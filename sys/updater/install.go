package updater

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ekesti.dev/etch/internal/update"
)

// Availability reports whether this client can currently self-update and, if
// not, why self-updates are unavailable.
func (c *Client) Availability() Availability {
	if c.isDev() {
		return UnavailableDev
	}
	if (c.opts.Feed == "" && !c.hasSource()) || c.opts.PublicKeys == "" {
		return UnavailableUnconfigured
	}
	if _, err := update.ParseKeyring(c.opts.PublicKeys); err != nil {
		return UnavailableUnconfigured
	}
	return availabilityFor(runtime.GOOS, startExe, c.opts.InstallTarget)
}

func availabilityFor(goos, exePath, explicitTarget string) Availability {
	if explicitTarget != "" {
		if goos == "darwin" {
			if !probeWritableDir(filepath.Dir(explicitTarget)) {
				return UnavailableReadOnly
			}
			return Available
		}
		if !probeWritableDir(explicitTarget) {
			return UnavailableReadOnly
		}
		return Available
	}

	exe := exePath
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	if goos == "darwin" {
		if strings.Contains(exe, "/AppTranslocation/") {
			return UnavailableTranslocated
		}
		bundle := bundleFromExe(exe)
		if !strings.HasSuffix(bundle, ".app") {
			return UnavailableNotBundle
		}
		if !probeWritableDir(filepath.Dir(bundle)) {
			return UnavailableReadOnly
		}
		return Available
	}
	if goos == "linux" && runningInsideAppImage(exe) {
		return UnavailableAppImage
	}
	dir := filepath.Dir(exe)
	if !hasInstallMarker(dir) {
		return UnavailableNotInstalled
	}
	if !probeWritableDir(dir) {
		return UnavailableReadOnly
	}
	return Available
}

func hasInstallMarker(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, update.FileList))
	return err == nil && info.Mode().IsRegular()
}

func runningInsideAppImage(exe string) bool {
	if os.Getenv("APPIMAGE") == "" {
		return false
	}
	appDir := os.Getenv("APPDIR")
	if appDir == "" {
		return true
	}
	if real, err := filepath.EvalSymlinks(appDir); err == nil {
		appDir = real
	}
	appDir = filepath.Clean(appDir)
	exe = filepath.Clean(exe)
	return exe == appDir || strings.HasPrefix(exe, appDir+string(filepath.Separator))
}

func probeWritableDir(dir string) bool {
	probe, err := os.MkdirTemp(dir, ".app-update-")
	if err != nil {
		return false
	}
	_ = os.Remove(probe)
	return true
}

func bundleFromExe(exe string) string {
	return filepath.Dir(filepath.Dir(filepath.Dir(exe)))
}

func (c *Client) installTarget() (string, error) {
	if c.opts.InstallTarget != "" {
		return c.opts.InstallTarget, nil
	}
	exe := startExe
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	if runtime.GOOS == "darwin" {
		bundle := bundleFromExe(exe)
		if !strings.HasSuffix(bundle, ".app") {
			return "", errors.New("updater: only app bundles can update themselves")
		}
		return bundle, nil
	}
	if runtime.GOOS == "linux" && runningInsideAppImage(exe) {
		return "", errors.New("updater: AppImages cannot update themselves")
	}
	dir := filepath.Dir(exe)
	if !hasInstallMarker(dir) {
		return "", errors.New("updater: application directory is missing .app-files install marker")
	}
	return dir, nil
}

func (c *Client) pid() int {
	if p := c.pidOverride.Load(); p > 0 {
		return int(p)
	}
	return os.Getpid()
}

func (c *Client) installUpdate(ctx context.Context, open mirrorOpener, m update.Manifest, ring update.Keyring, current, target string, progress func(downloaded, total int64)) error {
	if len(ring) == 0 {
		return errors.New("no trusted update keys")
	}
	workParent := workDirParent(runtime.GOOS, target)
	work, err := os.MkdirTemp(workParent, workPattern(target))
	if err != nil {
		if runtime.GOOS == "darwin" {
			return fmt.Errorf("cannot write next to the app: %w", err)
		}
		return fmt.Errorf("cannot write to the app directory: %w", err)
	}
	_ = os.WriteFile(filepath.Join(work, ".active"), []byte(strconv.Itoa(c.pid())+"\n"), 0o600)
	staged := false
	defer func() {
		if !staged {
			_ = os.RemoveAll(work)
		}
	}()
	unpacked := filepath.Join(work, "app")
	swap := swapFiles
	if runtime.GOOS == "darwin" {
		swap = func(dir, target string) error {
			err := c.stageBundle(work, dir, target)
			staged = err == nil
			return err
		}
	}

	if d := m.Delta(current); d != nil {
		err := c.applyDelta(ctx, open, m, *d, ring, target, work, unpacked, progress)
		if err == nil {
			return swap(unpacked, target)
		}
		if ctx.Err() != nil {
			return err
		}
		// Source errors can include signed download URLs or credentials.
		log.WarnContext(ctx, "delta update failed; downloading the full archive",
			"from", d.From, "to", m.Version)
		if err := os.RemoveAll(unpacked); err != nil {
			return err
		}
	}

	archivePath := filepath.Join(work, "update.archive")
	urls := m.Artifact.CandidateURLs(m.Mirrors, m.Version)
	if err := c.downloadMirrors(ctx, open, urls, m.Artifact.Size, m.Artifact.SHA256, m.Artifact.Signature, ring, m.Target, archivePath, progress); err != nil {
		return err
	}
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	err = update.ExtractArchive(f, unpacked)
	f.Close()
	if err != nil {
		return err
	}
	return swap(unpacked, target)
}

func workDirParent(goos, target string) string {
	if goos == "darwin" {
		return filepath.Dir(target)
	}
	return target
}

func workPattern(target string) string {
	name := filepath.Base(target)
	if name == "." || strings.ContainsFunc(name, func(r rune) bool { return r < 0x80 && os.IsPathSeparator(uint8(r)) }) {
		name = "app"
	}
	return "." + name + ".update-"
}

func (c *Client) applyDelta(ctx context.Context, open mirrorOpener, m update.Manifest, d update.Delta, ring update.Keyring, target, work, dir string, progress func(downloaded, total int64)) error {
	path := filepath.Join(work, "update.delta")
	urls := d.CandidateURLs(m.Mirrors, m.Version)
	if err := c.downloadMirrors(ctx, open, urls, d.Size, d.SHA256, d.Signature, ring, m.Target, path, progress); err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if runtime.GOOS == "darwin" {
		if err := os.Mkdir(dir, 0o755); err != nil {
			return err
		}
		dir = filepath.Join(dir, filepath.Base(target))
	}
	return update.ApplyDelta(f, d.Size, d.From, m.Version, target, dir)
}

type stagedUpdate struct {
	work    string
	bundle  string
	target  string
	errFile string
}

type pendingMarker struct {
	PID    int    `json:"pid"`
	Target string `json:"target"`
	Bundle string `json:"bundle"`
}

type execCmdHandle struct {
	cmd *exec.Cmd
}

// stageBundle records a staged macOS .app bundle in memory and writes a
// .pending marker inside work without spawning any child process. The actual
// post-exit swapper is spawned lazily by ApplyPendingOnRelaunch or
// ApplyPendingOnQuit when the application exits.
func (c *Client) stageBundle(work, dir, target string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), ".app") {
		return errors.New("the update holds no app bundle")
	}
	errFile := c.lastInstallErrorPath()
	if errFile != "" {
		if err := os.MkdirAll(filepath.Dir(errFile), 0o755); err != nil {
			errFile = filepath.Join(ensureSecureFallbackDir(c.fallbackCacheDir()), "last-install-error.txt")
		}
		_ = os.Remove(errFile)
	}
	bundle := filepath.Join(dir, entries[0].Name())
	marker, err := json.Marshal(pendingMarker{
		PID:    c.pid(),
		Target: target,
		Bundle: bundle,
	})
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(work, ".pending"), marker, 0o600); err != nil {
		return err
	}
	p := &stagedUpdate{
		work:    work,
		bundle:  bundle,
		target:  target,
		errFile: errFile,
	}
	c.pendingMu.Lock()
	old := c.pending
	c.pending = p
	c.pendingMu.Unlock()
	if old != nil {
		_ = os.RemoveAll(old.work)
	}
	return nil
}

// HasPending reports whether a staged macOS bundle update is waiting to be
// swapped on exit or relaunch.
func (c *Client) HasPending() bool {
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	return c.pending != nil
}

func (c *Client) takePending() *stagedUpdate {
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	p := c.pending
	c.pending = nil
	return p
}

// ApplyPendingOnRelaunch spawns the short-lived post-exit swapper for a
// pending staged macOS update and instructs it to relaunch the updated bundle
// with args once the current process exits. It returns true if a pending update
// was handed off to the swapper (so the caller should skip its own relaunch).
func (c *Client) ApplyPendingOnRelaunch(args []string) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	p := c.takePending()
	if p == nil {
		return false
	}
	if err := os.WriteFile(filepath.Join(p.work, "relaunch"), []byte(setArgs(openArgs(p.target, args))), 0o644); err != nil {
		recordInstallError(p.errFile, fmt.Sprintf("could not prepare update relaunch: %v", err))
		_ = os.RemoveAll(p.work)
		return false
	}
	if err := c.spawnSwapper(p); err != nil {
		recordInstallError(p.errFile, fmt.Sprintf("could not start update swapper: %v", err))
		_ = os.RemoveAll(p.work)
		return false
	}
	return true
}

// ApplyPendingOnQuit spawns the short-lived post-exit swapper for a pending
// staged macOS update without relaunching the app after the swap completes.
func (c *Client) ApplyPendingOnQuit() {
	if runtime.GOOS != "darwin" {
		return
	}
	p := c.takePending()
	if p == nil {
		return
	}
	_ = os.Remove(filepath.Join(p.work, "relaunch"))
	if err := c.spawnSwapper(p); err != nil {
		recordInstallError(p.errFile, fmt.Sprintf("could not start update swapper: %v", err))
		_ = os.RemoveAll(p.work)
	}
}

func (c *Client) spawnSwapper(p *stagedUpdate) error {
	cmd := exec.Command("/bin/sh", "-c", installAfterExit, "app-update", strconv.Itoa(c.pid()), p.target, p.bundle, p.work, p.errFile)
	if err := cmd.Start(); err != nil {
		return err
	}
	// Record swapper PID and refresh work directory mtime so CleanLeftovers in
	// a promptly reopened app never deletes an in-flight staged bundle mid-swap.
	if cmd.Process != nil {
		_ = os.WriteFile(filepath.Join(p.work, ".swapper"), []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o600)
	}
	now := time.Now()
	_ = os.Chtimes(p.work, now, now)
	c.pendingMu.Lock()
	c.lastSwapper = &execCmdHandle{cmd: cmd}
	c.pendingMu.Unlock()
	return nil
}

func recordInstallError(errFile, msg string) {
	if errFile == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(errFile), 0o755)
	_ = os.WriteFile(errFile, []byte(msg+"\n"), 0o644)
}

const installAfterExit = `pid=$1 target=$2 new=$3 work=$4 errfile=$5
trap '' HUP
while kill -0 "$pid" 2>/dev/null; do sleep 0.05; done
record_err() {
	if [ -n "$errfile" ]; then
		mkdir -p "$(dirname "$errfile")" 2>/dev/null || true
		printf '%s\n' "$1" > "$errfile" 2>/dev/null || true
	fi
}
if err=$(mv "$target" "$work/old" 2>&1); then
	if err2=$(mv "$new" "$target" 2>&1); then
		:
	else
		mv "$work/old" "$target" 2>/dev/null || true
		record_err "could not move new app into place: $err2"
	fi
else
	record_err "could not replace installed app: $err"
fi
relaunch=
if [ -e "$work/relaunch" ]; then relaunch=1; . "$work/relaunch"; fi
rm -rf "$work"
if [ -n "$relaunch" ]; then exec /usr/bin/open "$@"; fi
`

func openArgs(bundle string, args []string) []string {
	if len(args) == 0 {
		return []string{bundle}
	}
	return append([]string{bundle, "--args"}, args...)
}

func setArgs(args []string) string {
	var b strings.Builder
	b.WriteString("set --")
	for _, a := range args {
		b.WriteString(" '")
		b.WriteString(strings.ReplaceAll(a, "'", `'\''`))
		b.WriteString("'")
	}
	b.WriteString("\n")
	return b.String()
}

var swapSeq atomic.Uint64

func swapFiles(dir, target string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var names []string
	ours := map[string]bool{}
	for _, e := range entries {
		if e.Name() != update.FileList {
			names = append(names, e.Name())
			ours[e.Name()] = true
		}
	}
	if len(names) == 0 {
		return errors.New("the update is empty")
	}
	suffix := fmt.Sprintf(".old-%d-%d", os.Getpid(), swapSeq.Add(1))
	var moved, placed [][2]string
	undo := func() {
		for i := len(placed) - 1; i >= 0; i-- {
			if err := renameFile(placed[i][1], placed[i][0]); err != nil {
				if rmErr := os.RemoveAll(placed[i][1]); rmErr != nil {
					log.Error("could not roll back a newly installed file",
						"path", placed[i][1], "error", err, "remove_error", rmErr)
				}
			}
		}
		for i := len(moved) - 1; i >= 0; i-- {
			if err := renameFile(moved[i][1], moved[i][0]); err != nil {
				log.Error("could not restore a file during rollback",
					"path", moved[i][0], "backup", moved[i][1], "error", err)
			}
		}
	}
	moveAside := func(dst string) error {
		aside := filepath.Join(target, "."+filepath.Base(dst)+suffix)
		if err := renameFile(dst, aside); err != nil {
			return err
		}
		moved = append(moved, [2]string{dst, aside})
		return nil
	}

	running := runningEntry(target)
	workPref := workPattern(target)
	var left []string
	for _, name := range installedEntries(target) {
		dst := filepath.Join(target, name)
		if ours[name] || name == running || strings.HasPrefix(name, workPref) {
			continue
		}
		if _, err := os.Lstat(dst); err != nil {
			continue
		}
		if err := moveAside(dst); err != nil {
			log.Warn("could not remove an obsolete file", "path", dst, "error", err)
			left = append(left, name)
		}
	}
	if err := update.WriteFileList(dir, append(names, left...)); err != nil {
		undo()
		return err
	}

	for _, name := range append(names, update.FileList) {
		src, dst := filepath.Join(dir, name), filepath.Join(target, name)
		if _, err := os.Lstat(dst); err == nil {
			if err := moveAside(dst); err != nil {
				undo()
				return err
			}
		}
		if err := renameFile(src, dst); err != nil {
			undo()
			return err
		}
		placed = append(placed, [2]string{src, dst})
	}
	for _, m := range moved {
		_ = os.RemoveAll(m[1])
	}
	return nil
}

func installedEntries(target string) []string {
	b, err := readAppFile(filepath.Join(target, update.FileList))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Warn("could not read the installed file list; keeping obsolete files", "error", err)
		}
		return nil
	}
	return update.ParseFileList(b)
}

func runningEntry(target string) string {
	if startExe == "" {
		return ""
	}
	exe, dir := startExe, target
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	if filepath.Dir(exe) != filepath.Clean(dir) {
		return ""
	}
	return filepath.Base(exe)
}

// CleanLeftovers removes stale .update-* staging directories, Windows/Linux
// .old-<pid> leftovers from prior processes, and expired .part downloads.
// Clients without updates configured touch nothing.
func (c *Client) CleanLeftovers() {
	if (c.opts.Feed == "" && !c.hasSource()) || c.opts.PublicKeys == "" {
		return
	}
	now := time.Now()
	target, targetErr := c.installTarget()
	if runtime.GOOS != "darwin" {
		dirs := map[string]bool{}
		if c.opts.InstallTarget == "" && startExe != "" {
			dirs[filepath.Dir(startExe)] = true
		}
		if targetErr == nil {
			dirs[target] = true
		}
		pid := c.pid()
		for dir := range dirs {
			olds, _ := filepath.Glob(filepath.Join(dir, ".*.old-*"))
			for _, p := range olds {
				if isUpdateLeftover(filepath.Base(p), pid) {
					_ = os.RemoveAll(p)
				}
			}
		}
	}
	if targetErr == nil {
		if stages, err := filepath.Glob(filepath.Join(workDirParent(runtime.GOOS, target), workPattern(target)+"*")); err == nil {
			for _, p := range stages {
				if workHasLivePID(p) {
					continue
				}
				if info, err := os.Stat(p); err == nil && now.Sub(info.ModTime()) > 5*time.Minute {
					_ = os.RemoveAll(p)
				}
			}
		}
	}
	parts, _ := filepath.Glob(filepath.Join(c.cacheDirPath(), "*.part"))
	for _, p := range parts {
		if info, err := os.Stat(p); err == nil && now.Sub(info.ModTime()) > 7*24*time.Hour {
			_ = os.Remove(p)
		}
	}
}

func workHasLivePID(workDir string) bool {
	for _, marker := range []string{".active", ".swapper"} {
		data, err := os.ReadFile(filepath.Join(workDir, marker))
		if err != nil {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
		if err == nil && pidAlive(pid) {
			return true
		}
	}
	return false
}

// isUpdateLeftover reports whether name is one that swapFiles gives an entry
// it moves aside (.<name>.old-<pid> or .<name>.old-<pid>-<seq>) of a process
// other than pid.
func isUpdateLeftover(name string, pid int) bool {
	i := strings.LastIndex(name, ".old-")
	if i < 2 || name[0] != '.' {
		return false
	}
	rest := name[i+len(".old-"):]
	pidPart, seqPart, hasSeq := strings.Cut(rest, "-")
	if !isAllASCIIDigits(pidPart, 1, 10) {
		return false
	}
	if hasSeq && !isAllASCIIDigits(seqPart, 1, 20) {
		return false
	}
	return pidPart != strconv.Itoa(pid)
}

func isAllASCIIDigits(s string, minLen, maxLen int) bool {
	if len(s) < minLen || len(s) > maxLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

var currentOSVersion = sync.OnceValue(func() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	b, err := os.ReadFile("/System/Library/CoreServices/SystemVersion.plist")
	if err != nil {
		return ""
	}
	s := string(b)
	const key = "<key>ProductVersion</key>"
	_, rest, ok := strings.Cut(s, key)
	if !ok {
		return ""
	}
	_, rest, ok = strings.Cut(rest, "<string>")
	if !ok {
		return ""
	}
	ver, _, ok := strings.Cut(rest, "</string>")
	if !ok {
		return ""
	}
	return strings.TrimSpace(ver)
})

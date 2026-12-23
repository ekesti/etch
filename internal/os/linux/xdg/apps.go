//go:build linux && !android && (amd64 || arm64)

package xdg

import (
	"bufio"
	"bytes"
	"cmp"
	"fmt"
	"hash/fnv"
	"image"
	"image/png"
	"mime"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
	xdraw "golang.org/x/image/draw"

	"ekesti.dev/etch/internal/os/driver"
)

type fileStamp struct {
	path    string
	exists  bool
	ino     uint64
	size    int64
	modSec  int64
	modNsec int64
}

func statStamp(path string) fileStamp {
	var st syscall.Stat_t
	if syscall.Stat(path, &st) != nil {
		return fileStamp{path: path}
	}
	return fileStamp{
		path:    path,
		exists:  true,
		ino:     st.Ino,
		size:    st.Size,
		modSec:  st.Mtim.Sec,
		modNsec: st.Mtim.Nsec,
	}
}

func stampsMatch(stamps []fileStamp) bool {
	for i := range stamps {
		if statStamp(stamps[i].path) != stamps[i] {
			return false
		}
	}
	return true
}

func dirExists(path string) bool {
	var st syscall.Stat_t
	return syscall.Stat(path, &st) == nil && st.Mode&syscall.S_IFMT == syscall.S_IFDIR
}

type desktopEntry struct {
	ID         string
	Path       string
	Type       string
	Name       string
	Exec       string
	WorkingDir string
	Icon       string
	TryExec    string
	Terminal   bool
	NoDisplay  bool
	Hidden     bool
	OnlyShowIn []string
	NotShowIn  []string
	MimeTypes  []string
}

func (e desktopEntry) toDriverApp() driver.Application {
	return driver.Application{Name: e.Name, ID: e.ID, Path: e.Path}
}

func parseDesktopEntry(id, path string, data []byte) desktopEntry {
	return parseDesktopEntryWithLangs(id, path, data, preferredLangPrefixes())
}

func parseDesktopEntryWithLangs(id, path string, data []byte, langs []string) desktopEntry {
	e := desktopEntry{ID: id, Path: path}
	bestNameRank := len(langs) + 1

	scanINI(data, func(section, k, v string) bool {
		if section != "[Desktop Entry]" {
			return true
		}
		switch {
		case k == "Type":
			e.Type = v
		case k == "Name":
			if e.Name == "" {
				e.Name = v
			}
		case strings.HasPrefix(k, "Name[") && strings.HasSuffix(k, "]"):
			loc := k[len("Name[") : len(k)-1]
			if rank := slices.Index(langs, loc); rank >= 0 && rank < bestNameRank {
				bestNameRank = rank
				e.Name = v
			}
		case k == "Exec":
			e.Exec = v
		case k == "Path":
			e.WorkingDir = v
		case k == "Icon":
			e.Icon = v
		case k == "TryExec":
			e.TryExec = v
		case k == "Terminal":
			e.Terminal = strings.EqualFold(v, "true")
		case k == "NoDisplay":
			e.NoDisplay = strings.EqualFold(v, "true")
		case k == "Hidden":
			e.Hidden = strings.EqualFold(v, "true")
		case k == "OnlyShowIn":
			e.OnlyShowIn = splitSemicolon(v)
		case k == "NotShowIn":
			e.NotShowIn = splitSemicolon(v)
		case k == "MimeType":
			e.MimeTypes = splitSemicolon(v)
		}
		return true
	})
	return e
}

func preferredLangPrefixes() []string {
	// Per GNU gettext, LANGUAGE is ignored when the effective locale is C/POSIX.
	locale := ""
	for _, env := range [3]string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(env); v != "" {
			if v == "C" || v == "POSIX" || strings.HasPrefix(v, "C.") {
				return nil
			}
			locale = v
			break
		}
	}
	raw := os.Getenv("LANGUAGE")
	if raw == "" {
		raw = locale
	}
	if raw == "" {
		return nil
	}
	// Fast path for a single locale entry (common LANG=xx_YY.UTF-8 case): no map alloc.
	if !strings.ContainsRune(raw, ':') {
		part, _, _ := strings.Cut(raw, ".")
		part, _, _ = strings.Cut(part, "@")
		if part == "" {
			return nil
		}
		if lang, _, ok := strings.Cut(part, "_"); ok && lang != "" && lang != part {
			return []string{part, lang}
		}
		return []string{part}
	}
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for part := range strings.SplitSeq(raw, ":") {
		part, _, _ = strings.Cut(part, ".")
		part, _, _ = strings.Cut(part, "@")
		add(part)
		if lang, _, ok := strings.Cut(part, "_"); ok {
			add(lang)
		}
	}
	return out
}

func currentDesktops() []string {
	v := os.Getenv("XDG_CURRENT_DESKTOP")
	if v == "" {
		return nil
	}
	var out []string
	for p := range strings.SplitSeq(v, ":") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func hasDesktopOverlap(desktops, list []string) bool {
	for _, d := range desktops {
		for _, item := range list {
			if strings.EqualFold(d, item) {
				return true
			}
		}
	}
	return false
}

func (e desktopEntry) shouldShow() bool {
	return e.shouldShowFor(currentDesktops())
}

func (e desktopEntry) shouldShowFor(desktops []string) bool {
	if e.Type != "Application" || e.NoDisplay || e.Hidden || e.Exec == "" || e.Name == "" {
		return false
	}
	if e.TryExec != "" {
		if filepath.IsAbs(e.TryExec) {
			if _, err := os.Stat(e.TryExec); err != nil {
				return false
			}
		} else if _, err := exec.LookPath(e.TryExec); err != nil {
			return false
		}
	}
	if len(e.OnlyShowIn) > 0 && !hasDesktopOverlap(desktops, e.OnlyShowIn) {
		return false
	}
	return !hasDesktopOverlap(desktops, e.NotShowIn)
}

func xdgDataDirs() []string {
	return xdgSearchDirs("XDG_DATA_HOME", ".local/share", "XDG_DATA_DIRS", "/usr/local/share:/usr/share")
}

func xdgConfigDirs() []string {
	return xdgSearchDirs("XDG_CONFIG_HOME", ".config", "XDG_CONFIG_DIRS", "/etc/xdg")
}

func dataDirsEnvKey() string {
	return os.Getenv("HOME") + "\x00" + os.Getenv("XDG_DATA_HOME") + "\x00" + os.Getenv("XDG_DATA_DIRS")
}

type desktopEntryCache struct {
	envKey  string
	dirs    []fileStamp
	entries []desktopEntry
	byID    map[string]desktopEntry
	byPath  map[string]desktopEntry
}

var (
	desktopEntriesMu    sync.Mutex
	cachedDesktopResult *desktopEntryCache
)

func loadDesktopEntries() *desktopEntryCache {
	envKey := dataDirsEnvKey() + "\x00" + os.Getenv("LC_ALL") + "\x00" + os.Getenv("LC_MESSAGES") + "\x00" + os.Getenv("LANG") + "\x00" + os.Getenv("LANGUAGE")
	desktopEntriesMu.Lock()
	if c := cachedDesktopResult; c != nil && c.envKey == envKey && stampsMatch(c.dirs) {
		desktopEntriesMu.Unlock()
		return c
	}
	desktopEntriesMu.Unlock()

	langs := preferredLangPrefixes()
	seen := map[string]bool{}
	var (
		entries []desktopEntry
		dirs    []fileStamp
	)
	for _, base := range xdgDataDirs() {
		rawAppDir := filepath.Join(base, "applications")
		// Stamp the unresolved path (syscall.Stat follows symlinks on every
		// check) so NixOS/Flatpak generation symlink swaps invalidate the cache.
		rootStamp := statStamp(rawAppDir)
		dirs = append(dirs, rootStamp)
		if !rootStamp.exists {
			continue
		}
		appDir := rawAppDir
		// Resolve top-level symlinks (common on NixOS/Flatpak) so WalkDir descends.
		if resolved, err := filepath.EvalSymlinks(rawAppDir); err == nil {
			appDir = resolved
		}
		_ = filepath.WalkDir(appDir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if path != appDir {
					dirs = append(dirs, statStamp(path))
				}
				return nil
			}
			if !strings.HasSuffix(d.Name(), ".desktop") {
				return nil
			}
			rel, err := filepath.Rel(appDir, path)
			if err != nil {
				return nil
			}
			id := strings.ReplaceAll(filepath.ToSlash(rel), "/", "-")
			if seen[id] {
				return nil
			}
			seen[id] = true
			if data, err := os.ReadFile(path); err == nil {
				entries = append(entries, parseDesktopEntryWithLangs(id, path, data, langs))
			}
			return nil
		})
	}
	byID := make(map[string]desktopEntry, len(entries))
	byPath := make(map[string]desktopEntry, len(entries))
	for _, e := range entries {
		byID[e.ID] = e
		byPath[e.Path] = e
	}
	res := &desktopEntryCache{
		envKey:  envKey,
		dirs:    dirs,
		entries: entries,
		byID:    byID,
		byPath:  byPath,
	}
	desktopEntriesMu.Lock()
	cachedDesktopResult = res
	desktopEntriesMu.Unlock()
	return res
}

// Applications returns installed desktop applications visible on this desktop.
func Applications() ([]driver.Application, error) {
	entries := loadDesktopEntries().entries
	desktops := currentDesktops()
	out := make([]driver.Application, 0, len(entries))
	for _, e := range entries {
		if e.shouldShowFor(desktops) {
			out = append(out, e.toDriverApp())
		}
	}
	return out, nil
}

func stripDesktopFieldCodes(s string) string {
	if !strings.ContainsRune(s, '%') {
		return s
	}
	var out strings.Builder
	out.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+1 < len(s) {
			next := s[i+1]
			if next == '%' {
				out.WriteByte('%')
				i++
				continue
			}
			// Drop standard/deprecated Desktop Entry Exec field codes.
			if strings.IndexByte("fFuUdDnNickvm", next) >= 0 {
				i++
				continue
			}
		}
		out.WriteByte(s[i])
	}
	return out.String()
}

// unescapeDesktopString applies the XDG Desktop Entry Specification's
// general string escape rules (\s, \n, \t, \r, \\) before Exec tokenization.
func unescapeDesktopString(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			switch s[i+1] {
			case 's':
				b.WriteByte(' ')
				i++
				continue
			case 'n':
				b.WriteByte('\n')
				i++
				continue
			case 't':
				b.WriteByte('\t')
				i++
				continue
			case 'r':
				b.WriteByte('\r')
				i++
				continue
			case '\\':
				b.WriteByte('\\')
				i++
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func parseDesktopExec(execLine string) []string {
	execLine = unescapeDesktopString(execLine)
	var args []string
	var cur strings.Builder
	inQuote := false
	escaped := false
	flush := func() {
		if cur.Len() == 0 {
			return
		}
		s := stripDesktopFieldCodes(cur.String())
		cur.Reset()
		if s != "" {
			args = append(args, s)
		}
	}
	for i := 0; i < len(execLine); i++ {
		c := execLine[i]
		if escaped {
			cur.WriteByte(c)
			escaped = false
			continue
		}
		switch {
		case c == '\\':
			if !inQuote || (i+1 < len(execLine) && strings.IndexByte("\"`$\\", execLine[i+1]) >= 0) {
				escaped = true
			} else {
				cur.WriteByte(c)
			}
		case c == '"':
			inQuote = !inQuote
		case !inQuote && (c == ' ' || c == '\t'):
			flush()
		default:
			cur.WriteByte(c)
		}
	}
	if escaped {
		cur.WriteByte('\\')
	}
	flush()
	return args
}

func startDetached(name string, args []string, dir, activationToken string) error {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if dir != "" {
		cmd.Dir = dir
	}
	if activationToken != "" {
		cmd.Env = append(os.Environ(), "XDG_ACTIVATION_TOKEN="+activationToken)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

var terminalCandidates = [...]struct {
	bin   string
	flags []string
}{
	{"xdg-terminal-exec", nil},
	{"x-terminal-emulator", []string{"-e"}},
	{"kitty", []string{"-e"}},
	{"alacritty", []string{"-e"}},
	{"foot", []string{"-e"}},
	{"wezterm", []string{"start", "--"}},
	{"ghostty", []string{"-e"}},
	{"konsole", []string{"-e"}},
	{"gnome-terminal", []string{"--"}},
	{"xfce4-terminal", []string{"-x"}},
	{"xterm", []string{"-e"}},
}

func wrapTerminalCommand(args []string) (string, []string, bool) {
	for _, c := range terminalCandidates {
		if p, err := exec.LookPath(c.bin); err == nil {
			return p, slices.Concat(c.flags, args), true
		}
	}
	return "", nil, false
}

// OpenApplication launches the application described by the .desktop file at path.
func OpenApplication(path, activationToken string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("etch: %q is not a desktop entry of an application: %w", path, err)
	}
	e := parseDesktopEntry(filepath.Base(path), path, data)
	if e.Type != "Application" || e.Exec == "" {
		return fmt.Errorf("etch: %q is not a desktop entry of an application", path)
	}
	args := parseDesktopExec(e.Exec)
	if len(args) == 0 {
		return fmt.Errorf("etch: empty Exec in %q", path)
	}
	if e.Terminal {
		if termBin, termArgs, ok := wrapTerminalCommand(args); ok {
			return startDetached(termBin, termArgs, e.WorkingDir, activationToken)
		}
	}
	return startDetached(args[0], args[1:], e.WorkingDir, activationToken)
}

func openURIOptions(activationToken string) map[string]dbus.Variant {
	opts := map[string]dbus.Variant{}
	if activationToken != "" {
		opts["activation_token"] = dbus.MakeVariant(activationToken)
	}
	return opts
}

// OpenExternal opens a URL via the OpenURI portal, falling back to xdg-open.
func OpenExternal(bus *Bus, rawURL, activationToken string) error {
	if bus != nil {
		if conn, err := bus.Session(); err == nil {
			var handle dbus.ObjectPath
			if conn.Object(PortalDest, PortalPath).Call(
				OpenURIPortalIface+".OpenURI", 0, "", rawURL, openURIOptions(activationToken),
			).Store(&handle) == nil {
				return nil
			}
		}
	}
	return startDetached("xdg-open", []string{rawURL}, "", activationToken)
}

// OpenPath opens a local file or directory via the OpenURI portal (FD passing),
// falling back to xdg-open.
func OpenPath(bus *Bus, path, activationToken string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	openedViaPortal := false
	if bus != nil {
		if conn, cerr := bus.Session(); cerr == nil {
			// OpenURI.OpenFile opens both files and directories (OpenDirectory
			// opens the parent folder and highlights the item instead).
			var handle dbus.ObjectPath
			openedViaPortal = conn.Object(PortalDest, PortalPath).Call(
				OpenURIPortalIface+".OpenFile", 0, "", dbus.UnixFD(f.Fd()), openURIOptions(activationToken),
			).Store(&handle) == nil
		}
	}
	_ = f.Close()
	if openedViaPortal {
		return nil
	}
	return startDetached("xdg-open", []string{path}, "", activationToken)
}

func fileURI(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

// ShowItemInFolder reveals path in the user's file manager via
// org.freedesktop.FileManager1, falling back to opening its parent directory.
func ShowItemInFolder(bus *Bus, path, activationToken string) error {
	if path == "" {
		return fmt.Errorf("etch: empty path")
	}
	if bus != nil {
		if conn, err := bus.Session(); err == nil {
			if conn.Object("org.freedesktop.FileManager1", "/org/freedesktop/FileManager1").Call(
				"org.freedesktop.FileManager1.ShowItems", 0, []string{fileURI(path)}, activationToken,
			).Err == nil {
				return nil
			}
		}
	}
	return OpenPath(bus, filepath.Dir(path), activationToken)
}

// DefaultApp resolves the default desktop application for a URL or local path
// by inspecting mimeapps.list and installed .desktop entries.
func DefaultApp(rawURL string) (driver.Application, error) {
	var mimeType string
	if u, err := url.Parse(rawURL); err == nil && u.Scheme != "" && u.Scheme != "file" {
		mimeType = "x-scheme-handler/" + strings.ToLower(u.Scheme)
	} else {
		path := rawURL
		if u != nil && u.Scheme == "file" {
			path = u.Path
		}
		if path == "" {
			return driver.Application{}, fmt.Errorf("etch: invalid URL %q", rawURL)
		}
		mimeType = guessMIMEType(path)
	}
	if mimeType == "" {
		return driver.Application{}, fmt.Errorf("etch: no application found for %q", rawURL)
	}

	dc := loadDesktopEntries()
	defaults, added, removed := lookupMimeApps(mimeType)
	for _, id := range defaults {
		if e, ok := dc.byID[id]; ok && !e.Hidden {
			return e.toDriverApp(), nil
		}
	}
	for _, id := range added {
		if e, ok := dc.byID[id]; ok && !e.Hidden {
			return e.toDriverApp(), nil
		}
	}
	for _, e := range dc.entries {
		if e.Hidden || removed[e.ID] {
			continue
		}
		for _, mt := range e.MimeTypes {
			if strings.EqualFold(mt, mimeType) {
				return e.toDriverApp(), nil
			}
		}
	}
	return driver.Application{}, fmt.Errorf("etch: no application found for %q", rawURL)
}

func mimeAppsPaths() []string {
	desktops := currentDesktops()
	var paths []string
	addDir := func(dir string) {
		for _, d := range desktops {
			paths = append(paths, filepath.Join(dir, strings.ToLower(d)+"-mimeapps.list"))
		}
		paths = append(paths, filepath.Join(dir, "mimeapps.list"))
	}
	for _, cfg := range xdgConfigDirs() {
		addDir(cfg)
	}
	for _, dir := range xdgDataDirs() {
		addDir(filepath.Join(dir, "applications"))
	}
	return paths
}

type mimeAppsRecord struct {
	defaults []string
	added    []string
	removed  map[string]bool
	seenDef  map[string]bool
	seenAdd  map[string]bool
}

type mimeAppsCache struct {
	envKey string
	files  []fileStamp
	byMIME map[string]*mimeAppsRecord
}

var (
	mimeAppsMu    sync.Mutex
	cachedMimeApp *mimeAppsCache
)

func loadMimeAppsCache() *mimeAppsCache {
	envKey := os.Getenv("XDG_CONFIG_HOME") + "\x00" + os.Getenv("XDG_CONFIG_DIRS") + "\x00" +
		dataDirsEnvKey() + "\x00" + os.Getenv("XDG_CURRENT_DESKTOP")
	mimeAppsMu.Lock()
	if c := cachedMimeApp; c != nil && c.envKey == envKey && stampsMatch(c.files) {
		mimeAppsMu.Unlock()
		return c
	}
	mimeAppsMu.Unlock()

	paths := mimeAppsPaths()
	files := make([]fileStamp, len(paths))
	byMIME := map[string]*mimeAppsRecord{}
	getRec := func(mt string) *mimeAppsRecord {
		rec := byMIME[mt]
		if rec == nil {
			rec = &mimeAppsRecord{}
			byMIME[mt] = rec
		}
		return rec
	}
	for i, p := range paths {
		files[i] = statStamp(p)
		if !files[i].exists {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		scanINI(data, func(section, k, v string) bool {
			if section != defaultAppsSection && section != "[Added Associations]" && section != "[Removed Associations]" {
				return true
			}
			mt := toLowerASCIIFast(k)
			rec := getRec(mt)
			ids := splitSemicolon(v)
			switch section {
			case defaultAppsSection:
				if rec.seenDef == nil {
					rec.seenDef = map[string]bool{}
				}
				for _, id := range ids {
					if !rec.seenDef[id] {
						rec.seenDef[id] = true
						rec.defaults = append(rec.defaults, id)
					}
				}
			case "[Added Associations]":
				if rec.seenAdd == nil {
					rec.seenAdd = map[string]bool{}
				}
				for _, id := range ids {
					if !rec.removed[id] && !rec.seenAdd[id] {
						rec.seenAdd[id] = true
						rec.added = append(rec.added, id)
					}
				}
			case "[Removed Associations]":
				if rec.removed == nil {
					rec.removed = map[string]bool{}
				}
				for _, id := range ids {
					rec.removed[id] = true
				}
			}
			return true
		})
	}
	res := &mimeAppsCache{envKey: envKey, files: files, byMIME: byMIME}
	mimeAppsMu.Lock()
	cachedMimeApp = res
	mimeAppsMu.Unlock()
	return res
}

func lookupMimeApps(mimeType string) (defaults, added []string, removed map[string]bool) {
	rec := loadMimeAppsCache().byMIME[toLowerASCIIFast(mimeType)]
	if rec == nil {
		return nil, nil, nil
	}
	return rec.defaults, rec.added, rec.removed
}

type mimeGlobRule struct {
	mime          string
	pat           string
	patLen        int
	weight        int
	caseSensitive bool
}

type mimeGlobCache struct {
	envKey   string
	files    []fileStamp
	bySuffix map[string]mimeGlobRule
	complex  []mimeGlobRule
}

var (
	mimeGlobMu     sync.Mutex
	cachedMimeGlob *mimeGlobCache
)

func toLowerASCIIFast(s string) string {
	for i := range len(s) {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || c >= 0x80 {
			return strings.ToLower(s)
		}
	}
	return s
}

func loadMimeGlobCache() *mimeGlobCache {
	envKey := dataDirsEnvKey()
	mimeGlobMu.Lock()
	if c := cachedMimeGlob; c != nil && c.envKey == envKey && stampsMatch(c.files) {
		mimeGlobMu.Unlock()
		return c
	}
	mimeGlobMu.Unlock()

	dirs := xdgDataDirs()
	files := make([]fileStamp, len(dirs))
	bySuffix := map[string]mimeGlobRule{}
	var complexRules []mimeGlobRule

	for i, dir := range dirs {
		p := filepath.Join(dir, "mime", "globs2")
		files[i] = statStamp(p)
		if !files[i].exists {
			continue
		}
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := sc.Text()
			if line == "" || line[0] == '#' {
				continue
			}
			parts := strings.Split(line, ":")
			if len(parts) < 3 {
				continue
			}
			weight, err := strconv.Atoi(parts[0])
			if err != nil {
				continue
			}
			mt, pat := parts[1], parts[2]
			caseSensitive := len(parts) >= 4 && strings.Contains(parts[3], "cs")
			// Index simple case-insensitive "*.literal" suffix rules directly for O(dots) lookup.
			if !caseSensitive && len(pat) > 2 && pat[0] == '*' && pat[1] == '.' && !strings.ContainsAny(pat[2:], "*?[\\") {
				suffix := toLowerASCIIFast(pat[1:])
				prev, exists := bySuffix[suffix]
				if !exists || weight > prev.weight || (weight == prev.weight && len(pat) > prev.patLen) {
					bySuffix[suffix] = mimeGlobRule{mime: mt, patLen: len(pat), weight: weight}
				}
				continue
			}
			matchPat := pat
			if !caseSensitive {
				matchPat = toLowerASCIIFast(pat)
			}
			complexRules = append(complexRules, mimeGlobRule{
				mime:          mt,
				pat:           matchPat,
				patLen:        len(pat),
				weight:        weight,
				caseSensitive: caseSensitive,
			})
		}
		_ = f.Close()
	}

	res := &mimeGlobCache{
		envKey:   envKey,
		files:    files,
		bySuffix: bySuffix,
		complex:  complexRules,
	}
	mimeGlobMu.Lock()
	cachedMimeGlob = res
	mimeGlobMu.Unlock()
	return res
}

func matchSharedMimeGlob(base string) string {
	cache := loadMimeGlobCache()
	lowerBase := toLowerASCIIFast(base)
	bestMIME := ""
	bestWeight := -1
	bestLen := -1

	for i := range len(lowerBase) {
		if lowerBase[i] == '.' {
			if r, ok := cache.bySuffix[lowerBase[i:]]; ok {
				if r.weight > bestWeight || (r.weight == bestWeight && r.patLen > bestLen) {
					bestMIME, bestWeight, bestLen = r.mime, r.weight, r.patLen
				}
			}
		}
	}
	for i := range cache.complex {
		r := &cache.complex[i]
		target := lowerBase
		if r.caseSensitive {
			target = base
		}
		if matched, err := filepath.Match(r.pat, target); err != nil || !matched {
			continue
		}
		if r.weight > bestWeight || (r.weight == bestWeight && r.patLen > bestLen) {
			bestMIME, bestWeight, bestLen = r.mime, r.weight, r.patLen
		}
	}
	return bestMIME
}

func guessMIMEType(path string) string {
	if dirExists(path) {
		return "inode/directory"
	}
	// Check FreeDesktop shared-mime-info globs2 first so compound extensions
	// (e.g. *.tar.gz) and Linux-specific MIME globs take precedence over single-suffix stdlib guesses.
	if base := filepath.Base(path); base != "" && base != "." && base != "/" {
		if mt := matchSharedMimeGlob(base); mt != "" {
			return mt
		}
	}
	if ext := toLowerASCIIFast(filepath.Ext(path)); ext != "" {
		if mt := mime.TypeByExtension(ext); mt != "" {
			mt, _, _ = strings.Cut(mt, ";")
			return strings.TrimSpace(mt)
		}
	}
	return "application/octet-stream"
}

// FileIcon returns a PNG icon of size x size pixels for a file, folder, or
// .desktop entry from XDG icon themes.
func FileIcon(path string, size int) ([]byte, error) {
	return FileIconWithTheme(path, "", size)
}

// FileIconWithTheme returns a PNG icon of size x size pixels for path,
// preferring activeTheme (and its index.theme Inherits chain) before fallback themes.
func FileIconWithTheme(path, activeTheme string, size int) ([]byte, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	var names []string
	if strings.HasSuffix(path, ".desktop") {
		if e, ok := loadDesktopEntries().byPath[path]; ok {
			if e.Icon != "" {
				names = append(names, e.Icon)
			}
		} else if data, err := os.ReadFile(path); err == nil {
			if e := parseDesktopEntry(filepath.Base(path), path, data); e.Icon != "" {
				names = append(names, e.Icon)
			}
		}
	}
	names = append(names, mimeIconNames(guessMIMEType(path))...)
	if pngBytes, ok := lookupIconPNGWithTheme(names, activeTheme, size); ok {
		return pngBytes, nil
	}
	return nil, fmt.Errorf("etch: the icon theme has no icon for %q", path)
}

// TypeIcon returns a PNG icon of size x size pixels for files with extension ext.
func TypeIcon(ext string, size int) ([]byte, error) {
	return TypeIconWithTheme(ext, "", size)
}

// TypeIconWithTheme returns a PNG icon of size x size pixels for extension ext,
// preferring activeTheme (and its index.theme Inherits chain) before fallback themes.
func TypeIconWithTheme(ext, activeTheme string, size int) ([]byte, error) {
	ext = strings.TrimPrefix(ext, ".")
	mt := guessMIMEType("file." + ext)
	if pngBytes, ok := lookupIconPNGWithTheme(mimeIconNames(mt), activeTheme, size); ok {
		return pngBytes, nil
	}
	return nil, fmt.Errorf("etch: the icon theme has no icon for files of type %q", ext)
}

func mimeIconNames(mt string) []string {
	if mt == "inode/directory" {
		return []string{"folder", "inode-directory"}
	}
	out := []string{strings.ReplaceAll(mt, "/", "-")}
	if major, _, _ := strings.Cut(mt, "/"); major != "" {
		out = append(out, major+"-x-generic")
	}
	return append(out, "text-x-generic", "application-octet-stream")
}

var (
	fallbackIconThemes = [...]string{"hicolor", "Adwaita", "breeze", "Papirus"}
	iconCategories     = [...]string{"apps", "mimetypes", "places", "actions", "devices", "status"}
)

type iconCacheKey struct {
	envKey string
	theme  string
	names  string
	size   int
}

type iconCacheEntry struct {
	found    bool
	cachedAt time.Time
	stamp    fileStamp
	png      []byte
}

var (
	iconCacheMu sync.Mutex
	iconCache   = map[iconCacheKey]iconCacheEntry{}
)

const (
	maxIconCacheEntries  = 256
	iconNegativeCacheTTL = 30 * time.Second
)

// detectDesktopIconTheme reads the user's configured icon theme from KDE or
// GTK config files when no portal theme string was provided.
func detectDesktopIconTheme() string {
	cfgHome := xdgDir("XDG_CONFIG_HOME", ".config")
	if cfgHome == "" {
		return ""
	}
	if data, err := os.ReadFile(filepath.Join(cfgHome, "kdeglobals")); err == nil {
		var theme string
		scanINI(data, func(section, key, val string) bool {
			if section == "[Icons]" && key == "Theme" && strings.TrimSpace(val) != "" {
				theme = strings.TrimSpace(val)
				return false
			}
			return true
		})
		if theme != "" {
			return theme
		}
	}
	for _, rel := range [2]string{"gtk-4.0/settings.ini", "gtk-3.0/settings.ini"} {
		if data, err := os.ReadFile(filepath.Join(cfgHome, rel)); err == nil {
			var theme string
			scanINI(data, func(section, key, val string) bool {
				if section == "[Settings]" && key == "gtk-icon-theme-name" && strings.TrimSpace(val) != "" {
					theme = strings.TrimSpace(val)
					return false
				}
				return true
			})
			if theme != "" {
				return theme
			}
		}
	}
	return ""
}

// resolveIconThemeChain expands activeTheme through index.theme Inherits=
// (breadth-first, cycle-safe, bounded) followed by hicolor and common fallbacks.
func resolveIconThemeChain(activeTheme string, iconDirs []string) []string {
	var chain []string
	seen := map[string]bool{}
	var queue []string
	enqueue := func(t string) {
		t = strings.TrimSpace(t)
		if t == "" || seen[t] {
			return
		}
		seen[t] = true
		queue = append(queue, t)
	}
	if activeTheme != "" {
		enqueue(activeTheme)
	}
	const maxThemes = 16
	for len(queue) > 0 && len(chain) < maxThemes {
		cur := queue[0]
		queue = queue[1:]
		chain = append(chain, cur)
		for _, root := range iconDirs {
			data, err := os.ReadFile(filepath.Join(root, cur, "index.theme"))
			if err != nil {
				continue
			}
			scanINI(data, func(section, key, val string) bool {
				if section == "[Icon Theme]" && key == "Inherits" {
					for parent := range strings.SplitSeq(val, ",") {
						enqueue(parent)
					}
					return false
				}
				return true
			})
			break
		}
	}
	for _, fb := range fallbackIconThemes {
		if !seen[fb] {
			seen[fb] = true
			chain = append(chain, fb)
		}
	}
	return chain
}

func lookupIconPNG(names []string, size int) ([]byte, bool) {
	return lookupIconPNGWithTheme(names, "", size)
}

func lookupIconPNGWithTheme(names []string, activeTheme string, size int) ([]byte, bool) {
	if size <= 0 {
		size = 32
	}
	activeTheme = strings.TrimSpace(activeTheme)
	if activeTheme == "" {
		activeTheme = detectDesktopIconTheme()
	}
	key := iconCacheKey{
		envKey: dataDirsEnvKey(),
		theme:  activeTheme,
		names:  strings.Join(names, "\x00"),
		size:   size,
	}
	now := time.Now()
	iconCacheMu.Lock()
	if hit, ok := iconCache[key]; ok {
		iconCacheMu.Unlock()
		if !hit.found {
			if now.Sub(hit.cachedAt) < iconNegativeCacheTTL {
				return nil, false
			}
		} else if statStamp(hit.stamp.path) == hit.stamp {
			return bytes.Clone(hit.png), true
		}
	} else {
		iconCacheMu.Unlock()
	}

	var iconDirs []string
	for _, base := range xdgDataDirs() {
		iconDirs = append(iconDirs, filepath.Join(base, "icons"))
	}
	iconDirs = append(iconDirs, "/usr/share/pixmaps")
	themes := resolveIconThemeChain(activeTheme, iconDirs)
	sizeDirs := preferredIconSizeDirs(size)

	storeAndReturn := func(matchedPath string, b []byte) ([]byte, bool) {
		entry := iconCacheEntry{found: true, cachedAt: now, stamp: statStamp(matchedPath), png: b}
		iconCacheMu.Lock()
		if len(iconCache) >= maxIconCacheEntries {
			clear(iconCache)
		}
		iconCache[key] = entry
		iconCacheMu.Unlock()
		return bytes.Clone(b), true
	}

	for _, name := range names {
		if name == "" {
			continue
		}
		if filepath.IsAbs(name) {
			if b, ok := loadAndScalePNG(name, size); ok {
				return storeAndReturn(name, b)
			}
			continue
		}
		for _, theme := range themes {
			for _, root := range iconDirs {
				themeDir := filepath.Join(root, theme)
				if !dirExists(themeDir) {
					continue
				}
				for _, sz := range sizeDirs {
					szDir := filepath.Join(themeDir, sz)
					if !dirExists(szDir) {
						continue
					}
					for _, cat := range iconCategories {
						p := filepath.Join(szDir, cat, name+".png")
						if b, ok := loadAndScalePNG(p, size); ok {
							return storeAndReturn(p, b)
						}
					}
				}
			}
		}
		// Direct pixmaps fallback.
		for _, root := range iconDirs {
			if !dirExists(root) {
				continue
			}
			for _, cand := range [2]string{filepath.Join(root, name+".png"), filepath.Join(root, name)} {
				if b, ok := loadAndScalePNG(cand, size); ok {
					return storeAndReturn(cand, b)
				}
			}
		}
	}
	iconCacheMu.Lock()
	if len(iconCache) >= maxIconCacheEntries {
		clear(iconCache)
	}
	iconCache[key] = iconCacheEntry{found: false, cachedAt: now}
	iconCacheMu.Unlock()
	return nil, false
}

func preferredIconSizeDirs(want int) []string {
	sizes := []int{16, 22, 24, 32, 48, 64, 96, 128, 256, 512}
	abs := func(n int) int {
		if n < 0 {
			return -n
		}
		return n
	}
	slices.SortFunc(sizes, func(a, b int) int {
		return cmp.Or(cmp.Compare(abs(a-want), abs(b-want)), cmp.Compare(b, a))
	})
	out := make([]string, len(sizes))
	for i, s := range sizes {
		out[i] = fmt.Sprintf("%dx%d", s, s)
	}
	return out
}

func loadAndScalePNG(path string, size int) ([]byte, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, false
	}
	b := img.Bounds()
	if b.Dx() == size && b.Dy() == size {
		return raw, true
	}
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, b, xdraw.Src, nil)
	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return nil, false
	}
	return out.Bytes(), true
}

// UpdateLauncherEntry emits the com.canonical.Unity.LauncherEntry.Update
// signal for progress bars and badge counts on Plasma/Ubuntu docks.
func UpdateLauncherEntry(bus *Bus, progress float64, showing bool, badge string) {
	if bus == nil {
		return
	}
	conn, err := bus.Session()
	if err != nil {
		return
	}
	count, _ := strconv.Atoi(badge)
	props := map[string]dbus.Variant{
		"progress":         dbus.MakeVariant(progress),
		"progress-visible": dbus.MakeVariant(showing),
		"count":            dbus.MakeVariant(int64(count)),
		"count-visible":    dbus.MakeVariant(count > 0),
	}
	id := DesktopEntryID()
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
	path := dbus.ObjectPath(fmt.Sprintf("/com/canonical/unity/launcherentry/%d", h.Sum32()))
	_ = conn.Emit(path, "com.canonical.Unity.LauncherEntry.Update", "application://"+id, props)
}

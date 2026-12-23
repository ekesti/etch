package ctl

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// SessionRecord describes one live Etch dev/app control session registered for cross-CWD discovery.
type SessionRecord struct {
	PID       int    `json:"pid"`
	Addr      string `json:"addr"`
	CWD       string `json:"cwd"`
	App       string `json:"app,omitempty"`
	Mode      string `json:"mode,omitempty"`
	StartedAt int64  `json:"started_at"`
}

var sessionFileMu sync.Mutex

func sessionRegistryPath() string {
	if p := strings.TrimSpace(os.Getenv("ETCH_DEV_SESSIONS_FILE")); p != "" {
		return p
	}
	return defaultSessionRegistryPath()
}

func acquireSessionLock(path string) (func(), error) {
	sessionFileMu.Lock()
	unlockOS, err := lockSessionFileOS(path)
	if err != nil {
		sessionFileMu.Unlock()
		return nil, err
	}
	return func() {
		unlockOS()
		sessionFileMu.Unlock()
	}, nil
}

// ShouldAutoRegisterSession reports whether the current process should auto-register
// in the global Etch dev session registry (disabled for `go test` binaries unless
// ETCH_DEV_SESSIONS_FILE is explicitly set).
func ShouldAutoRegisterSession() bool {
	return shouldAutoRegisterSession()
}

func shouldAutoRegisterSession() bool {
	if strings.TrimSpace(os.Getenv("ETCH_DEV_SESSIONS_FILE")) != "" {
		return true
	}
	if len(os.Args) > 0 {
		arg0 := strings.ToLower(os.Args[0])
		if strings.HasSuffix(arg0, ".test") || strings.HasSuffix(arg0, ".test.exe") {
			return false
		}
	}
	return true
}

func normalizeSessionPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != "" {
		return filepath.Clean(resolved)
	}
	return clean
}

func loadSessionsLocked(path string) ([]SessionRecord, bool, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	var all []SessionRecord
	if len(b) == 0 {
		return nil, false, nil
	}
	if err := json.Unmarshal(b, &all); err != nil {
		return nil, true, nil
	}
	live := make([]SessionRecord, 0, len(all))
	pruned := false
	for _, r := range all {
		if r.Addr == "" || !processAlive(r.PID) {
			pruned = true
			continue
		}
		live = append(live, r)
	}
	return live, pruned, nil
}

func writeSessionsLocked(path string, recs []SessionRecord) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(recs, jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".etch-dev-sessions-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	var renameErr error
	attempts := 1
	if runtime.GOOS == "windows" {
		attempts = 8
	}
	for i := range attempts {
		renameErr = os.Rename(tmpName, path)
		if renameErr == nil {
			return nil
		}
		if i+1 < attempts {
			time.Sleep(time.Duration(i+1) * 5 * time.Millisecond)
		}
	}
	_ = os.Remove(tmpName)
	return renameErr
}

func sessionPathsEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// RegisterSession adds or updates a live session entry in the global registry, pruning dead PIDs.
func RegisterSession(rec SessionRecord) error {
	if strings.TrimSpace(rec.Addr) == "" {
		return nil
	}
	if rec.PID <= 0 {
		rec.PID = os.Getpid()
	}
	if rec.StartedAt == 0 {
		rec.StartedAt = time.Now().UnixNano()
	}
	rec.CWD = normalizeSessionPath(rec.CWD)
	if rec.CWD == "" {
		if wd, err := os.Getwd(); err == nil {
			rec.CWD = normalizeSessionPath(wd)
		}
	}

	path := sessionRegistryPath()
	unlock, err := acquireSessionLock(path)
	if err != nil {
		return err
	}
	defer unlock()

	live, _, err := loadSessionsLocked(path)
	if err != nil {
		return err
	}
	out := make([]SessionRecord, 0, len(live)+1)
	replaced := false
	for _, existing := range live {
		if existing.Addr == rec.Addr || (existing.PID == rec.PID && existing.Addr == rec.Addr) {
			if !replaced {
				out = append(out, rec)
				replaced = true
			}
			continue
		}
		out = append(out, existing)
	}
	if !replaced {
		out = append(out, rec)
	}
	return writeSessionsLocked(path, out)
}

// UnregisterSession removes matching session records for pid/addr (zero values act as wildcards) and prunes dead PIDs.
func UnregisterSession(pid int, addr string) error {
	path := sessionRegistryPath()
	unlock, err := acquireSessionLock(path)
	if err != nil {
		return err
	}
	defer unlock()

	live, pruned, err := loadSessionsLocked(path)
	if err != nil {
		return err
	}
	if len(live) == 0 && !pruned {
		return nil
	}
	out := make([]SessionRecord, 0, len(live))
	removed := pruned
	for _, existing := range live {
		pidMatch := pid == 0 || existing.PID == pid
		addrMatch := addr == "" || existing.Addr == addr
		if pidMatch && addrMatch {
			removed = true
			continue
		}
		out = append(out, existing)
	}
	if !removed {
		return nil
	}
	return writeSessionsLocked(path, out)
}

// ListSessions returns live registered Etch dev/app sessions after pruning exited PIDs.
func ListSessions() ([]SessionRecord, error) {
	path := sessionRegistryPath()
	unlock, err := acquireSessionLock(path)
	if err != nil {
		return nil, err
	}
	defer unlock()

	live, pruned, err := loadSessionsLocked(path)
	if err != nil {
		return nil, err
	}
	if pruned {
		_ = writeSessionsLocked(path, live)
	}
	return live, nil
}

// ResolveSessionAddr finds the best matching live control address for cwd.
// Priority: exact CWD -> deepest ancestor CWD -> shallowest descendant CWD -> single global session.
// Returns an explicit ambiguity error when multiple live sessions exist and none matches cwd.
func ResolveSessionAddr(cwd string) (string, error) {
	live, err := ListSessions()
	if err != nil || len(live) == 0 {
		return "", err
	}
	normCWD := normalizeSessionPath(cwd)

	var (
		exact      []SessionRecord
		ancestors  []SessionRecord
		ancestorLn int
		descend    []SessionRecord
		descDepth  int
	)
	if normCWD != "" {
		for _, r := range live {
			rcwd := normalizeSessionPath(r.CWD)
			if rcwd == "" {
				continue
			}
			if sessionPathsEqual(rcwd, normCWD) {
				exact = append(exact, r)
				continue
			}
			if isPathWithin(normCWD, rcwd) {
				if len(rcwd) > ancestorLn {
					ancestorLn = len(rcwd)
					ancestors = []SessionRecord{r}
				} else if len(rcwd) == ancestorLn {
					ancestors = append(ancestors, r)
				}
				continue
			}
			if isPathWithin(rcwd, normCWD) {
				d := pathDepthDiff(normCWD, rcwd)
				if descDepth == 0 || d < descDepth {
					descDepth = d
					descend = []SessionRecord{r}
				} else if d == descDepth {
					descend = append(descend, r)
				}
			}
		}
	}

	pickBest := func(recs []SessionRecord) SessionRecord {
		best := recs[0]
		for _, r := range recs[1:] {
			bestLive := strings.EqualFold(best.Mode, "live")
			curLive := strings.EqualFold(r.Mode, "live")
			if curLive && !bestLive {
				best = r
				continue
			}
			if bestLive && !curLive {
				continue
			}
			if r.StartedAt > best.StartedAt {
				best = r
			}
		}
		return best
	}

	switch {
	case len(exact) == 1:
		return exact[0].Addr, nil
	case len(exact) > 1:
		return pickBest(exact).Addr, nil
	case len(ancestors) == 1:
		return ancestors[0].Addr, nil
	case len(ancestors) > 1:
		return pickBest(ancestors).Addr, nil
	case len(descend) == 1:
		return descend[0].Addr, nil
	case len(descend) > 1:
		return pickBest(descend).Addr, nil
	case len(live) == 1:
		return live[0].Addr, nil
	default:
		// If all live sessions belong to a single CWD and include a LiveHost,
		// prefer the LiveHost over its supervised child app rather than failing as ambiguous.
		var liveHosts []SessionRecord
		firstCWD := normalizeSessionPath(live[0].CWD)
		sameCWD := firstCWD != ""
		for _, r := range live {
			if !sessionPathsEqual(normalizeSessionPath(r.CWD), firstCWD) {
				sameCWD = false
			}
			if strings.EqualFold(r.Mode, "live") {
				liveHosts = append(liveHosts, r)
			}
		}
		if sameCWD && len(liveHosts) > 0 {
			return pickBest(liveHosts).Addr, nil
		}
		return "", fmt.Errorf("multiple live sessions found (%d); pass --addr or run 'etch ctl sessions' to list", len(live))
	}
}

func isPathWithin(target, parent string) bool {
	rel, err := filepath.Rel(parent, target)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func pathDepthDiff(parent, child string) int {
	rel, err := filepath.Rel(parent, child)
	if err != nil || rel == "." {
		return 0
	}
	return strings.Count(rel, string(filepath.Separator)) + 1
}

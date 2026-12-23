package devcmd

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type changeKind uint8

const (
	changeNone changeKind = 0
	changeGo   changeKind = 1 << iota
	changeToken
	changeNative
	changeLocale
	changeShader
)

type fileSig struct {
	modUnix int64
	size    int64
}

type watchEvent struct {
	Kind        changeKind
	GoFiles     []string
	TokenFiles  []string
	NativeFiles []string
	LocaleFiles []string
	ShaderFiles []string
}

type watcherConfig struct {
	Roots       []string
	TokenFiles  []string
	LocaleDirs  []string
	ExcludeDirs []string
	Poll        time.Duration
	Debounce    time.Duration
}

type watcher struct {
	cfg        watcherConfig
	tokenSet   map[string]struct{}
	localeDirs map[string]struct{}
	exclude    map[string]struct{}
	snapshots  map[string]fileSig
}

func newWatcher(cfg watcherConfig) *watcher {
	if cfg.Poll <= 0 {
		cfg.Poll = 120 * time.Millisecond
	}
	if cfg.Debounce <= 0 {
		cfg.Debounce = 150 * time.Millisecond
	}
	if len(cfg.Roots) == 0 {
		cfg.Roots = []string{"."}
	}
	roots := make([]string, 0, len(cfg.Roots))
	for _, r := range cfg.Roots {
		if abs, err := filepath.Abs(r); err == nil {
			roots = append(roots, filepath.Clean(abs))
		} else {
			roots = append(roots, filepath.Clean(r))
		}
	}
	cfg.Roots = roots

	tokSet := make(map[string]struct{}, len(cfg.TokenFiles))
	for _, tf := range cfg.TokenFiles {
		if strings.TrimSpace(tf) == "" {
			continue
		}
		if abs, err := filepath.Abs(tf); err == nil {
			tokSet[filepath.Clean(abs)] = struct{}{}
		} else {
			tokSet[filepath.Clean(tf)] = struct{}{}
		}
	}

	excl := map[string]struct{}{
		".git":         {},
		"vendor":       {},
		"node_modules": {},
		"dist":         {},
		"tmp":          {},
	}
	for _, d := range cfg.ExcludeDirs {
		if abs, err := filepath.Abs(d); err == nil {
			excl[filepath.Clean(abs)] = struct{}{}
		}
		excl[filepath.Clean(d)] = struct{}{}
	}

	locDirs := make(map[string]struct{}, len(cfg.LocaleDirs))
	for _, ld := range cfg.LocaleDirs {
		if strings.TrimSpace(ld) == "" {
			continue
		}
		cleanDir := filepath.Clean(ld)
		if abs, err := filepath.Abs(cleanDir); err == nil {
			cleanDir = filepath.Clean(abs)
		}
		locDirs[cleanDir] = struct{}{}
		// Ensure configured locale dir is watched even if outside explicit --watch roots.
		if info, err := os.Stat(cleanDir); err == nil && info.IsDir() {
			covered := false
			for _, r := range cfg.Roots {
				if rel, rerr := filepath.Rel(r, cleanDir); rerr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					covered = true
					break
				}
			}
			if !covered {
				cfg.Roots = append(cfg.Roots, cleanDir)
			}
		}
	}

	w := &watcher{
		cfg:        cfg,
		tokenSet:   tokSet,
		localeDirs: locDirs,
		exclude:    excl,
		snapshots:  make(map[string]fileSig, 128),
	}
	_, _ = w.scan(true)
	return w
}

func (w *watcher) run(ctx context.Context, out chan<- watchEvent) {
	ticker := time.NewTicker(w.cfg.Poll)
	defer ticker.Stop()

	var pendingKind changeKind
	goSeen := make(map[string]struct{})
	tokSeen := make(map[string]struct{})
	natSeen := make(map[string]struct{})
	locSeen := make(map[string]struct{})
	shdSeen := make(map[string]struct{})
	var debounceTimer *time.Timer
	var debounceC <-chan time.Time

	stopTimer := func() {
		if debounceTimer != nil {
			if !debounceTimer.Stop() {
				select {
				case <-debounceTimer.C:
				default:
				}
			}
			debounceTimer = nil
			debounceC = nil
		}
	}
	defer stopTimer()

	flush := func() {
		if pendingKind == changeNone {
			return
		}
		ev := watchEvent{Kind: pendingKind}
		for p := range goSeen {
			ev.GoFiles = append(ev.GoFiles, p)
		}
		for p := range tokSeen {
			ev.TokenFiles = append(ev.TokenFiles, p)
		}
		for p := range natSeen {
			ev.NativeFiles = append(ev.NativeFiles, p)
		}
		for p := range locSeen {
			ev.LocaleFiles = append(ev.LocaleFiles, p)
		}
		for p := range shdSeen {
			ev.ShaderFiles = append(ev.ShaderFiles, p)
		}
		pendingKind = changeNone
		clear(goSeen)
		clear(tokSeen)
		clear(natSeen)
		clear(locSeen)
		clear(shdSeen)
		debounceTimer = nil
		debounceC = nil
		select {
		case out <- ev:
		case <-ctx.Done():
		}
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-debounceC:
			flush()
		case <-ticker.C:
			ev, changed := w.scan(false)
			if !changed {
				continue
			}
			pendingKind |= ev.Kind
			for _, p := range ev.GoFiles {
				goSeen[p] = struct{}{}
			}
			for _, p := range ev.TokenFiles {
				tokSeen[p] = struct{}{}
			}
			for _, p := range ev.NativeFiles {
				natSeen[p] = struct{}{}
			}
			for _, p := range ev.LocaleFiles {
				locSeen[p] = struct{}{}
			}
			for _, p := range ev.ShaderFiles {
				shdSeen[p] = struct{}{}
			}
			if debounceTimer == nil {
				debounceTimer = time.NewTimer(w.cfg.Debounce)
				debounceC = debounceTimer.C
			} else {
				if !debounceTimer.Stop() {
					select {
					case <-debounceTimer.C:
					default:
					}
				}
				debounceTimer.Reset(w.cfg.Debounce)
			}
		}
	}
}

func (w *watcher) scan(initial bool) (watchEvent, bool) {
	seen := make(map[string]fileSig, len(w.snapshots))
	for _, root := range w.cfg.Roots {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			clean := filepath.Clean(p)
			if d.IsDir() {
				if clean != root {
					name := d.Name()
					if name != "." && strings.HasPrefix(name, ".") {
						return filepath.SkipDir
					}
					if _, ok := w.exclude[name]; ok {
						return filepath.SkipDir
					}
				}
				if _, ok := w.exclude[clean]; ok {
					return filepath.SkipDir
				}
				return nil
			}
			kind := w.classify(clean)
			if kind == changeNone {
				return nil
			}
			info, ierr := d.Info()
			if ierr != nil {
				return nil
			}
			seen[clean] = fileSig{
				modUnix: info.ModTime().UnixNano(),
				size:    info.Size(),
			}
			return nil
		})
	}
	for tf := range w.tokenSet {
		if info, err := os.Stat(tf); err == nil && !info.IsDir() {
			seen[tf] = fileSig{
				modUnix: info.ModTime().UnixNano(),
				size:    info.Size(),
			}
		}
	}

	if initial {
		w.snapshots = seen
		return watchEvent{}, false
	}

	var ev watchEvent
	for p, sig := range seen {
		prev, ok := w.snapshots[p]
		if !ok || prev != sig {
			w.addEventFile(&ev, p)
		}
	}
	for p := range w.snapshots {
		if _, ok := seen[p]; !ok {
			w.addEventFile(&ev, p)
		}
	}
	w.snapshots = seen
	return ev, ev.Kind != changeNone
}

func (w *watcher) addEventFile(ev *watchEvent, path string) {
	k := w.classify(path)
	if k&changeToken != 0 {
		ev.Kind |= changeToken
		ev.TokenFiles = append(ev.TokenFiles, path)
	}
	if k&changeGo != 0 {
		ev.Kind |= changeGo
		ev.GoFiles = append(ev.GoFiles, path)
	}
	if k&changeNative != 0 {
		ev.Kind |= changeNative
		ev.NativeFiles = append(ev.NativeFiles, path)
	}
	if k&changeLocale != 0 {
		ev.Kind |= changeLocale
		ev.LocaleFiles = append(ev.LocaleFiles, path)
	}
	if k&changeShader != 0 {
		ev.Kind |= changeShader
		ev.ShaderFiles = append(ev.ShaderFiles, path)
	}
}

func (w *watcher) classify(cleanPath string) changeKind {
	if _, ok := w.tokenSet[cleanPath]; ok {
		return changeToken
	}
	base := filepath.Base(cleanPath)
	dir := filepath.Dir(cleanPath)
	isLocaleDir := false
	if len(w.localeDirs) > 0 {
		_, isLocaleDir = w.localeDirs[dir]
	} else {
		isLocaleDir = filepath.Base(dir) == "locales"
	}
	if isLocaleDir &&
		strings.HasSuffix(base, ".json") &&
		!strings.HasPrefix(base, ".") && !strings.HasPrefix(base, "_") {
		return changeLocale
	}
	if base == "go.mod" || base == "go.sum" {
		return changeGo
	}
	if strings.HasSuffix(base, ".go") && !strings.HasSuffix(base, "_test.go") {
		return changeGo
	}
	if strings.HasSuffix(strings.ToLower(base), ".etch.wgsl") && !strings.HasPrefix(base, ".") {
		return changeShader
	}
	switch strings.ToLower(filepath.Ext(base)) {
	case ".m", ".mm", ".c", ".h", ".metal", ".wgsl", ".hlsl":
		return changeNative
	}
	return changeNone
}

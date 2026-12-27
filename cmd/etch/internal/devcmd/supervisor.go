package devcmd

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"ekesti.dev/etch/cmd/etch/internal/appconfig"
	"ekesti.dev/etch/cmd/etch/internal/clierr"
	"ekesti.dev/etch/cmd/etch/internal/tier0"
	"ekesti.dev/etch/cmd/etch/internal/tracecmd"
	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/internal/term"
)

type stringSliceFlag []string

func (s *stringSliceFlag) String() string { return strings.Join(*s, ",") }
func (s *stringSliceFlag) Set(v string) error {
	for _, part := range strings.Split(v, ",") {
		p := strings.TrimSpace(part)
		if p != "" {
			*s = append(*s, p)
		}
	}
	return nil
}

type supervisorConfig struct {
	WorkDir       string
	Pkg           string
	WatchDirs     []string
	TokenFiles    []string
	CtlAddr       string
	PublicCtlAddr string
	ProbeMask     string
	Overlay       string
	Interval      time.Duration
	Tags          string
	AppArgs       []string
	ReloadState   bool
	ReplayTrace   string
	Interactive   bool
	NoColor       bool
	Verbose       bool
	Background    bool

	Stdout io.Writer
	Stderr io.Writer

	LiveMode         bool
	LiveDiff         bool
	NoTier0          bool
	DevTools         bool
	LiveHostAddr     string
	I18nDir          string
	I18nSource       string
	I18nLookup       bool
	MacOSMinVersion  string
	OnBuilding       func(reason string)
	OnBuildError     func(title, errText string)
	OnSynced         func(totalDur time.Duration)
	OnChildCrash     func(stderrTail string)
	OnToggleDiff     func() bool
	OnClearVault     func()
	OnHostRestart    func(reason string)
	OnBeginHotPatch  func()
	OnCancelHotPatch func()
	OnTier0Patch     func(count int, dur time.Duration)

	OnSwap        func(pid int, buildDur, swapDur time.Duration)
	OnBuildFailed func(errText string)
}

type childProc struct {
	cmd          *exec.Cmd
	pid          int
	doneCh       chan struct{}
	expectedStop bool
}

type tailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if b.max > 0 && len(b.buf) > b.max {
		b.buf = append(b.buf[:0], b.buf[len(b.buf)-b.max:]...)
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.buf))
}

type selfGenSig struct {
	modUnix int64
	size    int64
	sha     [32]byte
}

type buildRequest struct {
	gen             uint64
	reason          string
	coldReset       bool
	invalidateTier0 bool
}

type buildResult struct {
	gen       uint64
	outPath   string
	reason    string
	coldReset bool
	errOut    string
	err       error
	buildDur  time.Duration
}

type devSupervisor struct {
	cfg        supervisorConfig
	ui         *devTerminalUI
	tmpDir     string
	activeBin  string
	nextBin    string
	stateSeq   int
	overlayIx  int
	tier0      *tier0.Engine
	replayJSON string
	keyCh      chan string
	ctlFn      func(string) (ctl.Response, error)

	darkOverride   bool
	rtlOverride    bool
	motionMode     int // 0=1.0x, 1=0.25x, 2=paused
	localeIx       int
	localeOverride string
	selfGenMu      sync.Mutex
	selfGenFiles   map[string]selfGenSig
	reloads        int
	readyDur       time.Duration
	buildErr       bool

	mu          sync.Mutex
	child       *childProc
	devToolsMu  sync.Mutex
	devToolsCmd *exec.Cmd

	buildCancelMu    sync.Mutex
	buildCancel      context.CancelFunc
	buildCancelGen   uint64
	buildDoneCh      chan buildResult
	buildGen         uint64
	buildRunning     bool
	pendingBuild     *buildRequest
	buildWG          sync.WaitGroup
	replayCancelMu   sync.Mutex
	replayCancel     chan struct{}
	overrideCancelMu sync.Mutex
	overrideCancel   chan struct{}
}

var overlayCycleOrder = []string{"off", "damage", "clips", "rebuilds", "layout", "hits", "all"}

var devValueFlags = map[string]bool{
	"watch":        true,
	"watch-tokens": true,
	"addr":         true,
	"probe":        true,
	"overlay":      true,
	"interval":     true,
	"tags":         true,
	"args":         true,
	"replay":       true,
}

func reorderDevArgs(args []string) (flagArgs, posArgs, dashArgs []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			dashArgs = append(dashArgs, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			flagArgs = append(flagArgs, a)
			raw := strings.TrimPrefix(a, "--")
			if len(raw) == len(a) {
				raw = strings.TrimPrefix(a, "-")
			}
			name, _, hasEq := strings.Cut(raw, "=")
			if !hasEq && devValueFlags[name] && i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
			continue
		}
		posArgs = append(posArgs, a)
	}
	return flagArgs, posArgs, dashArgs
}

func parseDevConfig(args []string, wd string) (supervisorConfig, error) {
	fs := flag.NewFlagSet("dev", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var watchDirs stringSliceFlag
	var tokenFiles stringSliceFlag
	fs.Var(&watchDirs, "watch", "directory to watch (repeatable)")
	fs.Var(&tokenFiles, "watch-tokens", "JSON token file to hot-patch without recompiling (repeatable)")
	ctlAddr := fs.String("addr", "", "control socket/address (default auto-managed local socket/port)")
	probeMask := fs.String("probe", "default", "probe telemetry mask (off, default, all, or comma list)")
	overlay := fs.String("overlay", "off", "initial probe overlay (off, damage, clips, rebuilds, layout, hits, all)")
	interval := fs.Duration("interval", 120*time.Millisecond, "file watcher poll interval")
	tags := fs.String("tags", "", "additional go build -tags")
	appArgsStr := fs.String("args", "", "space-separated arguments forwarded to child app")
	noReloadState := fs.Bool("no-reload-state", false, "disable automatic state handover across restarts")
	noColor := fs.Bool("no-color", false, "disable ANSI colors in terminal UI")
	verbose := fs.Bool("verbose", false, "show build details and new PIDs")
	background := fs.Bool("background", false, "start without stealing OS foreground focus (sets ETCH_BACKGROUND=1)")
	liveMode := fs.Bool("live", false, "use Always-Live Scene Host window (Process A + B)")
	liveDiff := fs.Bool("live-diff", false, "flash changed UI regions across --live reloads")
	noTier0 := fs.Bool("no-tier0", false, "disable Tier 0 instant literal hot-patching under --live")
	devTools := fs.Bool("devtools", false, "attach visual DevTools workbench window in non-live dev mode")
	replayTrace := fs.String("replay", "", "path to recorded trace JSON to replay on launch and reloads")

	flagArgs, posArgs, dashArgs := reorderDevArgs(args)
	if err := fs.Parse(flagArgs); err != nil {
		return supervisorConfig{}, err
	}

	pkg := "."
	explicitPkg := false
	if fs.NArg() > 0 {
		pkg = fs.Arg(0)
		explicitPkg = true
	} else if len(posArgs) > 0 {
		pkg = posArgs[0]
		explicitPkg = true
	}

	appCfg, err := appconfig.Load(wd)
	if err != nil {
		return supervisorConfig{}, err
	}
	if !explicitPkg && appCfg.Main != "" {
		pkg = appCfg.Main
	}
	var i18nDir string
	var i18nSource string
	var i18nLookup bool
	if appCfg.I18n != nil {
		i18nDir = strings.TrimSpace(appCfg.I18n.Dir)
		i18nSource = appCfg.I18n.Source
		i18nLookup = appCfg.I18n.Lookup
	}

	var appArgs []string
	if strings.TrimSpace(*appArgsStr) != "" {
		appArgs = strings.Fields(*appArgsStr)
	}
	appArgs = append(appArgs, dashArgs...)

	return supervisorConfig{
		WorkDir:         wd,
		Pkg:             pkg,
		WatchDirs:       watchDirs,
		TokenFiles:      tokenFiles,
		CtlAddr:         strings.TrimSpace(*ctlAddr),
		ProbeMask:       strings.TrimSpace(*probeMask),
		Overlay:         strings.TrimSpace(*overlay),
		Interval:        *interval,
		Tags:            strings.TrimSpace(*tags),
		AppArgs:         appArgs,
		ReloadState:     !*noReloadState,
		ReplayTrace:     strings.TrimSpace(*replayTrace),
		Interactive:     term.IsTerminal(os.Stdin),
		NoColor:         *noColor,
		Verbose:         *verbose,
		Background:      *background,
		LiveMode:        *liveMode,
		LiveDiff:        *liveDiff,
		NoTier0:         *noTier0,
		DevTools:        *devTools,
		I18nDir:         i18nDir,
		I18nSource:      i18nSource,
		I18nLookup:      i18nLookup,
		MacOSMinVersion: strings.TrimSpace(appCfg.MacOS.MinVersion),
	}, nil
}

func Run(args []string, stdout, stderr io.Writer) error {
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	cfg, err := parseDevConfig(args, wd)
	if err != nil {
		return clierr.Usage(err.Error())
	}
	cfg.Stdout, cfg.Stderr = stdout, stderr

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch {
	case cfg.LiveMode:
		err = runLiveDevCmd(ctx, stop, cfg)
	case cfg.DevTools:
		err = runNonLiveWithDevTools(ctx, stop, cfg)
	default:
		sup, initErr := newDevSupervisor(cfg)
		if initErr != nil {
			return initErr
		}
		err = sup.Run(ctx)
	}
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func newDevSupervisor(cfg supervisorConfig) (*devSupervisor, error) {
	if cfg.WorkDir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		cfg.WorkDir = wd
	}
	if cfg.Pkg == "" {
		cfg.Pkg = "."
	}
	if len(cfg.WatchDirs) == 0 {
		cfg.WatchDirs = []string{cfg.WorkDir}
	}
	if cfg.CtlAddr == "" {
		cfg.CtlAddr = defaultControlAddr(cfg.WorkDir)
	}
	if cfg.ProbeMask == "" {
		cfg.ProbeMask = "default"
	}
	if cfg.Overlay == "" {
		cfg.Overlay = "off"
	}
	if cfg.Interval <= 0 {
		cfg.Interval = 120 * time.Millisecond
	}
	if cfg.Stdout == nil {
		cfg.Stdout = io.Discard
	}
	if cfg.Stderr == nil {
		cfg.Stderr = io.Discard
	}
	tmpDir, err := os.MkdirTemp("", "etch-dev-*")
	if err != nil {
		return nil, err
	}
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	var replayJSON string
	if cfg.ReplayTrace != "" {
		raw, rerr := os.ReadFile(cfg.ReplayTrace)
		if rerr != nil {
			_ = os.RemoveAll(tmpDir)
			return nil, fmt.Errorf("read replay trace %s: %w", cfg.ReplayTrace, rerr)
		}
		events, perr := tracecmd.ParseTraceEvents(raw)
		if perr != nil {
			_ = os.RemoveAll(tmpDir)
			return nil, fmt.Errorf("parse replay trace %s: %w", cfg.ReplayTrace, perr)
		}
		compacted, merr := marshalCompactJSON(events)
		if merr != nil {
			_ = os.RemoveAll(tmpDir)
			return nil, merr
		}
		replayJSON = compacted
	}
	s := &devSupervisor{
		cfg:          cfg,
		ui:           newDevTerminalUI(cfg.Stdout, cfg.Stderr, cfg.NoColor),
		tmpDir:       tmpDir,
		activeBin:    filepath.Join(tmpDir, "app"+ext),
		nextBin:      filepath.Join(tmpDir, "app.next"+ext),
		replayJSON:   replayJSON,
		keyCh:        make(chan string, 8),
		buildDoneCh:  make(chan buildResult, 1),
		selfGenFiles: make(map[string]selfGenSig),
	}
	for i, name := range overlayCycleOrder {
		if strings.EqualFold(name, cfg.Overlay) {
			s.overlayIx = i
			break
		}
	}
	if cfg.LiveMode && !cfg.NoTier0 {
		s.tier0 = tier0.NewEngine(cfg.WorkDir, cfg.Pkg, cfg.Tags, filepath.Join(tmpDir, "overlay"))
	}
	return s, nil
}

func (s *devSupervisor) ChildPID() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.child == nil {
		return 0
	}
	select {
	case <-s.child.doneCh:
		return 0
	default:
		return s.child.pid
	}
}

func (cfg supervisorConfig) controlAddress() string {
	if cfg.PublicCtlAddr != "" {
		return cfg.PublicCtlAddr
	}
	return cfg.CtlAddr
}

func (s *devSupervisor) statusSnapshot() devUIStatus {
	var roots []string
	for _, dir := range s.cfg.WatchDirs {
		if rel, err := filepath.Rel(s.cfg.WorkDir, dir); err == nil {
			dir = rel
		}
		if dir == "." {
			dir = "./"
		}
		roots = append(roots, dir)
	}
	st := devUIStatus{
		Pkg:       s.cfg.Pkg,
		CtlAddr:   s.cfg.controlAddress(),
		Watching:  strings.Join(roots, ", "),
		PID:       s.ChildPID(),
		LiveMode:  s.cfg.LiveMode,
		LiveDiff:  s.cfg.LiveDiff,
		Building:  s.buildRunning,
		BuildErr:  s.buildErr,
		Overlay:   s.cfg.Overlay,
		ProbeMask: s.cfg.ProbeMask,
		Theme:     "light",
		Direction: "LTR",
		Motion:    motionLabels[s.motionMode],
		Locale:    s.localeOverride,
		Reloads:   s.reloads,
		ReadyDur:  s.readyDur,
	}
	if s.darkOverride {
		st.Theme = "dark"
	}
	if s.rtlOverride {
		st.Direction = "RTL"
	}
	if st.Locale == "" {
		st.Locale = "system"
	}
	return st
}

func (s *devSupervisor) writeDiscoveryFiles() func() {
	addr := s.cfg.controlAddress()
	localAddrFile := filepath.Join(s.cfg.WorkDir, ".etch-dev.addr")
	globalAddrFile := filepath.Join(os.TempDir(), "etch-dev.addr")
	_ = os.WriteFile(localAddrFile, []byte(addr+"\n"), 0o600)
	_ = os.WriteFile(globalAddrFile, []byte(addr+"\n"), 0o600)
	mode := "dev"
	if s.cfg.LiveMode {
		mode = "live"
	}
	_ = ctl.RegisterSession(ctl.SessionRecord{
		PID:       os.Getpid(),
		Addr:      addr,
		CWD:       s.cfg.WorkDir,
		App:       s.cfg.Pkg,
		Mode:      mode,
		StartedAt: time.Now().UnixNano(),
	})
	return func() {
		if cur, err := os.ReadFile(localAddrFile); err == nil && strings.TrimSpace(string(cur)) == addr {
			_ = os.Remove(localAddrFile)
		}
		if cur, err := os.ReadFile(globalAddrFile); err == nil && strings.TrimSpace(string(cur)) == addr {
			_ = os.Remove(globalAddrFile)
		}
		_ = ctl.UnregisterSession(os.Getpid(), addr)
		if !s.cfg.LiveMode {
			unlinkUnixSocket(s.cfg.CtlAddr)
		}
	}
}

func (s *devSupervisor) Run(ctx context.Context) error {
	defer os.RemoveAll(s.tmpDir)
	cleanAddr := s.writeDiscoveryFiles()
	defer cleanAddr()
	defer s.stopChild()
	defer s.stopDevToolsInspector()
	defer s.waitInFlightBuild()

	if s.cfg.Verbose {
		s.ui.info("Building " + s.cfg.Pkg)
	}
	if s.cfg.OnBuilding != nil {
		s.cfg.OnBuilding(s.cfg.Pkg)
	}
	buildStart := time.Now()
	title := "Shader build failed"
	err := s.regenShaders()
	var detail string
	if err == nil {
		title = "Build failed"
		detail, err = s.compile(ctx, s.activeBin)
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if detail == "" {
			detail = err.Error()
		}
		if !s.cfg.LiveMode {
			return fmt.Errorf("%s\n%s", title, strings.TrimSpace(detail))
		}
		s.buildFailed(title, detail)
		s.ui.printBanner(s.statusSnapshot(), false)
	} else {
		buildDur := time.Since(buildStart)
		swapStart := time.Now()
		pid, err := s.startChild("")
		if err != nil {
			return err
		}
		s.replayTraceAsync()
		swapDur := time.Since(swapStart)
		s.readyDur = buildDur + swapDur
		s.ui.printBanner(s.statusSnapshot(), false)
		if s.cfg.OnSynced != nil {
			s.cfg.OnSynced(s.readyDur)
		}
		if s.cfg.OnSwap != nil {
			s.cfg.OnSwap(pid, buildDur, swapDur)
		}
	}

	var localeDirs []string
	if dir := strings.TrimSpace(s.cfg.I18nDir); dir != "" {
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(s.cfg.WorkDir, dir)
		}
		localeDirs = append(localeDirs, filepath.Clean(dir))
	}
	watchCh := make(chan watchEvent, 16)
	w := newWatcher(watcherConfig{
		Roots:       s.cfg.WatchDirs,
		TokenFiles:  s.cfg.TokenFiles,
		LocaleDirs:  localeDirs,
		ExcludeDirs: []string{s.tmpDir},
		Poll:        s.cfg.Interval,
		Debounce:    120 * time.Millisecond,
	})
	go w.run(ctx, watchCh)

	keyCh := s.keyCh
	if keyCh == nil {
		keyCh = make(chan string, 8)
	}
	if s.cfg.Interactive {
		restoreTerm, rawOK := term.EnterRawMode(int(os.Stdin.Fd()))
		defer restoreTerm()
		go func() {
			if rawOK {
				for {
					ev, rerr := term.ReadKey(os.Stdin)
					if rerr != nil {
						return
					}
					cmd := ""
					switch ev.Kind {
					case term.KeyCtrlC:
						cmd = "q"
					case term.KeyRune:
						cmd = normalizeInteractiveRune(ev.Rune)
					}
					if cmd == "" {
						continue
					}
					select {
					case keyCh <- cmd:
					case <-ctx.Done():
						return
					}
				}
			}
			sc := bufio.NewScanner(os.Stdin)
			for sc.Scan() {
				cmd := normalizeInteractiveLine(sc.Text())
				select {
				case keyCh <- cmd:
				case <-ctx.Done():
					return
				}
			}
		}()
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case res := <-s.buildDoneCh:
			s.handleBuildResult(ctx, res)
		case cmd := <-keyCh:
			if s.handleKeyCommand(ctx, cmd) {
				return nil
			}
		case ev := <-watchCh:
			if s.isSelfGenEvent(ev) {
				continue
			}
			if len(ev.LocaleFiles) > 0 {
				if err := s.regenLocales(ev.LocaleFiles); err != nil {
					s.buildFailed("Catalog generation failed", err.Error())
					continue
				}
			}
			if len(ev.ShaderFiles) > 0 {
				if err := s.regenShaders(); err != nil {
					s.buildFailed("Shader build failed", err.Error())
					continue
				}
			}
			var t0 *tier0.Engine
			if !s.buildRunning {
				t0 = s.tier0
			}
			dec := classifyReloadEvent(ev, s.cfg.WorkDir, t0)
			switch dec.Tier {
			case tier0Noop:
				s.ui.info("No reload needed (" + dec.Reason + ")")
			case tier0ParamPatch:
				if len(dec.TokenFiles) > 0 {
					s.applyTokenFiles(dec.TokenFiles)
				}
				if len(dec.Patches) > 0 {
					files := shortFileList(s.cfg.WorkDir, ev.GoFiles)
					if ok, why := s.applyTier0Patches(dec.Patches, files); !ok {
						if s.cfg.Verbose && why != "" {
							s.ui.info("Patch skipped: " + why)
						}
						s.requestAsyncRebuild(ctx, files, false)
					}
				}
			case tier3HostRestart:
				if s.cfg.OnHostRestart != nil {
					s.cfg.OnHostRestart(dec.Reason)
				}
				s.requestAsyncRebuildWithOpts(ctx, "cold reset · "+dec.Reason, true, true)
			default:
				if len(dec.TokenFiles) > 0 {
					s.applyTokenFiles(dec.TokenFiles)
				}
				files := slices.Concat(ev.GoFiles, ev.LocaleFiles, ev.ShaderFiles)
				s.requestAsyncRebuild(ctx, shortFileList(s.cfg.WorkDir, files), false)
			}
		}
	}
}

func normalizeInteractiveRune(r rune) string {
	switch r {
	case 'R', 'L':
		return string(r)
	default:
		return strings.ToLower(string(r))
	}
}

func normalizeInteractiveLine(raw string) string {
	raw = strings.TrimSpace(raw)
	switch raw {
	case "R", "L":
		return raw
	default:
		return strings.ToLower(raw)
	}
}

func (s *devSupervisor) handleKeyCommand(ctx context.Context, cmd string) bool {
	switch cmd {
	case "q", "quit":
		return true
	case "r", "reload":
		s.requestAsyncRebuild(ctx, "manual reload", false)
	case "R", "reset", "cold":
		s.requestAsyncRebuild(ctx, "cold reset", true)
	case "o", "overlay":
		s.cycleOverlay()
	case "f", "flash", "diff":
		if s.cfg.OnToggleDiff != nil {
			s.cfg.LiveDiff = s.cfg.OnToggleDiff()
			s.ui.info("Reload diff: " + onOff(s.cfg.LiveDiff))
		} else {
			s.ui.logWarn("reload diff requires --live mode")
		}
	case "d", "dark":
		s.toggleDark()
	case "l", "rtl":
		s.toggleRTL()
	case "L", "locale":
		s.cycleLocale()
	case "m", "motion":
		s.cycleMotion()
	case "s", "step":
		s.stepMotion()
	case "p", "probe":
		s.printProbeSummary()
	case "i", "inspect", "devtools":
		s.openDevToolsInspector()
	case "c", "clear":
		s.ui.printBanner(s.statusSnapshot(), true)
	case "h", "?", "help":
		s.ui.printHelp(s.statusSnapshot())
	}
	return false
}

func shortFileList(base string, files []string) string {
	if len(files) == 0 {
		return "go source"
	}
	parts := make([]string, 0, min(len(files), 3))
	for _, f := range files {
		if len(parts) == 3 {
			parts = append(parts, "...")
			break
		}
		if rel, err := filepath.Rel(base, f); err == nil {
			parts = append(parts, rel)
		} else {
			parts = append(parts, filepath.Base(f))
		}
	}
	return strings.Join(parts, ", ")
}

package ctl

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt/probe"
)

// CommandHandler handles one registered dev/control command on the control server.
type CommandHandler func(args []string) (any, error)

// RawCommandHandler handles one registered dev/control command with access to the
// unsplit argument remainder (preserving whitespace inside JSON payloads).
type RawCommandHandler func(args []string, rawArgs string) (any, error)

type registeredCmd struct {
	id  uint64
	fn  CommandHandler
	raw RawCommandHandler
}

var (
	regMu       sync.RWMutex
	regNextID   uint64
	regCommands map[string][]registeredCmd

	regArenas        regList[ArenaStatsLookup]
	regScopeMeta     regList[ScopeMetaLookup]
	regWarnings      regList[WarningsLookup]
	regMenuShortcuts regList[MenuShortcutHook]
	regHookList      regList[Hooks]

	activeMu             sync.Mutex
	activeServer         atomic.Pointer[Server]
	activeAutoRegistered bool
)

type regItem[T any] struct {
	id uint64
	v  T
}

type regList[T any] struct {
	items []regItem[T]
}

func (l *regList[T]) add(v T) func() {
	regMu.Lock()
	regNextID++
	id := regNextID
	l.items = append(l.items, regItem[T]{id: id, v: v})
	regMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			regMu.Lock()
			for i := range l.items {
				if l.items[i].id == id {
					l.items = slices.Delete(l.items, i, i+1)
					break
				}
			}
			regMu.Unlock()
		})
	}
}

func (l *regList[T]) snapshotRev() []T {
	regMu.RLock()
	out := make([]T, len(l.items))
	for i := range l.items {
		out[i] = l.items[len(l.items)-1-i].v
	}
	regMu.RUnlock()
	return out
}

type (
	ArenaStatsLookup func() (nodeCap, nodeLive, textCap uint32, bytes uint64, ok bool)
	ScopeMetaLookup  func(scopeID uint32) (ScopeMeta, bool)
	WarningsLookup   func() (DevWarningsResult, bool)
	MenuShortcutHook func(k input.Key, mods input.Modifiers, roles bool) bool
)

var builtinCommandNames = []string{
	"buckets",
	CmdCapabilities,
	CmdChain,
	"commands",
	CmdComplete,
	"frames",
	CmdJank,
	CmdL1,
	"memory",
	CmdPerf,
	"ping",
	CmdPixel,
	CmdProbe,
	"quit",
	CmdRule,
	"scopes",
	"spans",
	"status",
	"stream",
	"summary",
	CmdXray,
}

// SubSpec describes a subcommand verb and its expected argument hints.
type SubSpec struct {
	Name    string
	Summary string
	Args    []string
}

// CommandSpec describes a canonical v2 DevTools command for discovery, CLI
// subcommand generation, and shell completion.
type CommandSpec struct {
	Name        string
	Group       string
	Summary     string
	Aliases     []string
	Usage       string
	Flags       []string
	Subcommands []SubSpec
}

// CompletionItem represents a single shell-completion candidate returned by
// CmdComplete.
type CompletionItem struct {
	Value       string `json:"value"`
	Description string `json:"description,omitempty"`
}

// CompletionResult is the response payload of CmdComplete.
type CompletionResult struct {
	Items     []CompletionItem `json:"items"`
	Directive string           `json:"directive,omitempty"` // "no_file_comp", "default"
}

var canonicalCommandCatalog = []CommandSpec{
	// 1. Session & Server
	{Name: "ping", Group: "session", Summary: "Check control server connectivity"},
	{Name: "status", Group: "session", Summary: "Show probe, trigger, capture, and runtime status"},
	{Name: CmdCapabilities, Group: "session", Summary: "Show supported DevTools host capabilities & commands"},
	{Name: "commands", Group: "session", Summary: "List all supported server commands"},
	{
		Name:    "windows",
		Group:   "session",
		Summary: "List open Etch windows & geometry (or windows resize <w> <h> [id])",
		Usage:   "[resize <width> <height> [id]]",
		Subcommands: []SubSpec{
			{Name: "resize", Summary: "Resize window dimensions", Args: []string{"1280", "800"}},
		},
	},
	{
		Name:    "i18n",
		Group:   "session",
		Summary: "Inspect active locale & catalogs (or i18n locale <tag|reset>)",
		Usage:   "[locale <tag|reset>]",
		Subcommands: []SubSpec{
			{Name: "locale", Summary: "Inspect or switch transient dev locale"},
		},
	},
	{Name: CmdDiag, Group: "session", Summary: "Aggregate status, env, l1, audits, and recent jank in one shot"},
	{
		Name:    CmdSession,
		Group:   "session",
		Summary: "Manage session lifecycle (reload-prepare|reload-clear|quit)",
		Usage:   "<reload-prepare|reload-clear|quit>",
		Subcommands: []SubSpec{
			{Name: "reload-prepare", Summary: "Snapshot dev state before swap", Args: []string{"noquit"}},
			{Name: "reload-clear", Summary: "Clear preserved dev reload state"},
			{Name: "quit", Summary: "Exit running dev session", Args: []string{"reloading"}},
		},
	},

	// 2. UI Inspection
	{
		Name:    "tree",
		Group:   "ui",
		Summary: "Inspect the live UI tree and node bounds",
		Flags:   []string{"filter", "depth", "max-children", "interactive", "flat"},
	},
	{Name: CmdL1, Group: "ui", Summary: "Inspect L1 Surface, ChannelBank, RDG, and probe snapshot"},
	{
		Name:    CmdXray,
		Group:   "ui",
		Summary: "Inspect live GPU scene pools, ChannelBank, RDG telemetry, or frame captures",
		Usage:   "[now|last|list|dump [id]|clear|arm]",
		Subcommands: []SubSpec{
			{Name: "now", Summary: "Capture the current GPU frame immediately"},
			{Name: "last", Summary: "Show the latest captured frame summary"},
			{Name: "list", Summary: "List recorded frame captures"},
			{Name: "dump", Summary: "Dump passes, spans, and primitives of a capture", Args: []string{"<id>"}},
			{Name: "clear", Summary: "Clear recorded frame captures"},
			{Name: "arm", Summary: "Arm capture of the next rendered frame"},
		},
	},
	{Name: CmdPixel, Group: "ui", Summary: "Explain pixel RGBA, GPUScene primitive stack, and node hit", Usage: "<x> <y>"},
	{Name: CmdFocus, Group: "ui", Summary: "Inspect active text/keyboard focus & IME state"},
	{Name: "pick", Group: "ui", Summary: "Hit-pick UI element at (x, y) and highlight", Usage: "<x> <y>"},
	{Name: "highlight", Group: "ui", Summary: "Highlight node bounds in live overlay", Usage: "<node-id>"},
	{
		Name:    CmdNode,
		Group:   "ui",
		Summary: "Inspect node or manage live node overrides (get|override)",
		Usage:   "<get|override|clear>",
		Subcommands: []SubSpec{
			{Name: "get", Summary: "Inspect properties of node ID"},
			{Name: "override", Summary: "Apply transient visual override"},
			{Name: "clear", Summary: "Clear node overrides"},
		},
	},
	{
		Name:    CmdCallsites,
		Group:   "ui",
		Summary: "Toggle node creation source file:line attribution",
		Usage:   "[on|off]",
		Subcommands: []SubSpec{
			{Name: "on", Summary: "Enable node callsite attribution"},
			{Name: "off", Summary: "Disable node callsite attribution"},
		},
	},
	{
		Name:    CmdWarnings,
		Group:   "ui",
		Summary: "Inspect or clear deduplicated dev-mode warnings",
		Usage:   "[clear]",
		Flags:   []string{"limit"},
		Subcommands: []SubSpec{
			{Name: "clear", Summary: "Clear recorded warnings"},
		},
	},
	{
		Name:    CmdTasks,
		Group:   "ui",
		Summary: "Inspect or clear scope-bound ui.Task goroutines",
		Usage:   "[clear]",
		Flags:   []string{"limit"},
		Subcommands: []SubSpec{
			{Name: "clear", Summary: "Clear finished task history"},
		},
	},

	// 3. Interactive Input & Trace
	{
		Name:    CmdInput,
		Group:   "input",
		Summary: "Inject click/rclick/dblclick/hover/move/type/key/scroll/drag or inspect input log",
		Usage:   "<click|rclick|dblclick|hover|move|type|key|scroll|drag|log> [args...]",
		Flags:   []string{"limit"},
		Subcommands: []SubSpec{
			{Name: "click", Summary: "Click at coordinates (x y) or selector (--node/--test-id/--text)"},
			{Name: "rclick", Summary: "Right-click at coordinates or selector"},
			{Name: "dblclick", Summary: "Double-click at coordinates or selector"},
			{Name: "hover", Summary: "Move pointer to coordinates or selector"},
			{Name: "move", Summary: "Alias for hover: move pointer to coordinates or selector"},
			{Name: "type", Summary: "Type literal text"},
			{Name: "key", Summary: "Send key press / chord (supports primary/cmd/ctrl/shift/alt)"},
			{Name: "scroll", Summary: "Scroll wheel delta (<dx> <dy> [--at x,y|--node|--test-id|--text] or <x> <y> <dx> <dy>)"},
			{Name: "drag", Summary: "Drag pointer (<x1> <y1> <x2> <y2> [--steps N])"},
			{Name: "log", Summary: "Show or clear recent input events"},
		},
	},
	{
		Name:    "trace",
		Group:   "input",
		Summary: "Record, inspect, or replay deterministic input traces",
		Usage:   "<start|stop|status|replay|clear>",
		Flags:   []string{"out"},
		Subcommands: []SubSpec{
			{Name: "start", Summary: "Start recording input trace"},
			{Name: "stop", Summary: "Stop and return trace JSON"},
			{Name: "status", Summary: "Show active trace recorder status"},
			{Name: "replay", Summary: "Replay trace file or JSON"},
			{Name: "clear", Summary: "Clear recorded trace buffer"},
		},
	},

	// 4. Audits
	{
		Name:    CmdAudit,
		Group:   "audit",
		Summary: "Run layout, idle, parity, or combined audits",
		Usage:   "[layout|idle|parity|all]",
		Subcommands: []SubSpec{
			{Name: "layout", Summary: "Audit geometry clipping & overlaps"},
			{Name: "idle", Summary: "Audit idle CPU/frame steadiness"},
			{Name: "parity", Summary: "Audit native parity checks"},
			{Name: "all", Summary: "Run all audits"},
		},
	},

	// 5. Performance & Telemetry
	{Name: CmdPerf, Group: "perf", Summary: "Show performance summary, frame timings, and active dev warnings"},
	{Name: "summary", Group: "perf", Summary: "Show P50/P95/max phase breakdown and active dev warnings"},
	{Name: "frames", Group: "perf", Summary: "Dump recent frame records (--since S, --limit N)", Flags: []string{"since", "limit"}},
	{Name: CmdJank, Group: "perf", Summary: "Dump jank outliers or correlated jank bundle", Flags: []string{"since", "limit"}},
	{Name: "scopes", Group: "perf", Summary: "Dump scope rebuild attributions (--since S, --limit N)", Flags: []string{"since", "limit"}},
	{Name: "spans", Group: "perf", Summary: "Dump probe span stats and records", Flags: []string{"since", "limit"}},
	{Name: "buckets", Group: "perf", Summary: "Dump per-second aggregated buckets", Flags: []string{"since", "limit"}},
	{Name: "memory", Group: "perf", Summary: "Snapshot atlas, image, GPU, arena, and Go heap memory", Flags: []string{"gc"}},
	{
		Name:    CmdProbe,
		Group:   "perf",
		Summary: "Configure probe mask, overlay, trigger, capture, reset, release",
		Usage:   "<mask|overlay|trigger|capture|reset|release>",
		Flags:   []string{"since", "limit"},
		Subcommands: []SubSpec{
			{Name: "mask", Summary: "Set telemetry category mask", Args: []string{"off", "default", "all"}},
			{Name: "overlay", Summary: "Toggle visual debug overlay", Args: []string{"off", "damage", "rebuilds", "layout", "hits", "all"}},
			{Name: "trigger", Summary: "Configure probe capture trigger"},
			{Name: "capture", Summary: "Start manual probe capture"},
			{Name: "reset", Summary: "Reset probe ring buffers"},
			{Name: "release", Summary: "Release manual capture state"},
		},
	},
	{Name: "stream", Group: "perf", Summary: "Stream live telemetry ticks", Usage: "[interval-ms]"},

	// 6. Capture & Automation
	{
		Name:    CmdScreenshot,
		Group:   "capture",
		Summary: "Render & save PNG screenshot of live app or node",
		Aliases: []string{"shot"},
		Usage:   "[out.png]",
		Flags:   []string{"out", "node", "pad", "crop", "crop-px", "backend", "scale", "inline"},
	},
	{
		Name:    CmdCapture,
		Group:   "capture",
		Summary: "Capture, list, scrub, or export L0 GPU frame snapshots",
		Usage:   "[list|snap|scrub <id> [maxItems [maxSpans]]|exit|export <path>]",
		Subcommands: []SubSpec{
			{Name: "list", Summary: "List recorded L0 frame captures"},
			{Name: "snap", Summary: "Capture the current frame into the ring buffer"},
			{Name: "scrub", Summary: "Freeze presentation at capture <id> sliced to [maxItems [maxSpans]]"},
			{Name: "exit", Summary: "Exit frame scrub mode and resume live presentation"},
			{Name: "export", Summary: "Export recorded snap bundle to <path.etch-snap>"},
		},
	},
	{
		Name:    CmdChain,
		Group:   "capture",
		Summary: "Run sequential/conditional command chain",
		Usage:   "[--file spec.json] [step...]",
		Flags:   []string{"file", "spec", "continue-on-error", "var", "do"},
	},
	{
		Name:    CmdRule,
		Group:   "capture",
		Summary: "Manage zero-overhead trigger rules",
		Usage:   "<add|list|get|enable|disable|remove|clear|history|test|wait>",
		Flags: []string{
			"file", "on", "event", "poll-cmd", "poll", "id", "name",
			"post-frames", "debounce", "cooldown", "cooldown-frames",
			"once", "max-fires", "include-cold", "disabled",
			"continue-on-error", "do", "wait",
		},
		Subcommands: []SubSpec{
			{Name: "add", Summary: "Add a trigger rule"},
			{Name: "list", Summary: "List registered rules"},
			{Name: "get", Summary: "Inspect a rule by ID"},
			{Name: "enable", Summary: "Enable a rule by ID"},
			{Name: "disable", Summary: "Disable a rule by ID"},
			{Name: "remove", Summary: "Remove rule by ID"},
			{Name: "clear", Summary: "Clear all trigger rules"},
			{Name: "history", Summary: "Inspect rule fire history"},
			{Name: "test", Summary: "Manually trigger a rule by ID"},
			{Name: "wait", Summary: "Wait for rule match"},
		},
	},

	// 7. Live Environment & Overrides
	{
		Name:    "env",
		Group:   "env",
		Summary: "Inspect or override Dark/RTL/Scale/ReduceMotion/Locale",
		Usage:   "[dark|rtl|scale|reduce-motion|locale|reset] [value]",
		Subcommands: []SubSpec{
			{Name: "dark", Summary: "Override dark appearance", Args: []string{"on", "off", "reset"}},
			{Name: "rtl", Summary: "Override right-to-left layout", Args: []string{"on", "off", "reset"}},
			{Name: "scale", Summary: "Override UI scale factor", Args: []string{"1.0", "1.5", "2.0", "reset"}},
			{Name: "reduce-motion", Summary: "Override reduced motion", Args: []string{"on", "off", "reset"}},
			{Name: "locale", Summary: "Override locale tag"},
			{Name: "reset", Summary: "Reset all env overrides"},
		},
	},
	{
		Name:    "motion",
		Group:   "env",
		Summary: "Inspect, pause, resume, scale, or step Motion clock",
		Usage:   "[pause|resume|scale|step|reset]",
		Subcommands: []SubSpec{
			{Name: "pause", Summary: "Pause motion clock"},
			{Name: "resume", Summary: "Resume motion clock"},
			{Name: "scale", Summary: "Scale motion clock speed", Args: []string{"0.25", "0.5", "1.0", "2.0"}},
			{Name: "step", Summary: "Step paused motion clock", Args: []string{"16ms"}},
			{Name: "reset", Summary: "Restore normal motion clock"},
		},
	},
	{
		Name:    "token",
		Group:   "env",
		Summary: "Inspect or apply live theme tokens",
		Usage:   "[list|get|set|apply|reset]",
		Subcommands: []SubSpec{
			{Name: "list", Summary: "List registered color & float tokens"},
			{Name: "get", Summary: "Read live token value"},
			{Name: "set", Summary: "Override single token value"},
			{Name: "apply", Summary: "Apply JSON object of token overrides"},
			{Name: "reset", Summary: "Clear live token overrides"},
		},
	},
	{
		Name:    CmdVault,
		Group:   "env",
		Summary: "List or clear preserved dev StateVault entries",
		Usage:   "[list|clear]",
		Subcommands: []SubSpec{
			{Name: "list", Summary: "List stored vault keys"},
			{Name: "clear", Summary: "Clear stored vault entries"},
		},
	},
	{
		Name:    CmdMount,
		Group:   "env",
		Summary: "Inspect or configure DevTools workbench mount placement",
		Usage:   "[status|bottom|right|left|floating|detach|close]",
		Subcommands: []SubSpec{
			{Name: "status", Summary: "Inspect workbench mount state"},
			{Name: "bottom", Summary: "Dock DevTools at bottom"},
			{Name: "right", Summary: "Dock DevTools at right"},
			{Name: "left", Summary: "Dock DevTools at left"},
			{Name: "floating", Summary: "Detach DevTools to floating window"},
			{Name: "close", Summary: "Close mounted DevTools"},
		},
	},
	{
		Name:    "devparam",
		Group:   "env",
		Summary: "Inspect or set registered DevParams",
		Usage:   "<patch|reset>",
		Subcommands: []SubSpec{
			{Name: "patch", Summary: "Apply JSON DevParam patch"},
			{Name: "reset", Summary: "Clear DevParam overrides"},
		},
	},
}

// CommandCatalog returns the canonical v2 DevTools command catalog.
func CommandCatalog() []CommandSpec {
	out := make([]CommandSpec, len(canonicalCommandCatalog))
	copy(out, canonicalCommandCatalog)
	return out
}

// LookupSpec looks up a CommandSpec by canonical name or alias (case-insensitive).
func LookupSpec(name string) (CommandSpec, bool) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return CommandSpec{}, false
	}
	for _, spec := range canonicalCommandCatalog {
		if strings.EqualFold(spec.Name, key) || slices.Contains(spec.Aliases, key) {
			return spec, true
		}
	}
	return CommandSpec{}, false
}

// SuggestCommand returns the closest candidate within Levenshtein edit distance <= 2,
// or "" if no close match exists.
func SuggestCommand(input string, candidates []string) string {
	target := strings.ToLower(strings.TrimSpace(input))
	if target == "" {
		return ""
	}
	if len(candidates) == 0 {
		for _, spec := range canonicalCommandCatalog {
			candidates = append(candidates, spec.Name)
		}
	}
	best := ""
	bestDist := 3
	for _, cand := range candidates {
		cl := strings.ToLower(strings.TrimSpace(cand))
		if cl == "" || cl == target {
			continue
		}
		d := levenshteinDist(target, cl)
		if d < bestDist || (d == bestDist && d <= 2 && cand < best) {
			best = cand
			bestDist = d
		}
	}
	return best
}

func levenshteinDist(a, b string) int {
	la, lb := len(a), len(b)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}
	prev := make([]int, lb+1)
	cur := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		cur[0] = i
		for j := 1; j <= lb; j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			m := prev[j] + 1
			if cur[j-1]+1 < m {
				m = cur[j-1] + 1
			}
			if prev[j-1]+cost < m {
				m = prev[j-1] + cost
			}
			cur[j] = m
		}
		prev, cur = cur, prev
	}
	return prev[lb]
}

// EnvAddr returns the configured control server address from ETCH_DEV_CTL,
// falling back to ETCH_PROBE_ADDR. Returns "" when neither is set.
func EnvAddr() string {
	if addr := strings.TrimSpace(os.Getenv("ETCH_DEV_CTL")); addr != "" {
		return addr
	}
	return strings.TrimSpace(os.Getenv("ETCH_PROBE_ADDR"))
}

// Active returns the running process-singleton control Server started by StartEnv,
// or nil if dev/probe control is inactive.
func Active() *Server {
	return activeServer.Load()
}

func isSupervisedDevProcess() bool {
	return strings.TrimSpace(os.Getenv("ETCH_DEV_SUPERVISED")) != ""
}

// StartEnv starts the process-singleton control Server if ETCH_DEV_CTL or
// ETCH_PROBE_ADDR is set, using rec (or probe.Default() when nil) and dynamic
// process hooks. Calling StartEnv repeatedly while active returns the same Server.
// When neither env var is set, it returns (nil, nil) with zero goroutines or allocations.
func StartEnv(rec *probe.Recorder) (*Server, error) {
	if s := activeServer.Load(); s != nil {
		return s, nil
	}
	addr := EnvAddr()
	if addr == "" {
		return nil, nil
	}
	activeMu.Lock()
	defer activeMu.Unlock()
	if s := activeServer.Load(); s != nil {
		return s, nil
	}
	s, err := Listen(addr, rec, Hooks{})
	if err != nil {
		return nil, err
	}
	activeServer.Store(s)
	activeAutoRegistered = false
	if shouldAutoRegisterSession() && !isSupervisedDevProcess() {
		wd, _ := os.Getwd()
		app := ""
		if len(os.Args) > 0 {
			app = filepath.Base(os.Args[0])
		}
		_ = RegisterSession(SessionRecord{
			PID:       os.Getpid(),
			Addr:      s.Addr(),
			CWD:       wd,
			App:       app,
			Mode:      "app",
			StartedAt: time.Now().UnixNano(),
		})
		activeAutoRegistered = true
	}
	return s, nil
}

// CloseActive shuts down and clears the process-singleton control Server if active.
func CloseActive() error {
	activeMu.Lock()
	defer activeMu.Unlock()
	s := activeServer.Swap(nil)
	wasRegistered := activeAutoRegistered
	activeAutoRegistered = false
	if s == nil {
		return nil
	}
	if wasRegistered && shouldAutoRegisterSession() && !isSupervisedDevProcess() {
		_ = UnregisterSession(os.Getpid(), s.Addr())
	}
	return s.Close()
}

// RegisterCommand registers a custom control command (case-insensitive) and returns
// an idempotent unregister function.
func RegisterCommand(name string, fn CommandHandler) func() {
	if fn == nil {
		return func() {}
	}
	return registerCommandEntry(name, registeredCmd{fn: fn})
}

// RegisterRawCommand registers a custom control command that receives both split args
// and the unsplit raw argument string. Returns an idempotent unregister function.
func RegisterRawCommand(name string, fn RawCommandHandler) func() {
	if fn == nil {
		return func() {}
	}
	return registerCommandEntry(name, registeredCmd{raw: fn})
}

func registerCommandEntry(name string, entry registeredCmd) func() {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return func() {}
	}
	regMu.Lock()
	regNextID++
	id := regNextID
	entry.id = id
	if regCommands == nil {
		regCommands = make(map[string][]registeredCmd, 8)
	}
	regCommands[key] = append(regCommands[key], entry)
	regMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			regMu.Lock()
			list := regCommands[key]
			for i := range list {
				if list[i].id == id {
					list = slices.Delete(list, i, i+1)
					break
				}
			}
			if len(list) == 0 {
				delete(regCommands, key)
			} else {
				regCommands[key] = list
			}
			regMu.Unlock()
		})
	}
}

// RegisterArenaStatsLookup registers a retained UI arena stats lookup used by `ctl memory`.
func RegisterArenaStatsLookup(fn ArenaStatsLookup) func() {
	if fn == nil {
		return func() {}
	}
	return regArenas.add(fn)
}

// LookupArenaStats queries the latest registered UI arena stats provider.
func LookupArenaStats() (nodeCap, nodeLive, textCap uint32, bytes uint64, ok bool) {
	for _, fn := range regArenas.snapshotRev() {
		if fn != nil {
			if nc, nl, tc, ab, hit := fn(); hit {
				return nc, nl, tc, ab, true
			}
		}
	}
	return 0, 0, 0, 0, false
}

// RegisterScopeMetaLookup registers a UI scope metadata resolver used by `ctl scopes`.
func RegisterScopeMetaLookup(fn ScopeMetaLookup) func() {
	if fn == nil {
		return func() {}
	}
	return regScopeMeta.add(fn)
}

// LookupScopeMeta queries registered UI scope metadata resolvers for scopeID.
func LookupScopeMeta(scopeID uint32) (ScopeMeta, bool) {
	if scopeID == 0 {
		return ScopeMeta{}, false
	}
	for _, fn := range regScopeMeta.snapshotRev() {
		if fn != nil {
			if meta, ok := fn(scopeID); ok {
				return meta, true
			}
		}
	}
	return ScopeMeta{}, false
}

// RegisterWarningsLookup registers a thread-safe dev warnings provider used by
// `ctl status`, `ctl perf`, and `ctl summary` to surface active L2 warnings.
func RegisterWarningsLookup(fn WarningsLookup) func() {
	if fn == nil {
		return func() {}
	}
	return regWarnings.add(fn)
}

// LookupWarnings aggregates active dev warnings across registered UI providers.
func LookupWarnings() (DevWarningsResult, bool) {
	var out DevWarningsResult
	found := false
	for _, fn := range regWarnings.snapshotRev() {
		if fn == nil {
			continue
		}
		res, ok := fn()
		if !ok {
			continue
		}
		found = true
		n := max(res.Total, uint64(len(res.Warnings)))
		out.Total += n
		if len(res.Warnings) > 0 {
			out.Warnings = append(out.Warnings, res.Warnings...)
		}
	}
	return out, found
}

// RegisterMenuShortcutHook registers a menu accelerator matcher used by `ctl input key`
// in standalone mode to trigger application/window menu shortcuts identically to native OS dispatch.
func RegisterMenuShortcutHook(fn MenuShortcutHook) func() {
	if fn == nil {
		return func() {}
	}
	return regMenuShortcuts.add(fn)
}

// TryRegisteredMenuShortcut invokes registered menu shortcut hooks in reverse registration order.
func TryRegisteredMenuShortcut(k input.Key, mods input.Modifiers, roles bool) bool {
	for _, fn := range regMenuShortcuts.snapshotRev() {
		if fn != nil && fn(k, mods, roles) {
			return true
		}
	}
	return false
}

// RegisterHooks registers dynamic RuntimeInfo / SnapshotMemory / L1 / Xray / Pixel / Jank hooks
// used by the process-singleton control server, returning an idempotent unregister function.
func RegisterHooks(h Hooks) func() {
	if h.Info == nil && h.SnapshotMemory == nil && h.L1 == nil && h.Xray == nil && h.Pixel == nil && h.Jank == nil && h.Warnings == nil {
		return func() {}
	}
	return regHookList.add(h)
}

func lookupDynamicInfo() (RuntimeInfo, bool) {
	for _, h := range regHookList.snapshotRev() {
		if h.Info != nil {
			return h.Info(), true
		}
	}
	return RuntimeInfo{}, false
}

func lookupDynamicSnapshotMemory(includeGoMemStats bool) (probe.MemSample, bool) {
	for _, h := range regHookList.snapshotRev() {
		if h.SnapshotMemory != nil {
			return h.SnapshotMemory(includeGoMemStats), true
		}
	}
	return probe.MemSample{}, false
}

func lookupDynamicL1() (L1Bundle, bool) {
	for _, h := range regHookList.snapshotRev() {
		if h.L1 != nil {
			return h.L1(), true
		}
	}
	return L1Bundle{}, false
}

func lookupDynamicXray() (XrayBundle, bool) {
	for _, h := range regHookList.snapshotRev() {
		if h.Xray != nil {
			return h.Xray(), true
		}
	}
	return XrayBundle{}, false
}

func lookupDynamicPixel(x, y float32) (ExplainPixelResult, bool, error) {
	for _, h := range regHookList.snapshotRev() {
		if h.Pixel != nil {
			res, err := h.Pixel(x, y)
			return res, true, err
		}
	}
	return ExplainPixelResult{}, false, nil
}

func lookupDynamicJank(limit int) (JankBundleResult, bool) {
	for _, h := range regHookList.snapshotRev() {
		if h.Jank != nil {
			return h.Jank(limit), true
		}
	}
	return JankBundleResult{}, false
}

func applyDynamicEnrichJank(jb *JankBundleResult) {
	if jb == nil {
		return
	}
	for _, h := range regHookList.snapshotRev() {
		if h.EnrichJank != nil {
			h.EnrichJank(jb)
		}
	}
}

func hasRegisteredCommand(cmd string) bool {
	regMu.RLock()
	has := len(regCommands[cmd]) > 0
	regMu.RUnlock()
	return has
}

func lookupDynamicWarnings() (DevWarningsResult, bool) {
	for _, h := range regHookList.snapshotRev() {
		if h.Warnings != nil {
			return h.Warnings(), true
		}
	}
	return DevWarningsResult{}, false
}

func dispatchRegisteredCommand(cmd string, args []string, rawArgs string) (any, bool, error) {
	regMu.RLock()
	list := regCommands[cmd]
	var entry registeredCmd
	has := len(list) > 0
	if has {
		entry = list[len(list)-1]
	}
	regMu.RUnlock()
	if !has {
		return nil, false, nil
	}
	if entry.raw != nil {
		res, err := entry.raw(args, rawArgs)
		return res, true, err
	}
	if entry.fn != nil {
		res, err := entry.fn(args)
		return res, true, err
	}
	return nil, false, nil
}

func listAllCommands() []string {
	out := make([]string, len(builtinCommandNames))
	copy(out, builtinCommandNames)
	regMu.RLock()
	for name := range regCommands {
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	regMu.RUnlock()
	slices.Sort(out)
	return out
}

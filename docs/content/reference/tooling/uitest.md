+++
title = "Headless Testing Reference (ui/uitest)"
nav_title = "Testing (ui/uitest)"
description = "Exhaustive API reference for ekesti.dev/etch/ui/uitest: TestRoot, TestRootOpts, BackendNoop/BackendSoftware, queries, synthetic input/IME, virtual clock, MockFlyoutHost, goldens, and parity audits."
+++

# Headless Testing Reference (`ui/uitest`)

`ekesti.dev/etch/ui/uitest` · :badge[L2]{variant="info"} :badge[Headless]{variant="tip"} :badge[CGO_ENABLED=0]{variant="accent"} :badge[Stable 1.x]{variant="tip"}

Deterministic headless UI testing harness driving real retained [`ui.Root`](/reference/core/roots-scopes-and-state) trees, L1 `Surface` layout/hit-testing/motion channels, accessibility trees, in-memory OS flyouts, and offscreen rendering inside standard `go test` — with **zero OS windows, zero display servers, and a virtual clock starting at `0`**.

## Decision Matrices

### Choosing a Rendering Backend (`uitest.Backend`)

| Backend | Constant | Rasterizes? | Best For |
| :--- | :--- | :---: | :--- |
| **Noop** | `BackendNoop` (`"noop"`) | No (lazy software raster on `Readback`/`Screenshot`) | Fastest logic, state, layout bounds, focus/Tab, IME, flyout, and a11y tests. |
| **Software** | `BackendSoftware` (`"software"`, default) | Yes (CPU RGBA8) | Deterministic golden PNGs, `AssertAuditRebuildParity`, custom shader `WithSoftware` fallbacks. |
| **GPU** | `BackendMetal`, `BackendVulkan`, `BackendD3D12` | Yes (offscreen GPU) | Hardware backend parity tests on machines with matching GPU drivers (`BackendFromGPU(kind)`). |

### Choosing a Clock / Synchronization Method

| Need | Method | Behavior |
| :--- | :--- | :--- |
| Drive one deterministic frame (rebuild + L1 channels + render) | `tv.StepFrame(dt)` | Advances virtual clock by `dt`; returns `true` if a frame rendered. |
| Move virtual clock without rendering (e.g. gesture spacing / timer setup) | `tv.Advance(dt)` | Advances `now` by `dt` only; returns new timestamp. |
| Run animations/transitions/timers until idle | `tv.Settle(maxFrames...)` | Steps `16ms` frames until `StepFrame` returns `false` or `maxFrames` (default `60`). |
| Wait for `ui.Task` background goroutines + settle follow-up animations | `tv.WaitTasks(t, timeout)` / `WaitTasksCtx(ctx)` | Polls `16ms` frames until `ActiveTasks() == 0` and `Settle(30)` completes (default timeout `5s`). |
| Wait for an arbitrary condition across async state + frames | `tv.WaitFor(t, timeout, pred)` | Steps `16ms` frames until `pred()` is `true` (default timeout `2s`). |
| Low-level driver without `testing.TB` helpers | `tv.Harness()` | Direct access to `*Harness` (`StepFrame`, `Advance`, `SendEvent`, `Readback`, `AccessTree`). |

## Setup and Options

```go [uitest_setup.go]
type Backend string
const (
	BackendSoftware Backend = "software"
	BackendNoop     Backend = "noop"
	BackendMetal    Backend = "metal"
	BackendVulkan   Backend = "vulkan"
	BackendD3D12    Backend = "d3d12"
)

func BackendFromGPU(kind gpu.BackendKind) Backend
func NewTestRoot(root func(*ui.Ctx), opts TestRootOpts) (*TestRoot, error)
```

### `TestRootOpts`

::param-field
+++
name = "Width / Height"
type = "int"
lang = "go"
default = "800 / 600"
+++
Initial logical viewport width and height in DIPs (`<= 0` defaults to `800×600`).
::

::param-field
+++
name = "Scale"
type = "float64"
lang = "go"
default = "1"
+++
Display scale factor (e.g. `2` for HiDPI/Retina; `<= 0` defaults to `1`). Physical pixel buffer is `round(Width*Scale) × round(Height*Scale)`.
::

::param-field
+++
name = "Backend"
type = "uitest.Backend"
lang = "go"
default = "uitest.BackendSoftware"
+++
Offscreen rendering backend (`BackendSoftware`, `BackendNoop`, `BackendMetal`, `BackendVulkan`, `BackendD3D12`).
::

::param-field
+++
name = "ReducedMotion / RespectTextScale"
type = "*bool"
lang = "go"
default = "nil"
+++
Optional initial overrides for `Env.Preferences.ReduceMotion` and dynamic text scale behavior.
::

::param-field
+++
name = "CornerStyle"
type = "ui.CornerStyle"
lang = "go"
default = "ui.CornerAuto"
+++
Forwarded to `ui.RootOpts.CornerStyle` (`CornerAuto` → G2 continuous squircles, `CornerCircular`, `CornerBevel`).
::

::param-field
+++
name = "Context"
type = "context.Context"
lang = "go"
default = "nil"
+++
Parent context for scope-bound [`ui.Task`](/reference/core/roots-scopes-and-state) goroutines.
::

::param-field
+++
name = "DisableTasks"
type = "bool"
lang = "go"
default = "false"
+++
Suppresses `ui.Task` background goroutine launches (set automatically by fresh parity-audit rebuilds).
::

::param-field
+++
name = "DisableDiagnostics"
type = "bool"
lang = "go"
default = "false"
+++
Disables [`ui.DevRoot`](/reference/tooling/diagnostics) warning and callsite diagnostics. Diagnostics are **enabled by default** in `NewTestRoot`.
::

## Queries and Accessibility Inspection

If no frame has been stepped yet, queries automatically call `tv.StepFrame(0)` first. Role queries (`FindByRole` / `FindAllByRole` / `MustFindByRole`) and `AccessTree()` automatically enable and synchronize accessibility emission.

```go [uitest_queries.go]
type Node struct {
	ID      uint64
	Key     ui.NodeKey
	Role    input.AccessRole
	Label   string
	TestID  string
	Value   string
	Bounds  geom.RectF
	States  input.AccessStates
	Actions input.AccessActions
	Text    string
	Focused bool
}
func (n Node) Center() (x, y float64)
func (n Node) IsFocused() bool
func (n Node) IsDisabled() bool
func (n Node) IsSelected() bool
func (n Node) IsChecked() bool
func (n Node) IsExpanded() bool
```

| Method | Signature | Behavior |
| :--- | :--- | :--- |
| **By `TestID`** | `FindByTestID(id) (Node, bool)` · `FindAllByTestID(id) []Node` · `MustFindByTestID(t, id) Node` | Exact match on `.TestID(...)` or `ui.Access.TestID` in deterministic DFS order (including virtual a11y children). |
| **By Role** | `FindByRole(role, label) (Node, bool)` · `FindAllByRole(role) []Node` · `MustFindByRole(t, role, label) Node` | Matches `input.AccessRole` (and exact `label` when non-empty). Auto-enables accessibility. |
| **By Text** | `FindByText(substr) (Node, bool)` · `FindAllByText(substr) []Node` · `MustFindByText(t, substr) Node` | Substring match across `Text`, `Label`, and `Value` (including virtual a11y children). |
| **Focus** | `FocusedNode() (Node, bool)` | Returns the currently focused UI node, if any. |
| **A11y Tree** | `AccessTree() *AccessTree` · `SetAccessibility(on bool)` | Full snapshot (`Nodes []AccessNode`, `Focus uint64`, `Announcements`, `Alerts`). |
| **Live Regions** | `Announcements() []string` · `Alerts() []string` · `ClearAnnouncements()` | Inspect or clear accumulated `c.Announce` / `c.Alert` notices. |
| **IME & Cursor** | `TextInputState() input.TextInputState` · `Cursor() input.Cursor` | Active text-input/composition state and current hover cursor shape. |
| **Dictionary** | `Definitions() []DefinitionRecord` | Records `c.ShowDefinition` calls triggered by `tv.LookUp(x, y)`. |

```go [uitest_access_types.go]
type AccessTree struct {
	Nodes         []AccessNode
	Focus         uint64
	Announcements []string
	Alerts        []string
}

type AccessNode struct {
	ID              uint64
	Parent          int
	ParentID        uint64
	Role            input.AccessRole
	Label           string
	Value           string
	Placeholder     string
	Description     string
	TestID          string
	KeyShortcuts    string
	RoleDescription string
	Bounds          geom.RectF
	States          input.AccessStates
	Actions         input.AccessActions
	Min, Max        float64
	Now, Step       float64
	SelStart        int
	SelEnd          int
	TextRuns        []input.AccessTextRun
	LineBoxes       []input.AccessLineBox
	Level           int
	PosInSet        int
	SetSize         int
	RowCount        int
	ColCount        int
	RowIndex        int
	ColIndex        int
	RowSpan         int
	ColSpan         int
	Controls        []uint64
	DescribedBy     []uint64
	ErrorMessage    []uint64
	Current         input.AccessCurrent
	AutoComplete    input.AccessAutoComplete
	HasPopup        input.AccessPopup
}

type DefinitionFont struct { Family string; Size float64; Weight int; Italic bool }
type DefinitionRecord struct { Text string; X, Y float64; Font DefinitionFont }
```

## Synthetic Pointer, Keyboard, IME, and Environment Input

All high-level input helpers advance the virtual clock realistically, dispatch OS-ordered events, and step one `16ms` frame automatically.

### Pointer, Scroll, Zoom, and Lookup Actions

| Method | Signature | Exact Event Sequence |
| :--- | :--- | :--- |
| `MoveTo` / `Hover` | `MoveTo(x, y float64)` · `Hover(n Node)` | `+1ms` `PointerMove` → `StepFrame(16ms)`; updates `Cursor()`. |
| `Down` / `Up` | `Down(x, y float64, btn ...int)` · `Up(x, y float64, btn ...int)` | `PointerDown` / `PointerUp` (default button `0`) → `StepFrame(16ms)`. |
| `Click` | `ClickAt(x, y)` · `Click(n)` · `ClickTestID(t, id)` | `+1ms` `Move` → `+1ms` `Down(btn=0)` → `+16ms` `Up(btn=0)` → `StepFrame(16ms)`. |
| `RightClick` | `RightClickAt(x, y)` · `RightClick(n)` | Same as `Click` with `input.ButtonSecondary`. |
| `DoubleClick` | `DoubleClickAt(x, y)` · `DoubleClick(n)` | `Move` → `Down(1)` → `+16ms` `Up(1)` → `+32ms` `Down(2)` → `+16ms` `Up(2)` → `StepFrame(16ms)`. |
| `Drag` | `Drag(fromX, fromY, toX, toY float64)` | `Move` → `Down` → 4 linear `Move` steps (`+16ms` each, `Buttons: 1`) → `+1ms` `Up` → `StepFrame(16ms)`. |
| `Scroll` | `Scroll(x, y, dx, dy float64)` | `PointerMove` → `PointerScroll(Precise: true)` → `StepFrame(16ms)`. |
| `Zoom` | `Zoom(x, y, scale float64, mods ...input.Modifiers) EventOutcome` | `PointerZoom` with multiplicative `scale` → `StepFrame(16ms)`. |
| `LookUp` | `LookUp(x, y float64)` | `PointerLookUp` (dictionary lookup; captured in `Definitions()`) → `StepFrame(16ms)`. |

### Keyboard, Focus, Text/IME, and Accessibility Actions

| Method | Signature | Behavior |
| :--- | :--- | :--- |
| `KeyDown` / `KeyUp` | `KeyDown(key, mods...)` · `KeyUp(key, mods...)` | Dispatches `KeyPressed` (auto-populating printable ASCII `Text`) or `KeyReleased` + `StepFrame(16ms)`. |
| `PressKey` | `PressKey(key, mods...)` | Dispatches `KeyPressed` → (if printable ASCII without Ctrl/Alt/Super) `TextInput` → `+16ms` `KeyReleased` → `StepFrame(16ms)`. Matches real OS dispatch (suppressed automatically if `KeyPressed` was consumed). |
| `Tab` | `Tab(shift bool)` | Calls `PressKey(input.KeyTab)` (with `input.ModShift` when `shift == true`). |
| `TypeText` | `TypeText(s string)` | For each rune: printable ASCII dispatches `KeyPressed → TextInput → KeyReleased`; non-ASCII dispatches committed `TextInput`; finishes with `StepFrame(16ms)`. |
| `TypeInto` | `TypeInto(t testing.TB, testID, s string)` | `MustFindByTestID` → `Click` → `TypeText(s)`. |
| `Focus` / `FocusTestID` | `Focus(key ui.NodeKey)` · `FocusTestID(t, id)` | Programmatically focuses node (`FocusVisible = true`) and steps `16ms`. |
| `DispatchAccessAction` | `DispatchAccessAction(id uint64, action input.AccessActionKind) EventOutcome` | Dispatches `AccessAction` (e.g. `ActionPress`, `ActionSetValue`) directly to node `id`. |

### Low-Level `SendEvent`, `Event`, `EventKind`, and `EventOutcome`

Use `tv.SendEvent(ev)` for IME `TextComposition`, `FileDragOver`/`FileDrop`, `DataDragOver`/`DataDrop`, `TouchDown`/`TouchMove`/`TouchUp`/`TouchCancel`, `SurfaceFocus`/`SurfaceBlur`/`SurfaceLowMemory`, or custom discrete (`Precise: false`) scroll events.

```go [uitest_events.go]
type EventOutcome uint8
const (
	OutcomeIgnored EventOutcome = iota
	OutcomeHandled
	OutcomeTextInput
	OutcomeDeferred
)
func (o EventOutcome) Consumed() bool // o != OutcomeIgnored

type EventKind uint8
const (
	SurfaceFrame EventKind = iota
	SurfaceResize
	PointerMove; PointerDown; PointerUp; PointerCancel; PointerLeave; PointerScroll; PointerZoom
	KeyPressed; KeyReleased; ModifiersChanged; RawKeyPressed; RawKeyReleased
	TextInput; TextComposition
	SurfaceFocus; SurfaceBlur; SurfaceCommand; SurfaceCommandEnabled
	FileDragOver; FileDragLeave; FileDrop
	AccessibilityOn; AccessibilityOff; AccessAction
	SurfaceShown; SurfaceHidden
	DataDragOver; DataDragLeave; DataDrop
	SurfaceRenew; ViewPress; ViewTabOut; SurfaceLowMemory; ViewKey
	TouchDown; TouchMove; TouchUp; TouchCancel
	DragRegionAt; PointerLookUp
)

type Event struct {
	Kind                EventKind
	X, Y                float64
	Button              int
	Buttons             uint8
	Clicks              int
	DX, DY              float64
	Precise             bool
	Momentum            bool
	Swipe               bool
	ScrollPhase         input.ScrollPhase
	Scale, Rotation     float64
	Pointer             input.PointerKind
	Pressure            float64
	Width, Height       float64
	Key                 input.Key
	PhysicalKey         input.Key
	Code                input.KeyCode
	Mods                input.Modifiers
	Repeat              bool
	Text                string
	Caret               int
	CompositionSelStart int
	CompositionSelEnd   int
	CompositionClauses  []input.CompositionClause
	Replace             bool
	From, To            int
	Files               []string
	ID                  uint64
	Action              input.AccessActionKind
	Canceled            bool
	Paced               bool
	Timestamp           time.Duration
	TargetPresent       time.Duration
	RefreshPeriod       time.Duration
}
```

### Environment and Viewport Overrides

```go [uitest_env.go]
type EnvOverride struct {
	Dark, RightToLeft, HighContrast, ReduceMotion, Active, Focused, Occluded *bool
	TitleBar                                                                 *ui.TitleBar
	TextScale, Scale                                                         *float64
}

func (tv *TestRoot) Resize(w, h int, scale float64)
func (tv *TestRoot) SetDark(dark bool)
func (tv *TestRoot) SetRTL(rtl bool)
func (tv *TestRoot) SetHighContrast(hc bool)
func (tv *TestRoot) SetTextScale(scale float64)
func (tv *TestRoot) OverrideEnv(ov EnvOverride)
func (tv *TestRoot) ResetEnvOverrides()
```

All `Set*`, `OverrideEnv`, and `ResetEnvOverrides` helpers apply partial overrides over the saved base `Env` and immediately step one `16ms` frame.

## Virtual Clock, Idle Status, and Async Tasks

```go [uitest_clock.go]
type IdleStatus struct {
	Idle                    bool
	ActiveChannels          int
	ActiveInteractiveLeases int
	PendingScopes           int
	ActiveTasks             int
	ActiveTimers            int
}

func (tv *TestRoot) StepFrame(dt time.Duration) bool
func (tv *TestRoot) Advance(dt time.Duration) time.Duration
func (tv *TestRoot) Settle(maxFrames ...int) int          // default 60
func (tv *TestRoot) FramePending() bool
func (tv *TestRoot) IdleStatus() IdleStatus
func (tv *TestRoot) WaitFor(t testing.TB, timeout time.Duration, pred func() bool) // default 2s
func (tv *TestRoot) WaitTasks(t testing.TB, timeout time.Duration)                 // default 5s
func (tv *TestRoot) WaitTasksCtx(ctx context.Context) error
func (tv *TestRoot) Root() *ui.Root
func (tv *TestRoot) Harness() *Harness
func (tv *TestRoot) Close()
```

## Testing OS-Backed Flyouts (`MockFlyoutHost`)

In headless `uitest`, `c.OpenFlyout(...)` returns `nil` until you attach the in-memory flyout host with `tv.EnableFlyouts()`. Each opened flyout initializes at `360×320` (auto-fitted on `Show`), sets `childEnv.ShowsMaterial = spec.Material`, and enables `childEnv.AccessibilityOn = true`.

```go [uitest_flyouts.go]
func (tv *TestRoot) EnableFlyouts() *MockFlyoutHost

type MockFlyoutHost struct {
	Opened []*MockFlyout
}

type MockFlyout struct {
	Spec                   ui.FlyoutSpec
	Parent                 *MockFlyout
	Width, Height          float64
	Shown, Focused, Closed bool
}
func (f *MockFlyout) Show(focus bool)
func (f *MockFlyout) Focus()                       // blurs sibling focused flyouts
func (f *MockFlyout) SetAnchor(a geom.RectF)
func (f *MockFlyout) Invalidate()
func (f *MockFlyout) Close()                       // honors OnBeforeClose veto, runs OnClosed
func (f *MockFlyout) OnBeforeClose(fn func() bool) (off func())
func (f *MockFlyout) OnClosed(fn func()) (off func())
func (f *MockFlyout) StepFrame(dt ...time.Duration) // default 16ms
func (f *MockFlyout) DispatchEvent(ev Event)
func (f *MockFlyout) AccessTree() *AccessTree
```

## Goldens, Rebuild Parity, and Diagnostics Assertions

```go [uitest_assertions.go]
type GoldenOptions struct {
	MaxDiff          float64 // tolerated fraction of differing pixels in [0, 1]
	ChannelTolerance uint8   // ignore per-channel RGBA deltas <= ChannelTolerance
}

func CompareGolden(got, want *image.NRGBA, opts GoldenOptions) (diffCount int, maxDelta uint8, firstX, firstY int)

func (tv *TestRoot) Readback() (w, h int, rgba []byte) // premultiplied RGBA8; lazy software render on BackendNoop
func (tv *TestRoot) Screenshot() *image.NRGBA          // unpremultiplied *image.NRGBA
func (tv *TestRoot) AssertGolden(t testing.TB, path string, maxDiff ...float64)
func (tv *TestRoot) AssertGoldenWithOpts(t testing.TB, path string, opts GoldenOptions)
func (tv *TestRoot) AuditRebuildParity(maxDelta float64) error
func (tv *TestRoot) AssertAuditRebuildParity(t testing.TB, maxDelta ...float64) // default maxDelta 0
func (tv *TestRoot) DevWarnings() []ui.DevWarning
func (tv *TestRoot) AssertNoDevWarnings(t testing.TB)
```

::param-field
+++
name = "GoldenOptions.MaxDiff"
type = "float64"
lang = "go"
default = "0"
+++
Maximum allowed fraction of differing pixels in `[0, 1]`. Any dimension mismatch fails immediately.
::

::param-field
+++
name = "GoldenOptions.ChannelTolerance"
type = "uint8"
lang = "go"
default = "0"
+++
Ignores per-channel RGBA deltas `<= ChannelTolerance`. Useful when tolerating subtle cross-OS font-shaping antialiasing differences (CoreText vs DirectWrite vs Pango).
::

- **Golden env vars:** `ETCH_UPDATE_GOLDENS=1` writes/updates reference PNGs at `path`; `ETCH_GOLDEN_DIFF_DIR=<dir>` saves `<stem>.actual.png`, `<stem>.expected.png`, and `<stem>.diff.png` on failure.
- **`AuditRebuildParity`:** Constructs a fresh `TestRoot` with the same `rootFn`, dimensions, scale, backend, `Env`, and `DisableTasks: true`, runs `StepFrame(0)`, and asserts every RGBA channel matches `tv.Readback()` within `maxDelta`.

### Low-Level `Harness` Surface

```go [uitest_harness.go]
type Harness struct { /* unexported */ }
func (h *Harness) Root() *ui.Root
func (h *Harness) StepFrame(dt time.Duration) bool
func (h *Harness) Advance(dt time.Duration) time.Duration
func (h *Harness) Resize(w, height int, scale float64)
func (h *Harness) SendEvent(ev Event) EventOutcome
func (h *Harness) Readback() (w, height int, rgba []byte)
func (h *Harness) SetAccessibility(on bool)
func (h *Harness) AccessTree() (*AccessTree, bool)
func (h *Harness) Announcements() []string
func (h *Harness) Alerts() []string
func (h *Harness) ClearAnnouncements()
func (h *Harness) TextInputState() input.TextInputState
func (h *Harness) Cursor() input.Cursor
func (h *Harness) Definitions() []DefinitionRecord
func (h *Harness) FramePending() bool
func (h *Harness) Close()
```

## Hard Invariants and Anti-Patterns

- **Always register `t.Cleanup(tv.Close)`:** `Close()` calls `Root.Detach()` (running LIFO `ui.Use` disposers and canceling `ui.Task` contexts) and destroys the offscreen renderer.
- **Never run `Xvfb` on headless Linux CI:** `ui/uitest` runs natively under `CGO_ENABLED=0 go test ./...` and `CGO_ENABLED=1 go test -race ./...` with zero display server.
- **Call `tv.EnableFlyouts()` before testing flyout widgets:** Without it, `c.OpenFlyout` returns `nil` (for example in [`kit/overlay`](/reference/kit/overlay) `Menu{Flyout: true}` tests).
- **Import DAG boundary (`TestSemanticTierImportDAG`):** `ui/uitest` is L2 and cannot import root `etch`, `kit/*`, `native/*`, or `cmd/*`. External `_test` packages may freely import both `kit/*` and `ui/uitest`.
- **Parallel test safety:** `ui/uitest` holds zero mutable package globals, so independent tests can run with `t.Parallel()` (avoid sharing `ui.State` across parallel tests or calling `t.Setenv`).
- **Always end with `tv.AssertNoDevWarnings(t)`:** Catches `l2_anim_heavy_scope`, `frequent_root_rebuild`, `hook_type_mismatch`, and layout/key bugs automatically in CI. See [Diagnostics and DevTools](/reference/tooling/diagnostics).

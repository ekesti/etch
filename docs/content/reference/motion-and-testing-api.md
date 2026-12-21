+++
title = "Motion and UITest API Reference"
nav_title = "Motion and UITest"
description = "Symbol reference for ekesti.dev/etch/motion (springs, tweens, transitions, scroll physics) and ekesti.dev/etch/ui/uitest (headless testing harness)."
+++

# Motion and UITest API Reference

Symbol reference for [`motion`](#motion) :badge[L1]{variant="tip"} and [`ui/uitest`](#uiuitest) :badge[L2]{variant="info"}. Guides: [Motion and Springs](../guides/motion/motion.md), [Presence and FLIP](../guides/motion/presence-and-flip.md), [Scroll and Pan](../guides/motion/scroll-and-pan.md), [Testing with `ui/uitest`](../guides/tooling-and-testing/testing-with-uitest.md).

## `motion`

`ekesti.dev/etch/motion` · :badge[L1]{variant="tip"} · [Motion and Springs](../guides/motion/motion.md)

Pure-Go physics integrators for damped springs, bezier/cosine transitions, repeating tweens, and single-axis scroll physics with overscroll rubber-banding and snap points.

### Symbol Index

| Symbol | Signature | Notes |
| :--- | :--- | :--- |
| `AmbientFPS` | `const AmbientFPS float32 = 30` | Default frame-rate cap for `CadenceAmbient` tracks. |
| `EaseStandard` / `EaseInOut` / `EaseOutCubic` | `func() [4]float32` | Standard cubic-bezier `[x1, y1, x2, y2]` presets. |
| `SpringSnappy` / `Gentle` / `Bouncy` / `Critical` | `func() SpringSpec` | Tuned spring presets for UI motion. |
| `NewSpringState` | `func(initial float64, spec SpringSpec) SpringState` | Value-type damped harmonic oscillator (`Step(dt, reducedMotion)`). |
| `DefaultTransitionSpec` | `func() TransitionSpec` | Default duration/bezier transition preset. |
| `NewTransitionState` | `func(initial float32) TransitionState` | Duration-based interpolator with proportional reverse timing. |
| `TweenState` | `type TweenState struct` | Repeating/reversing keyframe driver with ambient pacing. |
| `ScrollState` | `type ScrollState struct` | Single-axis wheel, bounce, overscroll, and snap integrator. |

### Key Configuration Fields

#### `SpringSpec`

::param-field
+++
name = "Stiffness / Damping / Mass"
type = "float64"
+++
Harmonic oscillator parameters controlling response speed and overshoot. Prefer presets (`SpringSnappy`, `SpringGentle`, `SpringBouncy`, `SpringCritical`).
::

::param-field
+++
name = "RetargetMode"
type = "RetargetMode"
default = "RetargetPreserveVelocity"
+++
Mid-flight retargeting policy: `RetargetPreserveVelocity`, `RetargetLateTurn`, or `RetargetResetVelocity` (uses `LateTurnRatio` when `RetargetLateTurn`).
::

::param-field
+++
name = "SettleEps / VelocityEps"
type = "float64"
+++
Convergence tolerances. Call `spec.ForDIP()` for pixel-scale positions and sizes instead of `[0, 1]` unit floats.
::

#### `ScrollSpec`

::param-field
+++
name = "Friction"
type = "float64"
default = "10.0"
+++
Discrete wheel approach rate (`1/s`).
::

::param-field
+++
name = "BounceStiffness / BounceDamping / BounceMass"
type = "float64"
default = "280 / 34 / 1"
+++
Overscroll and snap-point return spring parameters.
::

::param-field
+++
name = "BounceSettleEps / BounceVelEps"
type = "float64"
default = "0.25 / 1.0"
+++
DIP settle tolerances for the return spring.
::

::param-field
+++
name = "OverscrollResist / OverscrollLimit"
type = "float64"
default = "0.55 / 0 (auto)"
+++
Rubber-band resistance coefficient and max overscroll DIPs (`0` computes automatically from `ViewportSize`).
::

::param-field
+++
name = "WheelOverscroll"
type = "bool"
default = "false"
+++
Opt-in non-sticky rubber-band overscroll for discrete mouse-wheel notches (`!precise`). When `false`, discrete notches clamp at `[MinOffset, MaxOffset]`.
::

::param-field
+++
name = "SnapInterval / SnapPoints"
type = "float32 / []float32"
+++
Optional uniform snap step or explicit target offsets aligned on release.
::

### Full API Surface

```go [motion_enums.go]
const AmbientFPS float32 = 30

func EaseStandard() [4]float32
func EaseInOut() [4]float32
func EaseOutCubic() [4]float32

type Cadence uint8
const (
	CadenceDefault Cadence = iota
	CadenceAmbient // paces ambient tracks at AmbientFPS (30 Hz)
)

type CurveKind uint8
const (
	CurveBezier CurveKind = iota
	CurveCosine // 0.5 - 0.5*cos(2*pi*u)
	CurveStep   // discrete 2-state hold: 0 for u < 0.5, 1 for u >= 0.5 (sparse L1 wake)
)

type RetargetMode uint8
const (
	RetargetPreserveVelocity RetargetMode = iota
	RetargetLateTurn
	RetargetResetVelocity
)
```

```go [motion_spring.go]
type SpringSpec struct {
	Stiffness, Damping, Mass       float64
	InitialVelocity, LateTurnRatio float64
	SettleEps, VelocityEps         float64
	RetargetMode                   RetargetMode
	Instant                        bool
}

func (s SpringSpec) ForDIP() SpringSpec
func SpringSnappy() SpringSpec
func SpringGentle() SpringSpec
func SpringBouncy() SpringSpec
func SpringCritical() SpringSpec

type SpringState struct { /* unexported */ }
func NewSpringState(initial float64, spec SpringSpec) SpringState
func (s *SpringState) Value() float64
func (s *SpringState) Target() float64
func (s *SpringState) Velocity() float64
func (s *SpringState) Active() bool
func (s *SpringState) Spec() SpringSpec
func (s *SpringState) OffsetValue(delta float64)
func (s *SpringState) SetTarget(target float64, spec SpringSpec)
func (s *SpringState) Snap(val float64)
func (s *SpringState) Step(dt time.Duration, reducedMotion bool) bool
```

```go [motion_transition.go]
type TransitionSpec struct {
	Duration, Delay       time.Duration
	Bezier                [4]float32            // zero = linear
	Curve                 func(float32) float32 // optional normalized curve f(u in [0..1])
	Instant               bool
	NoProportionalReverse bool
}

func DefaultTransitionSpec() TransitionSpec

type TransitionState struct { /* unexported */ }
func NewTransitionState(initial float32) TransitionState
func (tr *TransitionState) Value() float32
func (tr *TransitionState) Target() float32
func (tr *TransitionState) Active() bool
func (tr *TransitionState) Spec() TransitionSpec
func (tr *TransitionState) Initialized() bool
func (tr *TransitionState) Snap(val float32)
func (tr *TransitionState) SetTarget(target float32, spec TransitionSpec)
func (tr *TransitionState) Step(dt time.Duration, reducedMotion bool) bool
```

```go [motion_tween.go]
type TweenSpec struct {
	Duration, Delay  time.Duration
	Bezier           [4]float32
	Curve            func(float32) float32
	Repeat           int
	Reverse, Instant bool
	Cadence          Cadence
	MaxFPS           float32
	CurveKind        CurveKind
}

func (s TweenSpec) EffectiveFPS() float32

type TweenState struct { /* unexported */ }
func (t *TweenState) Value() float32
func (t *TweenState) Target() float32
func (t *TweenState) Active() bool
func (t *TweenState) Spec() TweenSpec
func (t *TweenState) Snap(val float32)
func (t *TweenState) Start(from, to float32, spec TweenSpec)
func (t *TweenState) IsAmbientPaced() bool
func (t *TweenState) Step(dt time.Duration, reducedMotion bool) bool
```

```go [motion_scroll.go]
type ScrollSpec struct {
	MinOffset, MaxOffset, ViewportSize float32
	Friction                           float64
	BounceStiffness, BounceDamping     float64
	BounceMass                         float64
	BounceSettleEps, BounceVelEps      float64
	OverscrollResist, OverscrollLimit  float64
	WheelOverscroll                    bool
	SnapInterval                       float32
	SnapPoints                         []float32
}

type ScrollState struct { /* unexported */ }
func (s *ScrollState) Value() float32
func (s *ScrollState) Offset() float32
func (s *ScrollState) Target() float32
func (s *ScrollState) Velocity() float32
func (s *ScrollState) Spec() ScrollSpec
func (s *ScrollState) Bouncing() bool
func (s *ScrollState) WheelSmoothing() bool
func (s *ScrollState) Snap(offset float32)
func (s *ScrollState) Configure(spec ScrollSpec)
func (s *ScrollState) AnimateTo(target float32) bool
func (s *ScrollState) AnimateToSpec(target float32, spec SpringSpec) bool
func (s *ScrollState) ApplyWheel(delta float32, precise bool, phase input.ScrollPhase) bool
func (s *ScrollState) ApplyWheelEvent(delta float32, precise bool, phase, momentum input.ScrollPhase, now time.Duration) bool
func (s *ScrollState) Active() bool
func (s *ScrollState) Step(dt time.Duration, reducedMotion bool) bool
```

## `ui/uitest`

`ekesti.dev/etch/ui/uitest` · :badge[L2]{variant="info"} · [Testing with `ui/uitest`](../guides/tooling-and-testing/testing-with-uitest.md)

Deterministic headless UI testing harness with a virtual clock starting at `0`, node/a11y queries, synthetic input dispatch, in-memory flyouts, software golden comparisons, and parity audits.

### Symbol Index

| Symbol | Signature | Notes |
| :--- | :--- | :--- |
| `NewTestRoot` | `func(root func(*ui.Ctx), opts TestRootOpts) (*TestRoot, error)` | Isolated surface with virtual clock `0`; always register `t.Cleanup(tv.Close)`. |
| `BackendFromGPU` | `func(kind gpu.BackendKind) Backend` | Maps a `gfx/gpu` backend kind to `uitest.Backend`. |
| `TestRoot.StepFrame` / `Advance` / `Settle` | clock and frame stepping | Drive deterministic animation/timer frames until `IdleStatus.Idle`. |
| `TestRoot.WaitFor` / `WaitTasks` / `WaitTasksCtx` | async sync | Wait for goroutine `ui.Task` completion or arbitrary predicate. |
| `TestRoot.FindByTestID` / `FindByRole` / `FindByText` | node queries | With `FindAll*`, `MustFind*`, `FocusedNode`, `AccessTree`, `Announcements`, `Alerts`. |
| `TestRoot.Click` / `Drag` / `Scroll` / `PressKey` / `TypeInto` | input synthesis | Pointer, wheel, keyboard, tab traversal, IME, and `DispatchAccessAction`. |
| `TestRoot.AssertGolden` / `AssertAuditRebuildParity` / `AssertNoDevWarnings` | assertions | Pixel diffing, incremental-vs-fresh rebuild parity audits, and dev warning checks. |
| `TestRoot.EnableFlyouts` | `func() *MockFlyoutHost` | In-memory flyout host capturing `*MockFlyout` instances. |
| `TestRoot.Harness` | `func() *Harness` | Low-level driver without `testing.TB` assertions. |
| `CompareGolden` | `func(got, want *image.NRGBA, opts GoldenOptions) (int, uint8, int, int)` | Returns `(diffCount, maxDelta, firstX, firstY)`. |

### Key Configuration Fields

#### `TestRootOpts`

::param-field
+++
name = "Width / Height / Scale"
type = "int / int / float64"
+++
Initial viewport DIP dimensions and DPI scale factor.
::

::param-field
+++
name = "Backend"
type = "Backend"
default = '"software"'
+++
`BackendSoftware` (deterministic CPU rasterizer for goldens and parity audits), `BackendNoop` (fastest for logic/layout/a11y), `BackendMetal`, `BackendVulkan`, or `BackendD3D12`.
::

::param-field
+++
name = "ReducedMotion / RespectTextScale"
type = "*bool"
+++
Optional overrides for initial motion and dynamic type preferences.
::

::param-field
+++
name = "DisableTasks / DisableDiagnostics"
type = "bool"
default = "false"
+++
Diagnostics are enabled by default; set `DisableDiagnostics: true` to skip warning collection.
::

#### `EnvOverride` and `GoldenOptions`

::param-field
+++
name = "EnvOverride"
type = "*bool / *ui.TitleBar / *float64 fields"
+++
Partial overrides applied via `tv.OverrideEnv(ov)` (`Dark`, `RightToLeft`, `HighContrast`, `ReduceMotion`, `Active`, `Focused`, `Occluded`, `TitleBar`, `TextScale`, `Scale`). Clear with `tv.ResetEnvOverrides()`.
::

::param-field
+++
name = "GoldenOptions.MaxDiff / ChannelTolerance"
type = "float64 / uint8"
+++
Allowed fraction of differing pixels and per-channel uint8 tolerance used by `CompareGolden` and `AssertGoldenWithOpts`.
::

### Full API Surface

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

type TestRootOpts struct {
	Width, Height      int
	Scale              float64
	Backend            Backend
	ReducedMotion      *bool
	RespectTextScale   *bool
	CornerStyle        ui.CornerStyle
	Context            context.Context
	DisableTasks       bool
	DisableDiagnostics bool
}

func NewTestRoot(root func(*ui.Ctx), opts TestRootOpts) (*TestRoot, error)

type EnvOverride struct {
	Dark, RightToLeft, HighContrast, ReduceMotion, Active, Focused, Occluded *bool
	TitleBar                                                                 *ui.TitleBar
	TextScale, Scale                                                         *float64
}

type IdleStatus struct {
	Idle              bool
	ActiveChannels    int
	ActiveInteractiveLeases int
	PendingScopes     int
	ActiveTasks       int
	ActiveTimers      int
}
```

```go [uitest_testview.go]
// Lifecycle, Clock & Async Tasks:
func (tv *TestRoot) Close()
func (tv *TestRoot) Root() *ui.Root
func (tv *TestRoot) Harness() *Harness
func (tv *TestRoot) Advance(dt time.Duration) time.Duration
func (tv *TestRoot) StepFrame(dt time.Duration) bool
func (tv *TestRoot) Settle(maxFrames ...int) int
func (tv *TestRoot) FramePending() bool
func (tv *TestRoot) IdleStatus() IdleStatus
func (tv *TestRoot) WaitFor(t testing.TB, timeout time.Duration, pred func() bool)
func (tv *TestRoot) WaitTasks(t testing.TB, timeout time.Duration)
func (tv *TestRoot) WaitTasksCtx(ctx context.Context) error

// Node Queries:
func (tv *TestRoot) FindByTestID(testID string) (Node, bool)
func (tv *TestRoot) FindAllByTestID(testID string) []Node
func (tv *TestRoot) MustFindByTestID(t testing.TB, testID string) Node
func (tv *TestRoot) FindByRole(role input.AccessRole, label string) (Node, bool)
func (tv *TestRoot) FindAllByRole(role input.AccessRole) []Node
func (tv *TestRoot) MustFindByRole(t testing.TB, role input.AccessRole, label string) Node
func (tv *TestRoot) FindByText(substr string) (Node, bool)
func (tv *TestRoot) FindAllByText(substr string) []Node
func (tv *TestRoot) MustFindByText(t testing.TB, substr string) Node
func (tv *TestRoot) FocusedNode() (Node, bool)

// Pointer, Scroll & Dictionary Lookup:
func (tv *TestRoot) MoveTo(x, y float64)
func (tv *TestRoot) Hover(n Node)
func (tv *TestRoot) Down(x, y float64, button ...int)
func (tv *TestRoot) Up(x, y float64, button ...int)
func (tv *TestRoot) Click(n Node)
func (tv *TestRoot) ClickAt(x, y float64)
func (tv *TestRoot) ClickTestID(t testing.TB, testID string)
func (tv *TestRoot) RightClick(n Node)
func (tv *TestRoot) RightClickAt(x, y float64)
func (tv *TestRoot) DoubleClick(n Node)
func (tv *TestRoot) DoubleClickAt(x, y float64)
func (tv *TestRoot) Drag(fromX, fromY, toX, toY float64)
func (tv *TestRoot) Scroll(x, y, dx, dy float64)
func (tv *TestRoot) Zoom(x, y, scale float64, mods ...input.Modifiers) EventOutcome
func (tv *TestRoot) LookUp(x, y float64)

// Keyboard, Focus & Text Input:
func (tv *TestRoot) KeyDown(key input.Key, mods ...input.Modifiers)
func (tv *TestRoot) KeyUp(key input.Key, mods ...input.Modifiers)
func (tv *TestRoot) PressKey(key input.Key, mods ...input.Modifiers)
func (tv *TestRoot) Tab(shift bool)
func (tv *TestRoot) TypeText(s string)
func (tv *TestRoot) TypeInto(t testing.TB, testID, s string)
func (tv *TestRoot) Focus(key ui.NodeKey)
func (tv *TestRoot) FocusTestID(t testing.TB, testID string)
func (tv *TestRoot) TextInputState() input.TextInputState

// Low-Level Events & Accessibility:
func (tv *TestRoot) SendEvent(ev Event) EventOutcome
func (tv *TestRoot) SetAccessibility(on bool)
func (tv *TestRoot) AccessTree() *AccessTree
func (tv *TestRoot) Announcements() []string
func (tv *TestRoot) Alerts() []string
func (tv *TestRoot) ClearAnnouncements()
func (tv *TestRoot) DispatchAccessAction(id uint64, action input.AccessActionKind) EventOutcome

// Environment, Viewport & Cursor:
func (tv *TestRoot) Resize(w, h int, scale float64)
func (tv *TestRoot) SetDark(dark bool)
func (tv *TestRoot) SetRTL(rtl bool)
func (tv *TestRoot) SetHighContrast(hc bool)
func (tv *TestRoot) SetTextScale(scale float64)
func (tv *TestRoot) OverrideEnv(ov EnvOverride)
func (tv *TestRoot) ResetEnvOverrides()
func (tv *TestRoot) Cursor() input.Cursor
func (tv *TestRoot) Definitions() []DefinitionRecord

// Flyouts, Screenshots, Goldens & Diagnostics:
func (tv *TestRoot) EnableFlyouts() *MockFlyoutHost
func (tv *TestRoot) Readback() (w, h int, rgba []byte)
func (tv *TestRoot) Screenshot() *image.NRGBA
func (tv *TestRoot) AssertGolden(t testing.TB, path string, maxDiff ...float64)
func (tv *TestRoot) AssertGoldenWithOpts(t testing.TB, path string, opts GoldenOptions)
func (tv *TestRoot) AuditRebuildParity(maxDelta float64) error
func (tv *TestRoot) AssertAuditRebuildParity(t testing.TB, maxDelta ...float64)
func (tv *TestRoot) DevWarnings() []ui.DevWarning
func (tv *TestRoot) AssertNoDevWarnings(t testing.TB)
```

```go [uitest_flyouts_harness.go]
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
func (f *MockFlyout) Focus()
func (f *MockFlyout) SetAnchor(a geom.RectF)
func (f *MockFlyout) Invalidate()
func (f *MockFlyout) Close()
func (f *MockFlyout) OnBeforeClose(fn func() bool) (off func())
func (f *MockFlyout) OnClosed(fn func()) (off func())
func (f *MockFlyout) StepFrame(dt ...time.Duration)
func (f *MockFlyout) DispatchEvent(ev Event)
func (f *MockFlyout) AccessTree() *AccessTree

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

```go [uitest_types.go]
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

type EventOutcome uint8
const (
	OutcomeIgnored EventOutcome = iota
	OutcomeHandled
	OutcomeTextInput
	OutcomeDeferred
)
func (o EventOutcome) Consumed() bool

type EventKind uint8
const (
	SurfaceFrame EventKind = iota
	SurfaceResize
	PointerMove
	PointerDown
	PointerUp
	PointerCancel
	PointerLeave
	PointerScroll
	PointerZoom
	KeyPressed
	KeyReleased
	ModifiersChanged
	RawKeyPressed
	RawKeyReleased
	TextInput
	TextComposition
	SurfaceFocus
	SurfaceBlur
	SurfaceCommand
	SurfaceCommandEnabled
	FileDragOver
	FileDragLeave
	FileDrop
	AccessibilityOn
	AccessibilityOff
	AccessAction
	SurfaceShown
	SurfaceHidden
	DataDragOver
	DataDragLeave
	DataDrop
	SurfaceRenew
	ViewPress
	ViewTabOut
	SurfaceLowMemory
	ViewKey
	TouchDown
	TouchMove
	TouchUp
	TouchCancel
	DragRegionAt
	PointerLookUp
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

type DefinitionFont struct {
	Family string
	Size   float64
	Weight int
	Italic bool
}

type DefinitionRecord struct {
	Text string
	X, Y float64
	Font DefinitionFont
}

type GoldenOptions struct {
	MaxDiff          float64
	ChannelTolerance uint8
}

func CompareGolden(got, want *image.NRGBA, opts GoldenOptions) (diffCount int, maxDelta uint8, firstX, firstY int)
```

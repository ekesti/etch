+++
title = "Core and UI API Reference"
nav_title = "Core and UI"
description = "Exported symbol reference for ekesti.dev/etch and ekesti.dev/etch/ui — app lifecycle, windows, flyouts, scopes, state, layout, styling, input, Canvas, motion, and DevRoot."
+++

# Core and UI API Reference

Symbol reference for [`etch`](#etch) and [`ui`](#ui) :badge[Stable 1.x]{variant="tip"} :badge[CGO_ENABLED=0]{variant="info"}. For `motion` and `ui/uitest`, see [Motion and UITest API](./motion-and-testing-api.md).

## `etch`

`ekesti.dev/etch` · :badge[Main-Thread Marshaled]{variant="tip"} · [App and Windows](../guides/core/app-and-windows.md)

Process lifecycle singleton (`App`), native OS windows, anchored flyouts, multi-monitor queries (`Screen`), and main-thread marshaling.

::callout
+++
type = "warning"
title = "Main-thread and shutdown rules"
+++
- `etch`'s `init()` calls `runtime.LockOSThread()`. **`etch.App.Run()` must be called from `main()`.**
- Use `App.Quit()` for graceful cancelable shutdown (`OnBeforeQuit`, `OnWillQuit`, `OnQuit`). **`App.Exit(code)` terminates immediately** and skips all quit hooks and `root.WaitTasks`.
::

### Symbol Index

| Symbol | Signature | Notes |
| :--- | :--- | :--- |
| `App` / `Screen` | `var *Application / *ScreenModule` | Global app lifecycle and display topology singletons. |
| `RunOnMain` / `PostOnMain` | `func(func())` / `func(func()) bool` | Sync or non-blocking async main-thread dispatch (dropped/`false` after quit). |
| `NewWindow` | `func(WindowOptions) (*Window, error)` | Creates a native window once `App` is ready (`App.WhenReady`). |
| `NewFlyout` | `func(FlyoutOptions) (*Window, error)` | Creates a frameless OS-backed flyout anchored to a parent window or tray. |
| `FocusedWindow` / `WindowByID` / `Windows` | window lookups | Inspect open native windows. |
| `ErrLoopStopped` / `ErrUnsupported` / `ErrWindowClosed` | `var error` | Match with `errors.Is`. |

### Key Configuration Fields

#### `WindowOptions`

::param-field
+++
name = "Width / Height"
type = "int"
default = "800 / 600"
+++
Initial visible, resizable, centered window size in logical DIPs (or client area when `UseContentSize: true`).
::

::param-field
+++
name = "StateKey"
type = "string"
+++
Persists and restores window geometry across launches and `go tool etch dev` reloads via `App.SetWindowStateStore`.
::

::param-field
+++
name = "TitleBarStyle / Frameless"
type = "TitleBarStyle / bool"
default = 'TitleBarDefault / false'
+++
Chrome style: `TitleBarDefault` (`"default"`), `TitleBarHidden` (`"hidden"`), or `TitleBarHiddenInset` (`"hiddenInset"`).
::

::param-field
+++
name = "Vibrancy / Transparent"
type = "Vibrancy / bool"
default = 'VibrancyNone / false'
+++
OS backdrop vibrancy (`Window`, `Content`, `Sidebar`, `HUD`, `Glass`, `GlassClear`, etc.) and window transparency.
::

#### `FlyoutOptions`

::param-field
+++
name = "Parent / Tray / Anchor"
type = "*Window / *TrayAnchor / Rectangle"
+++
Anchors the flyout to a parent window rectangle or a `shell.Tray.Anchor()`.
::

::param-field
+++
name = "FitContent / Popover / FadeIn"
type = "bool"
+++
Auto-sizes to content (clamped to `Min*`/`Max*`), applies popover dismissal semantics, and fades in on show.
::

### Full API Surface

```go [etch_top_level.go]
const Version = version.Version
var ErrLoopStopped, ErrUnsupported, ErrWindowClosed error
var App *Application
var Screen *ScreenModule

func RunOnMain(fn func())
func PostOnMain(fn func()) bool
func NewWindow(opts WindowOptions) (*Window, error)
func NewFlyout(opts FlyoutOptions) (*Window, error)
func FocusedWindow() *Window
func WindowByID(id int) *Window
func Windows() []*Window
```

```go [etch_application.go]
type AboutPanelOptions struct { ApplicationName, ApplicationVersion, Version, Copyright, Credits string }
type Preventable struct { /* unexported */ } // PreventDefault(); DefaultPrevented() bool
type QuitEvent struct {
	Preventable
	SessionEnding bool // OS logout/shutdown; cannot be canceled
	Reloading     bool // true during `go tool etch dev` hot-reload swap
}

// *Application methods (accessed via etch.App):
type Application interface { // concrete *Application
	Run() error
	Quit()
	Exit(code int)
	Relaunch(args ...string)
	IsReady() bool
	WhenReady(fn func())
	IsPackaged() bool
	IsDev() bool
	Name() string
	SetName(name string)
	Version() string
	SetVersion(v string)
	Identifier() string
	Focus()
	IsActive() bool
	Hide()
	Show()
	IsHidden() bool
	Badge() string
	SetBadge(text string)
	SetBadgeCount(n int)
	ShowAboutPanel(opts AboutPanelOptions)
	SetWindowStateStore(s WindowStateStore)
	ClearWindowStates() error
	// Events (all return unsubscribe `off func()`):
	OnReady(func()) func()
	OnWindowCreated(func(*Window)) func()
	OnWindowAllClosed(func()) func()
	OnActivate(func(hasVisibleWindows bool)) func()
	OnDidBecomeActive(func()) func()
	OnDidResignActive(func()) func()
	OnBeforeQuit(func(*QuitEvent)) func()
	OnWillQuit(func(*QuitEvent)) func()
	OnQuitCanceled(func()) func()
	OnQuit(func()) func()
	OnOpenFile(func(path string)) func()
	OnOpenURL(func(url string)) func()
	OnNotificationClick(func(id string)) func()
	OnMemoryWarning(func()) func()
}
```

```go [etch_window.go]
type Content struct { /* unexported */ } // Valid() bool
type CloseEvent struct { Preventable; Window *Window }
type FileDropEvent struct { Paths []string; X, Y int }

type TitleBarStyle string      // TitleBarDefault ("default"), TitleBarHidden ("hidden"), TitleBarHiddenInset ("hiddenInset")
type WindowButtonsTheme string // ButtonsThemeSystem ("system"), ButtonsThemeLight ("light"), ButtonsThemeDark ("dark")
type Vibrancy string           // VibrancyNone (""), VibrancyWindow, VibrancyContent, VibrancySidebar, VibrancyHeader,
                               // VibrancyTitlebar, VibrancyMenu, VibrancyPopover, VibrancyHUD, VibrancySheet,
                               // VibrancyGlass ("glass"), VibrancyGlassClear ("glass-clear")
type ProgressState string      // ProgressNone (""), ProgressNormal, ProgressIndeterminate, ProgressPaused, ProgressError
type ProgressBar struct { State ProgressState; Value float64 }

type WindowState struct {
	X, Y, Width, Height int
	Maximized, FullScreen bool
	PixelX, PixelY, PixelWidth, PixelHeight int
}
type WindowStateStore interface {
	LoadWindowStates() (map[string]WindowState, error)
	SaveWindowStates(states map[string]WindowState) error
}

type WindowOptions struct {
	Title string; Content Content; StateKey string
	Width, Height int; UseContentSize bool; Position *Point
	MinWidth, MinHeight, MaxWidth, MaxHeight int; Maximized, FullScreen bool
	Frameless bool; TitleBarStyle TitleBarStyle; TrafficLightPosition *Point
	TitleBarHeight int; HideWindowButtons, AutoHideMenuBar bool; CornerRadius int; DisableShadow bool
	Transparent bool; BackgroundColor string; Vibrancy Vibrancy; VibrancyTint string; VibrancyInteractive bool; Opacity *float64
	Hidden, ConsumeActivationClick, DisableResize, DisableMove bool
	DisableMinimize, DisableMaximize, DisableClose, DisableFullScreen bool
	AlwaysOnTop, SkipTaskbar, IgnoreMouseEvents bool; Parent *Window; Modal, Panel bool
}

// *Window methods:
type Window interface { // concrete *Window
	// Identity, Lifecycle, Visibility & Focus:
	ID() int; NativeHandle() uintptr; Parent() *Window
	IsFlyout() bool; IsPanel() bool; IsDestroyed() bool; Close(); Destroy()
	Show(); ShowInactive(); Hide(); IsVisible() bool; Focus(); Blur(); IsFocused() bool; FlashFrame(flash bool)
	// Geometry & Window State:
	Bounds() Rectangle; SetBounds(Rectangle); ContentBounds() Rectangle; SetContentBounds(Rectangle)
	Position() (x, y int); SetPosition(x, y int); Size() (w, h int); SetSize(w, h int)
	ContentSize() (w, h int); SetContentSize(w, h int); Center()
	SetMinimumSize(w, h int); SetMaximumSize(w, h int); CornerRadius() float64; SetAnchor(Rectangle)
	Minimize(); Restore(); IsMinimized() bool; Maximize(); Unmaximize(); ToggleMaximize(); IsMaximized() bool
	SetFullScreen(bool); ToggleFullScreen(); IsFullScreen() bool
	// Capabilities & Flags:
	SetResizable(bool); IsResizable() bool; SetMovable(bool); IsMovable() bool
	SetMinimizable(bool); IsMinimizable() bool; SetMaximizable(bool); IsMaximizable() bool
	SetClosable(bool); IsClosable() bool; SetAlwaysOnTop(bool); IsAlwaysOnTop() bool
	SetSkipTaskbar(bool); SetVisibleOnAllWorkspaces(bool); SetContentProtection(bool); SetAutoHideMenuBar(bool)
	// Appearance, Chrome, Input, DnD & Rendering:
	Title() string; SetTitle(string); SetBackgroundColor(string) error
	SetVibrancy(Vibrancy); SetVibrancyTint(string) error; SetVibrancyInteractive(bool); Opacity() float64; SetOpacity(float64)
	HasShadow() bool; SetHasShadow(bool); SetIcon(png []byte) error; SetWindowButtonsTheme(WindowButtonsTheme)
	SetDocumentEdited(bool); IsDocumentEdited() bool; SetRepresentedFile(string); RepresentedFile() string
	SetProgressBar(ProgressBar); IgnoresMouseEvents() bool; SetIgnoreMouseEvents(bool)
	SetInputRegion([]Rectangle); StartDataDrag(transfer.Data, transfer.DragOptions) error; CancelDataDrag()
	Invalidate(); Update(fn func()); Capture() ([]byte, error)
	// Events (all return unsubscribe `off func()`): OnReadyToShow, OnShow, OnHide, OnFocus, OnBlur, OnMove,
	// OnResize, OnMinimize, OnRestore, OnMaximize, OnUnmaximize, OnEnterFullScreen, OnLeaveFullScreen,
	// OnClose(func(*CloseEvent)), OnClosed, OnFileDrop(func(*FileDropEvent)).
}
```

```go [etch_flyout_screen.go]
type TrayAnchor struct { /* unexported */ } // returned by shell.Tray.Anchor
type AnchorSide uint8  // AnchorBottom, AnchorTop, AnchorLeft, AnchorRight
type AnchorAlign uint8 // AnchorStart, AnchorCenter, AnchorEnd
type FlyoutOptions struct {
	Parent *Window; Tray *TrayAnchor; Anchor Rectangle; Side AnchorSide; Align AnchorAlign
	Gap, Width, Height int; FitContent bool; MinWidth, MinHeight, MaxWidth, MaxHeight int
	Focusable, Hidden, Shadow, Popover bool; Vibrancy Vibrancy; CornerRadius int; FadeIn bool; Content Content
	OnBeforeClose func() bool; OnClosed func()
}

type Point struct{ X, Y int }
type Size struct{ Width, Height int }
type Rectangle struct{ X, Y, Width, Height int }
type Display struct {
	ID int64; Label string; Bounds, WorkArea Rectangle
	ScaleFactor float64; Rotation int; Internal, Primary bool
}
// *ScreenModule methods (etch.Screen): Displays() []Display; PrimaryDisplay() Display;
// DisplayNearestPoint(Point) Display; DisplayMatching(Rectangle) Display;
// CursorScreenPoint() Point; OnDisplaysChanged(func()) (off func())
```

## `ui`

`ekesti.dev/etch/ui` · :badge[L2]{variant="info"} :badge[UI-Thread Builders]{variant="warning"} · [Core App and UI](../guides/core/index.md)

Retained, scope-isolated UI tree with reactive state, Flex/Grid layout, premultiplied styling and materials, input/focus/IME/a11y, immediate-mode `Canvas`, L1 `ChannelBank` motion, and `DevRoot` diagnostics.

::callout
+++
type = "warning"
title = "Critical UI invariants"
+++
- **`ui.Pct(frac)` takes a `[0, 1]` fraction** (`ui.Pct(0.5)` = 50%, **not** `50`).
- **`Node.Shrink(weight)` defaults to `0`**, unlike CSS flexbox (`1`).
- `Node.GridPlacement(colStart, rowStart, colSpan, rowSpan)` uses **1-based** track indices (`0` = auto).
- **`ui.Visual` and `ui.PresenceVisual` are immutable value types** (unlike `ui.Node`) — always assign `s = s.Bg(...)`.
- **`ui.AlignAuto` is the zero value** — defaults to `AlignStart` in flex containers and `AlignStretch` in `Grid`; pass `ui.AlignStart` explicitly for start alignment in `Grid`.
- One call-signature rule: methods taking `c *ui.Ctx` (`State.Get(c)`, `Ref.IsFocused(c)`/`IsFocusVisible(c)`/`FocusWithin(c)`, `EnvKey.Get(c)`, `ScrollState.OffsetY(c)`) run in the synchronous build pass; non-`Ctx` commands (`State.Peek`/`Set`/`Update`/`Touch`, `Ref.Focus`/`Blur`/`ScrollIntoView`/`RequestDraw`, `ScrollState.ScrollTo`/`AnimateTo`) are goroutine-safe (except `Ref.Bounds()`/`ContentBounds()`/`Key()`, which read live arena state on the UI thread; never re-enter `s` inside `State.Update(fn)`).
::

### Symbol Index

| Symbol | Signature | Notes |
| :--- | :--- | :--- |
| `New` | `func(root func(*Ctx), opts ...RootOpts) *Root` | Creates a retained L2 root; mount via `r.Content()`. |
| `Scope` / `Memo` / `Key` / `For` / `ForN` | reactive scope and list builders | Isolate `State` subscriptions, prop-keyed O(1) memoization, lexical identity, and unified auto-virtualized lists. |
| `Use` / `Task` / `UseAsync` / `Ctx.WakeAfter` | lifecycle hooks | Zero-value `*T` retention (LIFO `Dispose`/`Close`), canceled goroutines, declarative async resources, and non-positional deadlines. |
| `State[T]` / `NewState` / `UseState` | zero-value embeddable reactive cell | `Get(c)` is build-pass only; `Peek`/`Set`/`Update`/`Touch` are goroutine-safe (`Update` is atomic under lock — never re-enter `s` inside `fn`). |
| `Ref` | zero-value embeddable node reference | Attach via `h.Ref(&r)` or `ui.Use[ui.Ref](c)`; goroutine-safe commands + O(1) targeted focus queries (`IsFocused(c)`). |
| `NewEnvKey` / `Provide` | environment cascade | Descendant value (or `*State[T]`) injection + `EnvFg()`, `EnvDisabled()`, `EnvTextStyle()`, `WithFg`, `WithDisabled`, `WithTextStyle`. |
| `Box` / `Row` / `Col` / `Wrap` / `Grid` / `ZStack` / `Spacer` / `Custom` | `func(*Ctx) Node` | Core Flex, 2D Grid, layered stack, and custom layout containers. |
| `Node.Portal` / `Presence` | specialized overlays and transitions | Elevated overlay layer (`PortalOpts.AnchorRef`) and animated enter/exit host (`PresenceSpec.From`). |
| `Text` / `Textf` / `TextSource` / `RichText` | text constructors | Static/scoped, `fmt.Sprintf`-formatted (inherits `EnvTextStyle`/`EnvFg`, explicit `State.Get(c)`), incremental doc (`*text.Source`), and multi-span interactive text. |
| `Image` / `Texture` / `SVG` / `Shader` / `Node.Draw` | media and custom draw | Uploaded raster, external GPU texture, SVG, WGSL shader, retained `*Canvas`. |
| `Size` / `Track` | `Px`/`Pct`/`Flex`/`Auto`/`Hug`/`Fill` | Layout dimensions and Grid track sizing. |
| `OnWindowShortcut` | `func(*Ctx, input.Key, input.Modifiers, func(), ...ShortcutOpts)` | Scope-bound shortcut; suppressed in text inputs unless `AllowInTextInput`. |
| `Node.Apply` | `func(fns ...func(Node) Node) Node` | Applies non-nil decorator functions left-to-right; pass package-level/non-capturing funcs in hot loops (`0 allocs/op`). |
| `Node.Animate` / `Node.Interactive` / `Node.Bind` / `Node.Cache` | L1 GPU motion, interactive leases & L0 layer caching | Implicit visual + FLIP animation (`Anim`), Hover/Press/Focus leases (`Interactive`), continuous `Channel` bindings (incl. `ShadowOpacity` and fluent `NodeBindings.Body`), and opt-in L0 static offscreen layer caching (`CacheLayer`/`CacheScaled`). |
| `Spring` / `Transition` / `Tween` / `Channel.Observe` | motion channel drivers & L1→L2 bridge | L1 `ChannelBank` `Channel` tracks (zero rebuilds) plus opt-in `Channel.Observe(c)` scope subscription for layout/text/Draw leaves. |
| `ScrollState` | zero-value embeddable scroll controller | Embed directly or retain via `ui.Use[ui.ScrollState](c)` for `Node.Scroll`. |
| `Root.Dev()` | `func() DevRoot` | Live node snapshots, picking, `FocusKey`, parity audits, and diagnostics. |

### Key Configuration Fields

#### `PortalOpts`

::param-field
+++
name = "ZOrder / Modal / ModalExempt"
type = "int32 / bool / bool"
+++
Layer stacking order, modal backdrop/blocking, and exemption from modal blocking (e.g., toasts).
::

::param-field
+++
name = "DismissOnOutside / DismissOnEscape / FocusTrap"
type = "bool"
+++
Automatic outside-press and :kbd[Escape] dismissal (firing `OnDismiss(DismissReason)`) plus focus trapping.
::

::param-field
+++
name = "AnchorRef / Anchor"
type = "*Ref / AnchorOpts"
+++
Target element anchor and placement (`Side`, `Align`, `Offset`, `NoFlip`, `NoClamp`).
::

#### `TextOpts`

::param-field
+++
name = "MaxLines / Ellipsis / Truncate"
type = "int / string / TruncateMode"
+++
Line clamping and truncation (`TruncateNone`, `TruncateEnd`, `TruncateMiddle`, `TruncateStart`).
::

::param-field
+++
name = "NoWrap / NoBreakWords / Justify / Balance / Pretty"
type = "bool"
+++
Wrapping, justification, and multi-line balancing controls.
::

#### `FocusNode` and `TextInputOpts`

::param-field
+++
name = "FocusNode"
type = "TabIndex, Disabled, Trap, RestoreFocus, CaptureShortcuts, OnFocus, OnBlur"
+++
Keyboard participation, tab order, modal focus trapping, unmount focus restoration, and focus-visible callback (`OnFocus(visible bool)`).
::

::param-field
+++
name = "TextInputOpts"
type = "Client, Purpose, NoInputMethod, CaretInWindow"
+++
Binds an `input.TextInputClient` (e.g., `kit/edit.TextBuffer`) to the OS IME protocol.
::

#### `ShaderOpts` and `TextureOpts`

::param-field
+++
name = "ShaderOpts.Uniforms / UniformChannels / Tex0..Tex3"
type = "[3][4]float32 / [3][4]Channel / gpu.TextureHandle"
+++
Up to 3 `vec4` static uniform rows, optional per-slot L1 `Channel` overrides (`UniformChannels`, zero L2 rebuilds), and 4 external texture bindings passed to `ui.Shader` / `Canvas.DrawShader`.
::

::param-field
+++
name = "TextureOpts.FilterNearest / Fit"
type = "bool / ImageFit"
+++
Nearest-neighbor sampling toggle and fit mode (`Contain`, `Cover`, `Fill`, `None`, `ScaleDown`).
::

#### `ScrollOpts`, `PanOpts` and `FlyoutSpec`

::param-field
+++
name = "ScrollOpts"
type = "State, Axes, Friction, Bounce*, Overscroll*, WheelOverscroll, Snap*, OnOffset"
+++
Scroll physics and optional shared `*ScrollState`. `Axes` selects `ScrollNone`/`Vertical`/`Horizontal`/`Both`; `WheelOverscroll` enables opt-in non-sticky rubber-band edge bounce for discrete mouse wheels.
::

::param-field
+++
name = "PanOpts"
type = "Button, Slop, Disabled, Cursor, DragCursor, OnPan, OnClick, OnHover"
+++
Pointer pan gesture with drag threshold `Slop`, velocity (`PanEvent.VelX`/`VelY`), and click disambiguation.
::

::param-field
+++
name = "FlyoutSpec"
type = "Parent, Anchor, Side, Align, Gap, Material, FadeIn, Radius, Focusable, Popover, Shadow, Min*/Max*, OnBeforeClose, OnClosed"
+++
Declarative OS-backed flyout spec for `Root.OpenFlyout` / `Ctx.OpenFlyout` (matching `etch.FlyoutOptions` conventions).
::

### Full API Surface

#### Root, Ctx, Scopes, Identity and Lifecycle

```go [ui_root_ctx_scopes.go]
type NodeID uint32
type NodeKey uint64
type RootOpts struct {
	ReducedMotion, RespectTextScale *bool
	CornerStyle                     CornerStyle // default for CornerAuto (defaults to CornerContinuous)
	Context                         context.Context
	DisableTasks, DisableDevControl bool
}
func New(root func(*Ctx), opts ...RootOpts) *Root

// *Root methods:
func (v *Root) Content() etch.Content
func (v *Root) Detach()
func (v *Root) Dev() DevRoot
func (v *Root) Now() time.Duration
func (v *Root) Post(fn func())                         // goroutine-safe; no root rebuild
func (v *Root) RequestFrame()                          // goroutine-safe
func (v *Root) ActiveTasks() int                       // goroutine-safe
func (v *Root) WaitTasks(ctx context.Context) error    // goroutine-safe
func (v *Root) ActiveDrag() (DragState, bool)
func (v *Root) OpenFlyout(spec FlyoutSpec, root func(*Ctx)) *Flyout
func (v *Root) WindowFocused() bool
func (v *Root) Blur()                                  // UI-thread-only
func (v *Root) FocusedKey() (NodeKey, bool)
func (v *Root) FocusTakesText() bool
func (v *Root) SyncTextInput()                         // UI-thread-only
func (v *Root) Announce(msg string)
func (v *Root) Alert(msg string)
func (v *Root) UploadImage(img image.Image) (gpu.ImageHandle, error)
func (v *Root) UploadImageBytes(w, h int, data []byte, format gpu.TextureFormat) (gpu.ImageHandle, error)
func (v *Root) UpdateImage(h gpu.ImageHandle, img image.Image) error
func (v *Root) UpdateImageBytes(h gpu.ImageHandle, w, hgt int, data []byte, format gpu.TextureFormat) error
func (v *Root) DeleteImage(h gpu.ImageHandle) bool
func (v *Root) RegisterMaterial(desc gpu.MaterialDesc) (gpu.MaterialHandle, error)
func (v *Root) UpdateMaterial(h gpu.MaterialHandle, desc gpu.MaterialDesc) (gpu.MaterialHandle, error)
func (v *Root) DeleteMaterial(h gpu.MaterialHandle) bool
func (v *Root) RegisterTexture(desc gpu.ExternalTextureDesc) (gpu.TextureHandle, error)
func (v *Root) UpdateTexture(h gpu.TextureHandle, desc gpu.ExternalTextureDesc) (gpu.TextureHandle, error)
func (v *Root) DeleteTexture(h gpu.TextureHandle) bool
func (v *Root) UseShader(asset gpu.ShaderAsset) gpu.MaterialHandle

// *Ctx methods (build-time only; never store across frames):
func (c *Ctx) Env() Env                    // subscribes active Scope/Memo
func (c *Ctx) Scale() float32              // subscribes active Scope/Memo
func (c *Ctx) TextScale() float32          // subscribes active Scope/Memo
func (c *Ctx) HighContrast() bool          // subscribes active Scope/Memo
func (c *Ctx) EffectiveDir() Dir           // resolved DirLTR/DirRTL from enclosing Node.Dir or Env().RightToLeft; subscribes active Scope/Memo
func (c *Ctx) Viewport() geom.RectF        // subscribes active Scope/Memo
func (c *Ctx) Now() time.Duration
func (c *Ctx) WindowFocused() bool
func (c *Ctx) RequestFrame()
func (c *Ctx) WakeAfter(delay time.Duration) // non-positional, conditional-safe deadline wake on active Scope
func (c *Ctx) Resources() Resources          // goroutine-safe GPU resource facade (mirrors *Root)
func (c *Ctx) TextSystem() *text.System
func (c *Ctx) Blur()
func (c *Ctx) FocusTakesText() bool
func (c *Ctx) SyncTextInput()
func (c *Ctx) Announce(msg string)
func (c *Ctx) Alert(msg string)
func (c *Ctx) ActiveDrag() (DragState, bool)
func (c *Ctx) OpenFlyout(spec FlyoutSpec, root func(*Ctx)) *Flyout
func (c *Ctx) PopupMenu(m *menu.Menu, x, y float64) bool
func (c *Ctx) CanShowDefinition() bool
func (c *Ctx) ShowDefinition(word string, x, y float64, style text.Style) bool

// Scopes, Keys, Lists & Tasks:
type ForVirtualizeMode uint8 // ForVirtualizeAuto, ForVirtualizeAlways, ForVirtualizeNever
type ForOpts struct { EstimatedExtent, UniformExtent, Overscan float32; Virtualize ForVirtualizeMode }
func Scope(c *Ctx, fn func(*Ctx))
func Memo[P comparable](c *Ctx, props P, fn func(*Ctx, P))
func Key[K comparable](c *Ctx, k K, fn func())
func For[T any, K comparable](c *Ctx, items []T, keyFn func(T) K, render func(*Ctx, T), opts ...ForOpts)
func ForN(c *Ctx, count int, render func(*Ctx, int), opts ...ForOpts)
func Use[T any](c *Ctx, init ...func(*T)) *T // zero-alloc when init omitted; auto-binds Ref; LIFO Dispose()/Close()
func Task[K comparable](c *Ctx, key K, fn func(ctx context.Context))
type AsyncOpts struct { Debounce time.Duration; KeepPreviousData bool }
type AsyncResult[T any] struct { Data T; Err error; Loading, Ready bool; Reload func() }
func UseAsync[K comparable, T any](c *Ctx, key K, fn func(ctx context.Context) (T, error), opts ...AsyncOpts) AsyncResult[T]

// *Ref (zero-value embeddable; inline via ui.Use[ui.Ref](c) or struct field):
type Ref struct { /* unexported */ }
// Goroutine-safe commands: Focus(opts ...FocusOpts); Blur(); ScrollIntoView(opts ...ScrollIntoOpts); RequestDraw()
// Targeted O(1) focus queries (pass c during build to subscribe, or nil in handlers):
//   IsFocused(c *Ctx) bool; IsFocusVisible(c *Ctx) bool; FocusWithin(c *Ctx) bool
// UI-thread geometry/identity (scrolled + transformed surface DIPs): Bounds() (geom.RectF, bool); ContentBounds() (geom.RectF, bool); Key() NodeKey
```

#### Reactive State and Environment Cascade

```go [ui_state_env.go]
type State[T any] struct { /* unexported; zero-value embeddable */ }
func NewState[T any](initial T) *State[T]
func UseState[T any](c *Ctx, initial T) *State[T]
// *State[T] methods:
//   func (s *State[T]) Get(c *Ctx) T        // build pass; subscribes active scope
//   func (s *State[T]) Peek() T             // goroutine-safe; non-subscribing
//   func (s *State[T]) Set(v T)             // goroutine-safe; no-op when equal
//   func (s *State[T]) Update(fn func(T) T) // goroutine-safe atomic read-modify-write under lock; no-op when equal; must not re-enter s inside fn
//   func (s *State[T]) Touch()              // goroutine-safe; bumps generation unconditionally

type EnvKey[T any] struct { /* unexported */ }
func NewEnvKey[T any](fallback T) EnvKey[T]
func (k EnvKey[T]) Get(c *Ctx) T
func Provide[T any](c *Ctx, key EnvKey[T], val T, body func())

func EnvDisabled() EnvKey[bool]
func EnvFg() EnvKey[Color]
func EnvTextStyle() EnvKey[TextStyle]
func WithFg(c *Ctx, col Color, body func())           // shorthand for Provide(c, EnvFg(), col, body)
func WithDisabled(c *Ctx, disabled bool, body func()) // shorthand for Provide(c, EnvDisabled(), disabled, body)
func WithTextStyle(c *Ctx, style TextStyle, body func()) // merges non-zero fields over inherited EnvTextStyle

type TitleBar struct{ Height, Left, Right, Bottom int }
type EnvPreferences struct { ReduceMotion, ReduceTransparency, HighContrast bool; TextScale float64 }
type Env struct {
	Dark, RightToLeft, Active, Focused, Occluded, AccessibilityOn, HideWindowButtons, WideGamut, ShowsMaterial bool
	Preferences EnvPreferences
	Locale, UIFont string
	Scale, ContentCorners float64
	RefreshPeriod time.Duration
	TitleBar TitleBar
}
```

#### Elements and Layout

```go [ui_elements_layout.go]
func Box(c *Ctx) Node; func Row(c *Ctx) Node; func Col(c *Ctx) Node
func Wrap(c *Ctx) Node; func ZStack(c *Ctx) Node; func Grid(c *Ctx) Node; func Spacer(c *Ctx) Node
func Custom(c *Ctx, l CustomLayout) Node
func Presence(c *Ctx, visible bool, spec PresenceSpec, fn func(*Ctx, PresenceState)) Node
func Text(c *Ctx, s string, styles ...TextStyle) Node
func Textf(c *Ctx, format string, args ...any) Node // delegates to Text (fmt.Sprintf); inherits EnvTextStyle/EnvFg; explicit State.Get(c) (use control.ObservedText for live L1 Channel text)
func TextSource(c *Ctx, src *text.Source, styles ...TextStyle) Node
func RichText(c *Ctx, spans ...TextSpan) Node
func Image(c *Ctx, img gpu.ImageHandle, opts ...ImageOpts) Node
func Texture(c *Ctx, tex gpu.TextureHandle, opts ...TextureOpts) Node
func SVG(c *Ctx, doc *svg.Doc, opts ...SVGOpts) Node
func Shader(c *Ctx, shader gpu.ShaderSource, opts ...ShaderOpts) Node

type SizeKind uint8 // SizeAuto, SizeFixed, SizePercent, SizeHug, SizeFill
type Size uint64
const (Auto Size = ...; Hug Size = ...; Fill Size = ...)
func Px(dp float32) Size
func Pct(frac float32) Size // fraction in [0, 1], NOT 0..100
func Flex(weight float32) Size
func (s Size) Kind() SizeKind; func (s Size) Value() float32

type Edge struct{ Top, Right, Bottom, Left float32 }
func EdgeAll(dp float32) Edge; func EdgeXY(x, y float32) Edge; func EdgeTRBL(t, r, b, l float32) Edge
type Align uint8 // AlignAuto (0: flex Start / grid Stretch), AlignStart, AlignCenter, AlignEnd, AlignStretch, AlignBaseline, AlignSpaceBetween, AlignSpaceAround, AlignSpaceEvenly
type Dir uint8   // DirAuto, DirLTR, DirRTL

type TrackKind uint8 // TrackKindAuto, TrackKindFixed, TrackKindFr, TrackKindMinContent, TrackKindMaxContent, TrackKindFitContent, TrackKindMinMax
type Track struct { Kind TrackKind; Min, Max float32 }
func TrackAuto() Track; func TrackFixed(dp float32) Track; func TrackFr(fr float32) Track
func TrackMinContent() Track; func TrackMaxContent() Track
func TrackFitContent(max float32) Track; func TrackMinMax(min, max float32) Track
type GridAutoFlow uint8 // GridFlowRow, GridFlowColumn, GridFlowRowDense, GridFlowColumnDense

type Constraints struct { MinW, MaxW, MinH, MaxH float32 }; type Size2D struct { W, H float32 }
type CustomLayout interface { Measure(lc *LayoutCtx, avail Constraints) Size2D; Arrange(lc *LayoutCtx, final Size2D) }
// *LayoutCtx methods: ChildCount() int; MeasureChild(i int, c Constraints) Size2D;
// PlaceChild(i int, x, y, w, h float32); VisibleRect() geom.RectF

type StickyOpts struct { Top, Bottom, Left, Right float32; PinTop, PinBottom, PinLeft, PinRight bool }
func StickyTop(dp float32) StickyOpts; func StickyBottom(dp float32) StickyOpts
func StickyLeft(dp float32) StickyOpts; func StickyRight(dp float32) StickyOpts

type AnchorSide uint8  // AnchorBottom, AnchorTop, AnchorLeft, AnchorRight
type AnchorAlign uint8 // AnchorStart, AnchorCenter, AnchorEnd
type AnchorOpts struct { Side AnchorSide; Align AnchorAlign; Offset, CrossOffset, Margin float32; NoFlip, NoClamp bool }
type DismissReason uint8 // DismissProgrammatic, DismissEscape, DismissOutside, DismissSelection, DismissBlur
type PortalOpts struct {
	ZOrder int32; Modal, ModalExempt, DismissOnOutside, DismissOnEscape, FocusTrap bool
	AnchorRef *Ref; Anchor AnchorOpts; OnDismiss func(DismissReason)
}

// Node Layout & Structure methods (return Node unless noted):
// Structure: Body(func()), Valid() bool, Key() NodeKey, Ref(*Ref), TestID(string),
//   OnLayout(func(bounds, visible geom.RectF)), Collapsed()
// Sizing: Size(w, h Size), W(Size), H(Size), Fill(), MinW(Size), MinH(Size),
//   MaxW(Size), MaxH(Size), Aspect(float32), Shrink(weight float32) // default 0
// Flex & Align: Gap(float32), RowColGap(row, col float32), Align(main, cross Align),
//   Justify(Align), Cross(Align), Center(), AlignSelf(Align), AlignContent(Align), Dir(Dir)
// Padding: Pad(Edge), PadAll(float32), PadXY(x, y float32), PadTRBL(t, r, b, l float32),
//   PadStart(float32), PadEnd(float32)
// Positioning: Absolute(), Pos(x, y float32), Inset(Edge),
//   InsetTop(float32), InsetRight(float32), InsetBottom(float32), InsetLeft(float32),
//   ZOrder(int32), Sticky(StickyOpts), Portal(PortalOpts)
// Grid: GridCols(...Track), GridRows(...Track), GridAutoCols(Track), GridAutoRows(Track),
//   GridAutoFlow(GridAutoFlow), Span(cols, rows int), GridPlacement(colStart, rowStart, colSpan, rowSpan int) // 1-based
```

#### Styling, Colors, Chrome, Filters and Materials

```go [ui_styling.go]
type ColorSpace uint8 // ColorSpaceSRGB, ColorSpaceDisplayP3, ColorSpaceOklab
type MixSpace uint8   // MixOklab, MixSRGB
type Color struct { /* 20 B premultiplied extended-sRGB + space + expr */ }
func Transparent() Color // explicit zero-alpha clear; zero Color{} = unset/inherit
func RGBA(r, g, b, a float32) Color; func PremulRGBA(r, g, b, a float32) Color
func Hex(rgb uint32) Color; func HexA(rgba uint32) Color; func ParseHex(s string) (Color, bool)
func DisplayP3(r, g, b, a float32) Color; func Oklch(l, c, h, a float32) Color
func Mix(c *Ctx, a, b Color, t Channel, spaceOpt ...MixSpace) Color // L1 color bind for Bg, Fg, Border.Color, and Shadow.Color
// Color methods: IsZero() bool; Space() ColorSpace; RGBA() (r, g, b, a float32); Premul() [4]float32;
// Mix(other Color, t float32, space ...MixSpace) Color; WithAlpha(float32) Color; ScaleAlpha(float32) Color

type BrushKind uint8 // BrushNone, BrushLinear, BrushRadial, BrushConic
type GradientSpread uint8 // SpreadPad, SpreadRepeat, SpreadReflect
type GradientStop struct { Offset float32; Color Color }
func ColorStop(offset float32, col Color) GradientStop
func LinearGradient(angleDeg float32, stops ...GradientStop) Brush
func LinearGradientPoints(x0, y0, x1, y1 float32, stops ...GradientStop) Brush
func RadialGradient(cx, cy, innerFrac, outerFrac float32, stops ...GradientStop) Brush
func ConicGradient(cx, cy, startRad, sweepRad float32, stops ...GradientStop) Brush
// Brush methods: Active() bool; StopCount() int; StopAt(i int) GradientStop; WithSpread(GradientSpread) Brush; WithSpace(MixSpace) Brush

type BorderStyle uint8    // BorderSolid, BorderDashed, BorderDotted
type BorderPosition uint8 // BorderInside, BorderCenter, BorderOutside, BorderOverlay
type Border struct {
	Width float32; Sides [4]float32; Color Color; Brush Brush
	Style BorderStyle; Position BorderPosition; DashPeriod, DashLen, DashPhase float32
}
func Stroke(width float32, col Color) Border; func StrokeSides(top, right, bottom, left float32, col Color) Border

type CornerStyle uint8 // CornerAuto (inherits RootOpts.CornerStyle, default CornerContinuous), CornerContinuous, CornerCircular, CornerBevel
type ClipMode uint8    // ClipNone, ClipRect, ClipRounded
type CacheMode uint8   // CacheNone, CacheLayer, CacheScaled (opt-in L0 static offscreen bitmap caching)
type MaskMode uint8    // MaskNone, MaskAlpha, MaskLuminance, MaskInvertedAlpha
type BlendMode uint8   // BlendNormal, BlendMultiply, BlendScreen, BlendOverlay, BlendDarken, BlendLighten,
                       // BlendColorDodge, BlendColorBurn, BlendHardLight, BlendSoftLight, BlendDifference,
                       // BlendExclusion, BlendHue, BlendSaturation, BlendColor, BlendLuminosity, BlendPlus,
                       // BlendSrcIn, BlendDstIn, BlendSrcOut, BlendPlusLighter
type Shadow struct { Color Color; Blur, Spread, OffsetX, OffsetY float32; Inset bool }

type FilterKind uint8 // FilterKindNone, FilterKindBlur, FilterKindProgressiveBlur,
                      // FilterKindSaturate, FilterKindBrightness, FilterKindContrast, FilterKindGrayscale
type Filter struct { Kind FilterKind; Value, DirX, DirY, StartFrac float32 }
func FilterBlur(radiusDP float32) Filter; func FilterProgressiveBlur(radiusDP, dirX, dirY, startFrac float32) Filter
func FilterSaturate(factor float32) Filter; func FilterBrightness(factor float32) Filter
func FilterContrast(factor float32) Filter; func FilterGrayscale(amount float32) Filter

type MaterialKind uint8 // MaterialKindNone, MaterialKindNativeGlass, MaterialKindFrosted, MaterialKindShader
type GlassClarity uint8 // GlassClarityRegular, GlassClarityClear
type Material struct {
	Kind MaterialKind; Tint Color; BlurRadius, Saturation, BackdropBlur float32
	Shader gpu.MaterialHandle; Tex [4]gpu.TextureHandle; Uniforms [3][4]float32; UniformChannels [3][4]Channel
}
func MaterialNativeGlass(tint ...Color) Material; func MaterialFrosted(blur float32, tint Color) Material
func MaterialShader(shader gpu.ShaderSource, opts ...ShaderOpts) Material
// Material methods: Clarity() GlassClarity; WithClarity(GlassClarity) Material; Interactive() bool; WithInteractive(bool) Material;
//   WithTint(Color) Material; WithBackdropBlur(float32) Material; FilterNearest() bool; WithFilterNearest(bool) Material;
//   WithTextures(t0, t1, t2, t3 gpu.TextureHandle) Material; WithUniforms([3][4]float32) Material; WithUniformChannels([3][4]Channel) Material

type Visual struct { /* unexported; immutable value type — always assign return value */ }
// Visual methods: Bg(Color), Fg(Color), Border(Border), Opacity(float32), Scale(float32), ScaleXY(sx, sy float32),
//   Translate(dx, dy float32), TranslateX(float32), TranslateY(float32), HoverOut(SpringSpec), SuppressHover(bool), Merge(Visual)
type Interactive struct { Hover, Press, Focus Visual; Spring SpringSpec; Source HoverSource }

// Node Styling, Transform & Compositing methods (return Node):
// Background & Borders: Bg(Color), BgBrush(Brush), Fg(Color), Border(Border), Radius(float32),
//   Corners(tl, tr, br, bl float32), CornerStyle(CornerStyle), Shadow(...Shadow)
// Layers & Effects: Opacity(float32), Clip(ClipMode), Isolate(BlendMode), Cache(...CacheMode),
//   Filters(...Filter), BackdropFilters(...Filter), Material(Material)
// Transforms, Composition & Interactive: Translate(x, y float32), TranslateX(float32), TranslateY(float32),
//   Scale(float32), ScaleXY(sx, sy float32), Rotate(rad float32), TransformOrigin(ox, oy float32),
//   Transform3D([16]float32), Apply(fns ...func(Node) Node), Interactive(Interactive)
//   (func (h Node) Apply(fns ...func(Node) Node) Node — left-to-right decorators; avoid per-row capturing closures in hot loops)
```

#### Text and Rich Text

```go [ui_text.go]
type TextStyle = text.Style // alias for gfx/text.Style
type TextAlign = text.Align // TextAlignStart, TextAlignCenter, TextAlignEnd, TextAlignLeft, TextAlignRight
type DecorationPattern = text.DecorationPattern // DecoSolid, DecoDotted, DecoDashed, DecoWavy, DecoDouble

type TruncateMode uint8 // TruncateNone, TruncateEnd, TruncateMiddle, TruncateStart
type TextOpts struct {
	MaxLines int; Ellipsis string; Truncate TruncateMode; NoWrap, NoBreakWords bool
	Align TextAlign; Justify, Balance, Pretty bool; Indent float32; Spans []text.Span
}
type TextSpan struct {
	Text string; Color, Bg Color; Font string; FontSize, LetterSpacing float32
	Weight int; Italic, Underline, Strikethrough bool; OnClick func(*InputEvent)
}
type TextColorSpan struct { Start, End int; Color Color }
type SelectableOpts struct { SelectionColor Color; OnCopy func(selected string); WriteClipboard func(string) }
// Node Text methods: TextStyle(TextStyle), FontSize(float32), Weight(int), TextAlign(TextAlign),
// TextOpts(TextOpts), NoWrap(), MaxLines(int), Truncate(TruncateMode), Selectable(...SelectableOpts)
```

#### Input, Focus, Shortcuts, DnD, IME and Accessibility

```go [ui_input_focus_a11y.go]
type EventKind uint8   // EventPointerMove/Down/Up/Cancel/Leave/Scroll/Zoom/LookUp, EventKeyDown/Up,
                       // EventTextInput, EventCommand, EventCommandEnabled
type EventPhase uint8  // PhaseCapture, PhaseTarget, PhaseBubble
type HoverSource uint8 // HoverPointer, HoverLayout

type InputEvent struct {
	Phase EventPhase; Target, Current NodeKey; Kind EventKind
	LocalX, LocalY, WindowX, WindowY, DX, DY, Scale float32
	Button, Clicks int; Buttons uint8; Pointer input.PointerKind
	Key, PhysicalKey input.Key; Code input.KeyCode; Mods input.Modifiers
	Repeat, Precise, Momentum bool; Text string
	ScrollPhase input.ScrollPhase; Timestamp time.Duration; HoverSource HoverSource
}
// *InputEvent methods: StopPropagation(); PreventDefault(); Handled() bool; SetCapture(); ReleaseCapture()

type Input struct {
	OnCapture, OnPointerDown, OnPointerMove, OnPointerUp, OnPointerCancel func(*InputEvent)
	OnClick, OnScroll, OnPointerZoom, OnPointerLookUp, OnKeyDown, OnKeyUp func(*InputEvent)
	OnTextInput, OnCommand, OnCommandEnabled func(*InputEvent)
	OnPointerHover, OnLayoutHover func(entered bool, ev *InputEvent)
	HitSlop Edge; Opaque, PassThrough, PreserveFocus bool; CustomHit func(localX, localY float32) bool
}

type ShortcutOpts struct { AllowInTextInput, ModalExempt bool }
func OnWindowShortcut(c *Ctx, key input.Key, mods input.Modifiers, fn func(), opts ...ShortcutOpts)
type FocusNode struct { TabIndex int; Disabled, Trap, RestoreFocus, CaptureShortcuts bool; OnFocus func(bool); OnBlur func() }
type FocusOpts struct { Quiet, PreventScroll bool }
type TextInputOpts struct { Client input.TextInputClient; Purpose input.TextInputPurpose; NoInputMethod, CaretInWindow bool }

type DragPayload struct { Data transfer.Data; Local any; Operations transfer.Operation; Preview image.Image; HotX, HotY int; Native bool }
type DragSource struct { Threshold float32; OnDragStart func(*InputEvent) (DragPayload, bool); OnDragEnd func(transfer.Result); Preview func(*Ctx) }
type DragState struct { Active bool; SourceKey NodeKey; WindowX, WindowY float32; Payload DragPayload; Effect transfer.Operation }
type DragEvent struct {
	LocalX, LocalY, WindowX, WindowY float32; Data transfer.Data; Local any
	Formats []transfer.Format; Files []string; Allowed, Effect transfer.Operation
} // HasFormat(transfer.Format) bool; Preferred(...transfer.Format) (transfer.Format, bool)
type DropTarget struct {
	AcceptFormats []transfer.Format; OnDragEnter func(*DragEvent)
	OnDragOver func(*DragEvent) transfer.Operation; OnDragLeave func(); OnDrop func(*DragEvent) bool
}

type Access struct {
	Role input.AccessRole; Label, Value, Placeholder, Description, TestID, KeyShortcuts, RoleDescription string
	States input.AccessStates; Actions input.AccessActions; Min, Max, Now, Step float64
	SelStart, SelEnd, Level, PosInSet, SetSize, RowCount, ColCount, RowIndex, ColIndex, RowSpan, ColSpan int
	TextRuns []input.AccessTextRun; LineBoxes []input.AccessLineBox
	Current input.AccessCurrent; AutoComplete input.AccessAutoComplete; HasPopup input.AccessPopup
	Controls, DescribedBy, ErrorMessage []*Ref; OnAction func(input.AccessActionKind, input.AccessActionEvent) bool
}
type AccessChild struct { Access Access; Bounds geom.RectF }
type AccessProvider interface {
	AccessChildCount() int; AccessChild(int) AccessChild
	AccessAction(int, input.AccessActionKind, input.AccessActionEvent) bool
}
type AccessFocusedProvider interface { AccessFocusedChild() (index int, ok bool) }

// Node Input, Focus, DnD, IME & Access methods (return Node):
// Input: Input(Input), OnClick/OnPointerDown/OnPointerZoom/OnKeyDown/OnOutsidePress(func(*InputEvent)),
//   OnHover(func(bool)), Cursor(input.Cursor), HitSlop(Edge), Opaque(), PassThrough(),
//   PassThroughSubtree(...bool), DragWindow(), Disabled(bool), SetInvalid(bool)
// Focus & IME: Focusable(), Focus(FocusNode), TabIndex(int), PreserveFocus(),
//   OnFocus(func(bool)), OnBlur(func()), TextInput(TextInputOpts)
// DnD & A11y: DragSource(DragSource), DropTarget(DropTarget), Access(Access), AccessVirtual(AccessProvider),
//   AddControls(...*Ref), AddDescribedBy(...*Ref), AddErrorMessage(...*Ref)
```

#### Drawing, Images, SVG, External Textures and Shaders

```go [ui_drawing_shaders.go]
type ImageFit uint8 // ImageFitContain, ImageFitCover, ImageFitFill, ImageFitNone, ImageFitScaleDown
type ImageOpts struct { Fit ImageFit; Tint Color; Radius, Width, Height float32; Alt string }
type TextureOpts struct { Fit ImageFit; Tint Color; Radius, Width, Height float32; FilterNearest bool; Alt string }
type SVGOpts struct { Width, Height float32; CurrentColor, Tint Color; StrokeWidth float32; Dark bool; Fit svg.FitMode; Alt, TestID string } // inherits ui.EnvFg() & .Fg(); supports Interactive.Fg / Animate Fg / Mix
type ShaderOpts struct {
	Width, Height, Radius, BackdropBlur float32; Radii [4]float32
	Tint Color; Uniforms [3][4]float32; UniformChannels [3][4]Channel
	Tex0, Tex1, Tex2, Tex3 gpu.TextureHandle; FilterNearest bool; Alt string
}

// Node Drawing methods: Draw(func(*Canvas, geom.RectF)), DrawOver(func(*Canvas, geom.RectF))
// *Canvas methods (valid only inside Draw / DrawOver):
type Canvas interface { // concrete *Canvas
	FillRect(r geom.RectF, col Color); FillRoundedRect(r geom.RectF, radii [4]float32, col Color)
	FillBrush(r geom.RectF, radii [4]float32, br Brush); FillCircle(cx, cy, radius float32, col Color)
	Border(r geom.RectF, radii [4]float32, width float32, col Color)
	Shadow(r geom.RectF, radii [4]float32, sh Shadow); Line(p0, p1 [2]float32, width float32, col Color)
	FillPath(p svg.Path, rule svg.FillRule, col Color); FillPathBrush(p svg.Path, rule svg.FillRule, br Brush)
	StrokePath(p svg.Path, st svg.StrokeStyle, col Color); PunchHole(dst geom.RectF, radii [4]float32)
	DrawText(x, y float32, layout *text.Layout, col Color)
	DrawTextColored(x, y float32, layout *text.Layout, defaultCol Color, spans []TextColorSpan)
	DrawImage(dst geom.RectF, img gpu.ImageHandle, uv geom.RectF, tint Color, radius float32)
	DrawTexture(dst geom.RectF, tex gpu.TextureHandle, uv geom.RectF, tint Color, radius float32, filterNearest bool)
	DrawSVG(doc *svg.Doc, dst geom.RectF, opts ...svg.DrawOptions)
	DrawShader(dst geom.RectF, shader gpu.ShaderSource, opts ...ShaderOpts)
	PushClip(r geom.RectF); PushRoundedClip(r geom.RectF, radii [4]float32); PopClip()
	PushOpacity(opacity float32); PopOpacity(); PushLayer(opacity float32, blend BlendMode); PopLayer()
	PushTransform(m geom.Transform2D); PushTranslate(dx, dy float32); PushScale(sx, sy float32)
	PushRotate(rad float32); PopTransform(); Scale() float32; Now() time.Duration
}
```

#### Motion, Presence, Implicit Animation, Scroll, Pan and Flyouts

```go [ui_motion_scroll_flyouts.go]
type SpringSpec = motion.SpringSpec; type TransitionSpec = motion.TransitionSpec
func SpringSnappy() SpringSpec; func SpringBouncy() SpringSpec; func SpringCritical() SpringSpec; func SpringGentle() SpringSpec
func TransitionDefault() TransitionSpec; func TransitionInstant() TransitionSpec

type AnimProp uint16
// AnimPos, AnimSize, AnimBg, AnimFg, AnimBorder, AnimOpacity, AnimRadius,
// AnimTranslate, AnimScale, AnimRotate, AnimColors (AnimBg|AnimFg|AnimBorder),
// AnimTransform (AnimTranslate|AnimScale|AnimRotate), AnimVisual, AnimAll.

type Anim struct {
	Spring     SpringSpec
	Transition *TransitionSpec
	Key        uint64   // optional explicit identity; defaults to node's NodeKey
	Props      AnimProp // selective property mask; zero defaults to AnimVisual (include AnimPos/AnimSize for FLIP)
}

type Channel struct { /* unexported; 12-byte pointer-free comparable value */ }
func ConstChannel(v float32) Channel
func Spring(c *Ctx, target float32, spec SpringSpec, from ...float32) Channel
func Transition(c *Ctx, target float32, spec TransitionSpec, from ...float32) Channel
func Tween(c *Ctx, active bool, from, to float32, spec motion.TweenSpec, resetKey uint64) Channel
func Div(c *Ctx, a, b Channel) Channel; func Recip(c *Ctx, f Channel) Channel
func Lerp(c *Ctx, a, b float32, t Channel) Channel
func OnSettle(c *Ctx, f Channel, fn func())
// Channel methods: Add(c, d), Mul(c, k), Div(c, d), Clamp(c, lo, hi), Remap(c, inMin, inMax, outMin, outMax),
//   Smoothstep(c, e0, e1), Active(c) bool, Value() float32, Observe(c *Ctx) float32

type PresenceVisual struct { /* unexported; immutable value type — Opacity, Scale, ScaleX, ScaleY, Translate, TranslateX, TranslateY, Rotate */ }
type PresenceSpec struct {
	Enter, Exit                     SpringSpec
	EnterTransition, ExitTransition *TransitionSpec
	From                            PresenceVisual // declarative enter-from / exit-to (Opacity, Scale, Translate, Rotate)
	KeepMounted, SkipInitialEnter   bool
}
func PresenceTransition(spec TransitionSpec) PresenceSpec
type PresenceState struct { Progress Channel; Entering, Exiting, Closed bool }

type ScrollAxes uint8 // ScrollNone, ScrollVertical, ScrollHorizontal, ScrollBoth
type ScrollIntoOpts struct { Margin Edge; Animate bool; Spring SpringSpec }
type ScrollOpts struct {
	State *ScrollState; Axes ScrollAxes; Friction, BounceStiffness, BounceDamping float64; Spring SpringSpec
	OverscrollResist, OverscrollLimit float64; WheelOverscroll bool; SnapIntervalX, SnapIntervalY float32
	SnapPointsX, SnapPointsY []float32; OnOffset func(x, y float32)
}
type ScrollState struct { /* unexported; zero-value embeddable & goroutine-safe */ }
// Offset() (x, y float32); OffsetX(*Ctx) Channel; OffsetY(*Ctx) Channel; ProgressX(*Ctx) Channel; ProgressY(*Ctx) Channel;
// ViewportSize() (w, h float32); ContentSize() (w, h float32); ScrollTo(x, y float32); ScrollBy(dx, dy float32);
// AnimateTo(x, y float32, opts ...SpringSpec); ApplyScroll(dx, dy float32, phase input.ScrollPhase, precise bool); Dispose()

type PanPhase uint8 // PanStart, PanMove, PanEnd, PanCancel
type PanEvent struct {
	Phase PanPhase; WindowX, WindowY, StartX, StartY, DX, DY, StepX, StepY, VelX, VelY float32
	Button int; Mods input.Modifiers; Timestamp time.Duration
}
type PanOpts struct { Button int; Slop float32; Disabled bool; Cursor, DragCursor input.Cursor; OnPan func(*PanEvent); OnClick func(*InputEvent); OnHover func(bool) }

type AnchorSide = etch.AnchorSide
type AnchorAlign = etch.AnchorAlign
type FlyoutSpec struct {
	Parent *Flyout; Anchor geom.RectF; Side AnchorSide; Align AnchorAlign; Gap int; Material, FadeIn bool
	Radius float32; Focusable, Popover, Shadow bool; MinWidth, MinHeight, MaxWidth, MaxHeight int
	OnBeforeClose func() bool; OnClosed func()
}
type Flyout struct { /* unexported */ } // Show(focus bool); Focus(); Close(); Invalidate(); SetAnchor(geom.RectF); OnBeforeClose(func() bool) func(); OnClosed(func()) func()

type NodeBindings struct { /* unexported; zero-alloc value wrapper returned by Node.Bind() */ }
// NodeBindings methods: Opacity(Channel), Radius(Channel), BorderWidth(Channel), BorderOpacity(Channel),
//   ShadowOpacity(Channel), TranslateX(Channel), TranslateY(Channel), Scale(Channel), ScaleX(Channel), ScaleY(Channel),
//   Rotate(Channel), Width(Channel), Height(Channel), Node() Node, Body(fn func()) Node

// Node Motion, Scroll & Pan methods:
// Animate(Anim), Interactive(Interactive), Bind() NodeBindings, Scroll(...ScrollOpts), OnPan(PanOpts)
```

### Dev and Diagnostics (`DevRoot`)

```go [ui_dev_root.go]
type DevWarning struct { Kind, Severity, Key, Message, Suggestion string; NodeID NodeID; ScopeID uint32; Callsite string }
type DevDiagnostics struct { Warnings []DevWarning; ScopeRebuilds uint64 }
type DevNodeInfo struct {
	ID, Parent NodeID; Key uint64; Kind string; Bounds, ScreenBounds, VisibleRect geom.RectF
	Portal bool; ScopeID uint32; SegmentID uint64; TransformIdx uint16; LayerID uint32
	Focused, Hovered, Pressed, Disabled, Visible, Deferred, OverrideActive bool
	Text, TestID string; Role input.AccessRole; RoleName, Label, Value string
	States input.AccessStates; Actions input.AccessActions; Pad, Border [4]float32; Gap float32
	FlexDir, MainAlign, CrossAlign, Clip string; HasBg bool; BgHex string; Radius [4]float32; Opacity float32
	ScrollX, ScrollY, ContentW, ContentH float32; ChildCount int; RebuildCount uint64; ActiveTasks int; Callsite string
}
type DevRoot struct { /* unexported */ }
// TreeSnapshot() []DevNodeInfo; Pick(x, y float32) (NodeID, bool); FocusKey(key NodeKey, opts ...FocusOpts);
// AuditParity(maxDelta float64) error; Diagnostics() DevDiagnostics; SetDiagnostics(bool); ClearDiagnostics();
// SetCallsites(bool); CallsitesEnabled() bool; ClearNodeOverride(NodeID); ClearAllOverrides(); ClearTaskHistory()
```

+++
title = "Roots, Scopes, and State Reference"
nav_title = "Roots, Scopes, and State"
description = "Complete API reference for ui.Root, RootOpts, *Ctx, Scope, Memo, Key, For, ForN, State[T], Use[T], EnvKey/Provide, *Ref, Task, UseAsync, WakeAfter, and Textf."
+++

# Roots, Scopes, and State Reference

`import "ekesti.dev/etch/ui"` · :badge[L2]{variant="info"} :badge[UI thread only]{variant="warning"} (build pass) · :badge[Goroutine-safe]{variant="tip"} (state & ref commands)

Retained-arena UI tree (`*ui.Root`), build context (`*ui.Ctx`), scope boundaries (`Scope`/`Memo`), lexical reconciliation and virtualization (`Key`/`For`/`ForN`), reactive state (`State[T]`), component-local retention (`Use[T]`), environment injection (`EnvKey`/`Provide`), node references (`*Ref`), scope-bound async (`Task`/`UseAsync`), declarative timers (`WakeAfter`), and formatted text (`Textf`). For conceptual walkthroughs, see [Roots, Scopes, and State Guide](/guides/core/roots-scopes-and-state).

## When to Choose Scope, State & Async Primitives

### Scope & List Boundary Chooser (`Scope` vs `Memo` vs `For` vs `ForN`)

| Primitive | On Parent Rebuild | On Inner `State`/`Env`/`Ref` Change | Virtualizes in `.Scroll()`? | Use When |
| :--- | :--- | :--- | :---: | :--- |
| **`ui.Scope(c, fn)`** | Always re-runs `fn` with fresh parent props/closures | Rebuilds **only `fn`** | No | Inline reactive isolation boundary; safe with capturing closures and local props. |
| **`ui.Memo[P](c, props, fn)`** | **Skips `fn` in O(1)** if `props == prevProps` and inner reactive reads are clean | Rebuilds **only `fn`** | No | Prop/model-keyed memoized subtree. Pass a **named function** for 0 closure allocs. |
| **`ui.For[T, K](c, items, keyFn, fn, opts...)`** | Auto-diffs comparable `T` (`item != prevItem`, 0 allocs); preserves surviving keyed scopes | Rebuilds **only affected row** | **Yes** (`UniformExtent` O(1) or Fenwick O(log N)) | Slice-driven lists with inserts, deletes, reorders, or per-item state/focus/FLIP. |
| **`ui.ForN(c, count, fn, opts...)`** | Rebuilds visible window unless row bodies use `Memo`/`State` | Rebuilds **only affected row** | **Yes** (O(visible) memory for 1M+ rows) | Index-addressed virtual tables, log viewers, cursor/DB-backed datasets without slicing. |

### Async & Scheduling Chooser

| Primitive | Backing Mechanism | Cancellation / Cleanup | Best For |
| :--- | :--- | :--- | :--- |
| **`ui.UseAsync[K, T]`** | `ui.Task` + atomic snapshot + monotonic sequence guard | Cancels on key change, `Reload()`, `fn == nil`, unmount, `Detach` | Request/response fetches with loading/error states, `Debounce`, and `KeepPreviousData`. |
| **`ui.Task[K]`** | Scope-bound goroutine inheriting `RootOpts.Context` | Cancels `ctx` non-blocking on key change, unmount, or `Detach` | Streaming subscriptions, multi-step jobs, action-triggered saves (keyed by incrementing `reqID`). |
| **`c.WakeAfter(delay)`** | Single per-root min-heap (integrated with `uitest` virtual clock) | Auto-disarmed when scope stops calling it or unmounts | Conditional-safe debounces, countdowns, toast expiry, periodic ticks (no positional hook slot!). |
| **`c.RequestFrame()`** | Next-frame dirty wake on active scope (or root via `r.RequestFrame()`) | Single-shot next frame | Manual next-frame step when interfacing with external frame sources. |

### Build-Pass Ownership & Lifetime Contract

```lineform
@title "Build-Pass Ownership & Lifetime Contract"

col gap=1.8 align=stretch {
  persist: record "Cross-Frame & Goroutine-Safe (Retained / Value)" {
    vals: "Size · literal Color · Edge · Specs" color=green badge="VALUE"
    state: "*State[T] (Peek / Set / Update / Touch)" color=green badge="SYNC"
    refs: "*Ref (Focus / Blur / Scroll / Draw)" color=cyan badge="AUTO-POST"
    hooks: "ui.Use[T] · *ScrollState · Resources" color=blue badge="LIFO"
  }
  scratch: record "UI Thread Only (Build / Draw Scratch Arena)" accent {
    ephem: "*Ctx · Node · Channel · *Canvas" color=yellow badge="SCRATCH"
    reads: "State.Get(c) · EnvKey.Get(c) · Ref.IsFocused(c)" color=yellow badge="SUBSCRIBES"
    ui_only: "Ref.Bounds() · ContentBounds() · SyncTextInput()" color=red badge="UI THREAD"
  }
}

persist.vals#e --> scratch.ephem#e "copy"
persist.state#w -> scratch.reads#w "Set wakes" style=signal accent
persist#s -> scratch#n "Root.Post / Ref" style=dashed
```

## `ui.Root`, `RootOpts`, `*ui.Ctx` & `Resources`

### `RootOpts` & `ui.New`

```go [ui_root_opts.go]
type NodeID uint32  // Arena slot handle; 0 is invalid
type NodeKey uint64 // Hierarchical FNV key within parent scope

type RootOpts struct {
	ReducedMotion     *bool           // Non-nil overrides OS ReduceMotion preference
	RespectTextScale  *bool           // Nil or true honors OS accessibility text scaling
	CornerStyle       CornerStyle     // Default for CornerAuto (zero defaults to CornerContinuous)
	Context           context.Context // Base context inherited by all ui.Task / UseAsync goroutines
	DisableTasks      bool            // Suppresses goroutine spawning (deterministic snapshot tests)
	DisableDevControl bool            // Disables dev probe hooks (auto-set on child flyouts)
}

func New(root func(*Ctx), opts ...RootOpts) *Root
```

::param-field
+++
name = "ReducedMotion / RespectTextScale"
type = "*bool / *bool"
default = "nil / nil (true)"
lang = "go"
+++
`ReducedMotion` overrides the OS reduced-motion setting when non-nil. `RespectTextScale` honors OS accessibility text scaling when `nil` or `true`.
::

::param-field
+++
name = "CornerStyle"
type = "ui.CornerStyle"
default = "ui.CornerAuto (→ ui.CornerContinuous)"
lang = "go"
+++
Root-wide default corner continuity resolved whenever a node leaves `CornerStyle` at `CornerAuto` (`CornerContinuous` G2 superellipse squircles, `CornerCircular`, or `CornerBevel`). Honored by backgrounds, borders, shadows, and `ClipRounded`.
::

::param-field
+++
name = "Context / DisableTasks / DisableDevControl"
type = "context.Context / bool / bool"
default = "context.Background() / false / false"
lang = "go"
+++
`Context` parents all `ui.Task`/`UseAsync` contexts. `DisableTasks` prevents task goroutines from spawning. `DisableDevControl` turns off live `etch ctl` probe registration.
::

### `*ui.Root` Methods (29 Methods)

| Category | Method | Thread Safety | Behavior |
| :--- | :--- | :---: | :--- |
| **Lifecycle & Loop** | `Content() etch.Content` | :badge[Goroutine-safe]{variant="tip"} | Returns opaque attachment for `etch.WindowOptions.Content` / `FlyoutOptions.Content`. |
| | `Detach()` | :badge[UI thread only]{variant="warning"} | Unmounts all scopes, runs `ui.Use` disposers in **LIFO** order, stops timers, cancels `ui.Task` contexts (non-blocking), releases L1 channels and cached shader assets. Auto-called on window destroy. |
| | `Post(fn func())` | :badge[Goroutine-safe]{variant="tip"} | Queues `fn` on the root's UI thread and wakes the surface with **zero root rebuild**. |
| | `RequestFrame()` | :badge[Goroutine-safe]{variant="tip"} | Schedules root rebuild on next frame. |
| | `Now() time.Duration` | :badge[Goroutine-safe]{variant="tip"} | Monotonic root clock (uses virtual clock in `uitest`). |
| **Tasks & Diagnostics** | `ActiveTasks() int` | :badge[Goroutine-safe]{variant="tip"} | Count of currently running `ui.Task` and `ui.UseAsync` goroutines. |
| | `WaitTasks(ctx context.Context) error` | :badge[Goroutine-safe]{variant="tip"} | Blocks until all active tasks exit or `ctx` cancels. |
| | `Dev() DevRoot` | :badge[UI thread only]{variant="warning"} | Zero-alloc diagnostics/inspector handle. See [Diagnostics Reference](/reference/tooling/diagnostics). |
| **Focus, IME, DnD & A11y** | `WindowFocused() bool` | :badge[UI thread only]{variant="warning"} | Reports whether host surface holds window focus. |
| | `Blur()` | :badge[UI thread only]{variant="warning"} | Clears focused node. |
| | `FocusedKey() (NodeKey, bool)` | :badge[UI thread only]{variant="warning"} | Returns hierarchical `NodeKey` of focused node. |
| | `FocusTakesText() bool` | :badge[UI thread only]{variant="warning"} | Reports whether focused node accepts text input (`Node.TextInput`). |
| | `SyncTextInput()` | :badge[UI thread only]{variant="warning"} | Pushes updated IME selection/caret bounds to OS after programmatic editor edits. |
| | `ActiveDrag() (DragState, bool)` | :badge[UI thread only]{variant="warning"} | Active internal or native drag state. |
| | `Announce(msg string)` / `Alert(msg string)` | :badge[UI thread only]{variant="warning"} | Polite / assertive screen-reader live announcements (no-op if `!AccessibilityOn`). |
| **Flyouts** | `OpenFlyout(spec FlyoutSpec, root func(*Ctx)) *Flyout` | :badge[UI thread only]{variant="warning"} | Opens child OS flyout sharing text, GPU resources, and active `Provide` context (`nil` if headless/unsupported). |
| **GPU Resources** | `UploadImage`, `UploadImageBytes`, `UpdateImage`, `UpdateImageBytes`, `DeleteImage`, `RegisterMaterial`, `UpdateMaterial`, `DeleteMaterial`, `RegisterTexture`, `UpdateTexture`, `DeleteTexture`, `UseShader` | :badge[Goroutine-safe]{variant="tip"} | Manage images, external textures, and custom shader materials scoped to this root (mirrors `ui.Resources`). See [Graphics Reference](/reference/graphics). |

### `*ui.Ctx` Methods (22 Methods — Build Pass Only)

Never store `*ui.Ctx` across frames or capture it in goroutines. Methods marked **Subscribes** automatically subscribe the active `Scope`/`Memo`/`For` item scope.

| Method | Subscribes? | Behavior |
| :--- | :---: | :--- |
| `Env() Env` | **Yes** | Reactive OS/window environment snapshot (dark mode, RTL, scale, active/focused, vibrancy, titlebar, a11y). |
| `Scale() float32` | **Yes** | Display DPI scale factor. |
| `Viewport() geom.RectF` | **Yes** | Surface viewport rectangle in DIPs. |
| `TextScale() float32` | **Yes** | Effective OS text scale (`1.0` when `RespectTextScale` is `false`). |
| `HighContrast() bool` | **Yes** | Effective OS high-contrast mode flag. |
| `EffectiveDir() Dir` | **Yes** | Resolved `DirLTR`/`DirRTL` from enclosing `Node.Dir` or `Env().RightToLeft`. |
| `Now() time.Duration` | No | Monotonic root clock. |
| `WindowFocused() bool` | No | Whether the host window currently holds focus. |
| `RequestFrame()` | No | Marks active scope dirty for next frame. |
| `WakeAfter(delay time.Duration)` | No (arms scope) | Non-positional, conditional-safe single-shot deadline on the active scope (earliest call in a build wins). |
| `Resources() Resources` | No | Returns goroutine-safe `ui.Resources` facade valid across frames and inside `Dispose()` until `Root.Detach()`. |
| `TextSystem() *text.System` | No | Shared `*text.System` owned by this root. |
| `OpenFlyout(spec FlyoutSpec, root func(*Ctx)) *Flyout` | No | Opens child OS flyout sharing GPU, text, and active `Provide` context. |
| `PopupMenu(m *menu.Menu, x, y float64) bool` | No | Presents native OS context menu at surface DIPs `(x, y)`. |
| `CanShowDefinition() bool` / `ShowDefinition(word string, x, y float64, style text.Style) bool` | No | Queries/shows native dictionary Look Up popover (macOS). |
| `Blur()` / `FocusTakesText() bool` / `SyncTextInput()` | No | Focus and OS IME sync helpers mirroring `*Root`. |
| `ActiveDrag() (DragState, bool)` | No | Current active drag state. |
| `Announce(msg string)` / `Alert(msg string)` | No | Polite / assertive assistive announcements. |

## Scopes, Memoization, Keys & Virtualized Lists

```go [ui_scopes_lists.go]
func Scope(c *Ctx, fn func(*Ctx))
func Memo[P comparable](c *Ctx, props P, fn func(*Ctx, P))
func Key[K comparable](c *Ctx, k K, fn func())

type ForVirtualizeMode uint8
const (
	ForVirtualizeAuto   ForVirtualizeMode = iota // Virtualizes in bounded scroll when content > overscan
	ForVirtualizeAlways                          // Forces virtualization whenever container supports windowing
	ForVirtualizeNever                           // Materializes all items eagerly
)

type ForOpts struct {
	EstimatedExtent float32           // Initial DIP extent estimate for variable items (0 probes initial items)
	UniformExtent   float32           // >0: fixed DIP extent per item -> O(1) indexing & O(visible) memory
	Overscan        float32           // Extra DIP prefetch beyond viewport (0 = automatic heuristic)
	Virtualize      ForVirtualizeMode // Default ForVirtualizeAuto
}

func For[T any, K comparable](c *Ctx, items []T, keyFn func(T) K, render func(*Ctx, T), opts ...ForOpts)
func ForN(c *Ctx, count int, render func(*Ctx, int), opts ...ForOpts)
```

### Key Semantics

- **Multi-child `Scope`/`Memo` inheritance:** Inside `Row` or `Col`, a multi-child `Scope`/`Memo` inherits the parent's direction, gap, and cross-alignment while keeping its retained GPU segment. Inside `Box`/`ZStack`, children stack at `(0, 0)`. `Scope` does **not** flatten into `Wrap`, `Grid`, or cross-boundary `AlignSpaceBetween`.
- **Scope-local relayout:** When only inner scopes rebuild and their outer `(w, h)` matches the cached rect, Etch updates only those subtrees without walking the full tree.
- **`Key[K]`:** Mixes `k` into the active 64-bit FNV build path hash and resets child, `Use`, and motion ordinals inside `fn`.
- **`For` comparable auto-diff:** When `T` is comparable (for example, a value struct), `For` checks `item != prevItem` with zero steady-state allocations. Pointer elements (`*Item`) compare by pointer address — mutate through `State[T]` inside `render` or pass value structs.
- **`ForN` scaling:** Shares the exact same Fenwick / uniform-extent engine as `For` without allocating a slice. Supply `UniformExtent > 0` for O(1) 1M+-row windowing; wrap individual row bodies in `ui.Memo` or `State` if rows should skip parent rebuilds.

## Reactive `State[T]`, `Use[T]` & Structural Disposers

### `State[T]`

`State[T]` is **zero-value embeddable** (embed directly as `Count ui.State[int]` in a struct, allocate externally with `NewState`, or retain locally with `UseState`).

```go [ui_state.go]
type State[T any] struct { /* unexported */ }

func NewState[T any](initial T) *State[T]
func UseState[T any](c *Ctx, initial T) *State[T]

func (s *State[T]) Get(c *Ctx) T        // UI-thread build pass only; subscribes active scope
func (s *State[T]) Peek() T             // Goroutine-safe; non-subscribing
func (s *State[T]) Set(v T)             // Goroutine-safe; equality no-op when unchanged
func (s *State[T]) Update(fn func(T) T) // Goroutine-safe atomic RMW under lock; equality no-op
func (s *State[T]) Touch()              // Goroutine-safe; bumps generation unconditionally
```

::param-field
+++
name = "State.Update"
type = "func(fn func(T) T)"
lang = "go"
+++
Atomically reads current `T`, computes `next := fn(cur)` **while holding `s`'s mutex**, stores `next`, and wakes subscribed scopes only when `next != cur`. Releases the lock safely (keeping the prior value) if `fn` panics. **Never call `Get`, `Peek`, `Set`, `Update`, or `Touch` on the same `s` inside `fn` (deadlock).**
::

### `Use[T]` & Disposers

```go [ui_use.go]
func Use[T any](c *Ctx, init ...func(*T)) *T
```

- Allocates `*T` once on mount (zero closure allocation when `init` is omitted) and runs optional `init(ptr)` once on mount.
- Automatically binds `*Root` for internal binder types such as `ui.Ref`.
- **Structural teardown (no exported `Disposer` interface required):** On slot removal, scope unmount, or `Root.Detach()`, `ui.Use` inspects `*T` and invokes:
  1. `Dispose()` (`interface{ Dispose() }`) if implemented — takes precedence; else
  2. `Close() error` (`interface{ Close() error }`) if implemented (error ignored).
- Disposers run deterministically in **LIFO (reverse creation) order**.

## Top-Down Environment (`EnvKey` & `Provide`)

```go [ui_env_key.go]
type EnvKey[T any] struct { /* unexported */ }
func NewEnvKey[T any](fallback T) EnvKey[T]
func (k EnvKey[T]) Get(c *Ctx) T
func Provide[T any](c *Ctx, key EnvKey[T], val T, body func())

// Built-in cascading keys & helpers (see /reference/core/styling-and-chrome):
func EnvDisabled() EnvKey[bool]
func EnvFg() EnvKey[Color]
func EnvTextStyle() EnvKey[TextStyle]
func WithDisabled(c *Ctx, disabled bool, body func())
func WithFg(c *Ctx, col Color, body func())
func WithTextStyle(c *Ctx, style TextStyle, body func()) // Merges non-zero fields over inherited EnvTextStyle
```

- When `Provide` runs with a changed comparable `val`, clean descendant `Memo`/`For` scopes that read `key` invalidate automatically.
- For high-fanout global tokens where intermediate `Memo` scopes should never rebuild on change, provide `*ui.State[Tokens]` and have leaves call `TokensEnv.Get(c).Get(c)`.

## Direct Node References (`*ui.Ref`)

`ui.Ref` is zero-value embeddable (`Input ui.Ref`), allocatable (`&ui.Ref{}`), or inline-retained (`ui.Use[ui.Ref](c)`). Attach with `h.Ref(r)`.

| Method | Thread Safety | Behavior |
| :--- | :---: | :--- |
| `Focus(opts ...FocusOpts)` | :badge[Goroutine-safe]{variant="tip"} | Moves keyboard focus (`FocusVisible = true` unless `FocusOpts{Quiet: true}`; scrolls into view unless `PreventScroll: true`). Queues same-frame post-layout transition if called during build. |
| `Blur()` | :badge[Goroutine-safe]{variant="tip"} | Clears focus if `r`'s node is currently focused. |
| `ScrollIntoView(opts ...ScrollIntoOpts)` | :badge[Goroutine-safe]{variant="tip"} | Reveals node through ancestor `.Scroll()` containers. |
| `RequestDraw()` | :badge[Goroutine-safe]{variant="tip"} | Triggers a zero-rebuild, zero-layout re-record of the node's `Draw`/`DrawOver` canvas. |
| `IsFocused(c *Ctx) bool` | Build (`c != nil`) / UI (`c == nil`) | O(1) targeted focus subscription when `c != nil` (wakes only losing/gaining scopes); non-subscribing when `c == nil`. |
| `IsFocusVisible(c *Ctx) bool` | Build (`c != nil`) / UI (`c == nil`) | O(1) targeted subscription for keyboard focus-ring visibility. |
| `FocusWithin(c *Ctx) bool` | Build (`c != nil`) / UI (`c == nil`) | Reports whether `r`'s node, a descendant, or a `Portal` anchored via `PortalOpts.AnchorRef` holds focus. |
| `Bounds() (geom.RectF, bool)` | :badge[UI thread only]{variant="warning"} | Live surface DIPs (incorporating ancestor scroll offsets and transforms; may realize deferred virtualized ancestors). |
| `ContentBounds() (geom.RectF, bool)` | :badge[UI thread only]{variant="warning"} | Live content box in surface DIPs (inset by padding/inward borders, resolving RTL logical padding, scroll, and transforms). |
| `Key() NodeKey` | :badge[UI thread only]{variant="warning"} | Hierarchical `NodeKey` of bound node (`0` if unmounted). |

## Async Work (`Task`, `UseAsync`), `WakeAfter` & `Textf`

```go [ui_async_textf.go]
func Task[K comparable](c *Ctx, key K, fn func(ctx context.Context))

type AsyncOpts struct {
	Debounce         time.Duration // Delays fn after key change or Reload; <= 0 means immediate
	KeepPreviousData bool          // Keeps prior Data & Ready while loading or on error
}

type AsyncResult[T any] struct {
	Data    T
	Err     error
	Loading bool
	Ready   bool
	Reload  func() // Goroutine-safe; cancels in-flight work and re-runs fn for current key
}

func UseAsync[K comparable, T any](
	c *Ctx,
	key K,
	fn func(ctx context.Context) (T, error),
	opts ...AsyncOpts,
) AsyncResult[T]

func Textf(c *Ctx, format string, args ...any) Node
```

- **`UseAsync` with `fn == nil`:** Cancels any in-flight work for that slot without spawning a goroutine (ideal for gating empty queries).
- **`Textf`:** Formats via `fmt.Sprintf(format, args...)` and delegates to `ui.Text`, inheriting `EnvTextStyle`/`EnvFg` and reusing retained text layout when the formatted output is unchanged. It does **not** implicitly unwrap `State` or `Channel` — call `s.Get(c)` inside a narrow `ui.Scope`, or use `control.ObservedText` ([Kit Control](/reference/kit/control)) for live L1 `Channel` text.

## Arena & Thread-Safety Internals (Agent Accuracy Notes)

- **`ui.Node` is 16 bytes** (`c *Ctx`, `id NodeID`, `gen uint32`); it holds `*Ctx` (so `Node` is **not** GC-pointer-free). What IS 100% Go-pointer-free are the 5 dense 256-slot SoA slabs (`headers`, `styles`, `boxes`, `visuals`, `caches`) and value types `Size` (8 B), `Channel` (12 B), `Color` (20 B), `Track` (12 B), and `Material` (268 B).
- **26 sparse facet maps** (tracked by `SparseMask` for O(facets) unmount cleanup): `borders`, `shadows`, `brushes`, `transforms`, `colorBinds`, `hoverChannels`, `filters`, `grids`, `customs`, `draws`, `images`, `svgs`, `scrolls`, `stickies`, `accesses`, `accessProviders`, `testIDs`, `accessRels`, `portals`, `anchors`, `textInputs`, `dragSources`, `dropTargets`, `onLayouts`, `anims`, `materials` (plus `zOrderParents`). There is **no** `unmounts` sparse map — unmount cleanup lives in `scopeSlot.uses[].dispose`.
- **Expression pools:** Reactive `Color` expressions (`ui.Mix`) live in a root-wide deduplicated generational pool (`colorExprSlotBits = 20`, up to **1,048,575 slots**); `Channel` expressions grow dynamically indexed by `rt.ChannelID.Slot()`.

## Invariants & Anti-Patterns

::callout
+++
type = "warning"
title = "Critical reactivity, hook, and concurrency hazards"
+++
1. **Follow the One Call-Signature Rule:** Any method taking `c *ui.Ctx` is build-pass only (UI thread). Never call `State.Get(c)` inside `OnClick`, `OnKeyDown`, or `ui.Task` — use `Peek()` or `Update(fn)`.
2. **Never re-enter `s` inside `s.Update(fn)`:** `Update` holds `s`'s mutex across `fn`. Calling `Get`, `Peek`, `Set`, `Update`, or `Touch` on the same `s` deadlocks.
3. **Never mutate slices/maps in place before `State.Set`:** Clone slices/maps before `Set`, or mutate under your own lock and call `State.Touch()`.
4. **Never store scratch values across frames:** `*ui.Ctx`, `ui.Node`, `ui.Channel`, reactive `ui.Color`, and `*ui.Canvas` are valid only during the synchronous build/draw pass. Persist `*ui.State[T]`, `*ui.Ref`, `*ui.ScrollState`, or `ui.Resources`.
5. **Keep positional hooks stable:** `Use`, `UseState`, `Task`, and `UseAsync` key by `(ui.Key path, ordinal)`. Embed widget state in one top-level `ui.Use[stateStruct](c)` or wrap conditional hook branches in `ui.Key(c, "branch", ...)`. (`c.WakeAfter` is non-positional and always conditional-safe.)
6. **Never call `ui.NewState` or spawn raw `go func()` inside a builder:** Both run on every rebuild (wiping state or leaking goroutines). Use `Use`/`UseState` and `Task`/`UseAsync`.
7. **Never capture changing parent locals in `ui.Memo`:** `Memo` skips `fn` whenever `props == prevProps`; any captured local outside `props` goes silently stale. Pass a named function and explicit comparable `props`.
8. **Never key `ui.For` by slice index:** Inserting or deleting at index 0 shifts every row's identity, corrupting focus, `Use`, and FLIP animations.
9. **Avoid high-frequency reads in large scopes:** Calling `State.Get(c)` or `ch.Observe(c)` in root or a `> 20`-node animated scope triggers `l2_anim_heavy_scope` / `frequent_root_rebuild`.
::

## Debugging & Verification Hooks

- **Runtime `DevWarning` codes:** `duplicate_ref`, `duplicate_use_key`, `hook_type_mismatch`, `duplicate_key`, `l2_anim_heavy_scope`, `frequent_root_rebuild`. Full trigger thresholds and fixes live in [Diagnostics Reference](/reference/tooling/diagnostics).
- **Live `etch ctl` probes:** `go tool etch ctl scopes`, `go tool etch ctl warnings`, `go tool etch ctl callsites on`, `go tool etch ctl status`. See [CTL Reference](/reference/tooling/ctl).
- **Headless `uitest` hooks:** `tv.WaitTasks(timeout)`, `tv.Advance(d)` / `tv.StepFrame(dt)` (drives `c.WakeAfter` deterministically), `tv.AssertNoDevWarnings()`, `tv.AssertAuditRebuildParity()`. See [UITest Reference](/reference/tooling/uitest).

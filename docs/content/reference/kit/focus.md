+++
title = "kit/focus Reference"
nav_title = "kit/focus"
description = "Exhaustive API reference for ekesti.dev/etch/kit/focus: RovingController (SetActive vs FocusItem & quiet focus, BeginVirtual), SelectionModel[T], Typeahead, DismissReason, and HoverDelayGroup."
+++

# `kit/focus`

`import "ekesti.dev/etch/kit/focus"` · :badge[L3]{variant="accent"} :badge[Headless]{variant="tip"} :badge[WAI-ARIA]{variant="info"} :badge[UI thread only]{variant="warning"}

Shared WAI-ARIA focus management, reactive selection, buffered typeahead, dismiss reason, and virtual-clock hover-delay primitives used across all other `kit/*` packages and available for authoring custom accessible widgets.

## When to Choose Each Primitive

| Need | Primitive | Key Design Trait |
| :--- | :--- | :--- |
| Single `TabIndex(0)` across a horizontal/vertical group of items | `RovingController` (`Begin`) | Dense ref registration + RTL-aware Arrow/:kbd[Home]/:kbd[End]/:kbd[PageUp]/:kbd[PageDown] |
| Virtualized `O(1)`-memory roving navigation over 10k+ items | `RovingController` (`BeginVirtual`) | No `O(N)` item slice; pairs with `ui.ForN` + bounded `refMountSlot` |
| Single, multi, or Shift-range selection with zero-alloc membership | `SelectionModel[T]` | Comparable value key or `ItemKey` string key; `O(1)` dense `int` range fast path |
| Printable-character prefix jump & repeated-letter cycling | `Typeahead` | Deterministic event-timestamp buffer (`500ms` default reset) |
| Unified overlay dismissal cause & veto protocol | `DismissReason` | Type alias for `ui.DismissReason` (`Programmatic`, `Escape`, `Outside`, `Selection`, `Blur`) |
| Shared tooltip warmup & instant sibling handoff | `HoverDelayGroup` | Virtual-clock timestamps (`400ms` open / `300ms` `SkipDelay`), zero goroutines |

## Core Contracts & Mechanics

### `RovingController`: `SetActive` vs `FocusItem` & Quiet Focus

Choosing between `SetActive`, `FocusItem(idx)`, and `FocusItem(idx, ui.FocusOpts{Quiet: true, ...})` is the central focus-visibility invariant across `kit/*`:

| Call | Updates `ActiveIndex` / `TabIndex(0)`? | Moves Focus? | Sets `FocusVisible`? | Use When |
| :--- | :---: | :---: | :---: | :--- |
| `r.SetActive(i)` | Yes | **No** | Unchanged | Pointer click on a normally focusable item (Etch's pointer hit-test already focuses quietly) OR pointer click on a `.PreserveFocus()` item (keeps focus in editor while updating roving target) OR syncing external state changes. |
| `r.FocusItem(i)` | Yes | Yes (if enabled & non-virtual) | **`true`** | Keyboard navigation (`HandleKey`: Arrow/:kbd[Home]/:kbd[End]/:kbd[PageUp]/:kbd[PageDown]), typeahead jumps, and assistive-technology `AccessPress`. |
| `r.FocusItem(i, ui.FocusOpts{Quiet: true, PreventScroll: true})` | Yes | Yes | **`false`** | Pointer-driven imperative focus transfers or hover-switching (e.g. `MenuBar` hover-switch, `Select` click restore) that must NOT flash a keyboard focus ring or jump scroll position. |

- **`Begin` vs `BeginVirtual`:**
  - Call `r.Begin(len(items))` at the top of each build pass for dense groups, then `r.Register(i, itemRef, disabled)` for each item.
  - Call `r.BeginVirtual(count, isDisabled)` for virtualized lists (`Listbox`, `Select`, `TreeView`); `RefAt(i)` returns `nil`, `Move` / `FirstEnabled` / `LastEnabled` / `HandleKey` run in `O(1)` memory, and `FocusItem` updates `ActiveIndex` while the caller scrolls and focuses the mounted row ref once realized.
- **`TabIndex(c, i)`:** Returns `0` for the active enabled index (falling back to `FirstEnabled()` if active became disabled or out of range) and `-1` for all other items. Pass `c` to subscribe the current `ui.Scope` to active-index changes, or `nil` for a non-subscribing read.
- **`HandleKey(c, cur, ev)`:** Handles Arrow keys matching `RovingOpts.Orientation` (honoring `RTL: true` by reversing :kbd[←]/:kbd[→]), :kbd[Home], :kbd[End], and :kbd[PageUp]/:kbd[PageDown] (default `PageStep: 5`). Stops event propagation when focus moves.

::param-field
+++
name = "RovingOpts"
type = "struct { Orientation Orientation; Loop bool; RTL bool; PageStep int }"
lang = "go"
default = "Orientation: Horizontal, Loop: false, RTL: false, PageStep: 5"
+++
Call `r.SetOpts(opts)` each build pass to update orientation, looping, or RTL dynamically without losing the active index or registrations.
::

### `SelectionModel[T]`

- **Identity & zero-alloc checks:** Comparable `T` is keyed by value (decided once at construction, never per item); non-comparable `T` **must** use `NewKeyedSelectionModel` / `UseKeyedSelectionModel` or call `SetKey(fn)` before the first mutation (otherwise panics with a descriptive message). `IsSelected(item)` never allocates.
- **Re-keying safety:** `SetKey` only re-keys existing selections when switching between value-keyed and function-keyed modes, so passing an equivalent closure each frame is cheap.
- **`HandleClick(ordered, target, mods, disabled)`:** Applies standard desktop pointer rules — :kbd[Shift] invokes `SelectFromAnchor`, :kbd[⌘]/:kbd[Ctrl] (`ModPrimary`) invokes `Toggle`, plain click invokes `Select` (skipping disabled items).
- **`O(1)` dense integer range fast path:** On a `*SelectionModel[int]` without a custom key, `SelectRange(nil, from, to)` represents the inclusive integer range `[from, to]` in `O(1)` memory for million-row virtual lists.
- **Reactivity:** Call `m.Version(c)` inside a narrow `ui.Scope` to subscribe to selection mutations without cloning `Items()`.

### `Typeahead`

- Accumulates printable runes into a prefix buffer (`ResetDelay` defaults to `500ms` when `<= 0`).
- **Repeated-character cycling:** Pressing the same character repeatedly (e.g. `s`, `s`, `s`) cycles through all enabled items starting with that character rather than searching for `"sss"`.
- **`MatchKey` vs `MatchText`:** `MatchKey` extracts printable characters from `*ui.InputEvent` (automatically ignoring :kbd[Ctrl]/:kbd[Alt]/:kbd[Super] shortcuts) and uses the event's virtual timestamp so headless `uitest` runs are 100% deterministic.

### `DismissReason`

- Type alias `type DismissReason = ui.DismissReason` re-exporting all 5 constants (`DismissProgrammatic`, `DismissEscape`, `DismissOutside`, `DismissSelection`, `DismissBlur`) so `kit/collection`, `kit/control`, `kit/overlay`, and `ui` share one unified dismiss-reason type with zero casts.

### `HoverDelayGroup`

- Coordinates hover warmup/cooldown across sibling triggers (such as toolbar tooltips via `overlay.ProvideTooltipGroup`) using **virtual-clock timestamps only** (zero goroutines, zero `time.Timer` allocations).
- Defaults: `OpenDelay: 400ms`, `CloseDelay: 0ms`, `SkipDelay: 300ms`.
- While any member is active OR within `SkipDelay` after `Deactivate(id, now)`, `IsWarm(now)` returns `true` and `EffectiveOpenDelay(now)` returns `0` for instant tooltip handoff.
- `ActiveID(c)` subscribes the caller's scope (when `c != nil`) so previously open siblings close immediately when `Activate(newID)` claims the group.

::param-field
+++
name = "HoverDelayOpts"
type = "struct { OpenDelay, CloseDelay, SkipDelay time.Duration }"
lang = "go"
default = "OpenDelay: 400ms, CloseDelay: 0ms, SkipDelay: 300ms"
+++
Passed to `NewHoverDelayGroup`, `UseHoverDelayGroup`, or `overlay.ProvideTooltipGroup`.
::

## Exhaustive API Surface

```go [kit_focus.go]
package focus // import "ekesti.dev/etch/kit/focus"

// DismissReason Alias & Constants
type DismissReason = ui.DismissReason
const (
	DismissProgrammatic = ui.DismissProgrammatic
	DismissEscape       = ui.DismissEscape
	DismissOutside      = ui.DismissOutside
	DismissSelection    = ui.DismissSelection
	DismissBlur         = ui.DismissBlur
)

// Enums
type Orientation uint8
const (
	Horizontal Orientation = iota
	Vertical
	Both
)

type SelectionMode uint8
const (
	SelectionSingle SelectionMode = iota
	SelectionMultiple
	SelectionNone
)

// RovingController
type RovingOpts struct {
	Orientation Orientation
	Loop        bool
	RTL         bool
	PageStep    int
}

type RovingController struct { /* unexported */ }
func NewRovingController(opts RovingOpts, activeIndex ...int) *RovingController
func UseRovingController(c *ui.Ctx, opts RovingOpts, activeIndex ...int) *RovingController
func (r *RovingController) Begin(count int)
func (r *RovingController) BeginVirtual(count int, isDisabled func(int) bool)
func (r *RovingController) Register(i int, ref *ui.Ref, disabled bool)
func (r *RovingController) SetOpts(opts RovingOpts)
func (r *RovingController) Count() int
func (r *RovingController) RefAt(i int) *ui.Ref
func (r *RovingController) ActiveIndex() int
func (r *RovingController) TrackActive(c *ui.Ctx) int
func (r *RovingController) SetActive(i int)
func (r *RovingController) FocusItem(i int, opts ...ui.FocusOpts) bool
func (r *RovingController) TabIndex(c *ui.Ctx, i int) int
func (r *RovingController) FirstEnabled() (int, bool)
func (r *RovingController) LastEnabled() (int, bool)
func (r *RovingController) Move(cur, step int) (int, bool)
func (r *RovingController) HandleKey(c *ui.Ctx, cur int, ev *ui.InputEvent) (int, bool)

// SelectionModel[T]
type SelectionModel[T any] struct { /* unexported */ }
func NewSelectionModel[T any](mode SelectionMode, initial ...T) *SelectionModel[T]
func UseSelectionModel[T any](c *ui.Ctx, mode SelectionMode, initial ...T) *SelectionModel[T]
func NewKeyedSelectionModel[T any](mode SelectionMode, key func(T) string, initial ...T) *SelectionModel[T]
func UseKeyedSelectionModel[T any](c *ui.Ctx, mode SelectionMode, key func(T) string, initial ...T) *SelectionModel[T]
func (m *SelectionModel[T]) Mode() SelectionMode
func (m *SelectionModel[T]) SetMode(mode SelectionMode)
func (m *SelectionModel[T]) HasKey() bool
func (m *SelectionModel[T]) SetKey(key func(T) string)
func (m *SelectionModel[T]) SetOnChange(fn func([]T))
func (m *SelectionModel[T]) Version(c *ui.Ctx) uint64
func (m *SelectionModel[T]) Count() int
func (m *SelectionModel[T]) Items() []T
func (m *SelectionModel[T]) First() (T, bool)
func (m *SelectionModel[T]) IsSelected(item T) bool
func (m *SelectionModel[T]) Select(item T)
func (m *SelectionModel[T]) Deselect(item T)
func (m *SelectionModel[T]) Toggle(item T)
func (m *SelectionModel[T]) SetSelected(items ...T)
func (m *SelectionModel[T]) Clear()
func (m *SelectionModel[T]) SelectAll(ordered []T, disabled func(T) bool)
func (m *SelectionModel[T]) SelectFromAnchor(ordered []T, target T, disabled func(T) bool)
func (m *SelectionModel[T]) SelectRange(ordered []T, from, to T) bool
func (m *SelectionModel[T]) HandleClick(ordered []T, target T, mods input.Modifiers, disabled func(T) bool) bool

// Typeahead
type Typeahead struct {
	ResetDelay time.Duration
	// unexported fields
}
func (t *Typeahead) Clear()
func (t *Typeahead) MatchKey(ev *ui.InputEvent, count, start int, label func(i int) string, disabled func(i int) bool) (int, bool)
func (t *Typeahead) MatchText(s string, now time.Duration, count, start int, label func(i int) string, disabled func(i int) bool) (int, bool)

// HoverDelayGroup
type HoverDelayOpts struct {
	OpenDelay  time.Duration // default 400ms
	CloseDelay time.Duration // default 0ms
	SkipDelay  time.Duration // default 300ms
}

type HoverDelayGroup struct { /* unexported */ }
func NewHoverDelayGroup(opts ...HoverDelayOpts) *HoverDelayGroup
func UseHoverDelayGroup(c *ui.Ctx, opts ...HoverDelayOpts) *HoverDelayGroup
func (g *HoverDelayGroup) AllocID() uint64
func (g *HoverDelayGroup) Activate(id uint64)
func (g *HoverDelayGroup) Deactivate(id uint64, now time.Duration)
func (g *HoverDelayGroup) ActiveID(c *ui.Ctx) uint64
func (g *HoverDelayGroup) OpenDelay() time.Duration
func (g *HoverDelayGroup) CloseDelay() time.Duration
func (g *HoverDelayGroup) EffectiveOpenDelay(now time.Duration) time.Duration
func (g *HoverDelayGroup) IsWarm(now time.Duration) bool
```

## Invariants & Anti-Patterns

- **Never call `FocusItem(idx)` without `Quiet: true` inside a pointer `OnClick` handler.** Bare `FocusItem(idx)` sets `FocusVisible = true` and flashes a keyboard focus ring on mouse clicks; call `SetActive(idx)` (for normal or `.PreserveFocus()` items) or `FocusItem(idx, ui.FocusOpts{Quiet: true, PreventScroll: true})`.
- **Never allocate `NewRovingController` / `NewSelectionModel` / `NewHoverDelayGroup` bare inside a build function.** Retain controllers with `UseRovingController`, `UseSelectionModel`, `UseKeyedSelectionModel`, or `UseHoverDelayGroup` (or store on a long-lived model struct), otherwise active index, range anchors, and warmup timers reset on every rebuild.
- **Always call `Begin` or `BeginVirtual` before `Register` each build pass.** Skipping `Begin` leaves stale item counts and disabled flags when items are added or removed.
- **Never rely on `RefAt(i)` after `BeginVirtual`.** Virtual mode intentionally omits the `O(N)` ref slice and always returns `nil`.
- **Never construct `SelectionModel[T]` for a non-comparable `T` without installing a key.** Use `NewKeyedSelectionModel` / `UseKeyedSelectionModel` or call `SetKey` before the first `Select`/`IsSelected` call.

## Debugging & Verification Hooks

- **`uitest` ([`/reference/tooling/uitest`](/reference/tooling/uitest)):**
  - Drive `Typeahead` and `HoverDelayGroup` deterministically using explicit `uitest.Event{Timestamp: ...}` and `tv.StepFrame(...)` — neither primitive uses `time.Now()`.
  - Verify roving `TabIndex` invariants by asserting only one item in a group receives focus via `tv.Tab(false)` and arrowing advances `tv.FocusedNode()` while skipping disabled entries.
  - Assert `FocusVisible` behavior via `ref.IsFocusVisible(nil)` after pointer clicks vs keyboard navigation.
- **`etch ctl` ([`/reference/tooling/ctl`](/reference/tooling/ctl)):** Run `go tool etch ctl --json chain 'focus' 'tree' 'warnings'` to inspect the live focused node key, focus visibility, and `TabIndex` distribution across roving widgets.

Related: [Overlays & Focus Guide](/guides/kit/overlays-and-focus) · [Core Input, Focus & Access](/reference/core/input-focus-and-access) · [`kit/nav`](/reference/kit/nav) · [`kit/collection`](/reference/kit/collection) · [`kit/overlay`](/reference/kit/overlay).

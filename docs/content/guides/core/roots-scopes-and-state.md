+++
title = "Roots, Scopes, and State"
nav_title = "Roots, Scopes, and State"
description = "Understand ui.Root's retained arena, fine-grained ui.Scope and ui.Memo invalidation, zero-value embeddable State/Ref/ScrollState, ui.Use[T], keyed virtualized ui.For/ui.ForN, top-down environment cascade, targeted O(1) focus reads, ui.Task, c.WakeAfter, and thread-safety rules."
+++

# Roots, Scopes, and State

Package `ui` (`ekesti.dev/etch/ui`) :badge[L2]{variant="info"} is Etch's retained-arena UI layer. Builders are plain Go functions taking `*ui.Ctx`; `ui.Root` maintains persistent nodes, scopes, layout caches, and GPU segments, rebuilding only affected scopes while delegating 60–120 Hz physics, hover/press/focus transitions, and scroll inertia directly to L1 `ChannelBank`.

## Two-Tier Execution Architecture and The One Signature Rule

`ui.Root` stores live nodes in **256-slot paged parallel slabs** (SoA) with generation-tagged `NodeID`s:

- **Dense slabs:** `headers`, `styles`, `boxes`, `visuals`, `caches` (measure cache).
- **Pooled tables:** `textPool` and `interactPool` (free-list recycled).
- **Sparse facet maps:** `borders`, `shadows`, `brushes`, `transforms`, `scrolls`, `portals`, `materials`, `accesses`, `unmount` — tracked by `SparseMask` for O(facets) unmount cleanup.

Everything runs across **two clean execution tiers**:

1. **L2 Reactive Scopes (`State[T]` + `Scope` / `Memo` / `For` / `ForN`):** All data, text, color, layout, and structural updates. Dirty scopes reconcile and emit retained GPU segments, reusing clean subtrees untouched.
2. **L1 `ChannelBank` (`Node.Animate`, `Node.Interactive`, `ui.Presence`, `Node.Bind`):** All 60–120 Hz springs, implicit visual/FLIP property transitions, hover/press/focus leases, scroll inertia, and continuous GPU curves—zero L2 Go rebuilds and zero idle channels.

```lineform
@title "Two-Tier Execution: L2 Reactive Scopes & L1 ChannelBank"

row gap=3 align=center {
  col gap=2 align=stretch {
    l2: group "L2 Reactive Scopes (Go Build)" {
      row gap=2 align=center {
        set: box "State.Set(v)" fill=solid detail="Goroutine-safe state mutation"
        scope: box "Dirty Scope" detail="Reconciles only subscribed scopes and lays out changed subtrees"
        seg: cards "Retained Segments" detail="Emits changed GPU segments while reusing clean subtrees"
      }
    }
    l1: group "L1 Compositor & Motion (60–120 Hz)" {
      row gap=2 align=center {
        input: box "Motion & Input" fill=dots detail="Animate, Interactive, Presence, Bind, and Scroll impulses"
        bank: bus "ChannelBank" accent fill=hatch detail="Pointer-free channel bus stepped on vsync with zero L2 Go rebuilds"
      }
    }
  }
  gpu: store "GPUScene" accent fill=solid detail="Commits only dirty draw ranges to L0 render graph"
}

l2.set -> l2.scope "Get(c)" -> l2.seg -> gpu "commit"
l1.input -> l1.bank style=signal
l1.bank -> gpu "patch" style=signal accent

@step "L2 state or structure change" focus=[l2.set, l2.scope, l2.seg, gpu] caption="Only subscribed scopes rebuild and emit updated retained segments; clean subtrees stay untouched."
@step "L1 120 Hz motion & hover" focus=[l1.input, l1.bank, gpu] caption="Springs, FLIP, hover leases, and scroll inertia patch GPUScene in place on vsync with zero L2 Go code."
```

### One Call-Signature Rule Across L2

Every reactive primitive in `package ui` follows one uniform rule:

- **Takes `c *ui.Ctx`** → participates in the synchronous build pass (subscribes the active scope or binds an L1 channel). Examples: `st.Get(c)`, `ref.IsFocused(c)`, `envKey.Get(c)`, `scroll.OffsetY(c)`.
- **Takes no `c *ui.Ctx`** → non-subscribing and goroutine-safe. Examples: `st.Peek()`, `st.Set(v)`, `st.Update(fn)`, `st.Touch()`, `ref.Focus()`, `ref.Blur()`, `ref.ScrollIntoView()`, `ref.RequestDraw()`, `scroll.ScrollTo(x, y)`.

### Constructing a `ui.Root`

```go [root.go]
root := ui.New(func(c *ui.Ctx) {
	AppRoot(c, model)
}, ui.RootOpts{
	Context: appCtx, // Base context inherited by all ui.Task goroutines
})

win, err := etch.NewWindow(etch.WindowOptions{
	Title:   "Notes",
	Width:   1024,
	Height:  720,
	Content: root.Content(),
})
```

#### `ui.RootOpts`

::param-field{name="ReducedMotion" type="*bool" default="nil"}
Overrides OS reduced-motion preference when non-nil.
::
::param-field{name="RespectTextScale" type="*bool" default="true"}
Honors OS accessibility text scaling when `nil` or `true`.
::
::param-field{name="Context" type="context.Context" default="context.Background()"}
Parent context inherited by all `ui.Task` goroutines in this root.
::
::param-field{name="DisableTasks" type="bool" default="false"}
Prevents `ui.Task` from spawning goroutines (deterministic snapshot tests).
::
::param-field{name="DisableDevControl" type="bool" default="false"}
Disables dev inspector hooks (set automatically on child flyouts).
::

#### Key `*ui.Root` and `*ui.Ctx` Lifecycle Methods

- **`r.Content() etch.Content`** — Returns the opaque `etch.Content` attachment for `etch.WindowOptions.Content` or `etch.FlyoutOptions.Content`.
- **`r.Post(fn func())`** — Thread-safe queue to run `fn` on the root's UI thread and wake the surface.
- **`r.Detach()`** — Unmounts the entire tree, runs `ui.Use` disposers in LIFO order, cancels all `ui.Task` contexts, stops all `WakeAfter` deadlines, and releases L1 channels and auto-registered shader assets. Called automatically when the owning [`etch.Window`](./app-and-windows.md) closes.
- **`c.Now() time.Duration`** / **`r.Now() time.Duration`** — Monotonic root clock (uses the virtual clock in headless `uitest` runs).
- **`c.RequestFrame()`** / **`r.RequestFrame()`** — Schedules the current scope (or root) to rebuild on the next frame.
- **`c.Env() ui.Env`** — Current reactive environment snapshot (dark mode, RTL, scale, active/focused state, titlebar insets, vibrancy material state, accessibility flags). Automatically subscribes the active scope (including `Memo` and `For` item scopes).

### Build-Pass Lifetimes Rule

::callout{type="caution" title="Build-pass scratch arena lifetimes"}
`*ui.Ctx`, `ui.Node`, `ui.Channel`, and reactive `ui.Color` values point into **per-frame scratch arenas** valid only during the synchronous build pass. Never store them in structs or goroutines — persist `*ui.State[T]`, `*ui.Ref`, and `*ui.ScrollState` instead.
::

## Fine-Grained Invalidation: `Scope` and `Memo`

Every `ui.Root` starts with a root scope. Placing **scope boundaries** lets Etch isolate reactive updates and skip clean subtrees during rebuilds, preserving their retained nodes, layout cache, and emitted GPU segments.

| Function | When Parent Rebuilds | When Inner `State.Get` / `Env` / `EnvKey` / `Ref.IsFocused` Changes | Use Case |
| :--- | :--- | :--- | :--- |
| **`ui.Scope(c, fn func(*Ctx))`** | **Re-runs `fn`** with fresh Go props/closures from the parent. | Rebuilds **only `fn`** (parent stays untouched). | Inline reactive isolation boundary — accepts closures/callbacks freely, isolates inner `State` reads, never silently stale on parent props. |
| **`ui.Memo[P comparable](c, props P, fn func(*Ctx, P))`** | **Skips `fn` completely in O(1)** whenever `props == prevProps` and inner reactive reads are clean. | Rebuilds **only `fn`** (parent stays untouched). | Prop/model-keyed memoized component boundary. Pass a **named function** (e.g. `ui.Memo(c, m, Sidebar)`) for **0 closure allocations** and **0 steady-state allocations**. |

A multi-child `ui.Scope` or `ui.Memo` inside a `ui.Row` or `ui.Col` inherits the enclosing container's direction and matching gap (when unset on the scope) instead of stacking children at `(0, 0)`, while preserving its retained segment. Inside a `ui.Box` or `ui.ZStack`, children continue to stack; `Scope` does not flatten into `Wrap`, `Grid`, or cross-boundary `SpaceBetween`.

```go [dashboard.go]
type SidebarProps struct {
	Model *AppModel
}

func Sidebar(c *ui.Ctx, p SidebarProps) {
	selected := p.Model.SelectedNav.Get(c)
	// ... render nav items ...
}

func Dashboard(c *ui.Ctx, m *AppModel) {
	ui.Row(c).Size(ui.Fill, ui.Fill).Body(func() {
		// Named function + comparable props: 0 closure allocs, skips Sidebar in O(1)
		// whenever Dashboard rebuilds and m.SelectedNav is unchanged.
		ui.Memo(c, SidebarProps{Model: m}, Sidebar)

		// Inline Scope accepts local closures/props while isolating high-frequency ticks.
		ui.Scope(c, func(c *ui.Ctx) {
			metric := m.LiveMetric.Get(c)
			MetricCard(c, "Throughput", metric)
		})
	})
}
```

::callout
+++
type = "tip"
title = "Automatic Env subscriptions"
+++
Calling **`c.Env()`**, **`c.TextScale()`**, **`c.HighContrast()`**, **`c.Viewport()`**, or **`c.Scale()`** automatically subscribes the active scope—including clean child `ui.Memo` and `ui.For` item scopes! When OS theme (`Dark`), locale/`RightToLeft`, `Active`/`Focused`, `ShowsMaterial`, `TextScale`, or `HighContrast` changes, subscribed child scopes automatically invalidate without extra plumbing. For high-fanout custom design tokens derived at the root, pass a comparable struct (or `*ui.State[Tokens]`) via `ui.Provide`. See [Light/Dark Theme Switching and Custom Design Tokens](./styling-and-chrome.md#lightdark-theme-switching-and-custom-design-tokens).
::

## Zero-Value Embeddable State, `ui.Use[T]`, and `ui.State[T]`

`ui.State[T]`, `ui.Ref`, and `ui.ScrollState` are all **zero-value embeddable**! You can embed them directly as value fields inside a plain Go widget state struct and retain the entire struct in **one single allocation** via `ui.Use[T](c)`:

```go [search_box.go]
type searchBoxState struct {
	Query  ui.State[string]
	Open   ui.State[bool]
	Input  ui.Ref
	Scroll ui.ScrollState
}

func SearchBox(c *ui.Ctx) {
	// Single allocation on mount, zero closure allocation, zero hook-order fragility:
	s := ui.Use[searchBoxState](c)

	ui.Col(c).Gap(8).Body(func() {
		ui.Box(c).Ref(&s.Input).OnClick(func(*ui.InputEvent) {
			s.Open.Set(true)
			s.Input.Focus()
		}).Body(func() {
			ui.Text(c, s.Query.Get(c))
		})
		if s.Open.Get(c) {
			ui.Col(c).H(ui.Px(200)).Scroll(ui.ScrollOpts{State: &s.Scroll}).Body(func() {
				// results...
			})
		}
	})
}
```

### Retaining Values and Unmount Cleanup (`ui.Use`)

- **`ui.Use[T any](c *ui.Ctx, init ...func(*T)) *T`** — Allocates and retains a single `*T` once on mount (zero closure allocation when `init` is omitted), runs optional `init(ptr)` once on mount, automatically binds `*Root` for types implementing the internal root binder (such as `ui.Ref`), and deterministically invokes **`Dispose()`** or **`Close() error`** in **LIFO (reverse creation) order** when the slot disappears, the scope unmounts, or `root.Detach()` runs.

```go [live_feed.go]
type subscriptionGuard struct {
	unsub func()
}

func (g *subscriptionGuard) Dispose() {
	if g.unsub != nil {
		g.unsub()
	}
}

func LiveFeed(c *ui.Ctx, bus *EventBus) {
	latest := ui.UseState(c, "")

	// Subscribes once on mount; calls Dispose() automatically on unmount or Root.Detach().
	ui.Use(c, func(g *subscriptionGuard) {
		g.unsub = bus.Subscribe(func(msg string) {
			latest.Set(msg)
		})
	})

	ui.Scope(c, func(c *ui.Ctx) {
		ui.Text(c, latest.Get(c))
	})
}
```

### Creating and Using `ui.State[T]`

- **Embedded zero value:** `Count ui.State[int]` inside a struct (e.g. your app model or a `ui.Use[myState](c)` struct).
- **`ui.NewState[T](initial T) *ui.State[T]`** — External/model-owned state with a non-zero initial value, shareable across windows and flyouts.
- **`ui.UseState[T](c *ui.Ctx, initial T) *ui.State[T]`** — Shorthand for component-local primitive state with a non-zero initial value (zero alloc in steady state).

| Method | Thread Safety | Subscribes Scope? | Notes |
| :--- | :--- | :--- | :--- |
| `st.Get(c *Ctx) T` | Main-thread build only | **Yes** (subscribes `c`'s active scope) | Unsubscribes automatically if the scope stops reading `st` or unmounts. |
| `st.Peek() T` | **Any goroutine** | **No** | Use in click handlers, `ui.Task` goroutines, and unmount disposers. |
| `st.Set(v T)` | **Any goroutine** | — | Compares `v` with the current value (fast paths for primitives, `string`, `Color`, `NodeKey`, `NodeID`, plus safe comparable check). **No-op if equal**; otherwise bumps generation and coalesces wakeups. |
| `st.Update(fn func(T) T)` | **Any goroutine** | — | Atomic read-modify-write under `st`'s lock: reads the current value, computes `next := fn(cur)`, **no-op if equal** (no spurious scope rebuilds), and unlocks safely even if `fn` panics. Prefer over `st.Set(st.Peek() + 1)`. **Keep `fn` fast and never re-enter `st`** (`Get`/`Peek`/`Set`/`Update`/`Touch` inside `fn` deadlocks). |
| `st.Touch()` | **Any goroutine** | — | Bumps generation and notifies subscribers after external in-place mutations to a pointer-held domain model without wrapping the model in UI locks. |

```go [state_mutation.go]
// Atomic read-modify-write inside an event handler or background goroutine
// (prefer Update over non-atomic count.Set(count.Peek() + 1)):
ui.Box(c).OnClick(func(*ui.InputEvent) {
	count.Update(func(n int) int { return n + 1 })
})

// External domain mutation + notify from any goroutine:
model.mu.Lock()
model.Notes = append(model.Notes, newNote)
model.mu.Unlock()
model.NotesRev.Touch()
```

#### Formatted Reactive Text (`ui.Textf`)

`ui.Textf(c *ui.Ctx, format string, args ...any) ui.Node` formats a string with `fmt.Sprintf` and delegates to `ui.Text`, inheriting `ui.EnvTextStyle()` (`ui.WithTextStyle`) and `ui.EnvFg()` (`ui.WithFg`) and supporting fluent modifiers (`.FontSize(...)`, `.Weight(...)`, `.Fg(...)`, `.NoWrap()`). When the formatted string matches the previous frame, the retained text layout is reused without extra layout invalidation.

- **Stay explicit on `State.Get(c)`:** `ui.Textf` does **not** perform hidden signal or reflection unwrapping — always read `state.Get(c)` explicitly inside a narrow `ui.Scope` (for example, `ui.Textf(c, "Count: %d", count.Get(c))`).
- **Live L1 `Channel` text:** for rolling counters or percentages driven by `ui.Spring` / `ui.Transition`, prefer [`control.ObservedText`](../kit/control.md#progress-meter-observedtext-disclosure-and-accordiont) instead of calling `ui.Textf` with `ch.Observe(c)` in an enclosing scope.

::callout
+++
type = "important"
title = "Slot-stability rule for positional hooks"
+++
Positional `ui.Use`, `ui.UseState`, `ui.Task`, and `ui.UseAsync` slots are keyed by `(enclosing ui.Key path, ordinal)`. Prefer embedding multiple states/refs into **one** `ui.Use[widgetState](c)` struct at the top of a component, and wrap conditional hook-bearing branches in `ui.Key(c, "branch-name", func() { ... })`. (By contrast, `c.WakeAfter` is non-positional and safe inside any conditional branch.)
::

## Lexical Identity and Unified Virtualized Lists (`Key`, `For`, `ForN`)

### `ui.Key`

`ui.Key[K comparable](c *ui.Ctx, k K, fn func())`{.ts-type} mixes `k` into the active build frame's 64-bit FNV path hash and resets child, `Use`, and motion ordinals inside `fn`. Use `ui.Key` whenever:

- Siblings can appear, disappear, or reorder conditionally.
- Two branches render similar widgets that must **not** share retained focus, scroll position, local `UseState`, or animations.

```go [keyed_branch.go]
if editing.Get(c) {
	ui.Key(c, "editor", func() {
		EditorPane(c, doc)
	})
} else {
	ui.Key(c, "preview", func() {
		PreviewPane(c, doc)
	})
}
```

### `ui.For` (Slice-Driven Keyed List)

`ui.For[T any, K comparable](c *ui.Ctx, items []T, keyFn func(T) K, render func(*ui.Ctx, T), opts ...ui.ForOpts)` renders a slice of items where **each item gets its own keyed retained memoized scope**:

```go [for_list.go]
ui.For(c, notes, func(n Note) string { return n.ID }, func(c *ui.Ctx, n Note) {
	NoteRow(c, n)
})
```

- **Keyed reconciliation and automatic comparable auto-diff:** Surviving items keep their retained arena subtrees, focus, `Use`, and animations intact across inserts, deletes, and reorders. When `T` is a **comparable** Go type (e.g. a value struct `Note`), `ui.For` automatically diffs `item != prevItem` on parent rebuild with **zero allocations**, so updated value structs re-render automatically while unchanged rows skip in O(1)! (For pointer or non-comparable slice items containing mutable fields, read reactive `*ui.State[...]` inside `render`.)
- **Automatic O(log N) lazy virtualization:** When `ui.For` runs inside a bounded scrollable `Col` or `Row`, Etch automatically backs the list with a **Fenwick prefix tree**, deferring off-screen items beyond the overscan window and measuring variable item heights incrementally on demand.

### `ui.ForN` (Count-Indexed Virtualized List)

`ui.ForN(c *ui.Ctx, count int, render func(*ui.Ctx, int), opts ...ui.ForOpts)` shares the exact same unified virtualization engine for index-addressed datasets (100,000+ database rows, log viewers, virtual tables) without allocating or passing a Go slice:

```go [forn_logs.go]
scroll := ui.Use[ui.ScrollState](c)

ui.Col(c).Fill().Scroll(ui.ScrollOpts{State: scroll}).Body(func() {
	ui.ForN(c, 1_000_000, func(c *ui.Ctx, idx int) {
		ui.Row(c).W(ui.Fill).H(ui.Px(28)).PadXY(12, 0).Cross(ui.AlignCenter).Body(func() {
			ui.Textf(c, "Log line #%d", idx).NoWrap()
		})
	}, ui.ForOpts{
		UniformExtent: 28,
		Overscan:      240, // Extra DIPs realized above & below viewport
	})
})
```

#### `ui.ForOpts`

| Field | Type | Behavior |
| :--- | :--- | :--- |
| `EstimatedExtent` | `float32` | Initial main-axis extent estimate (DIPs) for never-measured variable-height items (`0` probes initial items). |
| `UniformExtent` | `float32` | When `> 0`, specifies a fixed main-axis extent for every item — unlocks O(1) window calculation and O(visible) memory even for 1M+ rows. |
| `Overscan` | `float32` | Extra main-axis prefetch padding (DIPs) beyond the visible scroll viewport (`0` uses the automatic overscan heuristic). |
| `Virtualize` | `ForVirtualizeMode` | `ForVirtualizeAuto` (default), `ForVirtualizeAlways`, or `ForVirtualizeNever`. |

## Top-Down Environment (`ui.NewEnvKey`, `ui.Provide`, `EnvKey.Get`)

Environment keys pass typed values down the tree without threading parameters through every intermediate function, while participating cleanly in `ui.Scope` and `ui.Memo` invalidation.

```go [env_theme.go]
type Theme struct {
	Surface ui.Color
	Accent  ui.Color
	Text    ui.Color
}

var ThemeEnv = ui.NewEnvKey(Theme{
	Surface: ui.Hex(0xFFFFFF),
	Accent:  ui.Hex(0x4F46E5),
	Text:    ui.Hex(0x0F172A),
})
```

- **`ui.Provide[T](c, key, val, body)`** — Pushes `val` for `key`. When a parent rebuilds with a changed `val`, Etch automatically invalidates any clean descendant `Memo`/`For` scope that read `key`.
- **High-fanout reactive environment:** To skip intermediate `Memo` scopes completely when a global value changes, provide a `*ui.State[Theme]` via `ui.Provide(c, ThemeStateEnv, model.Theme, body)` and let leaf components call `ThemeStateEnv.Get(c).Get(c)`!
- **Built-in cascading keys & helpers:** `ui.EnvFg()` / `ui.WithFg(c, col, body)`, `ui.EnvDisabled()` / `ui.WithDisabled(c, disabled, body)`, and `ui.EnvTextStyle()` / `ui.WithTextStyle(c, style, body)` (which merges non-zero fields over the inherited `EnvTextStyle`).

```go [provide_example.go]
// Top of app — push comparable Theme derived from c.Env().Dark:
ui.Provide(c, ThemeEnv, tokensFor(c.Env().Dark), func() {
	MainLayout(c)
})

// Deep inside any component:
theme := ThemeEnv.Get(c)
ui.Text(c, "Hello").Fg(theme.Text)
```

### Choosing Between `State`, `UseState`, `Use`, and `Provide`

| API | Ownership and Lifetime | Scope Invalidation | Best For |
| :--- | :--- | :--- | :--- |
| **`ui.State[T]`** (embedded) / **`ui.NewState(v)`** | App model / outside builder; lives until GC'd; shareable across windows and flyouts. | Only scopes calling `.Get(c)`. | Application state, document models, multi-window shared state, background service bridges. |
| **`ui.Use[T](c, init...)`** | Component-local `*T` struct; disposed via `Dispose()`/`Close()` on unmount. | Depends on `ui.State[T]` fields inside `T`. | Grouping a widget's `State`, `Ref`, `ScrollState`, and cleanup handles into 1 allocation. |
| **`ui.UseState(c, v)`** | Component-local `*ui.State[T]` with non-zero initial value; disposed on unmount. | Only scopes calling `.Get(c)`. | Single local primitive flag or counter inside a small widget. |
| **`ui.Provide(c, key, val, body)`** | Value (or `*ui.State[T]` pointer) pushed from an ancestor during build. | Invalidates clean descendant `Memo`/`For` scopes reading `key` when `val` changes. | Design tokens, section theme overrides, ambient `EnvFg()`/`EnvDisabled()`, feature flags. |

## Direct Node References (`ui.Ref`) and Targeted O(1) Focus

A `*ui.Ref`{.ts-type} is a zero-value embeddable, generation-checked reference to a single retained node (`h.Ref(ref)`). Embed it directly in a struct (`Input ui.Ref`), allocate as `&ui.Ref{}`, or retain inline via `ui.Use[ui.Ref](c)`.

```go [ref.go]
inputRef := ui.Use[ui.Ref](c)

ui.Box(c).Ref(inputRef).Focusable().
	Border(ui.Stroke(2, pickFocusBorder(inputRef.IsFocusVisible(c)))).
	Body(func() {
		ui.Text(c, "Focusable box")
	})
```

| Method on `*ui.Ref` | Thread Safety | Behavior |
| :--- | :--- | :--- |
| `h.Ref(r)` | UI thread (build) | Binds node `h` to `r`. Binding the same `Ref` to two live nodes in the same frame triggers a `duplicate_ref` dev warning. |
| `r.Focus(opts ...FocusOpts)` | **Goroutine-safe** | Moves keyboard focus to the node (inline fast-path on UI thread; marshals via `Root.Post` off-thread). Safe during build (queues post-layout same frame). |
| `r.Blur()` | **Goroutine-safe** | Clears focus if `r`'s node is currently focused. |
| `r.ScrollIntoView(opts ...ScrollIntoOpts)` | **Goroutine-safe** | Scrolls ancestor `Scroll` containers to reveal `r`'s node. |
| `r.RequestDraw()` | **Goroutine-safe** | Schedules a zero-rebuild commit of the node's `Draw`/`DrawOver` hook without touching the UI tree. |
| `r.IsFocused(c *Ctx) bool` | Build (`c != nil`) or UI thread (`c == nil`) | Reports whether `r`'s node holds keyboard focus. When `c != nil`, subscribes **only** to this node's focus state (**O(1) targeted wake** — moving focus wakes only the losing and gaining scopes!). Pass `nil` in event handlers for a non-subscribing read. |
| `r.IsFocusVisible(c *Ctx) bool` | Build (`c != nil`) or UI thread (`c == nil`) | Same targeted O(1) subscription for keyboard focus-ring visibility. |
| `r.FocusWithin(c *Ctx) bool` | Build (`c != nil`) or UI thread (`c == nil`) | Reports whether `r`'s node or any descendant holds focus (walks only `oldID`/`newID` ancestor chains on focus change). |
| `r.Bounds() (geom.RectF, bool)` | UI thread | Returns resolved bounds in surface DIPs and whether the node is currently mounted (realizing deferred virtualized ancestors if needed). |
| `r.Key() ui.NodeKey` | UI thread | Returns the bound node's hierarchical `NodeKey` (`0` if unmounted). |

## Scope-Bound Background Work (`ui.Task`)

`ui.Task[K comparable](c *ui.Ctx, key K, fn func(ctx context.Context))`{.ts-type} ties a background goroutine's lifecycle directly to a UI scope and a comparable `key`:

- **Unchanged key:** Rebuilding the scope with the same `key` is a no-op (no duplicate goroutines).
- **Changed key:** Cancels the previous task's `ctx` (non-blocking) and immediately launches `fn` with a fresh `context.Context`.
- **Unmount or `Root.Detach()`:** Cancels `ctx` deterministically without blocking the UI thread.
- **Returning data to UI:** Mutate goroutine-safe `*ui.State[T]`{.ts-type} cells (`Set`, `Touch`) or call goroutine-safe `*ui.Ref` commands. **Never** capture `*ui.Ctx` inside `fn`.

```go [user_profile.go]
type profileState struct {
	Loading ui.State[bool]
	Profile ui.State[*Profile]
	Err     ui.State[error]
}

func UserProfile(c *ui.Ctx, userID string) {
	s := ui.Use[profileState](c, func(p *profileState) { p.Loading.Set(true) })

	ui.Task(c, userID, func(ctx context.Context) {
		s.Loading.Set(true)
		p, err := api.FetchProfile(ctx, userID)
		if ctx.Err() != nil {
			return // Stale request canceled because userID changed or scope unmounted
		}
		s.Profile.Set(p)
		s.Err.Set(err)
		s.Loading.Set(false)
	})

	if s.Loading.Get(c) {
		ui.Text(c, "Loading...")
		return
	}
	if err := s.Err.Get(c); err != nil {
		ui.Text(c, err.Error()).Fg(ui.Hex(0xEF4444))
		return
	}
	if p := s.Profile.Get(c); p != nil {
		ui.Text(c, p.Name).FontSize(18)
	}
}
```

For testing and graceful shutdown, `*ui.Root` exposes:
- `r.ActiveTasks() int` — Count of currently running `ui.Task` / `ui.UseAsync` goroutines.
- `r.WaitTasks(ctx context.Context) error` — Blocks until all running tasks exit or `ctx` expires.

### Declarative Async Resources (`ui.UseAsync`)

For request/response fetches keyed by a comparable input (search queries, selected item details, paginated lists), **`ui.UseAsync[K comparable, T any](c, key, fn, opts...)`** packages `ui.Task` + an atomic `Data`/`Err`/`Loading`/`Ready` snapshot + stale-response sequence guards + optional `Debounce` and `KeepPreviousData` + goroutine-safe `Reload()` in one call:

```go [search_results.go]
func SearchResults(c *ui.Ctx, query string) {
	res := ui.UseAsync(c, query, func(ctx context.Context) ([]SearchHit, error) {
		return api.Search(ctx, query)
	}, ui.AsyncOpts{
		Debounce:         200 * time.Millisecond,
		KeepPreviousData: true,
	})

	if res.Err != nil {
		ui.Row(c).Gap(8).Body(func() {
			ui.Text(c, res.Err.Error()).Fg(ui.Hex(0xEF4444))
			ui.Box(c).OnClick(func(*ui.InputEvent) { res.Reload() }).Body(func() {
				ui.Text(c, "Retry")
			})
		})
	}
	if res.Loading && !res.Ready {
		ui.Text(c, "Searching...")
		return
	}
	ui.For(c, res.Data, func(h SearchHit) string { return h.ID }, func(c *ui.Ctx, h SearchHit) {
		ui.Text(c, h.Title)
	})
}
```

Passing `fn == nil` cancels any in-flight request for that slot without spawning a goroutine (ideal for gating empty queries), and `Root.ActiveTasks()` / `Root.WaitTasks(ctx)` track `UseAsync` identically to `ui.Task`.

### Action-Triggered Async Work (Save / Refresh)

For **user-triggered** HTTP/DB actions (clicking "Save" or "Refresh") that still need automatic cancellation on re-click or unmount, gate `ui.Task` behind an incrementing `reqID` state (or run domain actions on your Go `Model` against your app-wide `context.Context` when work should outlive a tab):

```go [save_bar.go]
type saveBarState struct {
	ReqID  ui.State[uint64]
	Saving ui.State[bool]
	Err    ui.State[error]
}

func SaveDocumentBar(c *ui.Ctx, doc *ui.State[string]) {
	s := ui.Use[saveBarState](c)

	if id := s.ReqID.Get(c); id > 0 {
		payload := doc.Peek()
		ui.Task(c, id, func(ctx context.Context) {
			s.Saving.Set(true)
			s.Err.Set(nil)
			err := api.SaveDocument(ctx, payload)
			if ctx.Err() != nil {
				return // Superseded by a newer save or canceled on unmount
			}
			s.Err.Set(err)
			s.Saving.Set(false)
		})
	}

	ui.Row(c).Gap(10).Cross(ui.AlignCenter).Body(func() {
		busy := s.Saving.Get(c)
		label := "Save"
		if busy {
			label = "Saving..."
		}
		ui.Box(c).PadXY(14, 8).Radius(6).Bg(ui.Hex(0x4F46E5)).Disabled(busy).
			OnClick(func(*ui.InputEvent) {
				s.ReqID.Update(func(id uint64) uint64 { return id + 1 })
			}).
			Body(func() { ui.Text(c, label).Fg(ui.Hex(0xFFFFFF)) })

		if err := s.Err.Get(c); err != nil {
			ui.Text(c, err.Error()).Fg(ui.Hex(0xEF4444))
		}
	})
}
```

## Declarative Time and Deadlines (`c.WakeAfter`)

Instead of spawning `time.Ticker` goroutines or juggling positional timer hooks, Etch runs a **single min-heap timer scheduler** per `ui.Root`, integrated directly with `c.Now()` and `uitest`'s deterministic virtual clock.

::param-field
+++
name = "c.WakeAfter"
type = 'func(delay time.Duration)'
+++
Declaratively schedules the active scope to rebuild after `delay`. It is **non-positional and conditional-safe** (call it inside any `if` branch with zero `active bool` boilerplate). If called multiple times during a single scope build, the earliest deadline wins; when the scope stops calling `WakeAfter` or unmounts, no timer remains armed.
::

```go [debounce.go]
type searchState struct {
	Query     ui.State[string]
	Debounced ui.State[string]
	EditedAt  time.Duration
}

func DebouncedSearch(c *ui.Ctx) {
	s := ui.Use[searchState](c)
	query := s.Query.Get(c)

	edit.TextInput(c, &s.Query, edit.TextInputOpts{
		Placeholder: "Search...",
		OnChange: func(string) {
			s.EditedAt = c.Now()
		},
	})

	// Declarative 200ms debounce — zero positional hooks, zero spurious rebuilds:
	if query != s.Debounced.Peek() {
		remaining := 200*time.Millisecond - (c.Now() - s.EditedAt)
		if remaining <= 0 {
			s.Debounced.Set(query)
		} else {
			c.WakeAfter(remaining)
		}
	}
}
```

For periodic ticks (such as a live clock or countdown), simply read `c.Now()` inside a narrow `ui.Scope` and call `c.WakeAfter(time.Second)` while active!

## Thread-Safety and Panic Boundaries

Etch has **no `ui.Dispatch` function**—background goroutines push state directly through thread-safe primitives (`*ui.State[T]`, `*ui.Ref`, `*ui.ScrollState`) or marshal UI-thread work through `root.Post(fn)` / `win.Update(fn)` / `etch.RunOnMain(fn)` (see [Main-Thread Dispatch Rules](./app-and-windows.md#main-thread-dispatch-rules-runonmain-update-invalidate)).

### Goroutine-Safe vs. UI-Thread-Only Matrix

| Surface | Thread Safety | Safe Operations / Notes |
| :--- | :--- | :--- |
| `*ui.State[T]` (`Peek`, `Set`, `Update`, `Touch`) | :badge[Goroutine-safe]{variant="tip"} | Mutex-protected; wakes subscribed scopes automatically. `Update` holds the lock across `fn` — never re-enter the same `State` inside `fn`. |
| `*ui.Ref` commands (`Focus`, `Blur`, `ScrollIntoView`, `RequestDraw`) | :badge[Goroutine-safe]{variant="tip"} | Zero-alloc inline fast-path on UI thread; auto-marshals via `Root.Post` from background goroutines. |
| `*ui.ScrollState` (`Offset`, `ScrollTo`, `AnimateTo`, `ScrollBy`, `ApplyScroll`, `ContentSize`, `ViewportSize`) | :badge[Goroutine-safe]{variant="tip"} | Mutex-protected. (`OffsetX/Y(c)` and `ProgressX/Y(c)` take `*ui.Ctx` and are build-pass only.) |
| `*ui.Root` resource, post and task methods | :badge[Goroutine-safe]{variant="tip"} | `Post`, `RequestFrame`, `UploadImage`, `UploadImageBytes`, `DeleteImage`, `Register/Update/DeleteTexture`, `Register/Update/DeleteMaterial`, `UseShader`, `ActiveTasks`, `WaitTasks`. |
| `*text.System` (`gfx/text`) | :badge[Goroutine-safe]{variant="tip"} | Internally synchronized for shaping and font lookup. |
| `etch.App` / `*etch.Window` / `etch.Screen` | :badge[Goroutine-safe]{variant="tip"} | Transparently marshaled to the OS main thread (except `etch.App.Run()`, which must run on `main()`). |
| `*ui.Ctx`, `ui.Node`, `ui.Channel`, reactive `ui.Color`, `*ui.Canvas`, and any method taking `c *ui.Ctx` | :badge[UI thread only]{variant="warning"} | Build/draw pass only; per-frame scratch arenas. Never store across frames or pass to goroutines. |
| `(*ui.Ref).Bounds()`, `(*ui.Ref).Key()`, `(*ui.Root).Blur()`, `FocusedKey()`, `FocusTakesText()`, `SyncTextInput()` | :badge[UI thread only]{variant="warning"} | Marshal via `root.Post(...)` if needed from a background goroutine. |

### Panic Boundaries

Etch does **not** recover panics inside UI builders, event handlers, `ui.Task` goroutines, `Root.Post`, `Window.Update`, or `OnRelease` hooks—an unrecovered panic terminates the process. Only `sys/transfer.Lazy` providers (returned as `transfer.ErrProviderPanic`) and `Node.Selectable`'s default clipboard write recover panics.

## Choosing L2 Scopes vs. L1 GPU Motion

| Mechanism | Re-runs Go Scope Closure? | Runs Layout? | Best For |
| :--- | :--- | :--- | :--- |
| **`st.Get(c)` inside narrow `ui.Scope` / `ui.Memo`** | Yes (only subscribed scopes) | Only if layout facets changed | Data, live counters/text, colors, conditional branches, structural/list updates. |
| **`h.Animate(ui.Anim{...})`** | **No** (after commit) | **No** | Implicit GPU transitions on `Bg`, `Fg`, `Border`, `Opacity`, `Radius`, `Translate`, `Scale`, `Rotate`, and FLIP `Layout`/`Size`. |
| **`h.Interactive(ui.Interactive{...})`** | **No** | **No** | Zero-idle-cost GPU hover, press, and focus-visible transitions (`Bg`, `Fg`, `Border`, `Opacity`, `Scale`, `Translate`). |
| **`ui.Spring` / `ui.Transition` + `h.Bind().*`** | **No** | **No** | Synchronized multi-node 60–120 Hz curves, scroll-linked parallax, custom progress tracks in L1 [`ChannelBank`](../motion/motion.md). |
| **`ref.RequestDraw()`** | **No** | **No** | Re-recording a custom [`Node.Draw`](../graphics-and-shaders/canvas-images-and-svg.md) / `DrawOver` canvas (charts, waveforms, CAD viewports). |
| **`win.Invalidate()` / `win.Update(fn)`** | Yes (marks root scope dirty) | Yes | Coarse fallback when mutating non-`ui.State` Go structs. |

## Common Anti-Patterns

1. **Reading high-frequency `State.Get(c)` at the root:** Calling `elapsed.Get(c)` or `ui.Textf(c, "%d", counter.Get(c))` in your root builder rebuilds the whole application every tick. Push `State.Get(c)` reads (including `ui.Textf` calls) down into a leaf `ui.Scope`, use [`control.ObservedText`](../kit/control.md#progress-meter-observedtext-disclosure-and-accordiont) for live L1 `Channel` text, or use `h.Animate` / `h.Interactive` / `h.Bind()` for 60–120 Hz visual motion.
2. **Storing `ui.Node`, `ui.Channel`, or reactive `ui.Color` in structs:** They point into per-frame scratch storage and become invalid after the build pass ends. Store `*ui.State[T]`, `*ui.Ref`, or `*ui.ScrollState`.
3. **Calling `st.Get(c)` inside an event handler:** Event handlers run outside build passes—use `st.Peek()` or atomic `st.Update(fn)` inside `OnClick`, `OnKeyDown`, and `ui.Task` callbacks.
4. **Re-entering a `State[T]` inside `State.Update(fn)` (or using non-atomic `Set(Peek()+1)`):** `Update` holds the cell's lock while running `fn`, so calling `Get`, `Peek`, `Set`, `Update`, or `Touch` on the same `State` inside `fn` deadlocks. Keep `fn` pure and fast, and prefer `Update` over `Set(Peek()+1)` whenever updating based on the prior value.
5. **Conditional `ui.UseState` / `ui.Use` without `ui.Key`:** Skipping a positional hook call conditionally shifts the ordinal of subsequent hooks in the same scope. Embed fields in a single top-of-component `ui.Use[stateStruct](c)`, or wrap conditional hook branches in `ui.Key(c, id, func() { ... })`.
6. **Passing inline closures to `ui.Memo` when a named function works:** `ui.Memo(c, props, NamedFn)` avoids closure allocation on every parent rebuild and makes the prop dependency explicit in `props`.
7. **Spawning raw `go func()` inside a builder function:** A raw `go` statement runs on every rebuild and leaks when the component unmounts. Use `ui.Task(c, key, func(ctx context.Context) { ... })`.
8. **Calling `ui.NewState(...)` inside a builder function:** `ui.NewState` allocates a brand-new cell on every rebuild, silently wiping component state whenever the parent rebuilds. Use `ui.Use[widgetState](c)` or `ui.UseState(c, initial)` for component-local state, or embed `ui.State[T]` on your app model outside the builder.

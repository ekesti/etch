+++
title = "Roots, Scopes, and State"
nav_title = "Roots, Scopes, and State"
description = "Learn Etch's two-tier L2/L1 model, build-pass lifetimes, Scope vs. Memo isolation, zero-value State and ui.Use[T], keyed virtualized For/ForN lists, Provide context, Ref handles, Task/UseAsync, WakeAfter timers, and choosing L2 vs. L1 motion."
+++

# Roots, Scopes, and State

Package `ui` (`ekesti.dev/etch/ui`) :badge[L2]{variant="info"} is Etch's retained-arena UI layer. You describe interfaces with plain Go functions taking `*ui.Ctx`, and `ui.Root` keeps persistent nodes, scopes, layout caches, and GPU draw segments alive between frames—rebuilding only the scopes whose data changed while L1 `ChannelBank` drives 60–120 Hz motion in place.

::callout{type="note" title="Looking for exhaustive method tables?"}
This guide walks progressively through the mental model and idiomatic patterns. For complete `RootOpts`, `*ui.Root`, `*ui.Ctx`, `State[T]`, `ForOpts`, `*ui.Ref`, and `UseAsync` signatures, see the [Roots, Scopes, and State Reference](/reference/core/roots-scopes-and-state) and the [Core Conventions & Thread-Safety Contract](/reference).
::

## 1. Two-Tier Execution

Every `ui.Root` stores live UI nodes in **256-slot paged parallel SoA slabs** (`headers`, `styles`, `boxes`, `visuals`, `caches`—all 100% Go-pointer-free), backed by recycled `textPool`/`interactPool` tables and sparse facet maps tracked by a `SparseMask` for O(facets) unmount cleanup.

Work splits cleanly across **two execution tiers**:

1. **L2 Reactive Scopes (Go build pass):** Owns structure, text, layout, conditional branches, and discrete state. When a `State[T]` changes, only subscribed scopes rebuild and emit updated retained GPU segments; untouched subtrees keep their nodes, layout cache, and GPU data as-is.
2. **L1 `ChannelBank` (60–120 Hz compositor):** Owns springs, implicit property and FLIP transitions, hover/press/focus leases, and scroll inertia. On vsync, L1 patches `GPUScene` buffers directly with **zero L2 Go rebuilds** and zero idle overhead when motion settles.

```lineform
@title "Two-Tier Execution: L2 Reactive Scopes & L1 ChannelBank"

col gap=1.6 align=stretch {
  l2: group "L2 Reactive Scopes (Go Build Pass)" badge="STRUCTURE" {
    row gap=1.8 align=center {
      set: box "State.Set / Update" sub="Any goroutine" fill=solid detail="Thread-safe mutation marks only subscribed scopes dirty"
      scope: box "Dirty Scope" sub="SoA slabs & layout" detail="Reconciles subscribed scopes; clean subtrees skip"
      seg: cards "Retained Segments" sub="Clean subtrees kept" detail="Emits updated draw ranges while reusing clean GPU segments"
    }
  }
  l1: group "L1 ChannelBank (60–120 Hz VSync)" badge="MOTION" {
    row gap=1.8 align=center {
      imp: box "Animate / Interactive" sub="Springs, FLIP, Scroll" fill=dots detail="Declarative visual transitions, hover leases, and scroll inertia"
      bank: bus "ChannelBank" sub="Pointer-free slots" accent fill=hatch detail="Stepped on vsync with zero L2 Go code and zero idle channels"
    }
  }
  gpu: store "GPUScene" sub="Commits only dirty draw ranges to L0 render graph" accent fill=solid detail="Single-authority scene pools consumed by L0 RDGCompiler"
}

l2.set -> l2.scope "Get(c)" -> l2.seg
l2.seg#s -> gpu#n "commit segments"
l1.imp -> l1.bank style=signal
l1.bank#s -> gpu#n "patch in place" style=signal accent

@step "L2 data or structure change" focus=[l2.set, l2.scope, l2.seg, gpu] caption="Only subscribed scopes rebuild and emit updated retained segments; untouched subtrees stay cached."
@step "L1 60–120 Hz motion & hover" focus=[l1.imp, l1.bank, gpu] caption="Springs, FLIP, hover leases, and scroll inertia patch GPUScene directly on vsync with zero L2 Go rebuilds."
```

Creating a `ui.Root` attaches a root builder to an [`etch.Window`](/guides/core/app-and-windows) (or flyout) via `root.Content()`. Pass `ui.RootOpts{Context: appCtx}` to propagate cancellation to all scope-bound `ui.Task` goroutines, and let window teardown invoke `root.Detach()` automatically (see [Roots, Scopes, and State Reference](/reference/core/roots-scopes-and-state) for all `RootOpts` fields, including `CornerStyle` and `DisableTasks`):

```go [root.go]
root := ui.New(func(c *ui.Ctx) {
	AppRoot(c, model)
}, ui.RootOpts{
	Context: appCtx, // Parent context for all ui.Task / ui.UseAsync goroutines
})

win, err := etch.NewWindow(etch.WindowOptions{
	Title:   "Notes",
	Width:   1024,
	Height:  720,
	Content: root.Content(),
})
```

## 2. Build-Pass Lifetimes and the One Call-Signature Rule

Every reactive API in `package ui` obeys **one uniform call-signature rule**:

- **Takes `c *ui.Ctx`** → runs only during the synchronous UI-thread build pass and subscribes the active scope (or binds an L1 channel). Examples: `st.Get(c)`, `c.Env()`, `envKey.Get(c)`, `ref.IsFocused(c)`, `scroll.OffsetY(c)`.
- **Takes no `*ui.Ctx`** → non-subscribing, and for state/command handles (`State`, `Ref` commands, `ScrollState`, `Root.Post`) safe from **any goroutine**. Examples: `st.Peek()`, `st.Set(v)`, `st.Update(fn)`, `ref.Focus()`, `scroll.ScrollTo(x, y)`.

*(A small set of UI-thread inspection getters such as `ref.Bounds()` and `root.SyncTextInput()` also omit `*ui.Ctx` because they never subscribe; call them inside event handlers or via `root.Post(fn)`. See the full thread-safety contract in the [API Reference Overview](/reference).)*

```lineform
@title "Build-Pass Lifetimes & the One Call-Signature Rule"

col gap=1.8 align=stretch {
  persist: record "Cross-Frame & Goroutine-Safe (No *ui.Ctx)" {
    st: "*ui.State[T] (Peek · Set · Update · Touch)" color=green badge="SYNC" detail="Mutex-protected reactive cell safe from any goroutine"
    ref: "*ui.Ref (Focus · Blur · Scroll · Draw)" color=cyan badge="AUTO-POST" detail="Inline fast-path on UI thread; marshals via Root.Post off-thread"
    scr: "*ui.ScrollState (Offset · ScrollTo · AnimateTo)" color=blue badge="SYNC" detail="Thread-safe scroll controller embeddable at zero value"
    res: "ui.Resources · Root.Post" color=green badge="SAFE" detail="Survives across frames until Root.Detach()"
  }
  build: record "Synchronous Build Pass Only (Takes c *ui.Ctx — Never Store!)" accent {
    node: "*ui.Ctx · ui.Node (16 B) · *ui.Canvas" color=yellow badge="EPHEMERAL" detail="Node carries *Ctx; invalid as soon as the build pass returns"
    expr: "ui.Channel · reactive ui.Color" color=yellow badge="EPHEMERAL" detail="Bound to active build / expression pool; never stash in structs"
    sub: "Get(c) · Env() · IsFocused(c)" color=magenta badge="SUBSCRIBES" detail="Subscribes active Scope / Memo / For; unsubscribes automatically"
  }
}

persist.st#e -> build.sub#e "Set wakes scope" style=signal accent
persist.ref#w -> build.node#w "Root.Post / fast-path" style=dashed
```

::callout{type="caution" title="Never store build-pass values across frames"}
`*ui.Ctx`, `ui.Node` (a 16-byte stack handle holding `*ui.Ctx`), `ui.Channel`, reactive `ui.Color` expressions, and `*ui.Canvas` are valid **only** during the synchronous build or draw pass. Never save them in structs or capture them in goroutines—persist `*ui.State[T]`, `*ui.Ref`, `*ui.ScrollState`, or `c.Resources()` instead.
::

## 3. Reactive Isolation with `Scope` and `Memo`

Every `ui.Root` begins with a single root scope. Splitting your UI into smaller scopes prevents a frequent state change (a live counter, search filter, or selection highlight) from rebuilding unrelated panes.

Etch gives you two complementary boundaries:

- **`ui.Scope(c, fn func(*ui.Ctx))`** — An **inline reactive isolation boundary**. Whenever the parent rebuilds, `Scope` re-runs `fn` so local Go variables and closures can never go stale. Whenever an inner `State.Get(c)`, `c.Env()`, `EnvKey.Get(c)`, or `Ref.IsFocused(c)` changes, Etch rebuilds **only `fn`** while leaving the parent untouched.
- **`ui.Memo[P comparable](c, props P, fn func(*ui.Ctx, P))`** — A **prop-keyed memoization boundary**. When the parent rebuilds, `Memo` compares `props == prevProps`: if equal and its inner reactive reads are clean, it **skips `fn` completely in O(1)** and reuses its retained GPU segment. Pass a **named function** (`ui.Memo(c, p, Sidebar)`) for **0 closure allocations** and **0 steady-state allocations**.

```lineform
@title "Scope vs. Memo: Parent Rebuild & Inner Invalidation"

col gap=1.6 align=stretch {
  g_scope: group "ui.Scope(c, fn) — Inline Reactive Isolation" {
    row gap=1.8 align=center {
      s_par: box "Parent Rebuilds" fill=solid detail="Parent passes fresh closures or local variables"
      s_run: box "Re-runs fn" sub="Fresh closures\nParent stays clean" accent detail="Rebuilds only this scope on inner reads; always fresh on parent rebuild"
      s_inn: box "Inner State / Env" fill=dots detail="State.Get(c), c.Env(), EnvKey.Get(c), or Ref.IsFocused(c)"
    }
  }
  g_memo: group "ui.Memo[P](c, props, fn) — Prop-Keyed Skipping" {
    grid cols=2 col_gap=2.2 row_gap=1.4 {
      m_par: box "Parent Rebuilds" fill=solid row=1 col=1 detail="Passes comparable P struct to named function"
      m_chk: diamond "props == prev\n& inner clean?" row=1 col=2 detail="O(1) Go equality check on comparable props"
      m_skip: box "O(1) Skip Subtree" sub="0 allocs · keep GPU seg" color=green fill=solid row=2 col=1 detail="Reuses retained arena nodes, layout cache, and GPU segment"
      m_run: box "Rebuild Only fn" sub="Same (w, h) -> local layout" accent row=2 col=2 detail="Scope-local relayout avoids full-tree walk when outer size matches"
    }
  }
}

g_scope.s_par -> g_scope.s_run "always"
g_scope.s_inn -> g_scope.s_run "only fn" style=signal accent
g_memo.m_par -> g_memo.m_chk
g_memo.m_chk -> g_memo.m_skip "yes" color=green
g_memo.m_chk -> g_memo.m_run "no / dirty" style=signal accent
```

When only inner scopes rebuild and their outer `(w, h)` still matches the cached layout rect, Etch runs **scope-local relayout** on just those subtrees without walking the rest of the window. Multi-child `Scope`/`Memo` nodes inside a `ui.Row` or `ui.Col` automatically inherit the enclosing container's direction, gap, and cross-alignment while keeping their retained segment (they do not flatten into `Wrap`, `Grid`, or cross-boundary `SpaceBetween`).

```go [dashboard.go]
type SidebarProps struct {
	Model *AppModel
}

func Sidebar(c *ui.Ctx, p SidebarProps) {
	selected := p.Model.SelectedNav.Get(c)
	// ... render navigation items ...
}

func Dashboard(c *ui.Ctx, m *AppModel) {
	ui.Row(c).Fill().Body(func() {
		// Named function + comparable props: 0 closure allocs, O(1) skip on parent rebuild.
		ui.Memo(c, SidebarProps{Model: m}, Sidebar)

		// Inline Scope isolates high-frequency metric reads without risking stale closures.
		ui.Scope(c, func(c *ui.Ctx) {
			metric := m.LiveMetric.Get(c)
			MetricCard(c, "Throughput", metric)
		})
	})
}
```

::callout{type="tip" title="Automatic Env subscriptions inside Memo and For"}
Calling `c.Env()`, `c.TextScale()`, `c.HighContrast()`, `c.Viewport()`, `c.Scale()`, or `c.EffectiveDir()` automatically subscribes the active scope—including clean child `ui.Memo` and `ui.For` item scopes. When OS dark mode, RTL, window active/focused state, vibrancy material, or text scale changes, subscribed child scopes invalidate automatically.
::

## 4. Persistent State with Zero-Value Structs and `ui.Use[T]`

`ui.State[T]`, `ui.Ref`, and `ui.ScrollState` are all **zero-value embeddable**. Instead of juggling six separate hook calls per widget, embed them as value fields inside one plain Go struct and retain that struct in **a single mount-time allocation** with `ui.Use[T](c)`:

```lineform
@title "Zero-Value Struct + ui.Use[T] Mount & LIFO Dispose Lifecycle"

row gap=2.2 align=center {
  st: record "widgetState (1 Alloc via ui.Use[T])" {
    Query: "ui.State[string]" color=green badge="ZERO-VAL" detail="Zero-value reactive cell"
    Input: "ui.Ref (auto-bound)" color=cyan badge="ZERO-VAL" detail="Automatically bound to *ui.Root on mount"
    Scroll: "ui.ScrollState" color=blue badge="ZERO-VAL" detail="Zero-value scroll controller"
    guard: "Dispose() / Close()" color=magenta badge="LIFO" detail="Optional structural teardown hook"
  }
  life: group "Slot Lifecycle (Key, Ordinal)" {
    col gap=1.3 align=stretch {
      mount: box "1. First Mount" sub="Alloc *T · run init" fill=solid detail="Zero closure alloc when optional init callback is omitted"
      reb: box "2. Rebuilds" sub="Reuse same *T" accent detail="Returns the exact same *T pointer on every subsequent frame"
      unm: box "3. Unmount / Detach" sub="LIFO Dispose() / Close()" color=red fill=dots detail="Runs in reverse creation order when slot disappears or Root.Detach() fires"
    }
  }
}

st#e -> life.mount#w "pins once"
life.mount -> life.reb "same slot" -> life.unm "removed"
```

```go [search_box.go]
type searchBoxState struct {
	Query  ui.State[string]
	Open   ui.State[bool]
	Input  ui.Ref
	Scroll ui.ScrollState
}

func SearchBox(c *ui.Ctx) {
	// One allocation on mount, zero closure alloc, stable across rebuilds:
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

`ui.Use[T any](c *ui.Ctx, init ...func(*T)) *T` runs an optional `init(ptr)` callback once on mount, binds `*ui.Root` automatically for root-aware fields like `ui.Ref`, and cleans up deterministically when the slot disappears, its enclosing scope unmounts, or `root.Detach()` runs.

No interface registration is required: Etch inspects `*T` structurally and invokes **`Dispose()`** (taking precedence) or **`Close() error`** in **LIFO (reverse creation) order**:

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

::callout{type="important" title="Slot-stability rule for positional hooks"}
Positional hooks—`ui.Use`, `ui.UseState`, `ui.Task`, and `ui.UseAsync`—are keyed by `(enclosing ui.Key path, ordinal)`. Group a widget's local state into **one** `ui.Use[widgetState](c)` at the top of the component, and wrap any conditional hook-bearing branch in `ui.Key(c, "branch-name", func() { ... })`. (By contrast, `c.WakeAfter` is non-positional and safe inside any `if` branch.)
::

## 5. Reactive `State[T]`, `Textf`, and `Node.Apply`

Choose where a `State[T]` lives based on who owns its data:

- **Embedded zero value** (`Count ui.State[int]`) inside a `ui.Use[myState](c)` widget struct or your external Go app model.
- **`ui.NewState[T](initial)`** for external/model-owned state with a non-zero initial value, shareable across windows and flyouts.
- **`ui.UseState[T](c, initial)`** as a concise shorthand for a single local primitive with a non-zero initial value.

Reading `s.Get(c)` during build records a subscription on the active scope (and unsubscribes automatically if the scope later stops reading `s`). Mutating from any goroutine via `s.Set(v)` or atomic `s.Update(fn)` checks equality first—unchanged writes are **no-ops**—and wakes only subscribed scopes. When mutating a pointer-held domain struct under your own lock, call `s.Touch()` to bump the generation and wake subscribers.

```lineform
@title "State[T] Subscriptions, Atomic Update & Deadlock Hazard"

col gap=1.6 align=stretch {
  ok: group "Reactive Update Cycle (Any Goroutine -> UI Scope)" {
    row gap=1.8 align=center {
      mut: box "Set(v) / Update(fn)" sub="Locks s.mu · eq check" fill=solid detail="Atomic read-modify-write under lock; equality no-op avoids spurious rebuilds"
      cell: store "State[T]" sub="gen++ if changed" accent detail="Touch() bumps generation unconditionally after locked domain edits"
      wake: box "Subscribed Scopes" sub="Recorded via Get(c)" color=green fill=dots detail="Only scopes that called s.Get(c) rebuild on next frame"
    }
  }
  haz: group "Re-entry Deadlock Hazard inside Update(fn)" badge="DEADLOCK" border=dashed {
    row gap=1.8 align=center {
      u1: box "s.Update(fn)" sub="Holds s.mu.Lock()" color=yellow detail="Lock stays held across fn (and unlocks safely if fn panics)"
      u2: box "fn calls s.Peek()\nor s.Set()" sub="Waits on same s.mu" color=red fill=hatch detail="Never call Get, Peek, Set, Update, or Touch on the same State inside fn"
    }
  }
}

ok.mut -> ok.cell "changed" -> ok.wake "enqueue dirty" style=signal accent
haz.u1 -> haz.u2 "blocks forever" color=red style=dashed
```

Prefer **`s.Update(fn)`** over `s.Set(s.Peek() + 1)` whenever the next value depends on the current one—`Update` is atomic under `s`'s mutex and releases the lock safely if `fn` panics. Keep `fn` pure and fast, and **never re-enter the same `s` inside `fn`**.

```go [state_and_apply.go]
// Atomic read-modify-write in an event handler or background goroutine:
ui.Box(c).OnClick(func(*ui.InputEvent) {
	count.Update(func(n int) int { return n + 1 })
})

// External domain mutation under your own mutex + notify:
model.mu.Lock()
model.Notes = append(model.Notes, newNote)
model.mu.Unlock()
model.NotesRev.Touch()
```

### Formatted Reactive Text (`ui.Textf`) and Reusable Modifiers (`Node.Apply`)

- **`ui.Textf(c, format, args...)`** formats via `fmt.Sprintf`, inherits `EnvTextStyle`/`EnvFg`, and reuses retained text layout whenever the resulting string matches the previous frame. It does **not** unwrap signals implicitly—always read `s.Get(c)` explicitly inside a narrow `ui.Scope`. For rolling numbers driven by an L1 `ui.Channel`, use [`control.ObservedText`](/reference/kit/control) instead.
- **`Node.Apply(fns ...func(ui.Node) ui.Node)`** composes reusable style/behavior decorators left-to-right on a `ui.Node`. Pass package-level or non-capturing functions inside hot lists for zero per-frame closure allocations.

```go [textf_apply.go]
func badgePill(n ui.Node) ui.Node {
	return n.PadXY(8, 3).Radius(999).Bg(ui.Hex(0x312E81))
}

ui.Scope(c, func(c *ui.Ctx) {
	ui.Box(c).Apply(badgePill).Body(func() {
		ui.Textf(c, "%d unread", unread.Get(c)).Fg(ui.Hex(0xE0E7FF))
	})
})
```

For full `State[T]` and `Textf` signatures, see [Roots, Scopes, and State Reference](/reference/core/roots-scopes-and-state).

## 6. Identity and Large Lists (`Key`, `For`, `ForN`)

Retained UI needs stable identity whenever siblings appear, disappear, or reorder:

- **`ui.Key[K comparable](c, k, fn)`** mixes `k` into the active 64-bit FNV path hash and resets child, `Use`, and motion ordinals inside `fn`. Wrap conditional branches that should not share focus, scroll offset, `UseState`, or animations.
- **`ui.For[T, K](c, items, keyFn, render, opts...)`** gives every slice item its own keyed, memoized scope. Surviving rows keep their arena nodes, focus, `Use` state, and FLIP animations across inserts, deletes, and reorders. When `T` is a **comparable** value type, `For` auto-diffs `item != prevItem` with zero allocations so unchanged rows skip in O(1) (for pointer elements `*Item`, read `*ui.State` inside `render` or pass value structs).
- **`ui.ForN(c, count, render, opts...)`** drives the exact same virtualization engine for 100,000+ index-addressed rows (logs, DB cursors, virtual tables) without allocating a Go slice.

Inside a bounded `.Scroll()` `Row` or `Col`, both `ui.For` and `ui.ForN` automatically virtualize off-screen items: supply `ForOpts{UniformExtent: rowHeight}` for **O(1)** window indexing and **O(visible)** memory, or leave it `0` for incremental **O(log N) Fenwick prefix-tree** measurement of variable-height items.

```lineform
@title "Lexical ui.Key Identity & Unified For / ForN Virtualization"

col gap=1.6 align=stretch {
  kgrp: group "Lexical Identity (ui.Key)" {
    row gap=1.8 align=center {
      path: box "Parent FNV Path" sub="64-bit build hash" detail="Tracks lexical position down the retained tree"
      key: box "ui.Key(c, k, fn)" sub="Mix k · reset ordinals" accent detail="Prevents sibling branches from colliding on Use, Focus, or Motion"
      iso: box "Isolated Subtree" sub="Own Use, Focus, FLIP" color=green fill=solid detail="Swapping keys unmounts old branch cleanly and mounts fresh state"
    }
  }
  vgrp: group "Unified Virtualization (ui.For & ui.ForN inside .Scroll())" {
    grid cols=2 col_gap=2.2 row_gap=1.4 {
      mode: box "Index Engine" sub="UniformExtent: O(1)\nVariable: Fenwick O(log N)" row=1 col=1 detail="Computes visible index range from scroll offset without realizing all rows"
      win: box "Overscan Window" sub="Refills when scroll >25%" accent row=1 col=2 detail="Keeps buffer rows above and below the viewport"
      off: box "Off-Screen Items" sub="Deferred · 0 arena nodes" fill=dots border=dashed row=2 col=1 detail="Unmaterialized until scrolled into overscan window"
      live: cards "Visible Row Scopes" sub="Comparable T auto-diff" color=green fill=solid row=2 col=2 detail="Keyed retained scopes; ForN rows can wrap ui.Memo to skip parent rebuilds"
    }
  }
}

kgrp.path -> kgrp.key -> kgrp.iso
vgrp.mode -> vgrp.win "visible slice"
vgrp.mode -> vgrp.off "outside window" style=dashed
vgrp.win -> vgrp.live "materialize" style=signal accent
```

::code-group

```go [keyed_for.go]
// Slice-driven list with stable IDs and automatic comparable auto-diff:
ui.For(c, notes, func(n Note) string { return n.ID }, func(c *ui.Ctx, n Note) {
	NoteRow(c, n)
})
```

```go [forn_logs.go]
// 1,000,000 virtualized rows with O(1) windowing and O(visible) memory:
scroll := ui.Use[ui.ScrollState](c)

ui.Col(c).Fill().Scroll(ui.ScrollOpts{State: scroll}).Body(func() {
	ui.ForN(c, 1_000_000, func(c *ui.Ctx, idx int) {
		ui.Row(c).W(ui.Fill).H(ui.Px(28)).PadXY(12, 0).Cross(ui.AlignCenter).Body(func() {
			ui.Textf(c, "Log line #%d", idx).NoWrap()
		})
	}, ui.ForOpts{UniformExtent: 28, Overscan: 240})
})
```

::

See [Roots, Scopes, and State Reference](/reference/core/roots-scopes-and-state) for all `ForOpts` fields (`EstimatedExtent`, `UniformExtent`, `Overscan`, `Virtualize`).

## 7. Context Propagation (`ui.Provide` and High-Fanout Tokens)

Environment keys (`ui.NewEnvKey(fallback)`) pass typed context down a subtree without threading parameters through every intermediate component, while integrating cleanly with `Memo` and `For` invalidation. Built-in cascading helpers—`ui.WithFg`, `ui.WithDisabled`, and `ui.WithTextStyle`—use the exact same mechanism (see [Styling and Chrome](/guides/core/styling-and-chrome)).

Choose between two propagation patterns depending on change frequency and fan-out:

- **Value `Provide`:** Pass a comparable struct (`ui.Provide(c, ThemeEnv, tokensFor(c.Env().Dark), body)`). When the value changes on parent rebuild, Etch automatically invalidates clean descendant `Memo`/`For` scopes that read `ThemeEnv.Get(c)`.
- **High-fanout `*State[Tokens]` pattern:** For frequently changing or app-wide tokens where intermediate `Memo` boundaries should **never** rebuild, provide a stable `*ui.State[Tokens]` pointer once and let leaf scopes call `ThemeStateEnv.Get(c).Get(c)`.

```lineform
@title "ui.Provide Value Cascade vs. *State[Tokens] High-Fanout"

row gap=2 align=stretch {
  val: group "Value Provide (Tokens)" badge="SIMPLE" {
    col gap=1.4 align=center {
      p1: box "Provide(ThemeEnv, val)" sub="New value on rebuild" detail="Rebuilds parent with updated comparable struct"
      m1: box "Descendant Memo" sub="Invalidated if reading" color=yellow detail="Etch marks clean Memo/For readers dirty automatically"
      l1: box "Leaf Component" sub="ThemeEnv.Get(c)" fill=solid detail="Reads updated tokens directly"
    }
  }
  ptr: group "High-Fanout (*State[Tokens])" badge="0-FANOUT" accent {
    col gap=1.6 align=center {
      p2: box "Provide(StateEnv, ptr)" sub="Stable pointer forever" fill=solid detail="Pointer never changes across frames"
      row gap=1.5 align=stretch {
        m2: box "Intermediate\nMemo" sub="O(1) skipped" color=green detail="Skips rebuild completely when tokens update"
        l2: box "Leaf Scope" sub="Env.Get(c).Get(c)" accent fill=dots detail="Subscribes directly to *ui.State[Tokens]"
      }
    }
  }
}

val.p1 -> val.m1 "val changed" -> val.l1
ptr.p2 -> ptr.m2 "same ptr" style=dashed
ptr.p2 -> ptr.l2 "State.Set wakes" style=signal accent
```

```go [provide_tokens.go]
var ThemeStateEnv = ui.NewEnvKey[*ui.State[Theme]](nil)

// Root — provide the stable *ui.State[Theme] once:
ui.Provide(c, ThemeStateEnv, model.Theme, func() {
	MainWorkspace(c) // Intermediate ui.Memo panes stay completely skipped
})

// Deep leaf scope — wakes directly when model.Theme.Set(...) runs:
ui.Scope(c, func(c *ui.Ctx) {
	theme := ThemeStateEnv.Get(c).Get(c)
	ui.Text(c, "Status").Fg(theme.Text)
})
```

### Choosing Between `State`, `UseState`, `Use`, and `Provide`

| Primitive | Ownership and Lifetime | Invalidation Scope | Best For |
| :--- | :--- | :--- | :--- |
| **`ui.State[T]`** / **`ui.NewState`** | App model outside builder; shareable across windows and flyouts. | Only scopes calling `.Get(c)`. | Document models, shared app state, background service bridges. |
| **`ui.Use[T](c, init...)`** | Component-local `*T` struct; LIFO `Dispose()`/`Close()` on unmount. | Driven by embedded `ui.State[T]` fields. | Grouping a widget's `State`, `Ref`, `ScrollState`, and cleanup handles in 1 allocation. |
| **`ui.UseState(c, v)`** | Component-local `*ui.State[T]` with non-zero initial value. | Only scopes calling `.Get(c)`. | Single local flag or counter in a small widget. |
| **`ui.Provide(c, key, val, body)`** | Ancestor-pushed value (or `*ui.State[T]` pointer). | Descendant readers (or leaf `.Get(c)` subscribers). | Design tokens, section theme overrides, ambient `WithFg`/`WithDisabled`. |

## 8. Imperative Handles (`*ui.Ref`) and Targeted O(1) Focus

Attach a zero-value embeddable `*ui.Ref` to any node with `h.Ref(r)` when you need imperative control or surgical focus tracking:

- **Goroutine-safe commands (`Focus`, `Blur`, `ScrollIntoView`, `RequestDraw`):** Run on a zero-alloc inline fast-path on the UI thread, auto-marshal via `Root.Post` from background goroutines, and queue a same-frame post-layout focus transition if `Focus()` is called during build.
- **Targeted O(1) focus reads (`IsFocused(c)`, `IsFocusVisible(c)`, `FocusWithin(c)`):** Passing `c` subscribes **only** to that node's focus state—moving focus wakes only the losing and gaining scopes (and `FocusWithin` walks both physical ancestors and `PortalOpts.AnchorRef` logical portal chains). Pass `nil` in event handlers for a non-subscribing UI-thread read.

```lineform
@title "*ui.Ref Goroutine Commands & O(1) Targeted Focus Wake"

col gap=1.6 align=stretch {
  cmd: group "Goroutine-Safe Commands (Focus / Blur / ScrollIntoView / RequestDraw)" {
    grid cols=2 col_gap=2.2 row_gap=1.3 {
      bg: box "Background Goroutine" fill=dots row=1 col=1 detail="Calls ref.Focus() or ref.RequestDraw() off-thread"
      post: box "Root.Post Queue" sub="Auto-marshaled" row=1 col=2 detail="Wakes surface cleanly without rebuilding root"
      uith: box "UI Thread Handler" fill=solid row=2 col=1 detail="Runs inline with zero allocation"
      node: box "Bound Arena Node" sub="Generation-checked ID" accent row=2 col=2 detail="Ignores commands safely if node unmounted"
    }
  }
  foc: group "O(1) Targeted Focus Reads (IsFocused / IsFocusVisible / FocusWithin)" {
    row gap=1.8 align=center {
      old: box "Losing Scope" sub="Only wakes old focus" color=yellow detail="Scopes subscribed to other refs stay untouched"
      mgr: box "Focus Transition" sub="old/new + AnchorRef" accent fill=solid detail="Diffs previous and next focus chains in O(depth)"
      nw: box "Gaining Scope" sub="Only wakes new focus" color=green detail="Rebuilds only the newly focused scope"
    }
  }
}

cmd.bg -> cmd.post -> cmd.node
cmd.uith -> cmd.node "0-alloc fast-path"
foc.mgr -> foc.old "blur" style=signal
foc.mgr -> foc.nw "focus" style=signal accent
```

```go [ref_focus.go]
inputRef := ui.Use[ui.Ref](c)

ui.Box(c).Ref(inputRef).Focusable().
	Border(ui.Stroke(2, pickFocusBorder(inputRef.IsFocusVisible(c)))).
	Body(func() {
		ui.Text(c, "Focusable box")
	})
```

For `Bounds()`, `ContentBounds()`, `Key()`, and `FocusOpts` details, see the [Roots, Scopes, and State Reference](/reference/core/roots-scopes-and-state) and [Input, Focus, and DnD](/guides/core/input-focus-and-dnd).

## Scope-Bound Background Work (`ui.Task`)

Never spawn raw `go func()` inside a builder—it launches a new goroutine on every rebuild and leaks after unmount. Instead, bind async work to a scope and a comparable `key`:

- **`ui.Task[K comparable](c, key, fn func(ctx context.Context))`** starts `fn` with a child of `RootOpts.Context`. Rebuilding with the same `key` is a no-op; changing `key` cancels the prior `ctx` non-blocking and starts a fresh goroutine; unmounting or `root.Detach()` cancels `ctx` deterministically.
- **`ui.UseAsync[K, T](c, key, fn, opts...)`** layers an atomic `Data`/`Err`/`Loading`/`Ready` snapshot, a **monotonic sequence guard** that drops stale out-of-order responses, optional `Debounce` and `KeepPreviousData`, and a goroutine-safe `Reload()` callback on top of `ui.Task`. Passing `fn == nil` cancels any in-flight request without spawning a goroutine.

```lineform
@title "ui.Task & ui.UseAsync: Cancel, Debounce & Sequence Guard"

sequence gap=1.6 {
  sc: box "UI Scope"
  slot: box "Async / Task Slot"
  g1: box "Goroutine #1"
  g2: box "Goroutine #2"

  sc -> slot "UseAsync(key=\"a\")"
  slot -> g1 "spawn(ctx1, seq=1)"
  sc -> slot "key=\"ab\" (re-render)"
  slot -> g1 "cancel(ctx1)" style=dashed color=red
  slot -> g2 "debounce -> spawn(seq=2)" accent
  g1 --> slot "late reply (seq 1 != 2 -> drop)" color=yellow
  g2 -> slot "commit Data (seq 2)" color=green
  slot -> sc "State.Set wakes scope" style=signal accent
}
```

::code-group

```go [search_async.go]
// Declarative debounced fetch with stale-response guard & Reload():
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

```go [save_task.go]
// Action-triggered work: gate ui.Task behind an incrementing request ID:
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
				return // Superseded by newer save or canceled on unmount
			}
			s.Err.Set(err)
			s.Saving.Set(false)
		})
	}

	ui.Box(c).Disabled(s.Saving.Get(c)).OnClick(func(*ui.InputEvent) {
		s.ReqID.Update(func(id uint64) uint64 { return id + 1 })
	}).Body(func() {
		ui.Text(c, "Save")
	})
}
```

::

For graceful shutdown and deterministic tests, `*ui.Root` exposes `ActiveTasks()` and `WaitTasks(ctx)`. Never capture `*ui.Ctx` inside a task—publish results through `*ui.State[T]` or `*ui.Ref`.

## 10. Declarative Timers (`c.WakeAfter`)

Rather than spawning `time.Ticker` goroutines, `ui.Root` maintains a **single per-root min-heap timer scheduler** synchronized with `c.Now()` and headless `uitest`'s virtual clock.

Calling **`c.WakeAfter(delay)`** schedules the active scope to rebuild after `delay`. It is **non-positional and conditional-safe**: call it inside any `if` branch with zero hook-order constraints. If called multiple times during one scope build, the earliest deadline wins; when the scope stops calling `WakeAfter` or unmounts, no timer remains armed.

```lineform
@title "c.WakeAfter: Single Per-Root Min-Heap Scheduler"

col gap=1.6 align=center {
  scopes: group "Active Scopes (Conditional-Safe)" badge="NO HOOK SLOT" dir=lr gap=2.0 align=stretch {
    sc1: box "Debounce Scope" sub="if dirty: WakeAfter(200ms)" detail="Safe inside conditional branches; no positional hook slot"
    sc2: box "Clock / Toast Scope" sub="WakeAfter(1s)" detail="Re-arms itself each tick while active"
  }
  sched: group "Per-Root Scheduler (0 Goroutines)" badge="MIN-HEAP" dir=lr gap=1.4 align=center {
    clk: box "VSync / uitest Clock" sub="advanceTimers(now)" fill=dots detail="Deterministic under (*uitest.TestRoot).Advance(d)"
    heap: store "Per-Root Min-Heap" sub="Earliest deadline wins\n0 background timers" accent fill=solid detail="Single heap per ui.Root; zero background timers when idle"
    dis: box "Auto-Disarm" sub="No call / unmount -> idle" color=green detail="Zero wakeups/sec once a scope stops requesting deadlines"
  }
}

scopes.sc1#s -> sched.heap#n "arm"
scopes.sc2#s -> sched.heap#n "arm"
sched.clk#e -> sched.heap#w "pop <= now" style=signal accent
sched.heap#e --> sched.dis#w "not re-armed" style=dashed
```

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
		OnChange:    func(string) { s.EditedAt = c.Now() },
	})

	// Declarative 200ms debounce — zero goroutines, deterministic in uitest:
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

## 11. Choosing L2 Scopes vs. L1 GPU Motion

Keeping high-frequency visuals in L1 and discrete data in narrow L2 scopes is the single biggest lever for smooth 120 Hz performance. Rebuilding a root scope (`> 20` nodes) or a heavy child scope (`> 32` nodes, or `> 20` nodes taking `> 500 µs` across 3 consecutive animated frames) emits an [`l2_anim_heavy_scope`](/reference/tooling/diagnostics) dev warning; hammering root rebuilds (`> 32` nodes `>= 10` times in `250 ms`) emits `frequent_root_rebuild`.

```lineform
@title "Choosing L2 Reactive Scopes vs. L1 GPU Motion"

col gap=1.6 align=center {
  q1: diamond "Changing structure/text\nor 60–120 Hz visual?"
  row gap=2.8 align=stretch {
    l2: group "L2 Reactive Path" badge="GO BUILD" {
      col gap=1.2 align=stretch {
        l2_sc: box "Narrow ui.Scope" sub="State.Get(c) · ui.Textf\nKeep <=20 nodes if live" fill=solid detail="Best for discrete data, conditional trees, and lists"
        l2_obs: box "control.ObservedText" sub="1-node leaf for L1 text" color=cyan detail="Formats an L1 ui.Channel without tripping l2_anim_heavy_scope"
      }
    }
    l1: group "L1 GPU / Canvas (0 L2 Rebuilds)" badge="120 HZ" accent {
      col gap=1.2 align=stretch {
        l1_vis: box "Interactive / Animate\n/ Spring + Node.Bind()" sub="Hover, FLIP, color, curves" color=green fill=solid detail="Stepped in L1 ChannelBank on vsync with zero Go rebuilds"
        l1_draw: box "Ref.RequestDraw()" sub="0-layout Canvas repaint" color=blue detail="Re-records Node.Draw / DrawOver for charts and waveforms"
      }
    }
  }
}

q1#s -> l2.l2_sc#n "discrete data"
q1#w -> l2.l2_obs#w "live L1 number"
q1#s -> l1.l1_vis#n "visual / hover" style=signal accent
q1#e -> l1.l1_draw#e "custom plot" style=signal
```

| Mechanism | Re-runs Go Builder? | Runs Layout? | Best For |
| :--- | :---: | :---: | :--- |
| **`st.Get(c)` in narrow `Scope` / `Memo`** | Subscribed scopes only | Only if layout facets change | Data, text, conditional branches, structural/list updates. |
| **`h.Interactive(...)` / `h.Animate(...)`** | **No** | **No** | Hover/press/focus rings, implicit GPU visuals, and FLIP layout transitions. |
| **`ui.Spring` / `ui.Transition` + `h.Bind()`** | **No** | **No** | Linked multi-node 60–120 Hz curves and scroll parallax ([Motion Guide](/guides/motion/motion)). |
| **[`control.ObservedText`](/reference/kit/control)** | **1-node leaf** | Text only | Live rolling counters or percentages driven by an L1 `ui.Channel`. |
| **`ref.RequestDraw()`** | **No** | **No** | Re-recording [`Node.Draw`](/guides/graphics-and-shaders/canvas-images-and-svg) canvases (charts, waveforms, CAD). |
| **`win.Update(fn)` / `win.Invalidate()`** | Full root | Yes | Coarse fallback for non-`ui.State` Go structs (avoid on hot loops). |

::callout{type="note" title="Thread safety and panic boundaries"}
Etch has no `ui.Dispatch` function: mutate `*ui.State[T]`, `*ui.Ref` commands, or `*ui.ScrollState` directly from any goroutine, or marshal UI-thread work with `root.Post(fn)` / `etch.RunOnMain(fn)` (see [App and Windows](/guides/core/app-and-windows)). Etch does **not** recover panics in builders, handlers, `ui.Task`, or `Root.Post`—see the full thread-safety matrix and panic contract in the [API Reference Overview](/reference).
::

## Common Anti-Patterns

1. **Reading high-frequency `State.Get(c)` or `ch.Observe(c)` at the root:** Rebuilds the entire window every tick and triggers `l2_anim_heavy_scope` / `frequent_root_rebuild`. Push reads into a `<= 20`-node leaf `ui.Scope`, use [`control.ObservedText`](/reference/kit/control) for L1 numeric text, or animate via `Interactive` / `Animate` / `Bind()`.
2. **Storing `ui.Node`, `*ui.Ctx`, `ui.Channel`, or reactive `ui.Color` in structs:** They are build-pass scratch values. Persist `*ui.State[T]`, `*ui.Ref`, `*ui.ScrollState`, or `c.Resources()`.
3. **Calling `st.Get(c)` inside `OnClick`, `OnKeyDown`, or `ui.Task`:** Event handlers and tasks run outside build passes—use `st.Peek()` or atomic `st.Update(fn)`.
4. **Re-entering `s` inside `s.Update(fn)` (or using `Set(Peek() + 1)`):** `Update` holds `s`'s lock across `fn`, so calling `Get`/`Peek`/`Set`/`Update`/`Touch` on `s` inside `fn` deadlocks. Keep `fn` pure and prefer `Update` over non-atomic `Set(Peek() + 1)`.
5. **Skipping positional hooks conditionally without `ui.Key`:** Put widget state in one top-level `ui.Use[stateStruct](c)`, or wrap conditional `Use`/`Task`/`UseAsync` branches in `ui.Key`.
6. **Capturing mutable parent locals inside `ui.Memo`:** `Memo` skips `fn` when `props == prevProps`, leaving captured locals silently stale. Pass a named function with explicit comparable `props`.
7. **Calling `ui.NewState(...)` or `go func()` inside a builder:** Both re-execute on every rebuild, wiping state or leaking goroutines. Use `ui.Use` / `ui.UseState` and `ui.Task` / `ui.UseAsync`.
8. **Keying `ui.For` by slice index:** Inserting or deleting at index `0` shifts every row's identity, corrupting focus, `Use` state, and FLIP motion. Always key by a stable domain ID.

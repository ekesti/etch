# Etch — AI Coding Agent Guide

Start here before editing or generating Go code for `ekesti.dev/etch`.

**Read first:**
- [`llms.txt`](llms.txt) — token-budgeted task-to-file router across all docs.
- [`docs/content/agent-guide.md`](docs/content/agent-guide.md) — canonical import map, anti-hallucination rules, invariants, and verification loop.
- [`docs/content/reference/packages.md`](docs/content/reference/packages.md) — package layout and tier import DAG (`internal/*` is forbidden for apps and examples).

## Architecture & Conventions

Etch is strictly layered and pure Go (`CGO_ENABLED=0`) across macOS, Windows, and Linux Wayland:

- **Platform, System & Text:** `etch`, `sys/*`, `native/*`, `gfx/text`, `i18n`
- **L0 GPU Scene & Graphics:** `gfx/gpu`, `gfx/geom`, `gfx/svg`, AOT `*.etch.wgsl` shaders
- **L1 Motion:** `motion` (springs, tweens, scroll physics, hover leases, FLIP)
- **L2 Retained UI:** `ui` (reactive scopes, arena layout, `Canvas`, `Image`, `Shader`, `ui/uitest`)
- **L3 Headless Kit:** `kit/control`, `kit/edit`, `kit/focus`, `kit/nav`, `kit/overlay`, `kit/pane`, `kit/collection`
- **Toolchain:** `cmd/etch` (use via `go tool etch`, added once with `go get -tool ekesti.dev/etch/cmd/etch`)

**State style (MV):** prefer SwiftUI-style Model + View over separate ViewModels.
- `ui.State[T]`, `ui.Ref`, and `ui.ScrollState` are zero-value embeddable. For view-local state, embed them in a small struct retained with `ui.Use[myState](c)` (or use `ui.UseState(c, initial)` for a single primitive) and mutate with `state.Set(v)` / `state.Update(fn)` / `state.Touch()`.
- For shared app state or services, use a plain `Model` struct pinned with `ui.Use[Model](c, initModel)` — never `if m == nil { m = NewModel() }`, which resets state on rebuild.
- Reusable headless controller/state helpers (`Use*` such as `UseTableState`, `UseTreeState`, `UseToastStore`, `UseSidebarState`, `UsePanelGroupState`, `UseTextBuffer`, `UseSelectionModel`) live in L3 `kit/*`, not L2 `ui`.

## Non-Negotiable Rules

1. **Verify exact public APIs:** always use `ekesti.dev/etch` (prefer `ekesti.dev/*` vanity import paths unless a proxy/tool has issues resolving them), and never import `internal/*` from app or example code. Check [`docs/content/reference/`](docs/content/reference/index.md) before inventing names: children mount inside `.Body(func() { ... })` (including directly after `.Bind().*` via `NodeBindings.Body`), formatted text uses `ui.Textf(c, format, args...)` with explicit `state.Get(c)` (prefer `control.ObservedText` for live L1 `Channel` text), reusable node decorators compose left-to-right with `h.Apply(fn1, fn2)` (pass package-level/non-capturing funcs in hot loops), padding is `.PadAll`/`.PadXY`/`.Pad`, colors use `ui.Hex`/`ui.RGBA` (0..1 floats)/`ui.Transparent()`, image uploads use `c.Resources()` (`ImageStore`), and window state persistence uses `etch.WindowOptions.StateKey`.
2. **Respect layout & style invariants:** `ui.Pct(0.5)` is `[0, 1]` (not `0..100`), flex `Shrink` defaults to `0`, `GridPlacement` is 1-based, `ui.AlignAuto` is zero (defaults to `AlignStart` in flex and `AlignStretch` in `Grid`), `ui.Visual` and `ui.PresenceVisual` are immutable value types (always assign returns), `.Radius` does not clip children without `.Clip(ui.ClipRounded)`, and avoid `Fill`/`Pct`/`Spacer` along a `.Scroll()` axis (`scrollUnbounded = 1e6` DIP). Multi-child `ui.Scope` inside `Row`/`Col` inherits direction, gap, and cross-alignment.
3. **Preserve scope & threading safety:** one call-signature rule across L2 — methods taking `c *ui.Ctx` (`st.Get(c)`, `ref.IsFocused(c)`, `envKey.Get(c)`, `scroll.OffsetY(c)`) participate in the build pass and subscribe the active scope; methods taking no `c *ui.Ctx` (`st.Peek()`, `st.Set(v)`, `st.Update(fn)`, `st.Touch()`, `ref.Focus()`, `ref.Blur()`, `ref.ScrollIntoView()`, `ref.RequestDraw()`, `scroll.ScrollTo(...)`) are non-subscribing and goroutine-safe (prefer `st.Update(fn)` over `st.Set(st.Peek()+1)` for atomic read-modify-write, and never re-enter `st` inside `fn` since `st`'s lock is held) — **except** `ref.Bounds()`/`ref.ContentBounds()`/`ref.Key()`, which read live arena state on the UI thread only (returning scrolled, transformed surface DIPs). Use narrow `ui.Scope(c, fn)` or named-function `ui.Memo(c, props, fn)`, `ui.Use[T]` (`Dispose()`/`Close()`) for LIFO unmount cleanup, `ui.UseAsync` / `ui.Task` for canceled async work, `c.WakeAfter(delay)` for declarative deadlines, and `c.Env()`/`c.TextScale()`/`c.HighContrast()` (auto-subscribing) or `ui.Provide` (`ui.WithFg`, `ui.WithDisabled`, `ui.WithTextStyle`) for shared tokens.
4. **Run codegen before raw `go` commands:** `go tool etch dev` and `go tool etch build` run codegen automatically, while raw `go build`/`go test` do **not**. Run `go tool etch shaders` after editing `*.etch.wgsl` and `go tool etch i18n gen` after editing `locales/*.json`. Never pass inline closures to `WithSoftware`.
5. **Pure Go & Wayland-only Linux:** keep builds `CGO_ENABLED=0` (`-race` requires `CGO_ENABLED=1`). Linux desktop windows require Wayland (`WAYLAND_DISPLAY`); always use headless `ui/uitest` (never `Xvfb`) in tests and CI. When changing platform code, check `*_darwin.go`, `*_windows.go`, and `*_linux.go` counterparts.

## Documentation Map

| Topic | In-Repo Doc |
| :--- | :--- |
| Full docs hub & reading paths | [`docs/content/01-overview.md`](docs/content/01-overview.md) |
| Install, quickstart & notes tutorial | [`installation.md`](docs/content/guides/getting-started/installation.md) · [`quickstart.md`](docs/content/guides/getting-started/quickstart.md) · [`tutorial-notes-app.md`](docs/content/guides/getting-started/tutorial-notes-app.md) |
| App, windows, flyouts & portals | [`app-and-windows.md`](docs/content/guides/core/app-and-windows.md) · [`flyouts-and-portals.md`](docs/content/guides/core/flyouts-and-portals.md) |
| Roots, scopes, state, layout & styling | [`roots-scopes-and-state.md`](docs/content/guides/core/roots-scopes-and-state.md) · [`layout.md`](docs/content/guides/core/layout.md) · [`styling-and-chrome.md`](docs/content/guides/core/styling-and-chrome.md) |
| Input, focus, IME, DnD & text | [`input-focus-and-dnd.md`](docs/content/guides/core/input-focus-and-dnd.md) · [`text-and-rich-text.md`](docs/content/guides/core/text-and-rich-text.md) |
| Motion, presence, FLIP & scroll | [`motion.md`](docs/content/guides/motion/motion.md) · [`presence-and-flip.md`](docs/content/guides/motion/presence-and-flip.md) · [`scroll-and-pan.md`](docs/content/guides/motion/scroll-and-pan.md) |
| Headless `kit/*` widgets | [`index.md`](docs/content/guides/kit/index.md) · [`control.md`](docs/content/guides/kit/control.md) · [`edit.md`](docs/content/guides/kit/edit.md) · [`collection.md`](docs/content/guides/kit/collection.md) · [`nav.md`](docs/content/guides/kit/nav.md) · [`overlays-and-focus.md`](docs/content/guides/kit/overlays-and-focus.md) · [`pane.md`](docs/content/guides/kit/pane.md) |
| Canvas, images, SVG, WGSL & GPU IO | [`canvas-images-and-svg.md`](docs/content/guides/graphics-and-shaders/canvas-images-and-svg.md) · [`shaders-wgsl-aot.md`](docs/content/guides/graphics-and-shaders/shaders-wgsl-aot.md) · [`external-textures-gpu-io.md`](docs/content/guides/graphics-and-shaders/external-textures-gpu-io.md) · [`backends-and-performance.md`](docs/content/guides/graphics-and-shaders/backends-and-performance.md) |
| Menus, dialogs, shell, i18n & native | [`menus-dialogs-and-clipboard.md`](docs/content/guides/platform-and-system/menus-dialogs-and-clipboard.md) · [`shell-and-desktop.md`](docs/content/guides/platform-and-system/shell-and-desktop.md) · [`i18n-and-localization.md`](docs/content/guides/platform-and-system/i18n-and-localization.md) · [`native-platform.md`](docs/content/guides/platform-and-system/native-platform.md) |
| DevTools, `ctl`, `ui/uitest` & troubleshooting | [`live-mode-and-devtools.md`](docs/content/guides/tooling-and-testing/live-mode-and-devtools.md) · [`ctl-automation-and-probing.md`](docs/content/guides/tooling-and-testing/ctl-automation-and-probing.md) · [`testing-with-uitest.md`](docs/content/guides/tooling-and-testing/testing-with-uitest.md) · [`troubleshooting.md`](docs/content/guides/tooling-and-testing/troubleshooting.md) |
| Architecture, CLI & API Reference | [`architecture.md`](docs/content/02-architecture.md) · [`tooling/cli.md`](docs/content/reference/tooling/cli.md) · [`reference/core/`](docs/content/reference/core/index.md) · [`reference/motion/`](docs/content/reference/motion/index.md) · [`reference/kit/`](docs/content/reference/kit/index.md) · [`reference/graphics/`](docs/content/reference/graphics/index.md) · [`reference/platform/`](docs/content/reference/platform/index.md) · [`reference/tooling/`](docs/content/reference/tooling/index.md) |

## Reference Examples

See [`examples/README.md`](examples/README.md) for the full 13-example index and feature coverage matrix. Start from the closest example when implementing a pattern:

| Pattern | Example |
| :--- | :--- |
| Minimal counter & light/dark `Env` | [`examples/hello`](examples/hello) |
| Keyed `ui.For`, forms & todo state | [`examples/counter-todo`](examples/counter-todo) · [`examples/controls-forms`](examples/controls-forms) |
| Flex / `ZStack` / `Wrap` / clipping / scroll | [`examples/layout-gallery`](examples/layout-gallery) |
| Tabs, split panes, menus, dialogs, sheet, toasts, flyouts | [`examples/overlays-nav`](examples/overlays-nav) |
| Drag-and-drop, file drop, `OnPan`, clipboard | [`examples/dnd-clipboard`](examples/dnd-clipboard) |
| Springs, `Animate`, `Interactive`, `Bind()`, `Presence`, `ReduceMotion` | [`examples/motion-physics`](examples/motion-physics) |
| `Canvas`, SVG tinting, procedural `ui.Image` | [`examples/canvas-svg`](examples/canvas-svg) |
| AOT `*.etch.wgsl` shader + software fallback | [`examples/shader-studio`](examples/shader-studio) |
| Theme, `i18n`, dialogs, shell, updater | [`examples/system-desktop`](examples/system-desktop) |
| Virtualized 50k-row table | [`examples/virtual-table`](examples/virtual-table) |
| Full multi-window workspace app | [`examples/workspace-app`](examples/workspace-app) |

Run any binary example with `go run ./examples/<name>` and test all with `CGO_ENABLED=0 go test ./examples/...` (`examples/showcase` is a library package tested via `go test`).

## Verification Workflow

In this repo, enter the reproducible Nix dev shell from [`flake.nix`](flake.nix) via `direnv exec . <cmd>` (or `direnv allow`).

```sh
go tool etch shaders && go tool etch i18n gen  # whenever *.etch.wgsl or locales/*.json changed
CGO_ENABLED=0 go build ./...                   # zero-CGO compile gate
CGO_ENABLED=0 go vet ./...                     # static checks (add GOOS/GOARCH to cross-vet)
CGO_ENABLED=0 go test -count=1 ./...           # headless uitest suite (supports t.Parallel())
CGO_ENABLED=1 go test -race -count=1 ./ui/... ./kit/... ./internal/rt/... ./internal/update/... ./sys/... ./examples/... ./cmd/etch/...
```

For cross-platform changes, verify `GOOS=linux`, `GOOS=darwin`, and `GOOS=windows` with `CGO_ENABLED=0 go build ./... && go vet ./...` (matching [`.github/workflows/ci.yml`](.github/workflows/ci.yml)).

For live UI inspection, run `go tool etch dev --live` (or set `ETCH_PROBE_ADDR=127.0.0.1:0`) and gate with:

```sh
go tool etch ctl --json chain 'audit layout' 'audit idle' 'warnings' 'screenshot --out /tmp/check.png'
```

## Contributing Changes

- Keep `examples/` free of `internal/` imports (enforced by CI).
- Preserve existing `gofmt` formatting; only format files you touch.
- For `internal/gpu/software`, keep sampling and rendering deterministic and slot-invariant.
- For `cmd/etch/internal/devcmd`, keep child builds pure Go (`CGO_ENABLED=0`) with `PWD` aligned to `cmd.Dir`.

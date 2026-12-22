+++
title = "Tutorial: Build a Multi-Pane Notes App"
nav_title = "Notes App Tutorial"
description = "Build Folio, a complete pure-Go multi-pane desktop Notes app with fine-grained reactive state, keyed FLIP lists, split panes, editors, native menus and dialogs, headless ui/uitest tests, plus optional i18n and custom WGSL shaders."
+++

# Tutorial: Build a Multi-Pane Notes App

Build **Folio**, a pure-Go multi-pane Notes app :badge[CGO_ENABLED=0]{variant="accent"} :badge[L2 + L3]{variant="info"}. Steps **1–6** produce a tested, bundled desktop app; Steps **7–8** add optional compiled `i18n` and a custom `.etch.wgsl` shader.

For coding agents automating edits or verifying layout/parity gates, pair this tutorial with the [Agent Guide](/agent-guide) and the nested [API Reference](/reference).

## Step-to-Topic Quick Index

| Step | Topic and Anchor | Files | Key APIs and Commands |
| :--- | :--- | :--- | :--- |
| **Step 1** | [Project Layout and `etch.json`](#step-1-project-layout-and-etchjson) | `go.mod`, `etch.json` | `go mod init`, `go get -tool`, `etch.json` |
| **Step 2** | [Reactive State Model](#step-2-reactive-state-model-notesmodelgo) | `notes/model.go` | `ui.NewState`, `State.Update`, zero-value `ui.ScrollState`, `ShowToast` revision counter |
| **Step 3** | [Multi-Pane UI, Editors, Motion, and FLIP](#step-3-multi-pane-ui-lists-editors-motion-presence-and-flip-notesviewgo) | `notes/view.go` | `ui.Provide`, `ui.Scope`, `ui.For`, `pane.SplitPane`, `pane.ScrollArea`, `edit.TextInput`, `edit.TextArea`, `ui.Grid`, `ui.Presence`, `c.WakeAfter`, `h.Animate` |
| **Step 4** | [Native Menus, Dialogs, and Entry Point](#step-4-native-menus-dialogs-and-entry-point-maingo) | `main.go` | `etch.App`, `etch.NewWindow`, `sys/menu`, `sys/dialog` |
| **Step 5** | [Headless Deterministic Tests (`ui/uitest`)](#step-5-headless-deterministic-tests-with-uiuitest) | `notes/view_test.go` | `uitest.NewTestRoot`, `ClickTestID`, `TypeInto`, `Settle`, `AssertNoDevWarnings`, `AssertAuditRebuildParity` |
| **Step 6** | [Bundle and Package for Release](#step-6-bundle-and-package-for-release) | `dist/` | `go tool etch build --bundle`, `go tool etch package` |
| **Step 7** :badge[Optional]{variant="info"} | [Compiled `i18n` Localization Catalogs](#step-7-optional-compiled-i18n-localization-catalogs) | `locales/*.json` | `go tool etch i18n gen`, `go tool etch i18n check --strict`, `sys/locale` |
| **Step 8** :badge[Optional]{variant="info"} | [Custom `.etch.wgsl` AOT Shader](#step-8-optional-custom-etchwgsl-aot-shader-with-typed-params) | `shaders/paper_glow.etch.wgsl`, `shaders/doc.go` | `go tool etch shaders`, `ui.Shader`, `UniformChannels`, typed `Params` |

## Step 1: Project Layout and `etch.json`

Create the module and folder structure *(optional Steps 7 and 8 add `locales/` and `shaders/` later)*:

::file-tree
+++
title = "folio/"
+++
- `go.mod` — Go 1.27.3+ module manifest (including `tool ekesti.dev/etch/cmd/etch`)
- `etch.json` — App bundle metadata for `go tool etch dev` and `go tool etch build`
- `main.go` — Native menus, dialogs, and `etch.App` entry point
- `notes/`
  - `model.go` — Fine-grained reactive `Store` and `Note` model
  - `view.go` — Multi-pane UI, editors, motion, `Presence`, and FLIP
  - `view_test.go` — Deterministic headless `ui/uitest` suite
::

Initialize the module, add the project-scoped `etch` CLI tool, and create `etch.json` so [`go tool etch dev`](/guides/tooling-and-testing/live-mode-and-devtools) and `go tool etch build --bundle` pick up your app metadata automatically:

::code-group

```sh [init.sh]
mkdir -p folio/notes
cd folio
go mod init example.com/folio
go get ekesti.dev/etch
go get -tool ekesti.dev/etch/cmd/etch
```

```json [etch.json]
{
  "name": "Folio",
  "slug": "folio",
  "id": "com.example.folio",
  "version": "1.0.0",
  "main": ".",
  "out": "dist",
  "macos": {
    "minVersion": "13.0",
    "category": "public.app-category.productivity"
  },
  "linux": {
    "comment": "Fast native notes app built with Etch",
    "categories": ["Office", "Utility"]
  }
}
```

::

See the [CLI Reference](/reference/tooling/cli) for the full `etch.json` schema.

## Step 2: Reactive State Model (`notes/model.go`)

Design the model so **fine-grained mutations only wake the scopes that depend on them**:

```lineform inspector
@title "Fine-Grained Store & Note State Graph"

row gap=1.8 align=center {
  st: record "Store (*ui.State Cells)" color=cyan detail="Shared list, selection, filter query, split ratio, and toast state" {
    notes: "Notes []*Note" color=cyan
    query: "Query string" color=cyan
    sel: "SelectedID int" color=cyan
    ratio: "SplitRatio float32" color=blue
    toast: "ToastText · ToastRev" color=yellow
  }
  scopes: group "Subscribed UI Scopes" badge="ISOLATED" gap=1.0 {
    list: box "Sidebar ui.For" sub="Notes · Query · Count" color=cyan detail="Rebuilds only when list membership or search query changes"
    row_u: box "Single NoteRow" sub="Title · Body · Pinned" accent detail="Only the edited note row updates; sibling rows never rebuild"
    ed_u: box "Editor & Metrics" sub="SelectedID · Body" color=green detail="Isolated TextArea and 3-col Words/Chars/Lines footer scope"
    tst_u: box "Toast Scope" sub="ToastText · ToastRev" fill=dots color=yellow detail="Resets c.WakeAfter(2.4s) and drives ui.Presence enter/exit"
  }
  note: record "Per-Note *ui.State Cells" color=green accent detail="Each *Note owns independent *ui.State cells for zero sibling fan-out" {
    pin: "Pinned bool" color=magenta
    title: "Title string" color=green
    body: "Body string" color=green
  }
}

st.notes#e -> scopes.list#w style=signal color=cyan
st.query#e -> scopes.list#w style=dashed color=cyan
st.sel#e -> scopes.ed_u#w style=dashed color=cyan
st.toast#e -> scopes.tst_u#w style=signal color=yellow
note.pin#w -> scopes.row_u#e style=dashed color=magenta
note.title#w -> scopes.row_u#e style=signal color=green
note.body#w -> scopes.ed_u#e style=signal color=green

note scopes "Sibling NoteRows never rebuild on edits" side=s n=1

@step "1. Typing in Editor" focus=[note, scopes.row_u, scopes.ed_u] wires=[note.title->scopes.row_u, note.body->scopes.ed_u] caption="Editing Title or Body wakes only the active NoteRow and Editor/Metrics scopes — sibling rows stay untouched."
@step "2. Pinning & Filtering" focus=[st, note, scopes.list, scopes.row_u] wires=[st.notes->scopes.list, st.query->scopes.list, note.pin->scopes.row_u] caption="TogglePin sorts Notes and toggles Pinned; keyed ui.For reuses NoteRows and FLIP-animates on L1."
@step "3. Toast Notification" focus=[st, scopes.tst_u] wires=[st.toast->scopes.tst_u] caption="ShowToast bumps ToastRev, waking only the isolated Toast ui.Scope and re-arming c.WakeAfter(2.4s)."
```

- Each `Note` holds its own `Title *ui.State[string]`, `Body *ui.State[string]`, and `Pinned *ui.State[bool]`. Typing in the editor updates only the active note's `Body` and its sidebar row preview—never rebuilding sibling rows.
- List membership (`Notes`), search query (`Query`), selection (`SelectedID`), split ratio (`SplitRatio`), embedded zero-value `ScrollState`s, and toast state (`ToastText`, `ToastRev`) live on `Store`.
- `ShowToast(msg)` atomically increments `ToastRev` via `State.Update` so [`c.WakeAfter`](/reference/core/roots-scopes-and-state) resets the 2.4 s auto-dismiss deadline whenever a second toast arrives.

Create `notes/model.go`:

```go [notes/model.go]
package notes

import (
	"slices"
	"strings"
	"sync/atomic"

	"ekesti.dev/etch/ui"
)

type Note struct {
	ID     int
	Title  *ui.State[string]
	Body   *ui.State[string]
	Pinned *ui.State[bool]
}

type Store struct {
	nextID       atomic.Int64
	Notes        *ui.State[[]*Note]
	SelectedID   *ui.State[int]
	Query        *ui.State[string]
	SplitRatio   *ui.State[float32]
	ListScroll   ui.ScrollState // zero-value embeddable
	EditorScroll ui.ScrollState // zero-value embeddable
	ToastText    *ui.State[string]
	ToastRev     *ui.State[uint64]
}

func NewStore() *Store {
	s := &Store{
		Notes:      ui.NewState([]*Note(nil)),
		SelectedID: ui.NewState(0),
		Query:      ui.NewState(""),
		SplitRatio: ui.NewState[float32](0.30),
		ToastText:  ui.NewState(""),
		ToastRev:   ui.NewState[uint64](0),
	}
	first := s.CreateNote("Welcome to Etch 1.0", "Pure Go, zero CGO, direct Metal/D3D12/Vulkan rendering.\n\nTry pinning notes, resizing the split pane, or filtering the list.")
	s.CreateNote("Architecture Notes", "Retained arena UI -> display-rate motion runtime -> direct GPU renderers.")
	s.SelectedID.Set(first.ID)
	return s
}

func (s *Store) ShowToast(msg string) {
	s.ToastText.Set(msg)
	s.ToastRev.Update(func(v uint64) uint64 { return v + 1 })
}

func (s *Store) CreateNote(title, body string) *Note {
	id := int(s.nextID.Add(1))
	n := &Note{
		ID:     id,
		Title:  ui.NewState(title),
		Body:   ui.NewState(body),
		Pinned: ui.NewState(false),
	}
	list := slices.Clone(s.Notes.Peek())
	list = append([]*Note{n}, list...)
	s.Notes.Set(list)
	s.SelectedID.Set(id)
	return n
}

func (s *Store) TogglePin(id int) {
	list := slices.Clone(s.Notes.Peek())
	for _, n := range list {
		if n.ID == id {
			n.Pinned.Update(func(v bool) bool { return !v })
			break
		}
	}
	// Keep pinned notes sorted to the top; keyed rows will FLIP-animate smoothly.
	slices.SortStableFunc(list, func(a, b *Note) int {
		ap, bp := a.Pinned.Peek(), b.Pinned.Peek()
		if ap == bp {
			return 0
		}
		if ap {
			return -1
		}
		return 1
	})
	s.Notes.Set(list)
}

func (s *Store) DeleteNote(id int) {
	list := slices.Clone(s.Notes.Peek())
	idx := slices.IndexFunc(list, func(n *Note) bool { return n.ID == id })
	if idx < 0 {
		return
	}
	list = slices.Delete(list, idx, idx+1)
	s.Notes.Set(list)
	if s.SelectedID.Peek() == id {
		if len(list) > 0 {
			s.SelectedID.Set(list[min(idx, len(list)-1)].ID)
		} else {
			s.SelectedID.Set(0)
		}
	}
}

func (s *Store) Selected() *Note {
	id := s.SelectedID.Peek()
	for _, n := range s.Notes.Peek() {
		if n.ID == id {
			return n
		}
	}
	return nil
}

func (s *Store) Filtered(all []*Note, query string) []*Note {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return all
	}
	out := make([]*Note, 0, len(all))
	for _, n := range all {
		if strings.Contains(strings.ToLower(n.Title.Peek()), q) ||
			strings.Contains(strings.ToLower(n.Body.Peek()), q) {
			out = append(out, n)
		}
	}
	return out
}
```

See [Roots, Scopes, and State](/guides/core/roots-scopes-and-state) ([Reference](/reference/core/roots-scopes-and-state)).

## Step 3: Multi-Pane UI, Lists, Editors, Motion, Presence, and FLIP (`notes/view.go`)

Folio composes L2 layout primitives (`ZStack`, `Col`, `Row`, `Grid`, `ui.For`, `ui.Presence`) with L3 headless `kit/*` widgets (`pane.SplitPane`, `pane.ScrollArea`, `edit.TextInput`, `edit.TextArea`, `control.Button`):

```lineform inspector
@title "Folio Multi-Pane Window Wireframe (ZStack + SplitPane)"

manual {
  win: group "ui.ZStack (notes.Root) · Provide(themeCtx)" border=solid padding=0.9 {
    row gap=0.6 align=stretch {
      side: group "Sidebar · 30%" fill=dots color=cyan padding=0.7 {
        col gap=0.55 align=stretch {
          hdr: box "Folio Notes  [+ New]" color=cyan size=[10.2, 1.9] detail="Header row with app title and control.Button (+ New Note)"
          search: box "edit.TextInput" sub="Filter notes…" size=[10.2, 2.3] detail="Bound to store.Query for live filtering"
          list: group "ScrollArea + ui.For" border=dashed color=blue padding=0.5 {
            col gap=0.45 align=stretch {
              r1: box "Welcome to Etch" sub="★ pinned · FLIP" accent size=[9.0, 2.3] detail="Keyed by note.ID with AnimVisual | AnimPos FLIP spring"
              r2: region "Architecture Notes" sub="keyed NoteRow" size=[9.0, 2.1] detail="Each row subscribes only to its own Note cells"
            }
          }
          foot: region "ui.Scope · 2 notes" size=[10.2, 1.7] detail="Isolated note count scope (store.Notes)"
        }
      }
      sash: region "Sash" sub="4dp" fill=accent accent size=[2.0, 16.4] detail="Keyboard + pointer draggable SplitPane divider (store.SplitRatio)"
      ed: group "Editor Pane · 70%" border=solid color=blue padding=0.7 {
        col gap=0.55 align=stretch {
          bar: box "Title Input · Pin · Export · Delete" sub="56dp toolbar · control.Button" color=blue size=[17.0, 2.4] detail="edit.TextInput title plus Pin (SpringBouncy scale), Export, Delete buttons"
          body: region "edit.TextArea · Fill × Flex(1)" sub="Multiline note body (EditorScroll)" fill=hatch color=blue size=[17.0, 9.6] detail="Scrollable multiline editor bound to note.Body"
          grid cols=3 col_gap=0.45 {
            m1: region "Words" fill=dots color=green size=[5.35, 1.9] detail="ui.Grid TrackFr(1) footer metric"
            m2: region "Chars" fill=dots color=green size=[5.35, 1.9] detail="ui.Grid TrackFr(1) footer metric"
            m3: region "Lines" fill=dots color=green size=[5.35, 1.9] detail="ui.Grid TrackFr(1) footer metric"
          }
        }
      }
    }
  }
  toast: box "ui.Presence Toast" sub="WakeAfter 2.4s · Y+16" at=[23.2, 13.7] size=[10.7, 2.5] fill=solid color=magenta accent detail="Out-of-flow ZStack overlay: Absolute · InsetBottom(20) · InsetRight(20)"
}

dim win.side#s:0 .. win.side#s:1 "MinFirst 220dp (30%)" offset=1.8 color=cyan
dim win.ed#s:0 .. win.ed#s:1 "MinSecond 360dp (70%)" offset=1.8 color=blue
mark target toast#s:1 r=0.45 color=magenta
note win.sash "store.SplitRatio (0.30)" side=n n=1
note toast "Absolute · Inset(20)" side=e n=2
```

Both animations in Folio run in **L1 `ChannelBank` with zero L2 Go rebuilds** while in flight.

- **`ui.Provide` + `themeCtx`:** Pushes the Light/Dark palette down from the root scope so every descendant `ui.Scope` and `ui.For` row invalidates cleanly on theme toggles.
- **`pane.SplitPane` + `pane.ScrollArea`:** Resizable two-pane layout with keyboard/mouse sash control and GPU-accelerated overlay scrollbars ([Kit Pane Reference](/reference/kit/pane)).
- **`ui.For` + `h.Animate`:** Keyed rows (`func(n *Note) int { return n.ID }`) reuse retained subtrees across reorders; `.Animate(ui.Anim{Props: ui.AnimVisual | ui.AnimPos, Spring: ui.SpringSnappy()})` FLIP-animates rows smoothly on L1 ([Presence and FLIP Reference](/reference/motion/presence-and-flip)).
- **`edit.TextInput` and `edit.TextArea`:** Headless editors with UTF-16 IME, undo/redo, selection, clipboard, and isolated internal scopes ([Kit Edit Reference](/reference/kit/edit)).
- **`ui.Presence` + `c.WakeAfter`:** Keeps the floating toast mounted during its declarative `From` spring exit and unmounts cleanly on L1 settle. *(For multi-toast queues with actions and swipe-to-dismiss, see [`kit/overlay.Toaster`](/reference/kit/overlay).)*

Create `notes/view.go`:

```go [notes/view.go]
package notes

import (
	"fmt"
	"strings"
	"time"

	"ekesti.dev/etch/kit/control"
	"ekesti.dev/etch/kit/edit"
	"ekesti.dev/etch/kit/pane"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// Actions injects OS-backed operations (menus/dialogs) so notes.Root stays
// completely decoupled from OS windows and trivially testable in ui/uitest.
type Actions struct {
	OnExport func(note *Note)
	OnDelete func(note *Note)
}

type theme struct {
	bg, sidebarBg, surfaceBg, fg, muted, border, accent, accentSoft ui.Color
}

var themeCtx = ui.NewEnvKey(themeFor(false))

func themeFor(dark bool) theme {
	if dark {
		return theme{
			bg:         ui.Hex(0x0B1120),
			sidebarBg:  ui.Hex(0x111827),
			surfaceBg:  ui.Hex(0x1E293B),
			fg:         ui.Hex(0xF8FAFC),
			muted:      ui.Hex(0x94A3B8),
			border:     ui.Hex(0x334155),
			accent:     ui.Hex(0x818CF8),
			accentSoft: ui.RGBA(0.506, 0.549, 0.973, 0.18),
		}
	}
	return theme{
		bg:         ui.Hex(0xFFFFFF),
		sidebarBg:  ui.Hex(0xF8FAFC),
		surfaceBg:  ui.Hex(0xF1F5F9),
		fg:         ui.Hex(0x0F172A),
		muted:      ui.Hex(0x64748B),
		border:     ui.Hex(0xE2E8F0),
		accent:     ui.Hex(0x4F46E5),
		accentSoft: ui.RGBA(0.310, 0.275, 0.898, 0.12),
	}
}

func Root(c *ui.Ctx, store *Store, act Actions) {
	th := themeFor(c.Env().Dark)

	// Window-level shortcuts automatically pause when a modal portal is active.
	ui.OnWindowShortcut(c, input.KeyN, input.ModPrimary, func() {
		store.CreateNote("", "")
	}, ui.ShortcutOpts{AllowInTextInput: true})

	// Provide theme via EnvKey so descendant ui.Scope and ui.For rows share the palette cleanly.
	ui.Provide(c, themeCtx, th, func() {
		ui.ZStack(c).Fill().Bg(th.bg).Body(func() {
			pane.SplitPane(
				c,
				store.SplitRatio,
				func(c *ui.Ctx, h ui.Node) { renderSidebar(c, h, store) },
				func(c *ui.Ctx, h ui.Node) { renderEditor(c, h, store, act) },
				func(c *ui.Ctx, h ui.Node, st pane.SashState) {
					col := th.border
					if st.Dragging || st.Hovered || st.Focused {
						col = th.accent
					}
					h.Bg(col)
				},
				pane.SplitPaneOpts{
					MinFirst:     220,
					MinSecond:    360,
					SashSize:     4,
					DefaultRatio: 0.30,
					Label:        "Sidebar divider",
					TestID:       "split-sash",
				},
			).Fill()

			// Floating toast driven by ui.Presence so exit animations settle before unmount.
			// c.WakeAfter re-arms the 2.4s deadline whenever store.ShowToast bumps ToastRev.
			ui.Scope(c, func(c *ui.Ctx) {
				th := themeCtx.Get(c)
				toast := store.ToastText.Get(c)
				rev := store.ToastRev.Get(c)

				type toastTimer struct {
					rev   uint64
					until time.Duration
				}
				timer := ui.Use[toastTimer](c)
				now := c.Now()
				if toast != "" && rev != timer.rev {
					timer.rev = rev
					timer.until = now + 2400*time.Millisecond
				}
				visible := toast != "" && now < timer.until
				if visible {
					c.WakeAfter(timer.until - now)
				}

				ui.Presence(c, visible, ui.PresenceSpec{
					Enter: ui.SpringSnappy(),
					Exit:  ui.SpringGentle(),
					From:  ui.PresenceVisual{}.Opacity(0).TranslateY(16),
				}, func(c *ui.Ctx, _ ui.PresenceState) {
					ui.Box(c).
						Absolute().
						InsetBottom(20).
						InsetRight(20).
						Bg(th.surfaceBg).
						Border(ui.Stroke(1, th.accent)).
						Radius(10).
						PadXY(14, 10).
						TestID("toast-banner").
						Body(func() {
							ui.Text(c, toast).FontSize(13).Weight(500).Fg(th.fg)
						})
				})
			})
		})
	})
}

func renderSidebar(c *ui.Ctx, h ui.Node, store *Store) {
	th := themeCtx.Get(c)
	// Leave top inset for macOS hidden-inset traffic lights when present.
	topPad := max(float32(c.Env().TitleBar.Height), 12)

	h.Bg(th.sidebarBg).Body(func() {
		ui.Col(c).Fill().PadTRBL(topPad, 12, 12, 12).Gap(10).Body(func() {
			// Header row: app title + New Note button.
			ui.Row(c).W(ui.Fill).Justify(ui.AlignSpaceBetween).Cross(ui.AlignCenter).Body(func() {
				ui.Text(c, "Folio Notes").FontSize(15).Weight(700).Fg(th.fg)
				control.Button(c, func() {
					store.CreateNote("", "")
				}, control.ButtonOpts{
					Label:  "New Note",
					TestID: "btn-new-note",
				}).
					H(ui.Px(28)).PadXY(10, 0).Center().
					Bg(th.accent).Radius(7).
					Interactive(ui.Interactive{Hover: ui.Visual{}.Opacity(0.88), Spring: ui.SpringSnappy()}).
					Body(func() {
						ui.Text(c, "+ New Note").FontSize(12).Weight(600).Fg(ui.Hex(0xFFFFFF))
					})
			})

			// Search filter input.
			edit.TextInput(c, store.Query, edit.TextInputOpts{
				Placeholder:      "Filter notes…",
				Label:            "Filter notes…",
				TestID:           "search-input",
				Style:            ui.TextStyle{Size: 13},
				TextColor:        th.fg,
				PlaceholderColor: th.muted,
			}).
				W(ui.Fill).H(ui.Px(32)).
				Bg(th.bg).Border(ui.Stroke(1, th.border)).Radius(8).PadXY(10, 6)

			// Scrollable keyed list of notes with FLIP reorder transitions.
			pane.ScrollArea(c, &store.ListScroll, func(c *ui.Ctx) {
				ui.Scope(c, func(c *ui.Ctx) {
					all := store.Notes.Get(c)
					q := store.Query.Get(c)
					visible := store.Filtered(all, q)

					ui.Col(c).W(ui.Fill).Gap(6).Body(func() {
						ui.For(c, visible, func(n *Note) int { return n.ID }, func(c *ui.Ctx, n *Note) {
							renderNoteRow(c, store, n)
						})
					})
				})
			}, pane.ScrollAreaOpts{
				Label:  "Notes list",
				TestID: "notes-scroll",
				Scrollbar: pane.ScrollbarStyle{
					Enabled:  true,
					AutoHide: true,
				},
			}).Size(ui.Fill, ui.Flex(1))

			// Sidebar footer counter.
			ui.Scope(c, func(c *ui.Ctx) {
				th := themeCtx.Get(c)
				count := len(store.Notes.Get(c))
				ui.Text(c, noteCountText(count)).
					FontSize(11).Fg(th.muted).TestID("note-count")
			})
		})
	})
}

func renderNoteRow(c *ui.Ctx, store *Store, n *Note) {
	th := themeCtx.Get(c)
	selected := store.SelectedID.Get(c) == n.ID
	title := n.Title.Get(c)
	body := n.Body.Get(c)
	pinned := n.Pinned.Get(c)

	if strings.TrimSpace(title) == "" {
		title = "Note title"
	}
	rowBg := ui.Transparent()
	if selected {
		rowBg = th.accentSoft
	}

	// Animate(ui.Anim{Props: ui.AnimVisual | ui.AnimPos}) FLIP-animates rows smoothly when pinning/reordering notes.
	ui.Col(c).
		W(ui.Fill).
		PadXY(10, 8).
		Gap(3).
		Bg(rowBg).
		Radius(8).
		CornerStyle(ui.CornerContinuous).
		Animate(ui.Anim{
			Props:  ui.AnimVisual | ui.AnimPos,
			Spring: ui.SpringSnappy(),
		}).
		Interactive(ui.Interactive{
			Hover:  ui.Visual{}.Bg(th.fg.WithAlpha(0.06)),
			Spring: ui.SpringSnappy(),
		}).
		OnClick(func(*ui.InputEvent) {
			store.SelectedID.Set(n.ID)
		}).
		TestID(fmt.Sprintf("note-row-%d", n.ID)).
		Body(func() {
			ui.Row(c).W(ui.Fill).Justify(ui.AlignSpaceBetween).Cross(ui.AlignCenter).Gap(6).Body(func() {
				ui.Text(c, title).FontSize(13).Weight(600).Fg(th.fg).Truncate(ui.TruncateEnd)
				if pinned {
					ui.Text(c, "★").FontSize(11).Fg(th.accent)
				}
			})
			ui.Text(c, strings.ReplaceAll(body, "\n", " ")).
				FontSize(11).Fg(th.muted).Truncate(ui.TruncateEnd)
		})
}

func renderEditor(c *ui.Ctx, h ui.Node, store *Store, act Actions) {
	th := themeCtx.Get(c)
	h.Bg(th.bg).Body(func() {
		ui.Scope(c, func(c *ui.Ctx) {
			th := themeCtx.Get(c)
			_ = store.Notes.Get(c)
			_ = store.SelectedID.Get(c)
			note := store.Selected()
			if note == nil {
				ui.Col(c).Fill().Center().Body(func() {
					ui.Text(c, "Select or create a note").FontSize(15).Fg(th.muted).TestID("empty-state")
				})
				return
			}

			// Keying on note.ID ensures each note gets fresh editor state & spring phase.
			ui.Key(c, note.ID, func() {
				pinned := note.Pinned.Get(c)
				pinScale := ui.Spring(c, 0.9+0.15*boolToFloat(pinned), ui.SpringBouncy())

				ui.Col(c).Fill().Body(func() {
					// Editor header toolbar (Step 8 optionally backs this with a custom WGSL shader).
					ui.Row(c).
						W(ui.Fill).
						H(ui.Px(56)).
						PadXY(20, 10).
						Cross(ui.AlignCenter).
						Gap(10).
						Border(ui.StrokeSides(0, 0, 1, 0, th.border)).
						Body(func() {
							edit.TextInput(c, note.Title, edit.TextInputOpts{
								Placeholder:      "Note title",
								Label:            "Note title",
								TestID:           "editor-title",
								Style:            ui.TextStyle{Size: 18, Weight: 700},
								TextColor:        th.fg,
								PlaceholderColor: th.muted,
							}).Size(ui.Flex(1), ui.Px(34)).PadXY(4, 4)

							pinLabel := "Pin"
							if pinned {
								pinLabel = "Unpin"
							}
							toolbarButton(c, pinLabel, "btn-pin", th, func() {
								store.TogglePin(note.ID)
							}).Bind().Scale(pinScale)
							toolbarButton(c, "Export…", "btn-export", th, func() {
								if act.OnExport != nil {
									act.OnExport(note)
								}
							})
							toolbarButton(c, "Delete", "btn-delete", th, func() {
								if act.OnDelete != nil {
									act.OnDelete(note)
								} else {
									store.DeleteNote(note.ID)
								}
							})
						})

					// Multiline scrollable note body.
					edit.TextArea(c, note.Body, edit.TextAreaOpts{
						Placeholder:      "Start writing…",
						Label:            "Note body",
						TestID:           "editor-body",
						Scroll:           &store.EditorScroll,
						Style:            ui.TextStyle{Size: 14},
						TextColor:        th.fg,
						PlaceholderColor: th.muted,
					}).Size(ui.Fill, ui.Flex(1)).PadXY(20, 14)

					// Footer metrics bar built with ui.Grid (3 equal fractional columns).
					ui.Scope(c, func(c *ui.Ctx) {
						th := themeCtx.Get(c)
						body := note.Body.Get(c)
						words := len(strings.Fields(body))
						chars := len([]rune(body))
						lines := max(strings.Count(body, "\n")+1, 1)

						ui.Grid(c).
							W(ui.Fill).
							GridCols(ui.TrackFr(1), ui.TrackFr(1), ui.TrackFr(1)).
							Gap(12).
							PadXY(20, 10).
							Border(ui.StrokeSides(1, 0, 0, 0, th.border)).
							Body(func() {
								metricCell(c, "Words", words, th)
								metricCell(c, "Characters", chars, th)
								metricCell(c, "Lines", lines, th)
							})
					})
				})
			})
		})
	})
}

func toolbarButton(c *ui.Ctx, label, testID string, th theme, onClick func()) ui.Node {
	return control.Button(c, onClick, control.ButtonOpts{
		Label:  label,
		TestID: testID,
	}).
		H(ui.Px(28)).PadXY(10, 0).Center().
		Bg(th.surfaceBg).Border(ui.Stroke(1, th.border)).Radius(7).
		Interactive(ui.Interactive{Hover: ui.Visual{}.Bg(th.accentSoft), Spring: ui.SpringSnappy()}).
		Body(func() {
			ui.Text(c, label).FontSize(12).Weight(500).Fg(th.fg)
		})
}

func metricCell(c *ui.Ctx, label string, value int, th theme) {
	ui.Row(c).Gap(6).Cross(ui.AlignCenter).Body(func() {
		ui.Text(c, label).FontSize(11).Fg(th.muted)
		ui.Textf(c, "%d", value).FontSize(11).Weight(600).Fg(th.fg)
	})
}

func noteCountText(n int) string {
	switch n {
	case 0:
		return "No notes"
	case 1:
		return "1 note"
	default:
		return fmt.Sprintf("%d notes", n)
	}
}

func boolToFloat(b bool) float32 {
	if b {
		return 1
	}
	return 0
}
```

Deep dives: [Layout](/guides/core/layout) · [Kit Overview](/guides/kit) · [Controls](/guides/kit/control) · [Motion](/guides/motion/motion) · [Presence and FLIP](/guides/motion/presence-and-flip) · [Scroll and Pan](/guides/motion/scroll-and-pan).

## Step 4: Native Menus, Dialogs, and Entry Point (`main.go`)

Wire `sys/menu` and `sys/dialog` in `main.go`. `dialog.Save` and `dialog.Message` are safe to call from a background goroutine so native sheets never block event delivery, while calling `store.ShowToast(...)` from that goroutine safely wakes the toast `ui.Scope`.

Create `main.go`:

```go [main.go]
package main

import (
	"fmt"
	"log"
	"os"
	"strings"

	"example.com/folio/notes"

	"ekesti.dev/etch"
	"ekesti.dev/etch/sys/dialog"
	"ekesti.dev/etch/sys/menu"
	"ekesti.dev/etch/ui"
)

func main() {
	etch.App.SetName("Folio")
	store := notes.NewStore()

	var mainWin *etch.Window

	exportNote := func(n *notes.Note) {
		if n == nil {
			return
		}
		title, body := n.Title.Peek(), n.Body.Peek()
		go func() {
			slug := strings.TrimSpace(title)
			if slug == "" {
				slug = "untitled"
			}
			dst, err := dialog.Save(dialog.SaveOptions{
				Parent:      mainWin,
				Title:       "Export…",
				DefaultPath: slug + ".md",
				Filters: []dialog.FileFilter{
					{Name: "Markdown", Extensions: []string{"md", "txt"}},
				},
			})
			if err != nil || dst == "" {
				return
			}
			content := fmt.Sprintf("# %s\n\n%s\n", title, body)
			if err := os.WriteFile(dst, []byte(content), 0o644); err != nil {
				dialog.Error("Export failed", err.Error(), dialog.ErrorOptions{Parent: mainWin})
				return
			}
			store.ShowToast("Exported " + slug + ".md")
		}()
	}

	confirmDelete := func(n *notes.Note) {
		if n == nil {
			return
		}
		id, title := n.ID, n.Title.Peek()
		go func() {
			res, err := dialog.Message(dialog.MessageOptions{
				Parent:             mainWin,
				Type:               dialog.MessageWarning,
				Message:            fmt.Sprintf("Delete “%s”?", title),
				Detail:             "This note will be removed permanently.",
				Buttons:            []string{"Delete", "Cancel"},
				DestructiveButtons: []int{0},
			})
			if err == nil && res.Button == 0 {
				store.DeleteNote(id)
				store.ShowToast("Deleted note")
			}
		}()
	}

	menu.SetAppMenu(menu.NewMenu([]*menu.MenuItem{
		{Role: menu.RoleAppMenu},
		{
			Label: "File",
			Submenu: []*menu.MenuItem{
				{
					Label:       "New Note",
					Accelerator: "CmdOrCtrl+N",
					Click:       func(*menu.MenuItem, *etch.Window) { store.CreateNote("", "") },
				},
				{
					Label:       "Export Markdown…",
					Accelerator: "CmdOrCtrl+E",
					Click:       func(*menu.MenuItem, *etch.Window) { exportNote(store.Selected()) },
				},
				menu.Separator(),
				{Role: menu.RoleClose},
			},
		},
		{Role: menu.RoleEditMenu},
	}))

	root := ui.New(func(c *ui.Ctx) {
		notes.Root(c, store, notes.Actions{
			OnExport: exportNote,
			OnDelete: confirmDelete,
		})
	})

	etch.App.WhenReady(func() {
		w, err := etch.NewWindow(etch.WindowOptions{
			Title:           "Folio",
			Width:           1040,
			Height:          680,
			MinWidth:        640,
			MinHeight:       420,
			TitleBarStyle:   etch.TitleBarHiddenInset,
			BackgroundColor: "light-dark(#ffffff, #0b1120)",
			StateKey:        "folio-main-window",
			Content:         root.Content(),
		})
		if err != nil {
			log.Fatalf("create window: %v", err)
		}
		mainWin = w
	})

	if err := etch.App.Run(); err != nil {
		log.Fatal(err)
	}
}
```

Run with `go tool etch dev --live` and try pinning notes, resizing the split pane, or `go tool etch ctl env dark on`. Deep dives: [Menus, Dialogs, and Clipboard](/guides/platform-and-system/menus-dialogs-and-clipboard) · [App and Windows](/guides/core/app-and-windows).

## Step 5: Headless Deterministic Tests with `ui/uitest`

Because `notes.Root` is pure UI code with zero OS-window dependency, you can test full user flows—creating notes, typing into `TextInput`/`TextArea`, filtering, pinning with FLIP motion, settling animations, and verifying incremental-vs-full render parity—on any headless CI runner using `ui/uitest`.

Create `notes/view_test.go`:

```go [notes/view_test.go]
package notes_test

import (
	"strings"
	"testing"

	"example.com/folio/notes"

	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestFolioCreateEditPinAndFilter(t *testing.T) {
	store := notes.NewStore()
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		notes.Root(c, store, notes.Actions{})
	}, uitest.TestRootOpts{
		Width:  960,
		Height: 640,
		Scale:  2,
	})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()

	// Render frame 0 and confirm initial note count.
	tv.StepFrame(0)
	if got := tv.MustFindByTestID(t, "note-count").Text; got != "2 notes" {
		t.Fatalf("initial note count = %q, want %q", got, "2 notes")
	}

	// Click "New Note", type title and body, and verify state updates.
	tv.ClickTestID(t, "btn-new-note")
	tv.TypeInto(t, "editor-title", "Release Checklist")
	tv.TypeInto(t, "editor-body", "Run go test -race and go tool etch build --bundle.")
	tv.Settle()

	if got := tv.MustFindByTestID(t, "note-count").Text; got != "3 notes" {
		t.Fatalf("after create note count = %q, want %q", got, "3 notes")
	}
	if !strings.Contains(store.Selected().Title.Peek(), "Release Checklist") {
		t.Fatalf("selected title = %q, want Release Checklist", store.Selected().Title.Peek())
	}

	// Pin the active note and settle FLIP + spring transitions.
	tv.ClickTestID(t, "btn-pin")
	tv.Settle()
	if !store.Selected().Pinned.Peek() {
		t.Fatalf("expected active note to be pinned")
	}

	// Filter via the search bar and confirm only matching notes remain.
	tv.TypeInto(t, "search-input", "Checklist")
	tv.Settle()
	tv.MustFindByText(t, "Release Checklist")

	// Verify zero runtime dev warnings and exact pixel parity between incremental and full builds.
	// Blur the focused search input first so its blinking caret doesn't differ between passes.
	tv.AssertNoDevWarnings(t)
	tv.ClickTestID(t, "note-count")
	tv.Settle()
	tv.AssertAuditRebuildParity(t)
}
```

Run the headless zero-CGO test suite:

```sh [terminal]
CGO_ENABLED=0 go test -v ./...
# Optional when a C toolchain is available:
# CGO_ENABLED=1 go test -race -v ./...
```

See [Testing with `uitest`](/guides/tooling-and-testing/testing-with-uitest) and the [UITest Reference](/reference/tooling/uitest).

## Step 6: Bundle and Package for Release

`go tool etch build --bundle` strips symbols (`-s -w`), embeds icons and resources, writes a native OS bundle, and automatically runs `go tool etch i18n gen` and `go tool etch shaders` if present:

```sh [release.sh]
# Build native bundle for the current OS into dist/<os>-<arch>/
go tool etch build --bundle

# Cross-compile bundles for macOS Universal, Windows x64, and Linux x64
go tool etch build --bundle --platform darwin/universal
go tool etch build --bundle --platform windows/amd64
go tool etch build --bundle --platform linux/amd64

# Package macOS .app into a .dmg with SHA256SUMS manifest
go tool etch package --checksums dist/darwin-universal/Folio.app

# Package Linux .AppDir into .tar.gz and .deb
go tool etch package --format tar.gz,deb --arch amd64 dist/linux-amd64/Folio.AppDir
```

See the [CLI Reference](/reference/tooling/cli) for signing, notarization, and release packaging details.

## Optional Extensions

The two steps below layer cleanly onto your working Folio app without changing its test assertions (`go test -v ./...` continues to pass verbatim).

### Step 7 (Optional): Compiled `i18n` Localization Catalogs

Etch compiles ARB-style JSON catalogs into zero-allocation static Go lookup tables with ICU plural and argument formatting (`go tool etch i18n gen`).

::::steps
:::step{title="Add the i18n block to etch.json"}
```json [etch.json]
  "i18n": {
    "dir": "locales",
    "source": "en"
  },
```
:::
:::step{title="Create locales/en.json and locales/zh-Hans.json"}
Run `mkdir -p locales`, then create the two catalog files:

::code-group

```json [locales/en.json]
{
  "@@locale": "en",
  "appTitle": "Folio Notes",
  "newNote": "New Note",
  "searchPlaceholder": "Filter notes…",
  "titlePlaceholder": "Note title",
  "bodyPlaceholder": "Start writing…",
  "pin": "Pin",
  "unpin": "Unpin",
  "export": "Export…",
  "delete": "Delete",
  "noteCount": "{count, plural, =0 {No notes} one {# note} other {# notes}}",
  "@noteCount": { "description": "Sidebar footer note counter" },
  "emptyTitle": "Select or create a note",
  "confirmDeleteTitle": "Delete “{title}”?",
  "confirmDeleteDetail": "This note will be removed permanently.",
  "cancel": "Cancel",
  "wordsLabel": "Words",
  "charsLabel": "Characters",
  "linesLabel": "Lines"
}
```

```json [locales/zh-Hans.json]
{
  "@@locale": "zh-Hans",
  "appTitle": "Folio 笔记",
  "newNote": "新建笔记",
  "searchPlaceholder": "筛选笔记…",
  "titlePlaceholder": "笔记标题",
  "bodyPlaceholder": "开始书写…",
  "pin": "置顶",
  "unpin": "取消置顶",
  "export": "导出…",
  "delete": "删除",
  "noteCount": "{count, plural, =0 {暂无笔记} other {# 篇笔记}}",
  "emptyTitle": "选择或创建一篇笔记",
  "confirmDeleteTitle": "删除“{title}”？",
  "confirmDeleteDetail": "此笔记将被永久移除。",
  "cancel": "取消",
  "wordsLabel": "字数",
  "charsLabel": "字符",
  "linesLabel": "行数"
}
```

::
:::
:::step{title="Compile the catalogs into locales/catalog_gen.go"}
```sh [terminal]
go tool etch i18n gen
go tool etch i18n check --strict
```

`go tool etch i18n gen` generates package `locales` with `locales.In(locale)` returning a typed `Messages` struct (`AppTitle()`, `NoteCount(n int)`, `ConfirmDeleteTitle(title string)`, etc.) and registers the catalog in `init()`.
:::
:::step{title="Wire locales into notes/view.go via EnvKey"}
Wire `locales` into `notes/view.go` via `ui.EnvKey[locales.Messages]` so switching locales updates every inner `ui.Scope` and `ui.For` row cleanly:

```go [notes/view.go]
// In notes/view.go — import "example.com/folio/locales"
var msgCtx = ui.NewEnvKey(locales.In("en"))

// Inside Root(c, store, act):
env := c.Env()
th := themeFor(env.Dark)
msg := locales.In(env.Locale)
ui.Provide(c, themeCtx, th, func() {
	ui.Provide(c, msgCtx, msg, func() {
		// ... existing ui.ZStack body ...
	})
})
```

Read `msg := msgCtx.Get(c)` inside `renderSidebar`, `renderNoteRow`, `renderEditor`, and the footer counter `ui.Scope` (replacing `"Folio Notes"` with `msg.AppTitle()`, `noteCountText(count)` with `msg.NoteCount(count)`, etc.).
:::
:::step{title="Add a Language menu in main.go"}
In `main.go`, import `"example.com/folio/locales"` and `"ekesti.dev/etch/sys/locale"`, use `locales.In(locale.Locale())` inside `exportNote` and `confirmDelete`, and add a **Language** menu to `menu.SetAppMenu`:

```go [main.go]
{
	Label: "Language",
	Submenu: []*menu.MenuItem{
		{Label: "English", Click: func(*menu.MenuItem, *etch.Window) { _ = locale.SetLocale("en") }},
		{Label: "简体中文", Click: func(*menu.MenuItem, *etch.Window) { _ = locale.SetLocale("zh-Hans") }},
	},
},
```

Test live locale switching via the Language menu or `go tool etch ctl i18n locale zh-Hans`!
:::
::::

::callout
+++
type = "note"
title = "Regenerating catalogs before raw go build or go test"
+++
`go tool etch dev` and `go tool etch build` regenerate `locales/catalog_gen.go` automatically, but raw `go build` / `go test` do not — run `go tool etch i18n gen` after editing `locales/*.json`. See [i18n and Localization](/guides/platform-and-system/i18n-and-localization) and [i18n Reference](/reference/platform/i18n-and-locale).
::

### Step 8 (Optional): Custom `.etch.wgsl` AOT Shader with Typed `Params`

Add a subtle GPU-accelerated header accent banner behind the editor title bar using Etch's pure-Go AOT WGSL shader pipeline (`go tool etch shaders`).

::::steps
:::step{title="Create shaders/paper_glow.etch.wgsl and shaders/doc.go"}
Run `mkdir -p shaders`, then create the WGSL fragment shader and `go:generate` stub:

::code-group

```wgsl [shaders/paper_glow.etch.wgsl]
// etch:shader name=paper_glow blend=premul

struct Params {
    accent: vec4<f32>,
    intensity: f32,
    phase: f32,
}

fn etch_main(frag: EtchFrag, p: Params) -> vec4<f32> {
    // Soft radial sheen drifting gently across the editor header.
    let center = vec2<f32>(0.2 + 0.6 * p.phase, 0.0);
    let d = distance(frag.uv * vec2<f32>(1.0, 0.5), center);
    let glow = clamp(1.0 - d * 1.4, 0.0, 1.0);
    let alpha = glow * glow * p.intensity * p.accent.a;
    // Etch custom shaders return premultiplied linear-sRGB RGBA.
    return vec4<f32>(p.accent.rgb * alpha, alpha);
}
```

```go [shaders/doc.go]
//go:generate go tool etch shaders .
package shaders
```

::
:::
:::step{title="Run the pure-Go Naga AOT compiler"}
```sh [terminal]
go tool etch shaders
```

This generates OS-build-tagged Go files (`shaders_gen.go`, `shaders_darwin_gen.go`, `shaders_linux_gen.go`, `shaders_windows_gen.go`, `shaders_other_gen.go`) exporting:
- `shaders.PaperGlow` — an immutable `gpu.ShaderAsset` carrying SPIR-V 1.6 (Linux), HLSL SM 5.1 (Windows), and MSL 3.0 / optional `.metallib` (macOS).
- `shaders.PaperGlowParams` — a generated typed Go struct (`Accent [4]float32`, `Intensity float32`, `Phase float32`) with `.Uniforms() [3][4]float32`.
:::
:::step{title="Mount ui.Shader behind the editor header"}
Wrap the editor header `ui.Row` inside `notes/view.go` (`renderEditor`) in a `ui.ZStack` backed by `ui.Shader` (import `"example.com/folio/shaders"`):

```go [notes/view.go]
// Inside ui.Key(c, note.ID, func() { ... }) in renderEditor:
pinned := note.Pinned.Get(c)
// Both channels run 100% in L1 ChannelBank with zero L2 scope rebuilds:
// pinPhase binds straight into shader uniform slot [1][1] (Params.phase),
// while pinScale binds onto the pin icon via h.Bind().Scale(pinScale).
pinPhase := ui.Spring(c, boolToFloat(pinned), ui.SpringGentle())
pinScale := ui.Spring(c, 0.9+0.15*boolToFloat(pinned), ui.SpringBouncy())

// Replace the plain header ui.Row with a ZStack holding ui.Shader + ui.Row:
ui.ZStack(c).W(ui.Fill).H(ui.Px(56)).Clip(ui.ClipRect).Body(func() {
	ui.Shader(c, shaders.PaperGlow, ui.ShaderOpts{
		Uniforms: shaders.PaperGlowParams{
			Accent:    th.accent.Premul(),
			Intensity: 0.35,
		}.Uniforms(),
		// Params packs accent ([0][0..3]), intensity ([1][0]), phase ([1][1]).
		UniformChannels: [3][4]ui.Channel{1: {1: pinPhase}},
	}).Fill()

	ui.Row(c).Fill().PadXY(20, 10).Cross(ui.AlignCenter).Gap(10).Body(func() {
		// ... existing editor-title TextInput and toolbar buttons ...
	})
})
```

Re-run `CGO_ENABLED=0 go test -v ./...` to confirm the full integrated app (including `locales` and `shaders`) passes all tests and pixel-parity audits!
:::
::::

::callout
+++
type = "note"
title = "Recompiling shaders before raw go build or go test"
+++
`go tool etch dev` and `go tool etch build` compile `*.etch.wgsl` automatically, but raw `go build` / `go test` do not — run `go tool etch shaders` after editing any `.etch.wgsl` file. See [WGSL Shaders and AOT Pipeline](/guides/graphics-and-shaders/shaders-wgsl-aot) and [WGSL Shaders Reference](/reference/graphics/shaders-wgsl).
::

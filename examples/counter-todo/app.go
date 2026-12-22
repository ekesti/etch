package main

import (
	"fmt"
	"strings"

	"ekesti.dev/etch/kit/control"
	"ekesti.dev/etch/kit/edit"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// Filter selects which todo items are visible.
type Filter string

const (
	FilterAll    Filter = "All"
	FilterActive Filter = "Active"
	FilterDone   Filter = "Done"
)

// TodoItem represents a single reactive todo entry.
// Done is its own *ui.State[bool] so toggling an item inside a keyed ui.For
// updates only that row's scope (plus derived summaries via items.Touch).
type TodoItem struct {
	ID    int
	Title string
	Done  *ui.State[bool]
}

type todoPalette struct {
	bg, card, itemBg, fg, muted, border, accent, danger, doneFg, white ui.Color
}

func paletteFor(dark bool) todoPalette {
	if dark {
		return todoPalette{
			bg:     ui.Hex(0x0F172A),
			card:   ui.Hex(0x1E293B),
			itemBg: ui.Hex(0x0F172A),
			fg:     ui.Hex(0xF8FAFC),
			muted:  ui.Hex(0x94A3B8),
			border: ui.Hex(0x334155),
			accent: ui.Hex(0x6366F1),
			danger: ui.Hex(0xEF4444),
			doneFg: ui.Hex(0x64748B),
			white:  ui.Hex(0xFFFFFF),
		}
	}
	return todoPalette{
		bg:     ui.Hex(0xF1F5F9),
		card:   ui.Hex(0xFFFFFF),
		itemBg: ui.Hex(0xF8FAFC),
		fg:     ui.Hex(0x0F172A),
		muted:  ui.Hex(0x64748B),
		border: ui.Hex(0xCBD5E1),
		accent: ui.Hex(0x4F46E5),
		danger: ui.Hex(0xDC2626),
		doneFg: ui.Hex(0x94A3B8),
		white:  ui.Hex(0xFFFFFF),
	}
}

func flexRowItem(h ui.Node) ui.Node {
	return h.W(ui.Flex(1)).MinW(ui.Px(0)).Shrink(1)
}

func pillButton(h ui.Node) ui.Node {
	return h.H(ui.Px(28)).PadXY(12, 0).Radius(14).Center()
}

// Root builds the reactive Todo UI.
func Root(c *ui.Ctx) {
	items := ui.UseState(c, []*TodoItem{
		{ID: 1, Title: "Inspect Etch public APIs", Done: ui.NewState(true)},
		{ID: 2, Title: "Build reactive Todo list", Done: ui.NewState(false)},
		{ID: 3, Title: "Write headless uitest suite", Done: ui.NewState(false)},
	})
	draft := ui.UseState(c, "")
	filter := ui.UseState(c, FilterAll)
	scroll := ui.Use[ui.ScrollState](c)
	nextID := ui.UseState(c, 4)

	add := func(raw string) bool {
		title := strings.TrimSpace(raw)
		if title == "" {
			return false
		}
		var id int
		nextID.Update(func(n int) int {
			id = n
			return n + 1
		})
		item := &TodoItem{ID: id, Title: title, Done: ui.NewState(false)}
		items.Update(func(list []*TodoItem) []*TodoItem {
			next := make([]*TodoItem, len(list)+1)
			copy(next, list)
			next[len(list)] = item
			return next
		})
		draft.Set("")
		return true
	}

	toggle := func(id int) {
		for _, it := range items.Peek() {
			if it.ID == id {
				it.Done.Update(func(done bool) bool { return !done })
				items.Touch()
				return
			}
		}
	}

	remove := func(id int) {
		items.Update(func(list []*TodoItem) []*TodoItem {
			out := make([]*TodoItem, 0, len(list))
			for _, it := range list {
				if it.ID != id {
					out = append(out, it)
				}
			}
			return out
		})
	}

	clearCompleted := func() {
		items.Update(func(list []*TodoItem) []*TodoItem {
			out := make([]*TodoItem, 0, len(list))
			for _, it := range list {
				if !it.Done.Peek() {
					out = append(out, it)
				}
			}
			return out
		})
	}

	derived := func(c *ui.Ctx) (visible []*TodoItem, active, done int) {
		list := items.Get(c)
		f := filter.Get(c)
		visible = make([]*TodoItem, 0, len(list))
		for _, it := range list {
			isDone := it.Done.Peek()
			if isDone {
				done++
			} else {
				active++
			}
			switch f {
			case FilterActive:
				if !isDone {
					visible = append(visible, it)
				}
			case FilterDone:
				if isDone {
					visible = append(visible, it)
				}
			default:
				visible = append(visible, it)
			}
		}
		return visible, active, done
	}

	pal := paletteFor(c.Env().Dark)

	ui.Col(c).Fill().Bg(pal.bg).PadAll(20).Cross(ui.AlignCenter).Body(func() {
		ui.Col(c).
			W(ui.Fill).
			MaxW(ui.Px(520)).
			H(ui.Fill).
			MinH(ui.Px(0)).
			Shrink(1).
			Bg(pal.card).
			Radius(14).
			Border(ui.Stroke(1, pal.border)).
			PadAll(20).
			Gap(14).
			Shadow(ui.Shadow{Color: ui.RGBA(0, 0, 0, 0.12), Blur: 20, OffsetY: 6}).
			Body(func() {
				// Header
				ui.Row(c).W(ui.Fill).Cross(ui.AlignCenter).Gap(8).Body(func() {
					ui.Text(c, "Tasks").FontSize(24).Weight(700).Fg(pal.fg).TestID("todo-heading")
					ui.Spacer(c)
					ui.Scope(c, func(c *ui.Ctx) {
						_, active, done := derived(c)
						ui.Textf(c, "%d active · %d done", active, done).
							FontSize(12).
							Weight(600).
							Fg(pal.muted).
							TestID("todo-summary")
					})
				})

				// Inline add row (Enter key submit or Add button)
				ui.Row(c).W(ui.Fill).Gap(8).Cross(ui.AlignCenter).Body(func() {
					edit.TextInput(c, draft, edit.TextInputOpts{
						Placeholder:      "Add a task and press Enter...",
						Label:            "New task",
						TestID:           "todo-input",
						TextColor:        pal.fg,
						PlaceholderColor: pal.muted,
						CaretColor:       pal.accent,
						SelectionColor:   pal.accent.WithAlpha(0.28),
						OnSubmit: func(val string) {
							add(val)
						},
					}).Apply(flexRowItem).H(ui.Px(38)).
						Bg(pal.itemBg).Border(ui.Stroke(1, pal.border)).Radius(8).PadXY(12, 0)

					control.Button(c, func() {
						add(draft.Peek())
					}, control.ButtonOpts{Label: "Add task", TestID: "add-btn"}).
						H(ui.Px(38)).PadXY(16, 0).Bg(pal.accent).Radius(8).Center().Body(func() {
						ui.Text(c, "Add").FontSize(13).Weight(600).Fg(pal.white)
					})
				})

				// Filter pills + Clear completed
				ui.Scope(c, func(c *ui.Ctx) {
					activeFilter := filter.Get(c)
					_, _, doneCount := derived(c)
					ui.Row(c).W(ui.Fill).Gap(6).Cross(ui.AlignCenter).Body(func() {
						for _, f := range []Filter{FilterAll, FilterActive, FilterDone} {
							selected := activeFilter == f
							bg := pal.itemBg
							fg := pal.muted
							states := input.AccessStates(0)
							if selected {
								bg = pal.accent
								fg = pal.white
								states = input.AccessSelected
							}
							control.Button(c, func() {
								filter.Set(f)
							}, control.ButtonOpts{
								Label:  string(f),
								States: states,
								TestID: "filter-" + strings.ToLower(string(f)),
							}).Apply(pillButton).Bg(bg).Body(func() {
								ui.Text(c, string(f)).FontSize(12).Weight(600).Fg(fg)
							})
						}
						ui.Spacer(c)
						control.Button(c, func() {
							clearCompleted()
						}, control.ButtonOpts{
							Label:    "Clear completed",
							Disabled: doneCount == 0,
							TestID:   "clear-completed-btn",
						}).H(ui.Px(28)).PadXY(10, 0).Radius(6).Center().
							Opacity(func() float32 {
								if doneCount == 0 {
									return 0.45
								}
								return 1
							}()).Body(func() {
							ui.Textf(c, "Clear completed (%d)", doneCount).FontSize(12).Fg(pal.danger)
						})
					})
				})

				// Scrollable keyed list or empty state
				ui.Col(c).
					W(ui.Fill).
					H(ui.Flex(1)).
					MinH(ui.Px(0)).
					Shrink(1).
					Clip(ui.ClipRect).
					Scroll(ui.ScrollOpts{State: scroll, Axes: ui.ScrollVertical}).
					Gap(8).
					Body(func() {
						ui.Scope(c, func(c *ui.Ctx) {
							visible, _, _ := derived(c)
							if len(visible) == 0 {
								msg := "No tasks yet — add one above."
								if filter.Peek() == FilterActive {
									msg = "All caught up! No active tasks."
								} else if filter.Peek() == FilterDone {
									msg = "No completed tasks yet."
								}
								ui.Col(c).W(ui.Fill).PadXY(16, 40).Center().Bg(pal.itemBg).Radius(10).
									Border(ui.Border{Width: 1, Color: pal.border, Style: ui.BorderDashed}).
									TestID("empty-state").
									Body(func() {
										ui.Text(c, msg).FontSize(13).Fg(pal.muted)
									})
								return
							}
							ui.Col(c).W(ui.Fill).Gap(8).Body(func() {
								ui.For(c, visible, func(it *TodoItem) int { return it.ID }, func(c *ui.Ctx, it *TodoItem) {
									todoRow(c, it, toggle, remove, pal)
								})
							})
						})
					})

				// Footer readout
				ui.Scope(c, func(c *ui.Ctx) {
					_, active, _ := derived(c)
					unit := "items"
					if active == 1 {
						unit = "item"
					}
					ui.Textf(c, "%d %s left", active, unit).
						FontSize(12).Fg(pal.muted).TestID("items-left")
				})
			})
	})
}

func todoRow(c *ui.Ctx, it *TodoItem, onToggle, onDelete func(int), pal todoPalette) {
	done := it.Done.Get(c)
	checkBg := ui.Transparent()
	checkBorder := ui.Stroke(1.5, pal.border)
	checkStates := input.AccessStates(0)
	if done {
		checkBg = pal.accent
		checkBorder = ui.Stroke(1.5, pal.accent)
		checkStates = input.AccessChecked
	}

	ui.Row(c).
		W(ui.Fill).
		PadXY(12, 10).
		Gap(10).
		Bg(pal.itemBg).
		Radius(10).
		Border(ui.Stroke(1, pal.border)).
		Cross(ui.AlignCenter).
		TestID(fmt.Sprintf("todo-row-%d", it.ID)).
		Body(func() {
			control.Button(c, func() {
				onToggle(it.ID)
			}, control.ButtonOpts{
				Label:  "Toggle " + it.Title,
				Role:   input.RoleToggleButton,
				States: checkStates,
				TestID: fmt.Sprintf("toggle-%d", it.ID),
			}).Size(ui.Px(22), ui.Px(22)).Bg(checkBg).Border(checkBorder).Radius(6).Center().Body(func() {
				if done {
					ui.Text(c, "✓").FontSize(13).Weight(700).Fg(pal.white)
				}
			})

			labelColor := pal.fg
			if done {
				labelColor = pal.doneFg
			}
			ui.RichText(c, ui.TextSpan{
				Text:          it.Title,
				Color:         labelColor,
				FontSize:      14,
				Strikethrough: done,
			}).Apply(flexRowItem).TestID(fmt.Sprintf("todo-title-%d", it.ID))

			control.Button(c, func() {
				onDelete(it.ID)
			}, control.ButtonOpts{
				Label:  "Delete " + it.Title,
				TestID: fmt.Sprintf("delete-%d", it.ID),
			}).Size(ui.Px(26), ui.Px(26)).Radius(6).Center().Body(func() {
				ui.Text(c, "×").FontSize(16).Weight(600).Fg(pal.muted)
			})
		})
}

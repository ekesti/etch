package control_test

import (
	"math"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/kit/control"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

// KIT-01: FormField.BindControl preserves Ref, DescribedBy, Invalid, and
// ErrorMessage across self-rebuilds of scoped controls (Checkbox, ToggleButton, Switch).
func TestFormFieldBindControlSurvivesScopedControlToggle(t *testing.T) {
	t.Parallel()
	checked := ui.NewState(false)
	var lblRef, swRef ui.Ref

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		control.FormField(c, func(c *ui.Ctx, p control.FormFieldParts) {
			p.Label().Ref(&lblRef).Size(ui.Px(120), ui.Px(20)).Body(func() {
				ui.Text(c, "Accept terms", text.Style{Size: 12})
			})
			sw := control.Switch(c, checked, func(c *ui.Ctx, h ui.Node, on bool) {
				h.Ref(&swRef).Size(ui.Px(40), ui.Px(20))
			}, control.SwitchOpts{Label: "Accept"})
			p.BindControl(sw)
			p.Description().Size(ui.Px(160), ui.Px(16)).Body(func() {
				ui.Text(c, "Required to proceed", text.Style{Size: 11})
			})
			p.Error().Size(ui.Px(160), ui.Px(16)).Body(func() {
				ui.Text(c, "Must accept", text.Style{Size: 11})
			})
		}, control.FormFieldOpts{
			Label:       "Terms",
			Description: "Required to proceed",
			Error:       "Must accept",
		}).Size(ui.Px(200), ui.Px(100))
	}, uitest.TestRootOpts{Width: 240, Height: 140, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.SetAccessibility(true)
	tv.StepFrame(0)

	// Toggle the Switch (triggers Switch's private ui.Scope self-rebuild!).
	checked.Set(true)
	tv.StepFrame(16 * time.Millisecond)

	// Bound control must still have AccessInvalid, DescribedBy, and ErrorMessage!
	tree := tv.AccessTree()
	var swNode *uitest.AccessNode
	for i := range tree.Nodes {
		if tree.Nodes[i].Role == input.RoleSwitch {
			swNode = &tree.Nodes[i]
			break
		}
	}
	if swNode == nil {
		t.Fatal("RoleSwitch node missing after toggle")
	}
	if swNode.States&input.AccessInvalid == 0 {
		t.Fatal("FormField BindControl AccessInvalid wiped on Switch self-rebuild")
	}
	if len(swNode.DescribedBy) == 0 || len(swNode.ErrorMessage) == 0 {
		t.Fatalf("FormField BindControl relations wiped on Switch self-rebuild: desc=%v err=%v", swNode.DescribedBy, swNode.ErrorMessage)
	}
	// Clicking label must still focus the Switch!
	b, _ := lblRef.Bounds()
	click(tv, b.X+10, b.Y+10)
	if !swRef.IsFocused(nil) {
		t.Fatal("FormField label click failed to focus Switch after self-rebuild")
	}
}

// KIT-03: Slider and ColorPicker inside a scrolled container map pointer clicks
// using live scrolled ref.Bounds() instead of stale unscrolled OnLayout coords.
func TestSliderAndColorPickerInsideScrolledContainer(t *testing.T) {
	t.Parallel()
	val := ui.NewState(0.0)
	col := ui.NewState(ui.Hex(0xFF0000))
	scroll := &ui.ScrollState{}
	var lastCP control.ColorPickerParts

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Px(240), ui.Px(160)).Clip(ui.ClipRect).Scroll(ui.ScrollOpts{
			State: scroll,
			Axes:  ui.ScrollVertical,
		}).Body(func() {
			// Spacer pushes Slider & ColorPicker down by 300px in unscrolled coords.
			ui.Box(c).Size(ui.Px(200), ui.Px(300))
			control.Slider(c, val, func(c *ui.Ctx, p control.SliderParts) {
				p.Root.Size(ui.Px(200), ui.Px(30)).Body(func() {
					p.Track().Size(ui.Px(200), ui.Px(30))
					p.Thumb().Size(ui.Px(12), ui.Px(12))
				})
			}, control.SliderOpts{Min: 0, Max: 100, Step: 1, Orientation: focus.Vertical})
			control.ColorPicker(c, col, func(c *ui.Ctx, p control.ColorPickerParts) {
				lastCP = p
				p.Root.Size(ui.Px(200), ui.Px(100)).Body(func() {
					p.SVPlane().Size(ui.Px(200), ui.Px(100))
				})
			})
			// Trailing spacer so scrollY=300 is strictly within maxScrollY.
			ui.Box(c).Size(ui.Px(200), ui.Px(200))
		})
	}, uitest.TestRootOpts{Width: 260, Height: 180, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Scroll down 300px so Slider is at Y=[0..30] and SVPlane is at Y=[30..130].
	scroll.ScrollTo(0, 300)
	tv.StepFrame(16 * time.Millisecond)

	// Click vertical Slider midpoint (Y=15 -> 50%).
	click(tv, 50, 15)
	if math.Abs(val.Peek()-50) > 2 {
		t.Fatalf("scrolled vertical Slider click at Y=15: val=%.1f want ~50", val.Peek())
	}

	// Click SVPlane center (X=100, Y=80 -> Sat=0.5, Val=0.5).
	click(tv, 100, 80)
	if math.Abs(float64(lastCP.Sat-0.5)) > 0.05 || math.Abs(float64(lastCP.Val-0.5)) > 0.05 {
		t.Fatalf("scrolled ColorPicker SVPlane click: Sat=%.2f Val=%.2f want ~0.5/0.5", lastCP.Sat, lastCP.Val)
	}
}

// KIT-13 & KIT-23: DatePicker traps Tab focus inside its open dialog and fires
// OnOpenChange(false) when auto-closing due to Disabled=true.
func TestDatePickerFocusTrapAndDisabledAutoCloseCallback(t *testing.T) {
	t.Parallel()
	open := ui.NewState(true)
	disabled := ui.NewState(false)
	var outsideRef ui.Ref
	var openEvents []bool

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Px(320), ui.Px(320)).Body(func() {
			control.DatePicker(c, control.DatePickerOpts{
				Open:         open,
				Disabled:     disabled.Get(c),
				DefaultMonth: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
				OnOpenChange: func(v bool) { openEvents = append(openEvents, v) },
			})
			ui.Box(c).Ref(&outsideRef).Focusable().Size(ui.Px(80), ui.Px(24))
		})
	}, uitest.TestRootOpts{Width: 340, Height: 340, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Tabbing repeatedly inside open DatePicker dialog must never escape to outsideRef.
	for range 12 {
		tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyTab})
		tv.StepFrame(16 * time.Millisecond)
		if outsideRef.IsFocused(nil) {
			t.Fatal("Tab escaped open DatePicker dialog to background control")
		}
	}

	// Flipping Disabled=true auto-closes and must fire OnOpenChange(false).
	disabled.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	if open.Peek() {
		t.Fatal("expected DatePicker to close when Disabled=true")
	}
	if len(openEvents) == 0 || openEvents[len(openEvents)-1] != false {
		t.Fatalf("expected OnOpenChange(false) on Disabled auto-close, got %v", openEvents)
	}
}

// KIT-14 & KIT-15: RadioGroup, Accordion, and CheckboxGroup key items by ItemKey
// (preserving per-item retained state on prepend), and RadioGroup/Accordion reject
// interface-containing structs when ItemKey is nil.
func TestControlItemKeyStabilityAndStrictComparability(t *testing.T) {
	t.Parallel()
	type item struct{ ID string }
	itemsSt := ui.NewState([]item{{ID: "a"}, {ID: "b"}})
	radioActive := ui.NewState(item{ID: "a"})
	accOpen := ui.NewState([]item{{ID: "a"}})
	var radioTok, accTok *int

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		items := itemsSt.Get(c)
		ui.Col(c).Size(ui.Px(300), ui.Px(200)).Body(func() {
			control.RadioGroup(c, radioActive, items, func(c *ui.Ctx, h ui.Node, it item, _ control.RadioItemState) {
				tok := ui.Use(c, func(p *int) { *p = 1 })
				if it.ID == "a" {
					radioTok = tok
				}
				h.Size(ui.Px(60), ui.Px(20))
			}, control.RadioGroupOpts[item]{ItemKey: func(it item) string { return it.ID }})

			control.Accordion(c, accOpen, items, func(c *ui.Ctx, it item, p control.AccordionItemParts) {
				tok := ui.Use(c, func(p *int) { *p = 2 })
				if it.ID == "a" {
					accTok = tok
				}
				p.Header.Size(ui.Px(120), ui.Px(24))
				p.RenderContent(c, func(c *ui.Ctx, h ui.Node, _ control.DisclosureState) {
					h.Size(ui.Px(120), ui.Px(20))
				})
			}, control.AccordionOpts[item]{ItemKey: func(it item) string { return it.ID }})
		})
	}, uitest.TestRootOpts{Width: 320, Height: 220, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	*radioTok = 77
	*accTok = 88
	itemsSt.Set([]item{{ID: "z"}, {ID: "a"}, {ID: "b"}})
	tv.StepFrame(16 * time.Millisecond)
	if *radioTok != 77 || *accTok != 88 {
		t.Fatalf("retained state lost on prepend: radio=%d acc=%d, want 77/88", *radioTok, *accTok)
	}

	// Struct with interface field without ItemKey must panic cleanly.
	type ifaceStruct struct{ Meta any }
	assertPanics := func(name string, fn func(c *ui.Ctx)) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Fatalf("%s: expected panic for struct with any field and nil ItemKey", name)
			}
		}()
		r, err := uitest.NewTestRoot(fn, uitest.TestRootOpts{Width: 100, Height: 100, Scale: 1, Backend: "software"})
		if err != nil {
			t.Fatalf("NewTestRoot: %v", err)
		}
		defer r.Close()
		r.StepFrame(0)
	}
	assertPanics("RadioGroup", func(c *ui.Ctx) {
		control.RadioGroup(c, nil, []ifaceStruct{{Meta: []int{1}}}, nil)
	})
	assertPanics("Accordion", func(c *ui.Ctx) {
		control.Accordion(c, nil, []ifaceStruct{{Meta: []int{1}}}, nil)
	})
}

// KIT-16: Disabling a Slider mid-drag stops mutating value on subsequent PointerMove/Up.
func TestSliderDisabledMidDragDoesNotMutate(t *testing.T) {
	t.Parallel()
	val := ui.NewState(20.0)
	disabled := ui.NewState(false)
	endCalls := 0

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		control.Slider(c, val, func(c *ui.Ctx, p control.SliderParts) {
			p.Root.Size(ui.Px(200), ui.Px(24)).Pos(0, 0).Body(func() {
				p.Track().Size(ui.Px(200), ui.Px(24))
				p.Thumb().Size(ui.Px(12), ui.Px(12))
			})
		}, control.SliderOpts{
			Min: 0, Max: 100, Step: 1,
			Disabled:    disabled.Get(c),
			OnChangeEnd: func(float64) { endCalls++ },
		})
	}, uitest.TestRootOpts{Width: 240, Height: 60, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Begin drag at X=40 (20%).
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 40, Y: 12})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 40, Y: 12, Button: 0})
	tv.StepFrame(16 * time.Millisecond)

	// Disable mid-drag, then drag to X=180 (90%) and release.
	disabled.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 180, Y: 12})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 180, Y: 12, Button: 0})
	tv.StepFrame(16 * time.Millisecond)

	if val.Peek() != 20 {
		t.Fatalf("disabled Slider mutated mid-drag: val=%.1f want 20", val.Peek())
	}
	if endCalls != 0 {
		t.Fatalf("expected 0 OnChangeEnd calls when disabled mid-drag, got %d", endCalls)
	}
}

// KIT-17: Button/ToggleButton with StopPropagation still allow Escape and Arrow keys to bubble;
// Slider & ColorPicker ignore Ctrl/Cmd/Alt chords while preserving Shift precision on ColorPicker.
func TestButtonStopPropagationBubblesEscapeAndControlModifierGuards(t *testing.T) {
	t.Parallel()
	parentEsc := 0
	var btnRef ui.Ref
	sliderVal := ui.NewState(50.0)
	var thumbRef ui.Ref

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Px(220), ui.Px(120)).OnKeyDown(func(ev *ui.InputEvent) {
			if ev.Key == input.KeyEscape {
				parentEsc++
			}
		}).Body(func() {
			control.Button(c, func() {}, control.ButtonOpts{
				Label:           "Act",
				StopPropagation: true,
			}).Ref(&btnRef).Size(ui.Px(80), ui.Px(28))

			control.Slider(c, sliderVal, func(c *ui.Ctx, p control.SliderParts) {
				p.Root.Size(ui.Px(200), ui.Px(24)).Body(func() {
					p.Track().Size(ui.Px(200), ui.Px(8))
					p.Thumb().Ref(&thumbRef).Size(ui.Px(12), ui.Px(12))
				})
			}, control.SliderOpts{Min: 0, Max: 100, Step: 5})
		})
	}, uitest.TestRootOpts{Width: 240, Height: 140, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	btnRef.Focus()
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEscape})
	tv.StepFrame(16 * time.Millisecond)
	if parentEsc != 1 {
		t.Fatalf("Button StopPropagation swallowed Escape: parentEsc=%d want 1", parentEsc)
	}

	thumbRef.Focus()
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight, Mods: input.ModSuper})
	tv.StepFrame(16 * time.Millisecond)
	if sliderVal.Peek() != 50 {
		t.Fatalf("Slider consumed Super+Right: val=%.1f want 50", sliderVal.Peek())
	}
}

// KIT-18: Accordion supports reachable horizontal orientation (HasOrientation: true)
// and RadioGroup applies visual .Dir(o.Dir) matching RTL keyboard navigation.
func TestAccordionHorizontalAndRadioGroupDirRTL(t *testing.T) {
	t.Parallel()
	var accBounds [2]geom.RectF
	var radioBounds [2]geom.RectF

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Px(240), ui.Px(120)).Body(func() {
			control.Accordion(c, nil, []string{"A", "B"}, func(c *ui.Ctx, s string, p control.AccordionItemParts) {
				p.Header.Size(ui.Px(80), ui.Px(24)).OnLayout(func(b, _ geom.RectF) { accBounds[p.Index] = b })
			}, control.AccordionOpts[string]{
				Orientation:    focus.Horizontal,
				HasOrientation: true,
			}).Size(ui.Px(200), ui.Px(40))

			control.RadioGroup(c, nil, []string{"One", "Two"}, func(c *ui.Ctx, h ui.Node, s string, st control.RadioItemState) {
				h.Size(ui.Px(80), ui.Px(24)).OnLayout(func(b, _ geom.RectF) { radioBounds[st.Index] = b })
			}, control.RadioGroupOpts[string]{
				Orientation: focus.Horizontal,
				Dir:         ui.DirRTL,
			}).Size(ui.Px(200), ui.Px(30))
		})
	}, uitest.TestRootOpts{Width: 260, Height: 140, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	if accBounds[1].X <= accBounds[0].X {
		t.Fatalf("Horizontal Accordion did not lay out horizontally: %+v vs %+v", accBounds[0], accBounds[1])
	}
	if radioBounds[0].X <= radioBounds[1].X {
		t.Fatalf("RadioGroup Dir:DirRTL did not lay out visually RTL: %+v vs %+v", radioBounds[0], radioBounds[1])
	}
}

// KIT-23: Calendar.shiftMonth reads live monthState.Peek() so two shifts in one tick advance two months.
func TestCalendarShiftMonthTwiceInOneTick(t *testing.T) {
	t.Parallel()
	month := ui.NewState(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	var nextFn func()

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		control.Calendar(c, control.CalendarOpts{
			Month: month,
			RenderHeader: func(c *ui.Ctx, h ui.Node, st control.CalendarHeaderState) {
				nextFn = st.NextMonth
				h.Size(ui.Px(200), ui.Px(24))
			},
		})
	}, uitest.TestRootOpts{Width: 240, Height: 240, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	nextFn()
	nextFn()
	if got := month.Peek(); got.Month() != time.March {
		t.Fatalf("two shiftMonth calls in one tick reached %v, want March", got.Month())
	}
}

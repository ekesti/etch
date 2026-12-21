package control_test

import (
	"fmt"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/kit/control"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestDisclosureFoldAnimatesHeightIsolatesBodyAndNoDevWarnings(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	bodyBuilds := 0
	var belowBounds geom.RectF

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).W(ui.Px(300)).Body(func() {
			control.Disclosure(c, open,
				func(c *ui.Ctx, h ui.Node, isOpen bool) {
					h.H(ui.Px(30)).Body(func() {
						ui.Text(c, fmt.Sprintf("Toggle:%v", isOpen), ui.TextStyle{Size: 13})
					})
				},
				func(c *ui.Ctx, h ui.Node, _ control.DisclosureState) {
					bodyBuilds++
					// 40 child nodes (> 32 threshold) to verify Memo isolation prevents
					// both body rebuilds and l2_anim_heavy_scope dev warnings!
					h.Body(func() {
						for i := range 40 {
							ui.Box(c).H(ui.Px(3)).Bg(ui.Hex(uint32(0x101010 + i*0x010101)))
						}
					})
				},
				control.DisclosureOpts{
					Label:      "Details",
					Fold:       true,
					Transition: ui.TransitionSpec{Duration: 200 * time.Millisecond, Bezier: [4]float32{0, 0, 1, 1}},
				},
			)
			ui.Box(c).H(ui.Px(20)).OnLayout(func(b, _ geom.RectF) { belowBounds = b })
		})
	}, uitest.TestRootOpts{Width: 320, Height: 300, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)
	tv.StepFrame(16 * time.Millisecond)

	if belowBounds.Y < 29 || belowBounds.Y > 31 {
		t.Fatalf("closed sibling Y = %v, want 30", belowBounds.Y)
	}

	// Open disclosure -> smoothly folds height from 0 toward 120 without rebuilding the 40-node body!
	open.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	buildsOnOpen := bodyBuilds
	if buildsOnOpen != 1 {
		t.Fatalf("bodyBuilds on open = %d, want 1", buildsOnOpen)
	}

	sawMid := false
	for range 20 {
		tv.StepFrame(16 * time.Millisecond)
		if belowBounds.Y > 45 && belowBounds.Y < 135 {
			sawMid = true
		}
	}
	if !sawMid {
		t.Fatalf("expected intermediate sibling Y during fold open, final Y=%v", belowBounds.Y)
	}
	if belowBounds.Y < 148 || belowBounds.Y > 152 {
		t.Fatalf("expected settled open sibling Y ~150 (30 + 120), got %v", belowBounds.Y)
	}
	if bodyBuilds != buildsOnOpen {
		t.Fatalf("Fold open rebuilt panel body during animation: %d -> %d", buildsOnOpen, bodyBuilds)
	}

	// Close disclosure -> smoothly folds back to 30 and unmounts cleanly.
	open.Set(false)
	tv.StepFrame(16 * time.Millisecond)
	buildsOnClose := bodyBuilds

	sawCloseMid := false
	for range 25 {
		tv.StepFrame(16 * time.Millisecond)
		if belowBounds.Y > 45 && belowBounds.Y < 135 {
			sawCloseMid = true
		}
	}
	if !sawCloseMid {
		t.Fatalf("expected intermediate sibling Y during fold close, final Y=%v", belowBounds.Y)
	}
	if belowBounds.Y < 29 || belowBounds.Y > 31 {
		t.Fatalf("expected settled closed sibling Y ~30, got %v", belowBounds.Y)
	}
	if bodyBuilds != buildsOnClose {
		t.Fatalf("Fold close rebuilt panel body during animation: %d -> %d", buildsOnClose, bodyBuilds)
	}

	// Must produce zero l2_anim_heavy_scope or frequent_root_rebuild warnings!
	tv.AssertNoDevWarnings(t)
}

func TestAccordionFoldKeepMounted(t *testing.T) {
	t.Parallel()
	openItems := ui.NewState([]string{"a"})
	var mountedCount int

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		control.Accordion(c, openItems, []string{"a", "b"},
			func(c *ui.Ctx, item string, parts control.AccordionItemParts) {
				parts.Header.H(ui.Px(24)).Body(func() {
					ui.Text(c, item, ui.TextStyle{Size: 13})
				})
				parts.RenderContent(c, func(c *ui.Ctx, h ui.Node, _ control.DisclosureState) {
					seen := ui.Use(c, func(v *int) { *v = 1; mountedCount++ })
					_ = seen
					h.Body(func() {
						ui.Box(c).H(ui.Px(60))
					})
				})
			},
			control.AccordionOpts[string]{
				Collapsible: true,
				Fold:        true,
				KeepMounted: true,
				Transition:  ui.TransitionSpec{Duration: 120 * time.Millisecond, Bezier: [4]float32{0, 0, 1, 1}},
			},
		)
	}, uitest.TestRootOpts{Width: 300, Height: 240, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)
	tv.StepFrame(16 * time.Millisecond)

	openItems.Set(nil)
	for range 15 {
		tv.StepFrame(16 * time.Millisecond)
	}
	openItems.Set([]string{"a"})
	for range 15 {
		tv.StepFrame(16 * time.Millisecond)
	}
	if mountedCount != 2 {
		t.Fatalf("KeepMounted Accordion expected 2 initial mounts (a, b) with state preserved, got %d", mountedCount)
	}
	tv.AssertNoDevWarnings(t)
}

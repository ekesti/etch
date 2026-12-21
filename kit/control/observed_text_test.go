package control_test

import (
	"fmt"
	"math"
	"testing"
	"time"

	"ekesti.dev/etch/kit/control"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestObservedTextIsolatesParentScopeAndTriggersNoDevWarnings(t *testing.T) {
	t.Parallel()
	target := ui.NewState[float32](0)
	parentBuilds := 0
	var lastText string

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		parentBuilds++
		ch := ui.Spring(c, target.Get(c), ui.SpringSnappy())
		ui.WithTextStyle(c, ui.TextStyle{Size: 14}, func() {
			ui.WithFg(c, ui.Hex(0xE2E8F0), func() {
				ui.Col(c).Fill().Body(func() {
					// 35 static sibling nodes in the parent root (> 20 root threshold)
					// to prove ObservedText isolates L2 ticks to its 1-node Scope and
					// never triggers l2_anim_heavy_scope!
					for range 35 {
						ui.Box(c).H(ui.Px(2))
					}
					control.ObservedText(c, ch, func(v float32) string {
						lastText = fmt.Sprintf("%d%%", int(math.Round(float64(v*100))))
						return lastText
					}, control.ObservedTextOpts{TestID: "pct-readout"}).PadAll(4)
				})
			})
		})
	}, uitest.TestRootOpts{Width: 240, Height: 160, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)
	tv.StepFrame(16 * time.Millisecond)

	if lastText != "0%" {
		t.Fatalf("initial text = %q, want %q", lastText, "0%")
	}
	if parentBuilds != 1 {
		t.Fatalf("initial parentBuilds = %d, want 1", parentBuilds)
	}

	target.Set(1)
	tv.StepFrame(16 * time.Millisecond)
	buildsAfterTrigger := parentBuilds

	sawIntermediate := false
	for range 50 {
		tv.StepFrame(16 * time.Millisecond)
		if lastText != "0%" && lastText != "100%" {
			sawIntermediate = true
		}
	}
	if !sawIntermediate {
		t.Fatalf("expected intermediate formatted percentage during spring, lastText=%q", lastText)
	}
	if lastText != "100%" {
		t.Fatalf("settled text = %q, want %q", lastText, "100%")
	}
	if parentBuilds != buildsAfterTrigger {
		t.Fatalf("ObservedText rebuilt parent scope during animation: %d -> %d", buildsAfterTrigger, parentBuilds)
	}
	tv.AssertNoDevWarnings(t)
}

func TestObservedTextDefaultFormat(t *testing.T) {
	t.Parallel()
	var seen string
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ch := ui.ConstChannel(42)
		control.ObservedText(c, ch, nil, control.ObservedTextOpts{TestID: "def"})
		control.ObservedText(c, ui.ConstChannel(7), func(v float32) string {
			seen = fmt.Sprintf("v=%.0f", v)
			return seen
		})
	}, uitest.TestRootOpts{Width: 160, Height: 80, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)
	if seen != "v=7" {
		t.Fatalf("seen = %q, want v=7", seen)
	}
	tv.AssertNoDevWarnings(t)
}

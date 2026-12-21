package ui

import (
	"testing"
	"time"

	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gpu/software"
)

func TestCornerStyleDefaultContinuousAndRootOptsOverride(t *testing.T) {
	t.Parallel()
	runCase := func(rootStyle CornerStyle) (sharpFlags, roundFlags, circFlags, bevelFlags scene.ItemFlags) {
		sr := software.NewRenderer(300, 120, 1)
		defer sr.Destroy()
		v := newHeadlessView(sr, 300, 120, 1, func(c *Ctx) {
			Row(c).Size(Px(300), Px(120)).Body(func() {
				Box(c).Size(Px(50), Px(40)).Bg(Hex(0x111111))                                       // sharp (Radius=0)
				Box(c).Size(Px(50), Px(40)).Radius(8).Bg(Hex(0x222222))                             // rounded (CornerAuto)
				Box(c).Size(Px(50), Px(40)).Radius(8).CornerStyle(CornerCircular).Bg(Hex(0x333333)) // explicit circular
				Box(c).Size(Px(50), Px(40)).Radius(8).CornerStyle(CornerBevel).Bg(Hex(0x444444))    // explicit bevel
			})
		}, RootOpts{CornerStyle: rootStyle})
		defer v.Detach()
		if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
			t.Fatalf("stepFrame: %v", err)
		}
		items := v.surf.WorkScene().Items
		if len(items) < 4 {
			t.Fatalf("expected 4 rect items, got %d", len(items))
		}
		_, sharpFlags = scene.UnpackXFFlags(items[0].XFFlags)
		_, roundFlags = scene.UnpackXFFlags(items[1].XFFlags)
		_, circFlags = scene.UnpackXFFlags(items[2].XFFlags)
		_, bevelFlags = scene.UnpackXFFlags(items[3].XFFlags)
		return
	}

	// Default RootOpts (CornerAuto -> CornerContinuous):
	sharp, round, circ, bevel := runCase(CornerAuto)
	if sharp&scene.FlagSquircle != 0 || sharp&scene.FlagOpaqueRect == 0 {
		t.Fatalf("sharp rect should stay opaque fast-path without FlagSquircle, got flags=0x%x", sharp)
	}
	if round&scene.FlagSquircle == 0 {
		t.Fatalf("default rounded rect should emit FlagSquircle (CornerContinuous), got flags=0x%x", round)
	}
	if circ&(scene.FlagSquircle|scene.FlagBevel) != 0 {
		t.Fatalf("explicit CornerCircular should clear squircle/bevel flags, got flags=0x%x", circ)
	}
	if bevel&scene.FlagBevel == 0 {
		t.Fatalf("explicit CornerBevel should emit FlagBevel, got flags=0x%x", bevel)
	}

	// RootOpts{CornerStyle: CornerCircular} flips default rounded rects to circular:
	_, roundCirc, _, _ := runCase(CornerCircular)
	if roundCirc&(scene.FlagSquircle|scene.FlagBevel) != 0 {
		t.Fatalf("RootOpts CornerCircular should default rounded rects to circular, got flags=0x%x", roundCirc)
	}
}

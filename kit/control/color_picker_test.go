package control_test

import (
	"math"
	"testing"
	"time"

	"ekesti.dev/etch/kit/control"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestColorPickerHSVHelpers(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		col  ui.Color
		h    float32
		s    float32
		v    float32
		hex  string
	}{
		{"red", ui.Hex(0xFF0000), 0, 1, 1, "#FF0000FF"},
		{"yellow", ui.Hex(0xFFFF00), 60, 1, 1, "#FFFF00FF"},
		{"green", ui.Hex(0x00FF00), 120, 1, 1, "#00FF00FF"},
		{"cyan", ui.Hex(0x00FFFF), 180, 1, 1, "#00FFFFFF"},
		{"blue", ui.Hex(0x0000FF), 240, 1, 1, "#0000FFFF"},
		{"magenta", ui.Hex(0xFF00FF), 300, 1, 1, "#FF00FFFF"},
		{"white", ui.Hex(0xFFFFFF), 0, 0, 1, "#FFFFFFFF"},
		{"black", ui.Hex(0x000000), 0, 0, 0, "#000000FF"},
		{"halfAlphaOrange", ui.RGBA(1, 0.5, 0, 0.5), 30, 1, 1, "#FF800080"},
	}
	for _, tc := range cases {
		h, s, v := control.RGBToHSV(tc.col)
		if math.Abs(float64(h-tc.h)) > 0.5 || math.Abs(float64(s-tc.s)) > 1e-3 || math.Abs(float64(v-tc.v)) > 1e-3 {
			t.Fatalf("%s: RGBToHSV = (%.2f, %.3f, %.3f), want (%.2f, %.3f, %.3f)", tc.name, h, s, v, tc.h, tc.s, tc.v)
		}
		if gotHex := control.FormatHexRGBA(tc.col); gotHex != tc.hex {
			t.Fatalf("%s: FormatHexRGBA = %q, want %q", tc.name, gotHex, tc.hex)
		}
		tp := tc.col.Premul()
		rt := control.HSVToRGB(h, s, v, tp[3])
		rp := rt.Premul()
		if math.Abs(float64(rp[0]-tp[0])) > 1e-3 ||
			math.Abs(float64(rp[1]-tp[1])) > 1e-3 ||
			math.Abs(float64(rp[2]-tp[2])) > 1e-3 ||
			math.Abs(float64(rp[3]-tp[3])) > 1e-3 {
			t.Fatalf("%s: HSVToRGB round-trip = %+v, want %+v", tc.name, rt, tc.col)
		}
	}

	// Hue wrapping and channel clamping.
	wrapped := control.HSVToRGB(-60, 1.5, 2.0, 1.5)
	if hex := control.FormatHexRGBA(wrapped); hex != "#FF00FFFF" {
		t.Fatalf("HSVToRGB(-60, 1.5, 2, 1.5) = %s, want #FF00FFFF", hex)
	}
	if hex := control.FormatHexRGBA(control.HSVToRGB(360, 1, 1, 0)); hex != "#00000000" {
		t.Fatalf("HSVToRGB(360, 1, 1, 0) = %s, want #00000000", hex)
	}
}

func TestColorPickerPointerDragClickStabilityAndExternalSync(t *testing.T) {
	t.Parallel()
	colState := ui.NewState(ui.Hex(0xFF0000))
	disabled := ui.NewState(false)
	rootBuilds := 0
	var changes []ui.Color
	var lastParts control.ColorPickerParts
	var svRef *ui.Ref

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		rootBuilds++
		control.ColorPicker(c, colState, func(c *ui.Ctx, parts control.ColorPickerParts) {
			lastParts = parts
			svRef = ui.Use[ui.Ref](c)
			parts.Root.Gap(8).Pos(10, 10)
			parts.SVPlane().Ref(svRef).Size(ui.Px(200), ui.Px(100))
			parts.HueBar().Size(ui.Px(200), ui.Px(20))
			parts.AlphaBar().Size(ui.Px(200), ui.Px(20))
		}, control.ColorPickerOpts{
			ShowAlpha: true,
			Disabled:  disabled.Get(c),
			Label:     "Accent",
			TestID:    "accent-picker",
			OnChange:  func(c ui.Color) { changes = append(changes, c) },
		})
	}, uitest.TestRootOpts{Width: 240, Height: 180, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	if rootBuilds != 1 {
		t.Fatalf("initial rootBuilds = %d, want 1", rootBuilds)
	}
	if lastParts.Hex != "#FF0000FF" || lastParts.Hue != 0 || lastParts.Sat != 1 || lastParts.Val != 1 || lastParts.Alpha != 1 {
		t.Fatalf("unexpected initial parts: %+v", lastParts)
	}

	// Verify SVPlane and HueBar actually painted gradients via pixel readback.
	w, _, pix := tv.Readback()
	pxAt := func(x, y int) [4]uint8 {
		off := (y*w + x) * 4
		return [4]uint8{pix[off], pix[off+1], pix[off+2], pix[off+3]}
	}
	// SVPlane is at (10..210, 10..110). Top-left (11,11) near white, bottom-left (11,109) near black.
	tl := pxAt(12, 12)
	bl := pxAt(12, 108)
	if tl[0] < 220 || tl[1] < 220 || tl[2] < 220 {
		t.Fatalf("expected SVPlane top-left near white, got %v", tl)
	}
	if bl[0] > 30 || bl[1] > 30 || bl[2] > 30 {
		t.Fatalf("expected SVPlane bottom-left near black, got %v", bl)
	}

	// 1. Click on SVPlane at center (110, 60) -> Sat=0.5, Val=0.5.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 110, Y: 60})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 110, Y: 60, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 110, Y: 60, Button: 0})
	tv.StepFrame(16 * time.Millisecond)
	if math.Abs(float64(lastParts.Sat-0.5)) > 1e-3 || math.Abs(float64(lastParts.Val-0.5)) > 1e-3 {
		t.Fatalf("SVPlane click: Sat=%.3f Val=%.3f, want 0.5, 0.5", lastParts.Sat, lastParts.Val)
	}

	// 2. Immediate drag (1px move with Slop: -1) on SVPlane down to Val=0 (Y=110), Sat=0.75 (X=160).
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 110, Y: 60, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 111, Y: 60}) // 1px move must respond immediately!
	tv.StepFrame(16 * time.Millisecond)
	if math.Abs(float64(lastParts.Sat-0.505)) > 1e-3 {
		t.Fatalf("Slop:-1 1px move did not update immediately: Sat=%.4f", lastParts.Sat)
	}
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 160, Y: 110})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 160, Y: 110, Button: 0})
	tv.StepFrame(16 * time.Millisecond)
	if math.Abs(float64(lastParts.Sat-0.75)) > 1e-3 || lastParts.Val != 0 {
		t.Fatalf("SVPlane drag to black: Sat=%.3f Val=%.3f, want 0.75, 0", lastParts.Sat, lastParts.Val)
	}

	// 3. HueBar (at X=10..210, Y=118..138) drag to 180 deg (X=110) while Val == 0.
	// Hue must update to 180 and Sat must remain 0.75!
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 60, Y: 128})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 60, Y: 128, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 110, Y: 128})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 110, Y: 128, Button: 0})
	tv.StepFrame(16 * time.Millisecond)
	if math.Abs(float64(lastParts.Hue-180)) > 0.5 || math.Abs(float64(lastParts.Sat-0.75)) > 1e-3 || lastParts.Val != 0 {
		t.Fatalf("Hue drag while Val=0 failed stability: Hue=%.2f Sat=%.3f Val=%.3f", lastParts.Hue, lastParts.Sat, lastParts.Val)
	}

	// 4. Drag Val back up to 1 (Y=10, X=160) -> recovers Hue=180, Sat=0.75, Val=1!
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 160, Y: 60})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 160, Y: 60, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 160, Y: 10})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 160, Y: 10, Button: 0})
	tv.StepFrame(16 * time.Millisecond)
	if math.Abs(float64(lastParts.Hue-180)) > 0.5 || math.Abs(float64(lastParts.Sat-0.75)) > 1e-3 || lastParts.Val != 1 {
		t.Fatalf("recover from Val=0 failed: %+v", lastParts)
	}

	// 5. AlphaBar (at X=10..210, Y=146..166): drag to 0 (X=10), verify Hue/Sat/Val stay stable, then back to 0.5 (X=110).
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 110, Y: 156})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 110, Y: 156, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 10, Y: 156})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 10, Y: 156, Button: 0})
	tv.StepFrame(16 * time.Millisecond)
	if lastParts.Alpha != 0 || math.Abs(float64(lastParts.Hue-180)) > 0.5 || math.Abs(float64(lastParts.Sat-0.75)) > 1e-3 || lastParts.Val != 1 {
		t.Fatalf("Alpha=0 stability failed: %+v", lastParts)
	}
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 10, Y: 156, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 110, Y: 156})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 110, Y: 156, Button: 0})
	tv.StepFrame(16 * time.Millisecond)
	if math.Abs(float64(lastParts.Alpha-0.5)) > 1e-3 || math.Abs(float64(lastParts.Hue-180)) > 0.5 {
		t.Fatalf("Alpha=0.5 recovery failed: %+v", lastParts)
	}

	if rootBuilds != 1 {
		t.Fatalf("ColorPicker rebuilt parent scope: rootBuilds=%d, want 1", rootBuilds)
	}

	// 6. External color change syncs HSVA cleanly.
	colState.Set(ui.Hex(0x00FF00))
	tv.StepFrame(16 * time.Millisecond)
	if math.Abs(float64(lastParts.Hue-120)) > 0.5 || lastParts.Sat != 1 || lastParts.Val != 1 || lastParts.Alpha != 1 || lastParts.Hex != "#00FF00FF" {
		t.Fatalf("external sync to green failed: %+v", lastParts)
	}

	// 7. Accessibility tree has Root, HueBar, and AlphaBar sliders.
	tree, _ := tv.Harness().AccessTree()
	if an, ok := findAccessByLabel(tree, "Accent"); !ok || an.TestID != "accent-picker" {
		t.Fatalf("missing ColorPicker root AccessNode: ok=%v %+v", ok, an)
	}
	if hueAn, ok := findAccessByLabel(tree, "Accent hue"); !ok || hueAn.Role != input.RoleSlider || hueAn.Now != 120 {
		t.Fatalf("unexpected HueBar AccessNode: ok=%v %+v", ok, hueAn)
	}
	if alphaAn, ok := findAccessByLabel(tree, "Accent alpha"); !ok || alphaAn.Role != input.RoleSlider || alphaAn.Now != 100 {
		t.Fatalf("unexpected AlphaBar AccessNode: ok=%v %+v", ok, alphaAn)
	}

	// 8. Disabled blocks pointer interaction.
	disabled.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	prevChanges := len(changes)
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 110, Y: 128, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 110, Y: 128, Button: 0})
	tv.StepFrame(16 * time.Millisecond)
	if len(changes) != prevChanges || lastParts.Hex != "#00FF00FF" {
		t.Fatalf("disabled ColorPicker still mutated color: changes=%d->%d hex=%s", prevChanges, len(changes), lastParts.Hex)
	}

	// 9. Re-enable and test keyboard + AccessAction stepping + incremental pixel parity.
	disabled.Set(false)
	tv.StepFrame(16 * time.Millisecond)
	tree, _ = tv.Harness().AccessTree()
	hueAn, _ := findAccessByLabel(tree, "Accent hue")
	tv.SendEvent(uitest.Event{Kind: uitest.AccessAction, ID: hueAn.ID, Action: input.AccessIncrement})
	tv.StepFrame(16 * time.Millisecond)
	if math.Abs(float64(lastParts.Hue-125)) > 0.5 {
		t.Fatalf("HueBar AccessIncrement = %.2f, want 125", lastParts.Hue)
	}
	svRef.Focus()
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyLeft})
	tv.StepFrame(16 * time.Millisecond)
	if math.Abs(float64(lastParts.Sat-0.95)) > 1e-3 {
		t.Fatalf("SVPlane KeyLeft Sat = %.3f, want 0.95", lastParts.Sat)
	}
	if err := tv.AuditRebuildParity(2); err != nil {
		t.Fatalf("ColorPicker AuditRebuildParity: %v", err)
	}
}

func TestColorPickerWithoutAlpha(t *testing.T) {
	t.Parallel()
	colState := ui.NewState(ui.Hex(0x336699))
	var partsOut control.ColorPickerParts

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		control.ColorPicker(c, colState, func(c *ui.Ctx, parts control.ColorPickerParts) {
			partsOut = parts
			parts.Root.Gap(6)
			parts.SVPlane().Size(ui.Px(120), ui.Px(80))
			parts.HueBar().Size(ui.Px(120), ui.Px(16))
			parts.AlphaBar().Size(ui.Px(120), ui.Px(16)) // safe no-op when ShowAlpha=false
		}, control.ColorPickerOpts{
			ShowAlpha: false,
			Label:     "Solid",
		})
	}, uitest.TestRootOpts{Width: 160, Height: 140, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	if partsOut.AlphaBar().Key() != 0 {
		t.Fatalf("expected zero AlphaBar handle when ShowAlpha=false, got %v", partsOut.AlphaBar().Key())
	}
	tree, _ := tv.Harness().AccessTree()
	if _, ok := findAccessByLabel(tree, "Solid alpha"); ok {
		t.Fatal("unexpected AlphaBar AccessNode when ShowAlpha=false")
	}
}

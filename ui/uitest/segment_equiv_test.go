//go:build darwin

package uitest_test

import (
	"fmt"
	"image"
	"testing"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/uibridge"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func runSegmentMetalPixelEquivalence(t *testing.T) *image.NRGBA {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping Metal offscreen pixel equivalence test under -short")
	}
	selected := ui.NewState(0)
	showMenu := ui.NewState(false)
	tab := ui.NewState(0)

	app := func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Px(640), ui.Px(480)).Bg(ui.Hex(0x0F172A)).PadAll(12).Gap(8).Body(func() {
			ui.Scope(c, func(c *ui.Ctx) {
				tCur := tab.Get(c)
				ui.Row(c).Size(ui.Fill, ui.Px(32)).Gap(8).Body(func() {
					for i := range 3 {
						idx := i
						bg := ui.Hex(0x1E293B)
						if idx == tCur {
							bg = ui.Hex(0x2563EB)
						}
						ui.Box(c).Size(ui.Px(88), ui.Px(28)).Radius(6).Bg(bg).Align(ui.AlignCenter, ui.AlignCenter).Body(func() {
							ui.Text(c, fmt.Sprintf("Tab %d", idx), text.Style{Size: 12}).Fg(ui.Hex(0xFFFFFF))
						})
					}
				})
			})
			ui.Col(c).Size(ui.Fill, ui.Px(200)).Clip(ui.ClipRect).Gap(4).Body(func() {
				for i := range 5 {
					idx := i
					ui.Scope(c, func(c *ui.Ctx) {
						bg := ui.Hex(0x1E293B)
						if selected.Get(c) == idx {
							bg = ui.Hex(0x334155)
						}
						ui.Row(c).Size(ui.Fill, ui.Px(26)).Radius(4).Bg(bg).PadXY(8, 0).Align(ui.AlignStart, ui.AlignCenter).Body(func() {
							ui.Text(c, fmt.Sprintf("Item %d", idx), text.Style{Size: 12}).Fg(ui.Hex(0xE2E8F0))
						})
					})
				}
			})
			ui.Scope(c, func(c *ui.Ctx) {
				if showMenu.Get(c) {
					ui.Box(c).Absolute().Portal(ui.PortalOpts{ZOrder: 50}).Pos(420, 44).Size(ui.Px(160), ui.Px(84)).Radius(8).Bg(ui.Hex(0x1E293B)).Shadow(ui.Shadow{Blur: 12, Color: ui.RGBA(0, 0, 0, 0.4)}).Clip(ui.ClipRect).Body(func() {
						ui.Col(c).Size(ui.Fill, ui.Fill).PadAll(8).Gap(6).Body(func() {
							ui.Text(c, "Export CSV", text.Style{Size: 12}).Fg(ui.Hex(0xF8FAFC))
							ui.Text(c, "Export PDF", text.Style{Size: 12}).Fg(ui.Hex(0xF8FAFC))
						})
					})
				}
			})
		})
	}

	tvInc, err := uitest.NewTestRoot(app, uitest.TestRootOpts{Width: 640, Height: 480, Scale: 1, Backend: "metal", DisableTasks: true})
	if err != nil {
		t.Fatalf("NewTestView inc: %v", err)
	}
	defer tvInc.Close()
	tvInc.Settle()

	var menuOpenImg *image.NRGBA
	checkEquiv := func(name string, maxFrac float64) *image.NRGBA {
		t.Helper()
		drs := uibridge.Surface(tvInc.Root()).WorkScene().DirtyRects
		if len(drs) == 0 {
			t.Fatalf("%s: expected partial DirtyRects, got 0 (full redraw)", name)
		}
		var u geom.RectF
		for _, r := range drs {
			if u.W == 0 {
				u = r
			} else {
				u = geom.RectF{
					X: min(u.X, r.X), Y: min(u.Y, r.Y),
					W: max(u.X+u.W, r.X+r.W) - min(u.X, r.X),
					H: max(u.Y+u.H, r.Y+r.H) - min(u.Y, r.Y),
				}
			}
		}
		if frac := (u.W * u.H) / (640.0 * 480.0); frac > maxFrac {
			t.Fatalf("%s: partial dirty area frac=%.3f > %.3f (%+v)", name, frac, maxFrac, u)
		}
		got := tvInc.Screenshot()
		tvRef, err := uitest.NewTestRoot(app, uitest.TestRootOpts{Width: 640, Height: 480, Scale: 1, Backend: "metal", DisableTasks: true})
		if err != nil {
			t.Fatalf("NewTestView ref: %v", err)
		}
		defer tvRef.Close()
		tvRef.Settle()
		want := tvRef.Screenshot()
		diffs, maxDelta, fx, fy := uitest.CompareGolden(got, want, uitest.GoldenOptions{})
		if diffs > 0 {
			t.Fatalf("%s: incremental Segment pixels differ from fresh rebuild: diffs=%d maxDelta=%d at (%d,%d)", name, diffs, maxDelta, fx, fy)
		}
		return want
	}

	selected.Set(2)
	tvInc.Settle()
	checkEquiv("select_row_2", 0.25)

	showMenu.Set(true)
	tvInc.Settle()
	menuOpenImg = checkEquiv("menu_open", 0.25)

	// Guard against both incremental and fresh rebuild silently blanking glyphs
	// (e.g. missing atlas residency on GPUs without MTLResidencySet): the open
	// menu at (420..580, 44..128) must contain bright "Export CSV"/"Export PDF"
	// text pixels well above the 0x1E293B background.
	brightTextPx := 0
	for y := 48; y < 120; y++ {
		for x := 424; x < 576; x++ {
			c := menuOpenImg.NRGBAAt(x, y)
			if c.R > 180 && c.G > 180 && c.B > 180 {
				brightTextPx++
			}
		}
	}
	if brightTextPx < 50 {
		t.Fatalf("menu_open: expected visible text glyph pixels in menu box, got only %d bright pixels", brightTextPx)
	}

	tab.Set(2)
	tvInc.Settle()
	checkEquiv("tab_2", 0.25)

	showMenu.Set(false)
	tvInc.Settle()
	checkEquiv("menu_close", 0.25)
	return menuOpenImg
}

func TestSegmentMetalPixelEquivalence(t *testing.T) {
	runSegmentMetalPixelEquivalence(t)
}

func TestSegmentMetalPixelEquivalenceNoResidencySet(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping Metal offscreen pixel equivalence test under -short")
	}
	want := runSegmentMetalPixelEquivalence(t)
	t.Setenv("ETCH_METAL_NO_RESIDENCY_SET", "1")
	got := runSegmentMetalPixelEquivalence(t)
	diffs, maxDelta, fx, fy := uitest.CompareGolden(got, want, uitest.GoldenOptions{})
	if diffs > 0 {
		t.Fatalf("no-residency-set Metal pixels differ from default Metal: diffs=%d maxDelta=%d at (%d,%d)", diffs, maxDelta, fx, fy)
	}
}

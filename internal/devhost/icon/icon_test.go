package icon_test

import (
	"math"
	"testing"

	"ekesti.dev/etch/gfx/svg"
	"ekesti.dev/etch/internal/devhost/icon"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func approxEq(a, b, tol float32) bool {
	return math.Abs(float64(a-b)) <= float64(tol)
}

func countNonZeroPixels(pix []byte, x0, y0, x1, y1, strideW int) int {
	n := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			off := (y*strideW + x) * 4
			if pix[off] > 0 || pix[off+1] > 0 || pix[off+2] > 0 || pix[off+3] > 0 {
				n++
			}
		}
	}
	return n
}

func TestOpen1DStrokePathsSoftwareRender(t *testing.T) {
	t.Parallel()
	horiz := icon.StrokeDef("horiz", 24, 2, "M4 12 H20")
	vert := icon.StrokeDef("vert", 24, 2, "M12 4 V20")

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Row(c).Size(ui.Px(64), ui.Px(32)).Gap(8).Body(func() {
			icon.Icon(c, horiz, icon.IconOpts{Size: 24, Color: ui.Hex(0xFF0000)})
			icon.Icon(c, vert, icon.IconOpts{Size: 24, Color: ui.Hex(0x00FF00)})
		})
	}, uitest.TestRootOpts{Width: 64, Height: 32, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	w, _, pix := tv.Readback()
	// Horizontal line occupies x=[4..20], y~12 in first 24x24 icon.
	horizCount := countNonZeroPixels(pix, 4, 10, 20, 15, w)
	if horizCount < 14 {
		t.Fatalf("horizontal open stroke pixels = %d, want >= 14", horizCount)
	}
	// Vertical line occupies x~[32+12]=44, y=[4..20] in second 24x24 icon.
	vertCount := countNonZeroPixels(pix, 42, 4, 47, 20, w)
	if vertCount < 14 {
		t.Fatalf("vertical open stroke pixels = %d, want >= 14", vertCount)
	}
}

func TestAllCatalogIconsAndImageRender(t *testing.T) {
	t.Parallel()
	catalog := []icon.Def{
		icon.Crosshair,
		icon.Layers,
		icon.Cpu,
		icon.Activity,
		icon.Sliders,
		icon.Database,
		icon.Refresh,
		icon.Close,
		icon.ChevronRight,
		icon.ChevronDown,
		icon.Play,
		icon.Pause,
		icon.Record,
		icon.StepForward,
		icon.Trash,
		icon.Camera,
		icon.ZoomIn,
		icon.ZoomOut,
		icon.Maximize,
		icon.Zap,
		icon.AlertTriangle,
		icon.Flame,
		icon.Search,
		icon.Pin,
		icon.ExternalLink,
		icon.Copy,
		icon.Check,
		icon.RotateCcw,
		icon.PanelRight,
		icon.AppWindow,
		icon.LayoutGrid,
		icon.Eye,
		icon.EyeOff,
		icon.Film,
		icon.Grid,
		icon.ArrowRight,
		icon.Target,
		icon.Radio,
	}

	const cols = 8
	const cell = 32
	rows := (len(catalog) + cols - 1) / cols
	viewW := cols * cell
	viewH := (rows + 1) * cell // extra row for custom aspect-fit & FillDef tests

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Px(float32(viewW)), ui.Px(float32(viewH))).Body(func() {
			for r := range rows {
				ui.Row(c).Size(ui.Px(float32(viewW)), ui.Px(cell)).Body(func() {
					for colIdx := range cols {
						idx := r*cols + colIdx
						if idx >= len(catalog) {
							break
						}
						def := catalog[idx]
						icon.Icon(c, def, icon.IconOpts{
							Size:   cell,
							Color:  ui.Hex(0xE2E8F0),
							Label:  def.Name,
							TestID: "icon-" + def.Name,
						})
					}
				})
			}
			// Bottom row: non-square aspect-fit Icon + FillDef + default-color Icon.
			ui.Row(c).Size(ui.Px(float32(viewW)), ui.Px(cell)).Body(func() {
				// Non-square box 64x32 should center 24x24 icon at x=[16..48].
				icon.Icon(c, icon.Check, icon.IconOpts{
					Size: 32,
				}).Size(ui.Px(64), ui.Px(32))
				// FillDef helper check.
				filled := icon.FillDef("tri", 24, "M4 4 H20 V20 Z")
				icon.Icon(c, filled, icon.IconOpts{Size: 32, Color: ui.Hex(0x38BDF8)})
			})
		})
	}, uitest.TestRootOpts{Width: viewW, Height: viewH, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()

	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	w, h, pix := tv.Readback()
	if w != viewW || h != viewH {
		t.Fatalf("readback size = %dx%d, want %dx%d", w, h, viewW, viewH)
	}

	// Verify every catalog icon rendered non-zero pixels in its 32x32 cell.
	for idx, def := range catalog {
		r := idx / cols
		c := idx % cols
		x0, y0 := c*cell, r*cell
		nz := countNonZeroPixels(pix, x0, y0, x0+cell, y0+cell, w)
		if nz == 0 {
			t.Errorf("icon %q (%d) rendered 0 non-zero pixels in cell (%d,%d)", def.Name, idx, x0, y0)
		}
		// Record must have both filled center dot at (16,16) and outer ring around r~12 (x=28).
		if def.Name == "record" {
			centerOff := ((y0+16)*w + (x0 + 16)) * 4
			if pix[centerOff+3] == 0 {
				t.Errorf("record icon center dot is transparent at (%d,%d)", x0+16, y0+16)
			}
			ringNZ := countNonZeroPixels(pix, x0+26, y0+14, x0+30, y0+18, w)
			if ringNZ == 0 {
				t.Errorf("record icon outer ring missing near right edge")
			}
		}
	}

	// Verify non-square aspect-fit Check icon centered at x=0..64 (center around x=32).
	botY := rows * cell
	aspectNZ := countNonZeroPixels(pix, 16, botY, 48, botY+32, w)
	if aspectNZ == 0 {
		t.Fatal("non-square aspect-fit icon rendered 0 pixels in center region")
	}

	// Verify FillDef triangle cell (x=64..96).
	fillNZ := countNonZeroPixels(pix, 68, botY+4, 92, botY+28, w)
	if fillNZ == 0 {
		t.Fatal("FillDef icon rendered 0 pixels")
	}

	// Verify Accessibility nodes emitted for labeled icons.
	tree, _ := tv.Harness().AccessTree()
	if tree == nil {
		t.Fatal("expected non-nil AccessTree")
	}
	foundCrosshair := false
	for _, nd := range tree.Nodes {
		if nd.TestID == "icon-crosshair" && nd.Role == input.RoleImage && nd.Label == "crosshair" {
			foundCrosshair = true
		}
	}
	if !foundCrosshair {
		t.Fatal("missing expected AccessNode for icon-crosshair")
	}

	if err := tv.AuditRebuildParity(2); err != nil {
		t.Fatalf("AuditRebuildParity failed: %v", err)
	}
}

func TestSVGAndIconFromSVG(t *testing.T) {
	t.Parallel()
	doc := svg.MustParse([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24"><rect x="2" y="2" width="20" height="20" rx="3" fill="#ff0000"/></svg>`))
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Row(c).Size(ui.Px(80), ui.Px(36)).Pad(ui.EdgeAll(4)).Gap(8).Body(func() {
			icon.SVG(c, doc, ui.SVGOpts{
				Width:  24,
				Height: 24,
				Alt:    "Doc Logo",
				TestID: "icon-svg",
			})
			icon.IconFromSVG(c, doc, icon.IconOpts{
				Size:   24,
				Color:  ui.Hex(0x22c55e),
				Label:  "Tinted Icon",
				TestID: "icon-svg-tinted",
			})
		})
	}, uitest.TestRootOpts{Width: 80, Height: 36, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.Settle(30)

	w, _, pix := tv.Readback()
	// First icon at (4..28, 4..28) -> red
	c1 := (16*w + 16) * 4
	if pix[c1] < 200 || pix[c1+1] > 40 {
		t.Fatalf("expected red original SVG at (16,16), got RGBA=%v", pix[c1:c1+4])
	}
	// Second tinted icon at (36..60, 4..28) -> green (#22c55e)
	c2 := (16*w + 48) * 4
	if pix[c2+1] <= pix[c2] || pix[c2+1] <= pix[c2+2] {
		t.Fatalf("expected green tinted IconFromSVG at (48,16), got RGBA=%v", pix[c2:c2+4])
	}

	tree, _ := tv.Harness().AccessTree()
	if tree == nil {
		t.Fatal("expected AccessTree")
	}
	seen1, seen2 := false, false
	for _, nd := range tree.Nodes {
		if nd.TestID == "icon-svg" && nd.Role == input.RoleImage && nd.Label == "Doc Logo" {
			seen1 = true
		}
		if nd.TestID == "icon-svg-tinted" && nd.Role == input.RoleImage && nd.Label == "Tinted Icon" {
			seen2 = true
		}
	}
	if !seen1 || !seen2 {
		t.Fatalf("missing accessibility nodes: seen1=%v seen2=%v", seen1, seen2)
	}
}

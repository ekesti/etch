package main

import (
	"testing"

	"ekesti.dev/etch/ui/uitest"
)

func TestLayoutGalleryPrimitivesResponsiveAndScroll(t *testing.T) {
	tv, err := uitest.NewTestRoot(Root, uitest.TestRootOpts{
		Backend: uitest.BackendSoftware,
		Width:   920,
		Height:  720,
		Scale:   1,
	})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	t.Cleanup(tv.Close)

	tv.Settle()

	// Wide viewport selects 2-column mode via OnLayout.
	if _, ok := tv.FindByText("Wide (2-col)"); !ok {
		t.Fatal("expected wide layout badge at 920dp")
	}
	if _, ok := tv.FindByText("920dp"); !ok {
		t.Fatal("expected badge width readout to contain 920dp")
	}
	if got := tv.MustFindByTestID(t, "layout-mode-badge").Bounds.W; got <= 0 {
		t.Fatalf("expected positive badge width, got %v", got)
	}

	// Verify Flex(2) box is wider than Flex(1) box.
	f1 := tv.MustFindByTestID(t, "flex-1")
	f2 := tv.MustFindByTestID(t, "flex-2")
	if f2.Bounds.W <= f1.Bounds.W {
		t.Fatalf("expected Flex(2) width (%v) > Flex(1) width (%v)", f2.Bounds.W, f1.Bounds.W)
	}

	// Verify min/max constraint box stays within [120, 260] x [48, 64].
	cb := tv.MustFindByTestID(t, "constrained-box")
	if cb.Bounds.W < 120 || cb.Bounds.W > 260 || cb.Bounds.H < 48 || cb.Bounds.H > 64 {
		t.Fatalf("constrained-box bounds %v outside [120..260]x[48..64]", cb.Bounds)
	}

	// Verify ZStack badge sits at the top-right inset of the ZStack container.
	zs := tv.MustFindByTestID(t, "zstack-demo")
	badge := tv.MustFindByTestID(t, "zstack-badge")
	if badge.Bounds.X <= zs.Bounds.X || badge.Bounds.Y < zs.Bounds.Y {
		t.Fatalf("expected zstack-badge (%v) inside top-right of zstack (%v)", badge.Bounds, zs.Bounds)
	}
	// Verify distinct gallery rows do not overlap vertically.
	if zs.Bounds.Y < f1.Bounds.Y+f1.Bounds.H {
		t.Fatalf("expected zstack row (%v) below flex row (%v)", zs.Bounds, f1.Bounds)
	}

	// Scroll the outer page down so the inner scroll card moves up, then scroll it.
	innerBefore := tv.MustFindByTestID(t, "inner-scroll")
	outer := tv.MustFindByTestID(t, "gallery-scroll")
	ocx, ocy := outer.Center()
	tv.Scroll(ocx, ocy, 0, 400)
	tv.Settle()
	innerAfterPage := tv.MustFindByTestID(t, "inner-scroll")
	if innerAfterPage.Bounds.Y >= innerBefore.Bounds.Y {
		t.Fatalf("expected inner-scroll to move up after outer scroll (before=%v after=%v)", innerBefore.Bounds.Y, innerAfterPage.Bounds.Y)
	}

	row1Before := tv.MustFindByTestID(t, "scroll-row-1")
	cx, cy := innerAfterPage.Center()
	tv.Scroll(cx, cy, 0, 120)
	tv.Settle()
	row1After := tv.MustFindByTestID(t, "scroll-row-1")
	if row1After.Bounds.Y >= row1Before.Bounds.Y {
		t.Fatalf("expected scroll-row-1 to move up after inner scroll (before=%v after=%v)", row1Before.Bounds.Y, row1After.Bounds.Y)
	}

	// Scroll back to origin to verify clean scroll reset.
	tv.Scroll(cx, cy, 0, -400)
	tv.Settle()
	tv.Scroll(ocx, ocy, 0, -800)
	tv.Settle()

	// Resize below 680dp breakpoint -> responsive OnLayout switches to Compact (1-col).
	tv.Resize(480, 720, 1)
	tv.Settle()
	if _, ok := tv.FindByText("Compact (1-col)"); !ok {
		t.Fatal("expected compact layout badge at 480dp")
	}
	if _, ok := tv.FindByText("480dp"); !ok {
		t.Fatal("expected badge width readout to contain 480dp")
	}

	// Confirm non-blank software framebuffer.
	w, h, pix := tv.Readback()
	if w != 480 || h != 720 || len(pix) != 480*720*4 {
		t.Fatalf("unexpected Readback %dx%d len=%d", w, h, len(pix))
	}
	nonZero := false
	for i := 0; i < len(pix); i += 4 {
		if pix[i] != 0 || pix[i+1] != 0 || pix[i+2] != 0 {
			nonZero = true
			break
		}
	}
	if !nonZero {
		t.Fatal("layout-gallery rendered blank black framebuffer")
	}

	tv.AssertNoDevWarnings(t)
	tv.AssertAuditRebuildParity(t, 0)
}

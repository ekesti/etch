package ui

import (
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/gpu"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
)

func TestGridAlignAutoVsAlignStartAndMeasureSpan(t *testing.T) {
	var autoChild, startChild, spanGrid, baseGrid NodeID

	surf := rt.NewSurface(nil, 400, 400, 1)
	v := newView(surf, func(c *Ctx) {
		Col(c).Fill().Body(func() {
			// Default Grid (AlignAuto) stretches Auto-sized child to cell size (100x60).
			Grid(c).Size(Px(100), Px(60)).GridCols(TrackFixed(100)).GridRows(TrackFixed(60)).Body(func() {
				autoChild = Box(c).MinW(Px(20)).MinH(Px(15)).id
			})
			// Explicit Align(AlignStart, AlignStart) must NOT stretch Auto-sized child.
			Grid(c).Size(Px(100), Px(60)).GridCols(TrackFixed(100)).GridRows(TrackFixed(60)).Align(AlignStart, AlignStart).Body(func() {
				startChild = Box(c).MinW(Px(20)).MinH(Px(15)).id
			})
			// Intrinsic measureGrid (Hug parent) with rowSpan=2 on mount (prevH == 0).
			Box(c).Size(Hug, Hug).Body(func() {
				spanGrid = Grid(c).Size(Hug, Hug).GridCols(TrackFixed(50), TrackFixed(50)).RowColGap(10, 0).Body(func() {
					Box(c).Size(Px(50), Px(90)).Span(1, 2)
					Box(c).Size(Px(50), Px(20))
					Box(c).Size(Px(50), Px(20))
				}).id
			})
			// Intrinsic measureGrid with row-0 AlignBaseline on mount (prevH == 0).
			Box(c).Size(Hug, Hug).Body(func() {
				baseGrid = Grid(c).Size(Hug, Hug).GridCols(TrackFixed(60), TrackFixed(60)).Cross(AlignBaseline).Body(func() {
					Text(c, "Big", text.Style{Size: 28}).NoWrap()
					Box(c).Size(Px(40), Px(10))
				}).id
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	v.rebuildFrame()
	if r := v.box(autoChild).Rect; r[2] != 100 || r[3] != 60 {
		t.Fatalf("default Grid (AlignAuto) child rect = %v, want 100x60", r)
	}
	if r := v.box(startChild).Rect; r[2] != 20 || r[3] != 15 {
		t.Fatalf("explicit Grid AlignStart child rect = %v, want 20x15", r)
	}
	if r := v.box(spanGrid).Rect; r[3] < 89.5 {
		t.Fatalf("Hug Grid with rowSpan=2 measured height = %.1f, want >= 90", r[3])
	}
	if r := v.box(baseGrid).Rect; r[3] < 20 {
		t.Fatalf("Hug Grid with AlignBaseline measured height = %.1f, want >= 20", r[3])
	}
}

func TestWrapEffectiveAxisThroughScopeAndMemo(t *testing.T) {
	var fillChild NodeID
	surf := rt.NewSurface(nil, 300, 200, 1)
	v := newView(surf, func(c *Ctx) {
		Wrap(c).Size(Px(200), Hug).Gap(10).Body(func() {
			Box(c).Size(Px(50), Px(20))
			Memo(c, struct{}{}, func(mc *Ctx, _ struct{}) {
				fillChild = Box(mc).Size(Fill, Px(20)).id
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	v.rebuildFrame()
	// Line width 200 - 50 (first item) - 10 (gap) = 140 for the Memo-wrapped Fill child.
	if r := v.box(fillChild).Rect; r[2] != 140 {
		t.Fatalf("Wrap Memo-wrapped Fill child width = %.1f, want 140", r[2])
	}
}

func TestReconcileResetsTextHitSlopMaterialAndProgressiveBlur(t *testing.T) {
	mode := NewState(0)
	var textID, richSlotID, slopID, matID, blurID NodeID
	var slopClicks int

	surf := rt.NewSurface(&software.Renderer{}, 300, 300, 1)
	v := newView(surf, func(c *Ctx) {
		m := mode.Get(c)
		Col(c).Fill().Body(func() {
			if m == 0 {
				textID = Text(c, "hello world").NoWrap().MaxLines(1).Truncate(TruncateEnd).TextAlign(TextAlignEnd).Selectable().id
				richSlotID = RichText(c, TextSpan{Text: "Rich", Color: Hex(0xFF0000)}).id
				slopID = Box(c).Size(Px(20), Px(20)).HitSlop(EdgeAll(10)).OnClick(func(*InputEvent) {
					slopClicks++
				}).id
				matID = Box(c).Size(Px(40), Px(40)).Material(MaterialFrosted(8, Hex(0xFF0000).WithAlpha(0.5))).id
				blurID = Box(c).Size(Px(40), Px(40)).BackdropFilters(FilterProgressiveBlur(10, 0, -1, 0.2)).id
			} else {
				textID = Text(c, "hello world").id
				richSlotID = Text(c, "Plain").id
				slopID = Box(c).Size(Px(20), Px(20)).OnClick(func(*InputEvent) {
					slopClicks++
				}).id
				matID = Box(c).Size(Px(40), Px(40)).Material(MaterialFrosted(16, Hex(0x00FF00).WithAlpha(0.5))).id
				blurID = Box(c).Size(Px(40), Px(40)).BackdropFilters(FilterProgressiveBlur(10, 1, 0, 0.7)).id
			}
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	if tx := v.nodeText(textID); tx == nil || !tx.opts.NoWrap || tx.opts.MaxLines != 1 || tx.opts.Truncate != TruncateEnd || tx.opts.Align != TextAlignEnd || !tx.selectable {
		t.Fatalf("initial text state not set: %+v", tx)
	}
	if tx := v.nodeText(richSlotID); tx == nil || len(tx.spans) != 1 {
		t.Fatalf("initial RichText spans = %v, want 1", tx)
	}
	if got := v.box(slopID).HitSlop; got != [4]float32{10, 10, 10, 10} {
		t.Fatalf("initial HitSlop = %v, want [10 10 10 10]", got)
	}

	// Switch to mode 1 and check resets + dirtying before emit clears dirty bits.
	mode.Set(1)
	v.buildDirty()

	if tx := v.nodeText(textID); tx == nil || tx.opts.NoWrap || tx.opts.MaxLines != 0 || tx.opts.Truncate != TruncateNone || tx.opts.Align != TextAlignStart || tx.selectable {
		t.Fatalf("reused Text leaked stale opts/selectable: %+v", tx)
	}
	if v.hdr(textID).Dirty&nodeDirtyLayout == 0 {
		t.Fatalf("dropping TextOpts/Selectable must mark nodeDirtyLayout")
	}
	if tx := v.nodeText(richSlotID); tx == nil || len(tx.spans) != 0 || tx.str != "Plain" {
		t.Fatalf("RichText->Text leaked spans: %+v", tx)
	}
	if b := v.box(slopID); b.HitSlop != ([4]float32{}) || b.HasHitSlop {
		t.Fatalf("reused node leaked HitSlop: %v HasHitSlop=%v", b.HitSlop, b.HasHitSlop)
	}
	if v.hdr(matID).Dirty&nodeDirtySubtreeEmit == 0 {
		t.Fatalf("updating Node.Material on reused node must mark nodeDirtySubtreeEmit")
	}
	if v.hdr(blurID).Dirty&nodeDirtySubtreeEmit == 0 {
		t.Fatalf("updating FilterProgressiveBlur DirX/DirY/StartFrac must mark nodeDirtySubtreeEmit")
	}
}

func TestPadStartEndOrderIndependenceAndSequentialBody(t *testing.T) {
	var ltrA, ltrB, rtlA, rtlB, seqParent NodeID

	surf := rt.NewSurface(nil, 400, 300, 1)
	v := newView(surf, func(c *Ctx) {
		Col(c).Fill().Body(func() {
			Box(c).Size(Px(100), Px(40)).Dir(DirLTR).PadStart(12).PadXY(0, 8).Body(func() {
				ltrA = Box(c).Fill().id
			})
			Box(c).Size(Px(100), Px(40)).Dir(DirLTR).PadXY(0, 8).PadStart(12).Body(func() {
				ltrB = Box(c).Fill().id
			})
			Box(c).Size(Px(100), Px(40)).Dir(DirRTL).PadStart(12).PadXY(0, 8).Body(func() {
				rtlA = Box(c).Fill().id
			})
			Box(c).Size(Px(100), Px(40)).Dir(DirRTL).PadXY(0, 8).PadStart(12).Body(func() {
				rtlB = Box(c).Fill().id
			})
			seqParent = Row(c).Size(Px(100), Px(20)).Body(func() {
				Box(c).Size(Px(20), Px(20))
			}).Body(func() {
				Box(c).Size(Px(30), Px(20))
			}).id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	v.rebuildFrame()
	if ra, rb := v.box(ltrA).Rect, v.box(ltrB).Rect; ra != rb || ra != [4]float32{12, 8, 88, 24} {
		t.Fatalf("LTR PadStart+PadXY mismatch: a=%v b=%v want [12 8 88 24]", ra, rb)
	}
	if ra, rb := v.box(rtlA).Rect, v.box(rtlB).Rect; ra != rb || ra != [4]float32{0, 8, 88, 24} {
		t.Fatalf("RTL PadStart+PadXY mismatch: a=%v b=%v want [0 8 88 24]", ra, rb)
	}
	cnt := 0
	for ch := v.hdr(seqParent).FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
		cnt++
	}
	if cnt != 2 {
		t.Fatalf("sequential h.Body(fn1).Body(fn2) child count = %d, want 2", cnt)
	}
}

func TestImageRadiusAppliesRoundedClip(t *testing.T) {
	sw := software.NewRenderer(100, 50, 1)
	defer sw.Destroy()

	var imgH gpu.ImageHandle
	var optNode, chainedNode NodeID
	v := newHeadlessView(sw, 100, 50, 1, func(c *Ctx) {
		if !imgH.Valid() {
			red := make([]byte, 4*4*4)
			for i := 0; i < len(red); i += 4 {
				red[i+0], red[i+3] = 255, 255
			}
			var err error
			imgH, err = c.Resources().UploadImageBytes(4, 4, red, gpu.TexFormatRGBA8Premul)
			if err != nil {
				t.Fatalf("UploadImageBytes: %v", err)
			}
		}
		Row(c).Fill().Gap(10).Body(func() {
			optNode = Image(c, imgH, ImageOpts{Width: 40, Height: 40, Radius: 16, Fit: ImageFitFill}).id
			chainedNode = Image(c, imgH, ImageOpts{Width: 40, Height: 40, Fit: ImageFitFill}).Radius(16).id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	if v.hdr(optNode).ClipMode != ClipRounded {
		t.Fatalf("ImageOpts.Radius must set ClipRounded, got %v", v.hdr(optNode).ClipMode)
	}
	pix := sw.Pixels()
	pixelAt := func(x, y int) (r, g, b, a byte) {
		off := (y*100 + x) * 4
		return pix[off], pix[off+1], pix[off+2], pix[off+3]
	}
	// ImageOpts.Radius node at [0..40, 0..40]: corner (0,0) clipped transparent, center (20,20) red.
	if _, _, _, a := pixelAt(0, 0); a != 0 {
		t.Fatalf("ImageOpts.Radius corner (0,0) alpha = %d, want 0 (clipped)", a)
	}
	if r, _, _, a := pixelAt(20, 20); r < 250 || a < 250 {
		t.Fatalf("ImageOpts.Radius center (20,20) = (%d,a=%d), want red", r, a)
	}
	// Chained .Radius(16) node at [50..90, 0..40]: corner (50,0) clipped transparent, center (70,20) red.
	_ = chainedNode
	if _, _, _, a := pixelAt(50, 0); a != 0 {
		t.Fatalf("chained Image.Radius corner (50,0) alpha = %d, want 0 (rounded)", a)
	}
	if r, _, _, a := pixelAt(70, 20); r < 250 || a < 250 {
		t.Fatalf("chained Image.Radius center (70,20) = (%d,a=%d), want red", r, a)
	}
}

func TestNodeUpdateAccessAndIsDisabled(t *testing.T) {
	var actionFired bool
	var btnID NodeID
	var isDis1, isDis2, isDis3 bool

	surf := rt.NewSurface(nil, 200, 100, 1)
	v := newView(surf, func(c *Ctx) {
		Col(c).Fill().Body(func() {
			h := Box(c).Size(Px(60), Px(30)).Access(Access{
				Role:   input.RoleButton,
				Label:  "Save",
				TestID: "save-btn",
				States: input.AccessFocusable,
				OnAction: func(input.AccessActionKind, input.AccessActionEvent) bool {
					actionFired = true
					return true
				},
			})
			isDis1 = h.IsDisabled()
			h = h.UpdateAccess(func(a *Access) {
				a.HasPopup = input.PopupMenu
				a.States |= input.AccessExpanded
			})
			btnID = h.id

			h2 := Box(c).Size(Px(20), Px(20)).Disabled(true)
			isDis2 = h2.IsDisabled()

			Provide(c, EnvDisabled(), true, func() {
				h3 := Box(c).Size(Px(20), Px(20))
				isDis3 = h3.IsDisabled()
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	v.rebuildFrame()
	if isDis1 || !isDis2 || !isDis3 {
		t.Fatalf("IsDisabled mismatch: plain=%v explicit=%v env=%v, want false/true/true", isDis1, isDis2, isDis3)
	}
	acc := v.accesses[btnID]
	if acc.Role != input.RoleButton || acc.Label != "Save" || acc.TestID != "save-btn" ||
		acc.HasPopup != input.PopupMenu || acc.States&(input.AccessFocusable|input.AccessExpanded) != (input.AccessFocusable|input.AccessExpanded) {
		t.Fatalf("UpdateAccess lost or failed to merge fields: %+v", acc)
	}
	if acc.OnAction == nil || !acc.OnAction(input.AccessPress, input.AccessActionEvent{}) || !actionFired {
		t.Fatalf("UpdateAccess did not preserve OnAction")
	}
	_ = geom.RectF{}
}

package ui

import (
	"math"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/text"
)

func TestFlexRowInHugColWithMinHeightAndRelayoutTextSync(t *testing.T) {
	t.Parallel()
	tick := NewState(0)
	var rowID, descID, ctrlID NodeID
	v := newHeadlessView(nil, 460, 400, 2, func(c *Ctx) {
		_ = tick.Get(c)
		Col(c).W(Px(440)).Body(func() {
			Col(c).Shrink(0).W(Pct(1)).MinW(Px(0)).Body(func() {
				row := Row(c).W(Pct(1)).MinW(Px(0)).MinH(Px(44)).
					Align(AlignSpaceBetween, AlignCenter).
					Gap(16).PadXY(16, 12).Body(func() {
					Col(c).W(Flex(1)).MinW(Px(0)).Gap(2).Body(func() {
						Text(c, "Spacing", text.Style{Size: 14, LineHeight: 20.0 / 14.0}).W(Pct(1)).MinW(Px(0))
						d := Text(c, "From compact to loose: a body line's height over its text's size; headings, lists and code follows in proportion.",
							text.Style{Size: 12, LineHeight: 16.0 / 12.0}).W(Pct(1)).MinW(Px(0))
						descID = d.id
					})
					ctrl := Box(c).W(Px(124)).H(Px(32))
					ctrlID = ctrl.id
				})
				rowID = row.id
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	checkFrame := func(label string) {
		t.Helper()
		rowBox := v.box(rowID)
		descBox := v.box(descID)
		ctrlBox := v.box(ctrlID)
		if descBox.Rect[2] <= 0 || descBox.Rect[3] <= 16 {
			t.Fatalf("%s: expected wrapped multi-line desc, got rect=%v", label, descBox.Rect)
		}
		// Row height must fit top/bottom pad (24) + title (20) + gap (2) + wrapped desc height.
		wantMinRowH := float32(24 + 20 + 2) + descBox.Rect[3] - 0.5
		if rowBox.Rect[3] < wantMinRowH {
			t.Fatalf("%s: row height %.1f crushed below wrapped content %.1f (desc=%v)", label, rowBox.Rect[3], wantMinRowH, descBox.Rect)
		}
		// Description box must not overlap the right-hand control.
		if descBox.AbsX+descBox.Rect[2] > ctrlBox.AbsX-15.5 {
			t.Fatalf("%s: desc right %.1f overlaps control left %.1f", label, descBox.AbsX+descBox.Rect[2], ctrlBox.AbsX)
		}
		// Underlying shaped text.Layout must remain wrapped at descBox.Rect[2], not clobbered by measureNode.
		tx := v.nodeText(descID)
		if tx == nil || tx.layout == nil {
			t.Fatalf("%s: missing text layout", label)
		}
		if math.Abs(float64(tx.layout.Params.Width-descBox.Rect[2])) > 0.5 {
			t.Fatalf("%s: tx.layout.Params.Width=%.1f desynced from desc rect width %.1f", label, tx.layout.Params.Width, descBox.Rect[2])
		}
		if tx.layout.Width > descBox.Rect[2]+1.0 {
			t.Fatalf("%s: shaped text width %.1f overflows desc rect width %.1f", label, tx.layout.Width, descBox.Rect[2])
		}
	}

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	checkFrame("frame1")

	// Trigger a parent relayout on frame 2 (the exact path where measureNode previously clobbered tx.layout).
	tick.Set(1)
	v.markNodeDirty(v.rootNode, nodeDirtyLayout)
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	checkFrame("frame2")
}

func TestMeasureFitContentFlyoutMenuDoesNotInflateToWorkArea(t *testing.T) {
	t.Parallel()
	var menuID, rowID, sepID, shortcutID NodeID
	v := newHeadlessView(nil, 240, 200, 2, func(c *Ctx) {
		menu := Col(c).MinW(Px(180)).Align(AlignStart, AlignStretch).PadAll(5).Gap(2).Body(func() {
			r := Row(c).Align(AlignStart, AlignCenter).PadXY(8, 5).Gap(8).Body(func() {
				Box(c).Size(Px(14), Px(14))
				Text(c, "Open Alongside", text.Style{Size: 13}).NoWrap()
				Box(c).W(Flex(1)).MinW(Px(16)).H(Px(1))
				sc := Text(c, "Cmd+D", text.Style{Size: 12}).NoWrap()
				shortcutID = sc.id
			})
			rowID = r.id
			sep := Box(c).W(Flex(1)).H(Px(1))
			sepID = sep.id
		})
		menuID = menu.id
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	w, h := v.measureFitContent(1728, 0)
	if w < 180 || w > 340 {
		t.Fatalf("MeasureFitContent(1728, 0) inflated menu width: got %.1fx%.1f, want tight [180..340]", w, h)
	}
	if h <= 0 || h > 200 {
		t.Fatalf("MeasureFitContent(1728, 0) unexpected height %.1f", h)
	}

	v.surf.Resize(w, h, 2)
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	menuBox, rowBox, sepBox, scBox := v.box(menuID), v.box(rowID), v.box(sepID), v.box(shortcutID)
	innerW := menuBox.Rect[2] - 10
	if math.Abs(float64(sepBox.Rect[2]-innerW)) > 1.0 {
		t.Fatalf("separator width %.1f != menu inner width %.1f", sepBox.Rect[2], innerW)
	}
	wantRight := rowBox.AbsX + rowBox.Rect[2] - 8
	gotRight := scBox.AbsX + scBox.Rect[2]
	if math.Abs(float64(gotRight-wantRight)) > 1.5 {
		t.Fatalf("shortcut right %.1f not flush with row right %.1f", gotRight, wantRight)
	}
}

func TestHugWrapWithFlexChildDoesNotInflate(t *testing.T) {
	t.Parallel()
	v := newHeadlessView(nil, 200, 100, 1, func(c *Ctx) {
		Wrap(c).Gap(8).Body(func() {
			Box(c).Size(Px(60), Px(24))
			Box(c).W(Flex(1)).MinW(Px(20)).H(Px(24))
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	w, h := v.measureFitContent(1728, 0)
	if math.Abs(float64(w-88)) > 1.0 || math.Abs(float64(h-24)) > 1.0 {
		t.Fatalf("hug Wrap inflated: got %.1fx%.1f, want 88x24", w, h)
	}
}

func TestHugBoxAndZStackWithFillLayerAndScopeLifting(t *testing.T) {
	t.Parallel()
	var zID, bgID, targetID, btnID NodeID
	v := newHeadlessView(nil, 1200, 800, 1, func(c *Ctx) {
		Col(c).Fill().Align(AlignStart, AlignStart).Body(func() {
			z := ZStack(c).Body(func() {
				bg := Box(c).Fill()
				bgID = bg.id
				Box(c).Size(Px(80), Px(28))
			})
			zID = z.id

			Box(c).Size(Px(32), Px(32)).Body(func() {
				Scope(c, func(c *Ctx) {
					t1 := Box(c).Fill()
					targetID = t1.id
					b1 := Box(c).Fill()
					btnID = b1.id
					Box(c).Absolute().Size(Px(10), Px(10))
				})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	if r := v.box(zID).Rect; r[2] != 80 || r[3] != 28 {
		t.Fatalf("hug ZStack inflated: got %v, want 80x28", r)
	}
	if r := v.box(bgID).Rect; r[2] != 80 || r[3] != 28 {
		t.Fatalf("ZStack Fill background did not stretch to resolved content: got %v, want 80x28", r)
	}
	if r := v.box(targetID).Rect; r[2] != 32 || r[3] != 32 {
		t.Fatalf("multi-fill Scope target collapsed: got %v, want 32x32", r)
	}
	if r := v.box(btnID).Rect; r[2] != 32 || r[3] != 32 {
		t.Fatalf("multi-fill Scope sibling collapsed: got %v, want 32x32", r)
	}
}

func TestHugCrossLinearAndGridAutoRowWithFillChild(t *testing.T) {
	t.Parallel()
	var rowID, divID, gridID, cellID NodeID
	v := newHeadlessView(nil, 1200, 800, 1, func(c *Ctx) {
		Col(c).Fill().Align(AlignStart, AlignStart).Body(func() {
			r := Row(c).W(Px(300)).Align(AlignStart, AlignStart).Body(func() {
				d := Box(c).W(Px(1)).H(Flex(1))
				divID = d.id
				Box(c).Size(Px(80), Px(24))
			})
			rowID = r.id

			g := Grid(c).W(Px(200)).GridCols(TrackFixed(100), TrackFixed(100)).Body(func() {
				fc := Box(c).W(Px(100)).H(Flex(1))
				cellID = fc.id
				Box(c).Size(Px(100), Px(30))
			})
			gridID = g.id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	if r := v.box(rowID).Rect; r[2] != 300 || r[3] != 24 {
		t.Fatalf("hug-cross Row inflated: got %v, want 300x24", r)
	}
	if r := v.box(divID).Rect; r[2] != 1 || r[3] != 24 {
		t.Fatalf("hug-cross Row Fill divider did not stretch to 24: got %v", r)
	}
	if r := v.box(gridID).Rect; r[2] != 200 || r[3] != 30 {
		t.Fatalf("Grid auto row with H(Flex(1)) child inflated: got %v, want 200x30", r)
	}
	if r := v.box(cellID).Rect; r[2] != 100 || r[3] != 30 {
		t.Fatalf("Grid auto row Fill cell did not stretch to 30: got %v", r)
	}
}

func TestFixedColStretchAutoWidthRowWithFlexWrappingText(t *testing.T) {
	t.Parallel()
	var rowID, descID, ctrlID NodeID
	v := newHeadlessView(nil, 460, 400, 2, func(c *Ctx) {
		Col(c).W(Px(440)).Align(AlignStart, AlignStretch).Body(func() {
			r := Row(c).Align(AlignSpaceBetween, AlignCenter).Gap(16).PadXY(16, 12).Body(func() {
				Col(c).W(Flex(1)).MinW(Px(0)).Gap(2).Body(func() {
					d := Text(c, "From compact to loose: a body line's height over its text's size; headings, lists and code follows in proportion.",
						text.Style{Size: 12, LineHeight: 16.0 / 12.0}).W(Pct(1)).MinW(Px(0))
					descID = d.id
				})
				ctrl := Box(c).W(Px(124)).H(Px(32))
				ctrlID = ctrl.id
			})
			rowID = r.id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	rowBox, descBox, ctrlBox := v.box(rowID), v.box(descID), v.box(ctrlID)
	if descBox.Rect[3] <= 16 {
		t.Fatalf("expected multi-line wrapped desc in auto-width Row under stretched Col, got rect=%v", descBox.Rect)
	}
	if rowBox.Rect[3] < descBox.Rect[3]+23.5 {
		t.Fatalf("row height %.1f crushed below wrapped desc %.1f", rowBox.Rect[3], descBox.Rect[3]+24)
	}
	if descBox.AbsX+descBox.Rect[2] > ctrlBox.AbsX-15.5 {
		t.Fatalf("desc right %.1f overlaps control left %.1f", descBox.AbsX+descBox.Rect[2], ctrlBox.AbsX)
	}
}

func TestScopeInheritsLinearDirectionAndGap(t *testing.T) {
	t.Parallel()
	var (
		rowID, rA, rB, rC               NodeID
		colID, cA, cB, cC               NodeID
		stretchColID, sA, sB            NodeID
		centerRowID, crA, crB           NodeID
		nestedRowID, nrA, nrB, nrC      NodeID
		nestedColID, ncA, ncB, ncC      NodeID
		boxID, bA, bB, zstackID, zA, zB NodeID
	)
	wide := NewState(false)
	useRow := NewState(true)
	gapVal := NewState[float32](6)
	var mA, mB NodeID

	v := newHeadlessView(nil, 600, 500, 1, func(c *Ctx) {
		Col(c).Fill().Align(AlignStart, AlignStart).Gap(10).Body(func() {
			r := Row(c).Gap(8).Body(func() {
				Scope(c, func(c *Ctx) {
					w := float32(20)
					if wide.Get(c) {
						w = 45
					}
					rA = Box(c).Size(Px(w), Px(14)).id
					rB = Box(c).Size(Px(30), Px(14)).id
				})
				rC = Box(c).Size(Px(15), Px(14)).id
			})
			rowID = r.id

			cl := Col(c).Gap(6).Body(func() {
				Scope(c, func(c *Ctx) {
					cA = Box(c).Size(Px(25), Px(10)).id
					cB = Box(c).Size(Px(40), Px(12)).id
				})
				cC = Box(c).Size(Px(20), Px(8)).id
			})
			colID = cl.id

			sc := Col(c).W(Px(180)).Gap(4).Align(AlignStart, AlignStretch).Body(func() {
				Scope(c, func(c *Ctx) {
					sA = Box(c).H(Px(10)).id
					sB = Box(c).H(Px(16)).id
				})
			})
			stretchColID = sc.id

			cr := Row(c).Gap(5).Align(AlignStart, AlignCenter).Body(func() {
				Scope(c, func(c *Ctx) {
					crA = Box(c).Size(Px(20), Px(10)).id
					crB = Box(c).Size(Px(20), Px(30)).id
				})
			})
			centerRowID = cr.id

			nr := Row(c).Gap(7).Body(func() {
				Scope(c, func(c *Ctx) {
					Scope(c, func(c *Ctx) {
						nrA = Box(c).Size(Px(10), Px(10)).id
						nrB = Box(c).Size(Px(12), Px(10)).id
					})
				})
				Scope(c, func(c *Ctx) {
					nrC = Box(c).Size(Px(14), Px(10)).id
				})
			})
			nestedRowID = nr.id

			nc := Col(c).Gap(5).Body(func() {
				Scope(c, func(c *Ctx) {
					ncA = Box(c).Size(Px(10), Px(8)).id
					Scope(c, func(c *Ctx) {
						ncB = Box(c).Size(Px(10), Px(9)).id
						ncC = Box(c).Size(Px(10), Px(11)).id
					})
				})
			})
			nestedColID = nc.id

			bx := Box(c).Body(func() {
				Scope(c, func(c *Ctx) {
					bA = Box(c).Size(Px(20), Px(10)).id
					bB = Box(c).Size(Px(30), Px(15)).id
				})
			})
			boxID = bx.id

			zs := ZStack(c).Body(func() {
				Scope(c, func(c *Ctx) {
					zA = Box(c).Size(Px(20), Px(10)).id
					zB = Box(c).Size(Px(30), Px(15)).id
				})
			})
			zstackID = zs.id

			var h Node
			if useRow.Get(c) {
				h = Row(c).Gap(gapVal.Get(c))
			} else {
				h = Col(c).Gap(gapVal.Get(c))
			}
			h.Body(func() {
				Memo(c, 0, func(c *Ctx, _ int) {
					mA = Box(c).Size(Px(16), Px(10)).id
					mB = Box(c).Size(Px(20), Px(12)).id
				})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Row + Gap(8)
	if br := v.box(rowID).Rect; br[2] != 20+8+30+8+15 || br[3] != 14 {
		t.Fatalf("row rect = %v, want width=81 height=14", br)
	}
	if ba, bb, bc := v.box(rA), v.box(rB), v.box(rC); bb.AbsX != ba.AbsX+28 || bc.AbsX != bb.AbsX+38 || ba.AbsY != bb.AbsY {
		t.Fatalf("row scope children mismatch: a=(%v,%v) b=(%v,%v) c=(%v,%v)", ba.AbsX, ba.AbsY, bb.AbsX, bb.AbsY, bc.AbsX, bc.AbsY)
	}

	// Col + Gap(6)
	if bc := v.box(colID).Rect; bc[2] != 40 || bc[3] != 10+6+12+6+8 {
		t.Fatalf("col rect = %v, want width=40 height=42", bc)
	}
	if ba, bb, bc := v.box(cA), v.box(cB), v.box(cC); bb.AbsY != ba.AbsY+16 || bc.AbsY != bb.AbsY+18 || ba.AbsX != bb.AbsX {
		t.Fatalf("col scope children mismatch: a=(%v,%v) b=(%v,%v) c=(%v,%v)", ba.AbsX, ba.AbsY, bb.AbsX, bb.AbsY, bc.AbsX, bc.AbsY)
	}

	// Col + AlignStretch
	if ba, bb := v.box(sA), v.box(sB); ba.Rect[2] != 180 || bb.Rect[2] != 180 || bb.AbsY != ba.AbsY+14 {
		t.Fatalf("stretch col scope mismatch: col=%v a=%v(absY=%v) b=%v(absY=%v)", v.box(stretchColID).Rect, ba.Rect, ba.AbsY, bb.Rect, bb.AbsY)
	}

	// Row + AlignCenter
	if ba, bb := v.box(crA), v.box(crB); bb.AbsX != ba.AbsX+25 || ba.AbsY != bb.AbsY+10 {
		t.Fatalf("center row scope mismatch: row=%v a=(%v,%v) b=(%v,%v)", v.box(centerRowID).Rect, ba.AbsX, ba.AbsY, bb.AbsX, bb.AbsY)
	}

	// Nested Scope inside Row (Scope -> Scope -> [A, B])
	if ba, bb, bc := v.box(nrA), v.box(nrB), v.box(nrC); bb.AbsX != ba.AbsX+17 || bc.AbsX != bb.AbsX+19 {
		t.Fatalf("nested row scope mismatch: row=%v a=%v b=%v c=%v", v.box(nestedRowID).Rect, ba.AbsX, bb.AbsX, bc.AbsX)
	}

	// Nested Scope inside Col (Scope -> [A, Scope -> [B, C]])
	if ba, bb, bc := v.box(ncA), v.box(ncB), v.box(ncC); bb.AbsY != ba.AbsY+13 || bc.AbsY != bb.AbsY+14 {
		t.Fatalf("nested col scope mismatch: col=%v a=%v b=%v c=%v", v.box(nestedColID).Rect, ba.AbsY, bb.AbsY, bc.AbsY)
	}

	// Box and ZStack still stack Scope children at (0, 0)
	if ba, bb := v.box(bA), v.box(bB); ba.AbsX != bb.AbsX || ba.AbsY != bb.AbsY || v.box(boxID).Rect[2] != 30 || v.box(boxID).Rect[3] != 15 {
		t.Fatalf("box scope should stack: box=%v a=(%v,%v) b=(%v,%v)", v.box(boxID).Rect, ba.AbsX, ba.AbsY, bb.AbsX, bb.AbsY)
	}
	if ba, bb := v.box(zA), v.box(zB); ba.AbsX != bb.AbsX || ba.AbsY != bb.AbsY || v.box(zstackID).Rect[2] != 30 || v.box(zstackID).Rect[3] != 15 {
		t.Fatalf("zstack scope should stack: zstack=%v a=(%v,%v) b=(%v,%v)", v.box(zstackID).Rect, ba.AbsX, ba.AbsY, bb.AbsX, bb.AbsY)
	}

	// Memo child inside container initially Row + Gap(6)
	if ba, bb := v.box(mA), v.box(mB); bb.AbsX != ba.AbsX+22 || ba.AbsY != bb.AbsY {
		t.Fatalf("memo initial Row+Gap(6) mismatch: a=(%v,%v) b=(%v,%v)", ba.AbsX, ba.AbsY, bb.AbsX, bb.AbsY)
	}

	// Reactive Scope update inside Row keeps inherited direction and gap
	wide.Set(true)
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if br := v.box(rowID).Rect; br[2] != 45+8+30+8+15 {
		t.Fatalf("row rect after inner scope update = %v, want width=106", br)
	}
	if ba, bb, bc := v.box(rA), v.box(rB), v.box(rC); bb.AbsX != ba.AbsX+53 || bc.AbsX != bb.AbsX+38 {
		t.Fatalf("row scope children after update mismatch: a=%v b=%v c=%v", ba.AbsX, bb.AbsX, bc.AbsX)
	}

	// Parent Row->Col and Gap change invalidates clean Memo child cache
	useRow.Set(false)
	gapVal.Set(12)
	_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	if ba, bb := v.box(mA), v.box(mB); bb.AbsY != ba.AbsY+22 || ba.AbsX != bb.AbsX {
		t.Fatalf("memo after parent Col+Gap(12) mismatch: a=(%v,%v) b=(%v,%v)", ba.AbsX, ba.AbsY, bb.AbsX, bb.AbsY)
	}
}

func TestHugLinearWithFlexChildPreservesIntrinsicAndDistributesMinMain(t *testing.T) {
	t.Parallel()
	var (
		hugRowID, markID, labelID, shortID       NodeID
		spacerRowID, spacerID                    NodeID
		minRowID, minLabelID, minShortID         NodeID
		minColID, minColBodyID, minColFootID     NodeID
		popID, popRow1ID, popRow2ID, popShort1ID NodeID
		popLongID, popShort2ID                   NodeID
	)
	v := newHeadlessView(nil, 800, 600, 1, func(c *Ctx) {
		Col(c).Fill().Align(AlignStart, AlignStart).Gap(12).Body(func() {
			// 1. Hugging Row (no MinW) with Flex(1) non-empty Text: must NOT collapse text to 0px or overlap trailing sibling.
			hugRowID = Row(c).Gap(8).Align(AlignStart, AlignCenter).Body(func() {
				markID = Box(c).Size(Px(14), Px(14)).id
				labelID = Text(c, "Paragraph", text.Style{Size: 13}).NoWrap().W(Flex(1)).id
				shortID = Text(c, "Cmd+0", text.Style{Size: 11}).NoWrap().id
			}).id

			// 2. Empty Flex(1) spacer inside a hugging Row still measures 0px (or MinW if set).
			spacerRowID = Row(c).Gap(8).Body(func() {
				Box(c).Size(Px(20), Px(14))
				spacerID = Box(c).W(Flex(1)).H(Px(1)).id
				Box(c).Size(Px(20), Px(14))
			}).id

			// 3. Hugging Row with MinW(220) distributes surplus to Flex(1) child, aligning trailing sibling flush right.
			minRowID = Row(c).MinW(Px(220)).PadXY(8, 4).Gap(8).Align(AlignStart, AlignCenter).Body(func() {
				minLabelID = Text(c, "Quote", text.Style{Size: 13}).NoWrap().W(Flex(1)).id
				minShortID = Text(c, "Q", text.Style{Size: 11}).NoWrap().id
			}).id

			// 4. Vertical symmetry: hugging Col with MinH(140) distributes surplus to H(Flex(1)) child.
			minColID = Col(c).MinH(Px(140)).PadAll(6).Gap(4).Body(func() {
				minColBodyID = Text(c, "Header", text.Style{Size: 13}).NoWrap().H(Flex(1)).id
				minColFootID = Box(c).Size(Px(40), Px(20)).id
			}).id

			// 5. Popover panel Box().MinW(220) -> Col().W(Fill).Cross(AlignStretch) -> Row().W(Fill)
			//    with one short row and one long row exceeding 220px.
			popID = Box(c).MinW(Px(220)).PadAll(6).Body(func() {
				Col(c).W(Fill).Cross(AlignStretch).Body(func() {
					popRow1ID = Row(c).W(Fill).PadXY(8, 4).Gap(8).Align(AlignStart, AlignCenter).Body(func() {
						Text(c, "Quote", text.Style{Size: 13}).NoWrap().W(Flex(1))
						popShort1ID = Text(c, "Q", text.Style{Size: 11}).NoWrap().id
					}).id
					popRow2ID = Row(c).W(Fill).PadXY(8, 4).Gap(8).Align(AlignStart, AlignCenter).Body(func() {
						popLongID = Text(c, "Very Long Menu Item Exceeding Min Panel Width", text.Style{Size: 13}).NoWrap().W(Flex(1)).id
						popShort2ID = Text(c, "Cmd+Shift+9", text.Style{Size: 11}).NoWrap().id
					}).id
				})
			}).id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// 1. Hugging Row with Flex(1) Text
	markB, labelB, shortB := v.box(markID), v.box(labelID), v.box(shortID)
	if labelB.Rect[2] < 30 {
		t.Fatalf("Flex(1) text in hugging Row collapsed to %.1fpx (rect=%v)", labelB.Rect[2], labelB.Rect)
	}
	if markB.AbsX+markB.Rect[2]+7.5 > labelB.AbsX {
		t.Fatalf("mark right %.1f overlaps label left %.1f", markB.AbsX+markB.Rect[2], labelB.AbsX)
	}
	if labelB.AbsX+labelB.Rect[2]+7.5 > shortB.AbsX {
		t.Fatalf("label right %.1f overlaps shortcut left %.1f (hugRow=%v)", labelB.AbsX+labelB.Rect[2], shortB.AbsX, v.box(hugRowID).Rect)
	}

	// 2. Empty spacer still measures 0px
	if spW := v.box(spacerID).Rect[2]; spW != 0 {
		t.Fatalf("empty Flex(1) spacer in hugging Row = %.1f, want 0", spW)
	}
	if srW := v.box(spacerRowID).Rect[2]; math.Abs(float64(srW-56)) > 0.5 {
		t.Fatalf("hugging Row with empty Flex(1) spacer width = %.1f, want 56", srW)
	}

	// 3. Hugging Row with MinW(220) expands Flex(1) child so shortcut sits flush right
	minRowB, minLblB, minShB := v.box(minRowID), v.box(minLabelID), v.box(minShortID)
	if math.Abs(float64(minRowB.Rect[2]-220)) > 0.5 {
		t.Fatalf("MinW(220) hugging Row width = %.1f, want 220", minRowB.Rect[2])
	}
	wantRight := minRowB.AbsX + minRowB.Rect[2] - 8
	gotRight := minShB.AbsX + minShB.Rect[2]
	if math.Abs(float64(gotRight-wantRight)) > 1.0 {
		t.Fatalf("MinW(220) Row shortcut right %.1f != flush right %.1f (label=%v)", gotRight, wantRight, minLblB.Rect)
	}

	// 4. Hugging Col with MinH(140) pushes footer to bottom
	minColB, minBodyB, minFootB := v.box(minColID), v.box(minColBodyID), v.box(minColFootID)
	if math.Abs(float64(minColB.Rect[3]-140)) > 0.5 {
		t.Fatalf("MinH(140) hugging Col height = %.1f, want 140", minColB.Rect[3])
	}
	wantBot := minColB.AbsY + minColB.Rect[3] - 6
	gotBot := minFootB.AbsY + minFootB.Rect[3]
	if math.Abs(float64(gotBot-wantBot)) > 1.0 {
		t.Fatalf("MinH(140) Col footer bottom %.1f != flush bottom %.1f (body=%v)", gotBot, wantBot, minBodyB.Rect)
	}

	// 5. Popover panel grows beyond 220px for long Flex(1) item and stretches all rows cleanly
	popB, r1B, r2B := v.box(popID), v.box(popRow1ID), v.box(popRow2ID)
	longB, s1B, s2B := v.box(popLongID), v.box(popShort1ID), v.box(popShort2ID)
	if popB.Rect[2] <= 220 {
		t.Fatalf("popover panel failed to expand past MinW(220) for long Flex(1) label: width=%.1f", popB.Rect[2])
	}
	if math.Abs(float64(r1B.Rect[2]-r2B.Rect[2])) > 0.5 {
		t.Fatalf("popover rows mismatched widths: row1=%.1f row2=%.1f", r1B.Rect[2], r2B.Rect[2])
	}
	if math.Abs(float64((s1B.AbsX+s1B.Rect[2])-(s2B.AbsX+s2B.Rect[2]))) > 1.0 {
		t.Fatalf("popover trailing shortcuts not right-aligned: s1Right=%.1f s2Right=%.1f", s1B.AbsX+s1B.Rect[2], s2B.AbsX+s2B.Rect[2])
	}
	if longB.AbsX+longB.Rect[2]+7.5 > s2B.AbsX {
		t.Fatalf("long popover label right %.1f overlaps shortcut left %.1f", longB.AbsX+longB.Rect[2], s2B.AbsX)
	}
}

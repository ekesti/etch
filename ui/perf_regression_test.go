package ui

import (
	"testing"
)

func TestTextStyleSettersZeroAlloc(t *testing.T) {
	var textID NodeID
	v := New(func(c *Ctx) {
		h := Text(c, "hello", TextStyle{Size: 14, Weight: 400}).FontSize(14).Weight(400)
		textID = h.id
	}, RootOpts{DisableDevControl: true})
	defer v.Detach()
	v.rebuildFrame()

	h := Node{c: &v.ctx, id: textID, gen: v.hdr(textID).Gen}
	allocs := testing.AllocsPerRun(200, func() {
		h.FontSize(14).Weight(400)
	})
	if allocs != 0 {
		t.Fatalf("FontSize/Weight steady-state allocs = %.1f, want 0", allocs)
	}
	h.FontSize(18).Weight(700)
	tx := v.nodeText(textID)
	if tx == nil || tx.style.Size != 18 || tx.style.Weight != 700 {
		t.Fatalf("style not updated: %+v", tx)
	}
}

func TestInteractivePoolDiffAndBorderOutsetTracking(t *testing.T) {
	var (
		show      State[bool]
		hoverBg   State[Color]
		outset    State[bool]
		interNode NodeID
		brdNode   NodeID
	)
	show.Set(true)
	hoverBg.Set(RGBA(1, 0, 0, 1))
	outset.Set(false)

	v := New(func(c *Ctx) {
		if !show.Get(c) {
			Box(c).Size(Px(10), Px(10))
			return
		}
		b := Stroke(1, RGBA(0, 0, 0, 1))
		if outset.Get(c) {
			b.Position = BorderOutside
		}
		h := Box(c).Size(Px(40), Px(20)).Border(b).Interactive(Interactive{
			Hover: Visual{}.Bg(hoverBg.Get(c)),
		})
		interNode = h.id
		brdNode = h.id
	}, RootOpts{DisableDevControl: true})
	defer v.Detach()
	v.rebuildFrame()

	if len(v.outsetBorders) != 0 {
		t.Fatalf("inside border populated outsetBorders: len=%d", len(v.outsetBorders))
	}
	if v.hdr(interNode).InteractIdx == 0 {
		t.Fatal("expected interact slot allocated")
	}
	if got := v.interactSlot(v.hdr(interNode).InteractIdx).lastInteractiveGen; got != v.hdr(interNode).Gen {
		t.Fatalf("lastInteractiveGen = %d, want %d", got, v.hdr(interNode).Gen)
	}

	outset.Set(true)
	v.rebuildFrame()
	if _, ok := v.outsetBorders[brdNode]; !ok {
		t.Fatalf("expected outside border node %d in outsetBorders", brdNode)
	}

	// Unmounting must recycle border to borderFree, clear outsetBorders, and release interact slot.
	show.Set(false)
	v.rebuildFrame()
	if len(v.outsetBorders) != 0 {
		t.Fatalf("outsetBorders leaked after unmount: len=%d", len(v.outsetBorders))
	}
	if len(v.borderFree) == 0 {
		t.Fatal("expected unmounted border recycled into borderFree pool")
	}
	if v.hdr(interNode).InteractIdx != 0 {
		t.Fatalf("interact slot leaked on unmount: idx=%d", v.hdr(interNode).InteractIdx)
	}
}

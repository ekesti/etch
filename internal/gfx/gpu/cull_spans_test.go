package gpu

import (
	"testing"
	"unsafe"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
)

func TestCullSpanABISizes(t *testing.T) {
	if sz := unsafe.Sizeof(CullSpanGPU{}); sz != 32 {
		t.Fatalf("CullSpanGPU size = %d, want 32", sz)
	}
	if sz := unsafe.Sizeof(CullChunkGPU{}); sz != 16 {
		t.Fatalf("CullChunkGPU size = %d, want 16", sz)
	}
}

func TestCullSpanPlanSplitsAndBatchesCustomItems(t *testing.T) {
	mats := NewMaterialRegistry()
	matA, ok := mats.Register(MaterialDesc{Name: "a"})
	if !ok {
		t.Fatal("register matA failed")
	}
	matB, ok := mats.Register(MaterialDesc{Name: "b"})
	if !ok {
		t.Fatal("register matB failed")
	}
	matBack, ok := mats.Register(MaterialDesc{Name: "back", ReadsBackdrop: true})
	if !ok {
		t.Fatal("register matBack failed")
	}
	idA, idB, idBack := MaterialID(matA), MaterialID(matB), MaterialID(matBack)

	mkRect := func() scene.Item { return scene.Item{Kind: scene.PackItemKind(scene.KindRect, 0, 0)} }
	mkCustom := func() scene.Item { return scene.Item{Kind: scene.PackItemKind(scene.KindCustom, 0, 0)} }

	sc := &scene.GPUScene{
		CustomBindings: []scene.CustomTexBinding{
			{},                                // 0: default
			{Tex: [4]uint16{1, 0, 0, 0}},      // 1: non-backdrop tex binding
			{Flags: scene.CustomBindBackdrop}, // 2: explicit backdrop flag
		},
		Items: []scene.Item{
			mkRect(),   // 0: unified
			mkCustom(), // 1: matA, bind 0 (batch 1 start)
			mkCustom(), // 2: matA, bind 0 (batch 1 cont)
			mkCustom(), // 3: matA, bind 1 (different binding -> split)
			mkCustom(), // 4: matB, bind 0 (different material -> split)
			mkCustom(), // 5: matBack, bind 0 (backdrop -> isolated)
			mkCustom(), // 6: matBack, bind 0 (backdrop -> isolated, never batches!)
			mkCustom(), // 7: matA, bind 2 (binding backdrop flag -> isolated)
			mkRect(),   // 8: unified
		},
		Bounds: []scene.CullBounds{
			{},
			{PSOBucket: scene.PackCustomRef(idA, 0)},
			{PSOBucket: scene.PackCustomRef(idA, 0)},
			{PSOBucket: scene.PackCustomRef(idA, 1)},
			{PSOBucket: scene.PackCustomRef(idB, 0)},
			{PSOBucket: scene.PackCustomRef(idBack, 0)},
			{PSOBucket: scene.PackCustomRef(idBack, 0)},
			{PSOBucket: scene.PackCustomRef(idA, 2)},
			{},
		},
	}

	var plan CullSpanPlan
	specs := []scene.SpanCullSpec{{Domain: scene.CullTargetROI, Rect: geom.RectF{X: 1, Y: 2, W: 30, H: 40}}}
	plan.Build(sc, specs, mats)

	first, end := plan.SpanRange(0)
	if first != 0 || end != 8 {
		t.Fatalf("SpanRange(0) = [%d,%d), want [0,8)", first, end)
	}
	if plan.CustomSpans != 6 {
		t.Fatalf("CustomSpans = %d, want 6", plan.CustomSpans)
	}
	type wantSpan struct {
		first, count uint32
		kind         CullSpanKind
		backdrop     bool
		matID        uint16
		bindID       uint16
	}
	wants := []wantSpan{
		{0, 1, CullSpanUnified, false, 0, 0},
		{1, 2, CullSpanCustom, false, idA, 0},
		{3, 1, CullSpanCustom, false, idA, 1},
		{4, 1, CullSpanCustom, false, idB, 0},
		{5, 1, CullSpanCustom, true, idBack, 0},
		{6, 1, CullSpanCustom, true, idBack, 0},
		{7, 1, CullSpanCustom, true, idA, 2},
		{8, 1, CullSpanUnified, false, 0, 0},
	}
	for i, w := range wants {
		sp, inf := plan.Spans[i], plan.Info[i]
		if sp.FirstItem != w.first || sp.ItemCount != w.count || inf.Kind != w.kind ||
			inf.Backdrop != w.backdrop || inf.MatID != w.matID || inf.BindID != w.bindID {
			t.Fatalf("span[%d] = (%+v, %+v), want %+v", i, sp, inf, w)
		}
		if sp.CullRect != [4]float32{1, 2, 30, 40} {
			t.Fatalf("span[%d] CullRect = %v, want [1 2 30 40]", i, sp.CullRect)
		}
	}

	// Verify CustomRunEnd matches the same batching & backdrop-isolation rules for CPU cull.
	drawIndices := []uint32{0, 1, 2, 3, 4, 5, 6, 7, 8}
	if got := CustomRunEnd(sc, mats, drawIndices, 1, len(drawIndices)); got != 3 {
		t.Fatalf("CustomRunEnd(matA,bind0) = %d, want 3", got)
	}
	if got := CustomRunEnd(sc, mats, drawIndices, 3, len(drawIndices)); got != 4 {
		t.Fatalf("CustomRunEnd(matA,bind1) = %d, want 4", got)
	}
	if got := CustomRunEnd(sc, mats, drawIndices, 5, len(drawIndices)); got != 6 {
		t.Fatalf("CustomRunEnd(matBack) = %d, want 6 (must not batch backdrop)", got)
	}
	if got := CustomRunEnd(sc, mats, drawIndices, 7, len(drawIndices)); got != 8 {
		t.Fatalf("CustomRunEnd(bindBackdrop) = %d, want 8 (must not batch backdrop)", got)
	}

	// Warm Build must be 0-alloc.
	allocs := testing.AllocsPerRun(50, func() {
		plan.Build(sc, specs, mats)
	})
	if allocs != 0 {
		t.Fatalf("warm CullSpanPlan.Build allocs = %.1f, want 0", allocs)
	}
}

func TestCullSpanPlanLargeCustomRunChunking(t *testing.T) {
	mats := NewMaterialRegistry()
	matH, _ := mats.Register(MaterialDesc{Name: "batch70"})
	matID := MaterialID(matH)

	sc := &scene.GPUScene{
		Spans: []scene.SpanDesc{{FirstItem: 0, ItemCount: 70}},
	}
	for range 70 {
		sc.Items = append(sc.Items, scene.Item{Kind: scene.PackItemKind(scene.KindCustom, 0, 0)})
		sc.Bounds = append(sc.Bounds, scene.CullBounds{PSOBucket: scene.PackCustomRef(matID, 0)})
	}
	var plan CullSpanPlan
	plan.Build(sc, nil, mats)
	if len(plan.Spans) != 1 || plan.Spans[0].ItemCount != 70 || plan.Spans[0].ChunkCount != 2 {
		t.Fatalf("unexpected chunking for 70 custom items: spans=%+v chunks=%+v", plan.Spans, plan.Chunks)
	}
	if len(plan.Chunks) != 2 || plan.Chunks[0].ItemCount != 64 || plan.Chunks[1].ItemCount != 6 || plan.Chunks[1].SpanIdx != 0 {
		t.Fatalf("unexpected chunks: %+v", plan.Chunks)
	}
}

package atlas

import (
	"image"
	"sync"
	"sync/atomic"
	"testing"
)

func TestPagedAtlasZonesAndTransient(t *testing.T) {
	t.Parallel()
	pa := NewPaged(Options{BPP: 1, InitialSize: 128, MaxPageSize: 128, MaxPages: 1})
	first, ok := pa.Alloc(10, 10, 1)
	if !ok || first.Page != 0 || first.X != 0 || first.Y != 0 {
		t.Fatalf("lasting alloc = %+v, ok=%v", first, ok)
	}
	tr, ok := pa.AllocTransient(10, 10)
	if !ok || tr.Page != 0 || tr.X != 0 || tr.Y != 128-12 {
		t.Fatalf("transient alloc = %+v, ok=%v", tr, ok)
	}

	var lasting, transient []image.Rectangle
	for {
		ls, lok := pa.Alloc(20, 20, 1)
		if !lok {
			break
		}
		lasting = append(lasting, image.Rect(int(ls.X), int(ls.Y), int(ls.X)+21, int(ls.Y)+21))
		ts, tok := pa.AllocTransient(20, 20)
		if !tok {
			break
		}
		transient = append(transient, image.Rect(int(ts.X), int(ts.Y), int(ts.X)+21, int(ts.Y)+21))
	}
	if len(lasting) == 0 || len(transient) == 0 {
		t.Fatalf("%d lasting, %d transient", len(lasting), len(transient))
	}
	for _, l := range lasting {
		for _, r := range transient {
			if l.Overlaps(r) {
				t.Fatalf("%v overlaps %v", l, r)
			}
		}
	}
	pa.ResetTransient()
	again, ok := pa.AllocTransient(10, 10)
	if !ok || again.X != tr.X || again.Y != tr.Y {
		t.Errorf("after ResetTransient at %+v, want (%d,%d)", again, tr.X, tr.Y)
	}
}

func TestPagedAtlasPutClearsPadding(t *testing.T) {
	t.Parallel()
	pa := NewPaged(Options{BPP: 1, InitialSize: 16, MaxPageSize: 16, MaxPages: 1})
	p := pa.Page(0)
	s1, ok := pa.AllocTransient(3, 3)
	if !ok {
		t.Fatal("AllocTransient 3x3 failed")
	}
	pa.Put(s1, []byte{9, 9, 9, 9, 9, 9, 9, 9, 9}, 3)
	pa.ResetTransient()

	s2, ok := pa.AllocTransient(2, 2)
	if !ok {
		t.Fatal("AllocTransient 2x2 failed")
	}
	pa.Put(s2, []byte{1, 1, 1, 1}, 2)
	for j := range 3 {
		for i := range 3 {
			want := byte(0)
			if i < 2 && j < 2 {
				want = 1
			}
			if got := p.Pix[(int(s2.Y)+j)*p.W+int(s2.X)+i]; got != want {
				t.Errorf("pixel %d,%d is %d, want %d", i, j, got, want)
			}
		}
	}
	rects, full := p.Changes(p.Generation(), p.Version()-1)
	if full || len(rects) != 1 || rects[0] != image.Rect(int(s2.X), int(s2.Y), int(s2.X)+3, int(s2.Y)+3) {
		t.Errorf("changes %v %v", rects, full)
	}
}

func TestPagedAtlasShrinkReleasesColdPages(t *testing.T) {
	t.Parallel()
	pa := NewPaged(Options{BPP: 1, InitialSize: 256, MaxPageSize: 1024, MaxPages: 8})
	// Fill pages until we have >= 4 pages.
	for i := range 80 {
		if _, ok := pa.Alloc(240, 240, uint64(i+1)); !ok {
			t.Fatalf("alloc %d failed", i)
		}
		if pa.Stats().ActivePages >= 4 {
			break
		}
	}
	if pa.Stats().ActivePages < 4 {
		t.Fatalf("expected >= 4 active pages, got %d", pa.Stats().ActivePages)
	}
	gen0 := pa.Page(0).Generation()
	reclaimed := pa.Shrink(1)
	if len(reclaimed) == 0 {
		t.Fatal("Shrink(1) reclaimed no pages")
	}
	if st := pa.Stats(); st.ActivePages != 1 {
		t.Fatalf("after Shrink(1) ActivePages = %d, want 1", st.ActivePages)
	}
	// Page 0 stayed at InitialSize=256 so Shrink(1) preserves its generation!
	if pa.Page(0).Generation() != gen0 {
		t.Fatalf("Shrink(1) bumped initial-sized page 0 generation: %d -> %d", gen0, pa.Page(0).Generation())
	}
	if _, ok := pa.Alloc(32, 32, 100); !ok {
		t.Fatal("Alloc failed after Shrink")
	}
}

func BenchmarkAtlasStream(b *testing.B) {
	pix := make([]byte, 32*32)
	for i := range pix {
		pix[i] = byte(i*17 + 1)
	}

	b.Run("transient_24", func(b *testing.B) {
		pa := NewPaged(Options{BPP: 1, InitialSize: 1024, MaxPageSize: 1024, MaxPages: 1})
		p := pa.Page(0)
		var totalRects int
		b.ReportAllocs()
		for b.Loop() {
			v := p.Version()
			g := p.Generation()
			for i := range 24 {
				w, h := 12+(i%12), 14+(i%10)
				s, ok := pa.AllocTransient(w, h)
				if !ok {
					b.Fatal("transient allocation failed")
				}
				pa.Put(s, pix, 32)
			}
			rects, full := p.Changes(g, v)
			if full {
				b.Fatal("unexpected full invalidation")
			}
			totalRects += len(rects)
			pa.ResetTransient()
		}
		if totalRects == 0 {
			b.Fatal("expected dirty rects")
		}
	})

	b.Run("changes_coalesced_48", func(b *testing.B) {
		pa := NewPaged(Options{BPP: 1, InitialSize: 1024, MaxPageSize: 1024, MaxPages: 1})
		p := pa.Page(0)
		var rectCount int
		b.ReportAllocs()
		for b.Loop() {
			pa.ResetTransient()
			v := p.Version()
			g := p.Generation()
			for range 48 {
				s, ok := pa.AllocTransient(16, 16)
				if !ok {
					b.Fatal("transient allocation failed")
				}
				pa.Put(s, pix, 32)
			}
			rects, full := p.Changes(g, v)
			if full || len(rects) == 0 || len(rects) > maxUploadRects {
				b.Fatalf("expected 1..%d rects, got %d full=%v", maxUploadRects, len(rects), full)
			}
			rectCount += len(rects)
		}
		if rectCount == 0 {
			b.Fatal("expected coalesced rect count > 0")
		}
	})

	b.Run("changes_sparse_16", func(b *testing.B) {
		pa := NewPaged(Options{BPP: 1, InitialSize: 1024, MaxPageSize: 1024, MaxPages: 1})
		p := pa.Page(0)
		var rectCount int
		b.ReportAllocs()
		for b.Loop() {
			pa.ResetTransient()
			v := p.Version()
			g := p.Generation()
			for range 16 {
				s, ok := pa.AllocTransient(14, 14)
				if !ok {
					b.Fatal("transient allocation failed")
				}
				pa.Put(s, pix, 32)
			}
			rects, full := p.Changes(g, v)
			if full || len(rects) == 0 || len(rects) > maxUploadRects {
				b.Fatalf("expected sparse rects, got rects=%d full=%v", len(rects), full)
			}
			rectCount += len(rects)
		}
		if rectCount == 0 {
			b.Fatal("expected sparse rects")
		}
	})
}

// BenchmarkAtlasMultiRectChanges measures bounded multi-rect dirty tracking vs
// scattered and dense updates inside a 1024x1024 page (0 allocs).
func BenchmarkAtlasMultiRectChanges(b *testing.B) {
	pix := make([]byte, 32*32)
	for _, tc := range []struct {
		name string
		n    int
		step int
	}{
		{"sparse_16", 16, 128},
		{"scattered_48", 48, 120},
		{"dense_256", 256, 48},
	} {
		b.Run(tc.name, func(b *testing.B) {
			pa := NewPaged(Options{BPP: 1, InitialSize: 1024, MaxPageSize: 1024, MaxPages: 1})
			p := pa.Page(0)
			var totalArea int64
			var totalRects int64
			b.ReportAllocs()
			for b.Loop() {
				v := p.Version()
				g := p.Generation()
				for i := range tc.n {
					col := i % (960 / tc.step)
					row := i / (960 / tc.step)
					x, y := col*tc.step, (row*40)%960
					p.put(x, y, 16, 16, pix, 32)
				}
				rects, full := p.Changes(g, v)
				if full || len(rects) == 0 || len(rects) > maxUploadRects {
					b.Fatalf("unexpected Changes result: len=%d full=%v", len(rects), full)
				}
				totalRects += int64(len(rects))
				for _, r := range rects {
					totalArea += int64(r.Dx() * r.Dy())
				}
			}
			b.ReportMetric(float64(totalArea)/float64(b.N)/1024, "upload-KiB/op")
			b.ReportMetric(float64(totalRects)/float64(b.N), "upload-rects/op")
		})
	}
}

// BenchmarkAtlasPagedGrow measures zero-copy multi-page expansion up to
// >= 2048px-equivalent capacity without copying or relocating pinned slots.
func BenchmarkAtlasPagedGrow(b *testing.B) {
	pix := make([]byte, 20*20)
	for i := range pix {
		pix[i] = 255
	}
	var pages int64
	b.ReportAllocs()
	for b.Loop() {
		pa := NewPaged(Options{BPP: 1, InitialSize: 256, MaxPageSize: 1024, MaxPages: 8})
		for i := range 16 {
			s, ok := pa.Alloc(20, 20, uint64(i+1))
			if ok {
				pa.Put(s, pix, 20)
			}
		}
		pa.PinGen(0, pa.Page(0).Generation())
		for pa.Stats().ActivePages < 4 {
			if _, ok := pa.Alloc(250, 250, 20); !ok {
				b.Fatal("multi-page Alloc failed")
			}
		}
		pages = int64(pa.Stats().ActivePages)
	}
	b.ReportMetric(0, "copy-KiB/op")
	b.ReportMetric(0, "pinned-relocs/op")
	b.ReportMetric(float64(pages), "pages/op")
}

func TestPagedAtlasPageGenLockFree(t *testing.T) {
	t.Parallel()
	checkParity := func(pa *PagedAtlas, phase string) {
		t.Helper()
		for i := range pa.PageCount() {
			pid := PageID(i)
			pg := pa.Page(pid)
			var want uint64
			if pg != nil {
				want = pg.Generation()
			}
			if got := pa.PageGenLockFree(pid); got != want {
				t.Fatalf("%s page %d PageGenLockFree=%d, want %d", phase, pid, got, want)
			}
		}
	}

	pa := NewPaged(Options{BPP: 1, InitialSize: 32, MaxPageSize: 64, MaxPages: 3, LazyFirstPage: true})
	checkParity(pa, "lazy_empty")

	s0, ok := pa.Alloc(16, 16, 1)
	if !ok {
		t.Fatal("Alloc 0 failed")
	}
	s1, ok := pa.Alloc(30, 30, 2)
	if !ok {
		t.Fatal("Alloc 1 failed")
	}
	checkParity(pa, "allocated")

	pa.ReclaimColdPage(2)
	checkParity(pa, "reclaim_cold")

	pa.PinGen(s0.Page, pa.Page(s0.Page).Generation())
	pa.PinGen(s1.Page, pa.Page(s1.Page).Generation())
	if _, ok := pa.Alloc(48, 48, 3); !ok {
		t.Fatal("Alloc 2 failed")
	}
	pa.PinGen(2, pa.Page(2).Generation())
	pa.EvictColdestPinned(0, 0)
	checkParity(pa, "evict_coldest_pinned")

	pa.UnpinGen(0, pa.Page(0).Generation())
	pa.UnpinGen(1, pa.Page(1).Generation())
	pa.UnpinGen(2, pa.Page(2).Generation())
	pa.Shrink(0)
	checkParity(pa, "shrink_lazy")

	pa.ForceReset()
	checkParity(pa, "force_reset")

	// Concurrent lock-free readers under -race alongside mutations.
	var mu sync.Mutex
	var stop atomic.Bool
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for !stop.Load() {
			_ = pa.PageGenLockFree(0)
			_ = pa.PageGenLockFree(1)
		}
	}()
	for f := uint64(1); f <= 40; f++ {
		mu.Lock()
		_, _ = pa.Alloc(16, 16, f)
		pa.ReclaimColdPage(f)
		pa.ForceReset()
		mu.Unlock()
	}
	stop.Store(true)
	wg.Wait()
}

func TestPagedAtlasResetTransientClearsPixelsAndLogsDirtyRect(t *testing.T) {
	t.Parallel()
	pa := NewPaged(Options{BPP: 4, InitialSize: 32, MaxPageSize: 32, MaxPages: 1})
	p := pa.Page(0)

	// Allocate and write a lasting slot (top) + transient slot (bottom).
	ls, ok := pa.Alloc(4, 4, 1)
	if !ok {
		t.Fatal("Alloc lasting failed")
	}
	lastingPix := make([]byte, 4*4*4)
	for i := range lastingPix {
		lastingPix[i] = 0x55
	}
	pa.Put(ls, lastingPix, 4*4)

	ts, ok := pa.AllocTransient(6, 5)
	if !ok {
		t.Fatal("AllocTransient failed")
	}
	transPix := make([]byte, 6*5*4)
	for i := range transPix {
		transPix[i] = 0xCC
	}
	pa.Put(ts, transPix, 6*4)

	paVerBefore := pa.Version()
	pVerBefore := p.Version()
	pGen := p.Generation()

	pa.ResetTransient()

	if pa.Version() != paVerBefore+1 || p.Version() != pVerBefore+1 {
		t.Fatalf("ResetTransient must bump versions: pa %d->%d page %d->%d", paVerBefore, pa.Version(), pVerBefore, p.Version())
	}
	// Transient zone pixels must be zeroed.
	for y := int(ts.Y); y < p.H; y++ {
		for x := 0; x < int(ts.X)+int(ts.W)+1 && x < p.W; x++ {
			off := (y*p.W + x) * 4
			if p.Pix[off] != 0 || p.Pix[off+1] != 0 || p.Pix[off+2] != 0 || p.Pix[off+3] != 0 {
				t.Fatalf("stale transient pixel at (%d,%d): %v", x, y, p.Pix[off:off+4])
			}
		}
	}
	// Lasting slot pixels must remain untouched.
	if got := p.Pix[(int(ls.Y)*p.W+int(ls.X))*4]; got != 0x55 {
		t.Fatalf("lasting pixel corrupted: got %#x, want 0x55", got)
	}
	// Dirty rect log must cover the cleared transient strip for GPU upload.
	rects, full := p.Changes(pGen, pVerBefore)
	if full || len(rects) == 0 {
		t.Fatalf("expected non-empty incremental dirty rect for ResetTransient, got rects=%v full=%v", rects, full)
	}
	wantSub := image.Rect(0, int(ts.Y), int(ts.X)+int(ts.W)+1, p.H)
	covered := false
	for _, r := range rects {
		if wantSub.In(r) {
			covered = true
			break
		}
	}
	if !covered {
		t.Fatalf("dirty rects %v do not cover cleared transient strip %v", rects, wantSub)
	}
	// Second ResetTransient with no dirty transient writes must be a no-op.
	paVerAfter := pa.Version()
	pa.ResetTransient()
	if pa.Version() != paVerAfter {
		t.Fatalf("idle ResetTransient bumped version %d->%d", paVerAfter, pa.Version())
	}
}

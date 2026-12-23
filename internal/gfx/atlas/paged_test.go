package atlas

import (
	"image"
	"runtime"
	"sync"
	"testing"
	"weak"
)

func TestPagedAtlasGrowthPreservesExistingSlotsAndGens(t *testing.T) {
	t.Parallel()
	pa := NewPaged(Options{
		BPP:         1,
		InitialSize: 64,
		MaxPageSize: 128,
		MaxPages:    4,
	})
	first, ok := pa.Alloc(20, 20, 1)
	if !ok || first.Page != 0 {
		t.Fatalf("first alloc failed: %+v ok=%v", first, ok)
	}
	pix := make([]byte, 20*20)
	for i := range pix {
		pix[i] = byte(i%251 + 1)
	}
	pa.Put(first, pix, 20)
	firstGen := pa.Page(first.Page).Generation()

	// Fill page 0 until page 1 opens; page 0 must keep its exact Gen and pixels.
	var slots []Slot
	slots = append(slots, first)
	for i := range 20 {
		s, ok := pa.Alloc(24, 24, 1)
		if !ok {
			t.Fatalf("alloc %d failed unexpectedly", i)
		}
		slots = append(slots, s)
		if s.Page > 0 {
			break
		}
	}
	if pa.PageCount() < 2 {
		t.Fatalf("expected second page to open, PageCount=%d", pa.PageCount())
	}
	if pa.Page(first.Page).Generation() != firstGen {
		t.Fatalf("page 0 generation bumped on page 1 open: got %d want %d", pa.Page(first.Page).Generation(), firstGen)
	}
	p0 := pa.Page(0)
	for y := range 20 {
		got := p0.Pix[(int(first.Y)+y)*p0.W+int(first.X) : (int(first.Y)+y)*p0.W+int(first.X)+20]
		want := pix[y*20 : (y+1)*20]
		for x := range 20 {
			if got[x] != want[x] {
				t.Fatalf("page 0 pixel mutated at (%d,%d): got %d want %d", x, y, got[x], want[x])
			}
		}
	}
}

func TestPagedAtlasPinProtectsAgainstReclaimAndShrink(t *testing.T) {
	t.Parallel()
	pa := NewPaged(Options{
		BPP:         1,
		InitialSize: 64,
		MaxPageSize: 64,
		MaxPages:    3,
	})
	s0, ok := pa.Alloc(50, 50, 1)
	if !ok || s0.Page != 0 {
		t.Fatalf("s0=%+v ok=%v", s0, ok)
	}
	pa.Put(s0, make([]byte, 50*50), 50)
	s1, ok := pa.Alloc(50, 50, 2)
	if !ok || s1.Page != 1 {
		t.Fatalf("s1=%+v ok=%v", s1, ok)
	}
	pa.Put(s1, make([]byte, 50*50), 50)
	s2, ok := pa.Alloc(50, 50, 3)
	if !ok || s2.Page != 2 {
		t.Fatalf("s2=%+v ok=%v", s2, ok)
	}

	// Pin page 0 twice so page 1 is the oldest unpinned cold page.
	gen0 := pa.Page(0).Generation()
	if !pa.PinGen(0, gen0) || !pa.PinGen(0, gen0) {
		t.Fatal("PinGen(0) failed")
	}

	reclaimed, ok := pa.ReclaimColdPage(4)
	if !ok || reclaimed != 1 {
		t.Fatalf("ReclaimColdPage picked page %d (ok=%v), want 1 (page 0 pinned)", reclaimed, ok)
	}
	if pa.Page(0).Generation() != gen0 {
		t.Fatalf("pinned page 0 generation changed: %d -> %d", gen0, pa.Page(0).Generation())
	}

	// Shrink(1) must drop unpinned trailing pages (>1) while leaving pinned page 0 untouched.
	dropped := pa.Shrink(1)
	if len(dropped) == 0 {
		t.Fatalf("expected Shrink(1) to drop unpinned cold pages")
	}
	if pa.Page(0).Generation() != gen0 || !pa.Page(0).Pinned() {
		t.Fatalf("pinned page 0 disturbed by Shrink(1)")
	}

	// Only after both pins are released can page 0 become evictable.
	pa.UnpinGen(0, gen0)
	if !pa.Page(0).Pinned() {
		t.Fatal("expected page 0 still pinned at refcount 1")
	}
	pa.UnpinGen(0, gen0)
	if pa.Page(0).Pinned() {
		t.Fatal("expected page 0 unpinned at refcount 0")
	}
}

func TestPagedAtlasBoundedMultiRectChanges(t *testing.T) {
	t.Parallel()
	pa := NewPaged(Options{BPP: 1, InitialSize: 1024, MaxPageSize: 1024, MaxPages: 1})
	p := pa.Page(0)
	v0 := p.Version()
	g0 := p.Generation()
	pix := make([]byte, 16*16)

	// Scatter 48 separated glyphs across a grid inside 1024x1024; Changes must
	// coalesce to <= maxUploadRects without exploding into a 1024x1024 union.
	for i := range 48 {
		col := i % 8
		row := i / 8
		x, y := col*120, row*160
		p.put(x, y, 16, 16, pix, 16)
	}
	rects, full := p.Changes(g0, v0)
	if full {
		t.Fatal("unexpected full invalidation")
	}
	if len(rects) == 0 || len(rects) > maxUploadRects {
		t.Fatalf("len(rects) = %d, want 1..%d", len(rects), maxUploadRects)
	}
	var area int
	for _, r := range rects {
		area += r.Dx() * r.Dy()
	}
	if area >= 600*600 {
		t.Fatalf("scattered coalesced area too large: %d (want bounded multi-rect)", area)
	}
}

func TestPagedAtlasLazyColorAndPinGen(t *testing.T) {
	t.Parallel()
	pa := NewPaged(Options{
		BPP:           4,
		InitialSize:   128,
		MaxPageSize:   512,
		MaxPages:      4,
		LazyFirstPage: true,
	})
	if st := pa.Stats(); st.ActivePages != 0 || st.BackingBytes != 0 {
		t.Fatalf("lazy atlas preallocated pages: %+v", st)
	}
	slot, ok := pa.Alloc(4, 3, 1)
	if !ok || slot.Page != 0 {
		t.Fatalf("Alloc on lazy atlas failed: %+v ok=%v", slot, ok)
	}
	src := make([]byte, 4*3*4)
	for i := range src {
		src[i] = byte(i + 1)
	}
	v0 := pa.Page(0).Version()
	pa.Put(slot, src, 4*4)
	rects, full := pa.Page(0).Changes(slot.Gen, v0)
	if full || len(rects) != 1 || rects[0] != image.Rect(int(slot.X), int(slot.Y), int(slot.X)+5, int(slot.Y)+4) {
		t.Fatalf("unexpected dirty rect: rects=%+v full=%v", rects, full)
	}
	// Verify PinGen/UnpinGen reject stale generations after reclaim.
	oldGen := slot.Gen
	if !pa.PinGen(slot.Page, oldGen) {
		t.Fatal("PinGen with matching generation failed")
	}
	if pa.PinGen(slot.Page, oldGen+99) || pa.UnpinGen(slot.Page, oldGen+99) {
		t.Fatal("PinGen/UnpinGen accepted mismatched generation")
	}
	if !pa.UnpinGen(slot.Page, oldGen) {
		t.Fatal("UnpinGen with matching generation failed")
	}
	if _, ok := pa.ReclaimColdPage(2); !ok {
		t.Fatal("ReclaimColdPage failed")
	}
	if pa.PinGen(slot.Page, oldGen) {
		t.Fatal("PinGen accepted stale generation after reclaim")
	}
}

func TestPagedAtlasShrinkFreesBackingAndBumpsGenOnceInEnsurePageFor(t *testing.T) {
	t.Parallel()
	pa := NewPaged(Options{BPP: 1, InitialSize: 256, MaxPageSize: 256, MaxPages: 1})
	g0 := pa.Page(0).Generation()
	if _, didReclaim, changed := pa.EnsurePageFor(1024, 1024, 1); !changed || !didReclaim {
		t.Fatalf("EnsurePageFor(1024, 1024) = (reclaim=%v, changed=%v), want true, true", didReclaim, changed)
	}
	if g1 := pa.Page(0).Generation(); g1 != g0+1 {
		t.Fatalf("EnsurePageFor bumped generation from %d to %d, want single bump %d", g0, g1, g0+1)
	}
	if cap(pa.Page(0).Pix) < 1024*1024 {
		t.Fatalf("expected >= 1MiB cap after EnsurePageFor, got %d", cap(pa.Page(0).Pix))
	}
	reclaimed := pa.Shrink(1)
	if len(reclaimed) != 1 || reclaimed[0] != 0 {
		t.Fatalf("Shrink(1) = %v, want [0]", reclaimed)
	}
	if got := cap(pa.Page(0).Pix); got > 256*256*2 {
		t.Fatalf("Shrink leaked oversized backing cap: %d", got)
	}
}

func TestPagedAtlasClampsMaxPages(t *testing.T) {
	t.Parallel()
	pa := NewPaged(Options{
		BPP:         1,
		InitialSize: 64,
		MaxPageSize: 128,
		MaxPages:    128,
	})
	if got := pa.Options().MaxPages; got != MaxPages {
		t.Fatalf("Options().MaxPages = %d, want %d", got, MaxPages)
	}
}

func TestPageAppendChangesAndPinBatchConcurrentRace(t *testing.T) {
	t.Parallel()
	pa := NewPaged(Options{
		BPP:         1,
		InitialSize: 256,
		MaxPageSize: 256,
		MaxPages:    4,
	})
	var slots []Slot
	pix := make([]byte, 8*8)
	for i := range pix {
		pix[i] = byte(i + 1)
	}
	for range 32 {
		s, ok := pa.Alloc(8, 8, 1)
		if !ok {
			t.Fatal("alloc failed")
		}
		pa.Put(s, pix, 8)
		slots = append(slots, s)
	}

	var mu sync.RWMutex
	var wg sync.WaitGroup
	// Concurrent renderers holding RLock reading AppendChanges + PinBatch/UnpinBatch
	// while a writer acquires Lock for Put (matching AtlasPool locking).
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var scratch ChangeScratch
			var dst []image.Rectangle
			var gen, ver uint64
			for range 100 {
				mu.RLock()
				p := pa.Page(0)
				if p != nil {
					dst, gen, ver, _ = p.AppendChanges(dst[:0], &scratch, gen, ver)
				}
				pa.PinBatch(slots)
				pa.UnpinBatch(slots)
				mu.RUnlock()
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range 50 {
			mu.Lock()
			pa.Put(slots[i%len(slots)], pix, 8)
			mu.Unlock()
		}
	}()
	wg.Wait()
	if got := pa.PinBatch(slots); got != len(slots) {
		t.Fatalf("PinBatch(slots) = %d, want %d", got, len(slots))
	}
	if got := pa.UnpinBatch(slots); got != len(slots) {
		t.Fatalf("UnpinBatch(slots) = %d, want %d", got, len(slots))
	}
	if p := pa.Page(0); p.Pinned() {
		t.Fatalf("page 0 still pinned after UnpinBatch: pins=%d", p.Pins())
	}
}

func TestPagedAtlasEnsurePageForReclaimsAndGrowsColdPageWhenFittingFull(t *testing.T) {
	t.Parallel()
	pa := NewPaged(Options{
		BPP:         1,
		InitialSize: 64,
		MaxPageSize: 128,
		MaxPages:    2,
	})
	// Page 0: small initial page at frame 1 (cold, unpinned).
	s0, ok := pa.Alloc(16, 16, 1)
	if !ok || s0.Page != 0 {
		t.Fatalf("initial alloc = %+v ok=%v", s0, ok)
	}
	// Open page 1 sized >= 200x200 at frame 10, fill it, and pin it.
	_, didReclaim, added := pa.EnsurePageFor(200, 200, 10)
	if didReclaim || !added {
		t.Fatalf("first EnsurePageFor = (reclaim=%v, added=%v), want false, true", didReclaim, added)
	}
	var p1Slots []Slot
	for range 4 {
		s, ok := pa.Alloc(96, 96, 10)
		if !ok || s.Page != 1 {
			t.Fatalf("alloc on page 1 = %+v ok=%v", s, ok)
		}
		p1Slots = append(p1Slots, s)
	}
	pa.PinBatch(p1Slots)

	// Now page 1 is 256x256 (fits 200x200 by dimensions) but is FULL and pinned;
	// page 0 is 64x64, cold (frame 1), unpinned.
	// EnsurePageFor(200, 200, 20) must reclaim & grow page 0 rather than thinking page 1 suffices.
	reclaimedID, didReclaim, changed := pa.EnsurePageFor(200, 200, 20)
	if !didReclaim || !changed || reclaimedID != 0 {
		t.Fatalf("EnsurePageFor(200, 200, 20) = (id=%d, reclaim=%v, changed=%v), want (0, true, true)", reclaimedID, didReclaim, changed)
	}
	if _, ok := pa.Alloc(199, 199, 20); !ok {
		t.Fatal("Alloc(199, 199) failed after EnsurePageFor")
	}
}

func TestPageCompactLogPreservesIncrementalUpdatesOver600Puts(t *testing.T) {
	t.Parallel()
	pa := NewPaged(Options{
		BPP:         1,
		InitialSize: 512,
		MaxPageSize: 512,
		MaxPages:    1,
	})
	p := pa.Page(0)
	gen := p.Generation()
	var scratch ChangeScratch
	// Flush initial state so reader sits at current version.
	_, gen, ver, _ := p.AppendChanges(nil, &scratch, gen, 0)

	pix := make([]byte, 8*8)
	for i := range pix {
		pix[i] = 0x7f
	}
	for i := range 650 {
		s, ok := pa.Alloc(8, 8, 1)
		if !ok {
			t.Fatalf("alloc %d failed", i)
		}
		pa.Put(s, pix, 8)
	}

	rects, nextGen, nextVer, full := p.AppendChanges(nil, &scratch, gen, ver)
	if full {
		t.Fatalf("AppendChanges forced full=true after 650 puts; want coalesced incremental rects")
	}
	if len(rects) == 0 || nextVer <= ver || nextGen != gen {
		t.Fatalf("unexpected AppendChanges result: len=%d gen=%d->%d ver=%d->%d", len(rects), gen, nextGen, ver, nextVer)
	}
}

func TestPagedAtlasEvictColdestPinnedBumpsRepackEpoch(t *testing.T) {
	t.Parallel()
	pa := NewPaged(Options{
		BPP:         1,
		InitialSize: 64,
		MaxPageSize: 64,
		MaxPages:    2,
	})
	s0, ok := pa.Alloc(48, 48, 5)
	if !ok || s0.Page != 0 {
		t.Fatalf("alloc 0 = %+v ok=%v", s0, ok)
	}
	s1, ok := pa.Alloc(48, 48, 10)
	if !ok || s1.Page != 1 {
		t.Fatalf("alloc 1 = %+v ok=%v", s1, ok)
	}
	pa.PinBatch([]Slot{s0, s1})

	if _, ok := pa.Alloc(48, 48, 11); ok {
		t.Fatal("unexpected Alloc success when both pages are full")
	}
	if _, ok := pa.ReclaimColdPage(11); ok {
		t.Fatal("ReclaimColdPage succeeded while all pages pinned")
	}

	e0 := pa.RepackEpoch()
	id, e1, ok := pa.EvictColdestPinned(0, 0)
	if !ok || id != 0 {
		t.Fatalf("EvictColdestPinned = (id=%d, epoch=%d, ok=%v), want (0, >%d, true)", id, e1, ok, e0)
	}
	if e1 != e0+1 || pa.RepackEpoch() != e1 {
		t.Fatalf("RepackEpoch = %d (returned %d), want %d", pa.RepackEpoch(), e1, e0+1)
	}
	if _, ok := pa.Alloc(48, 48, 12); !ok {
		t.Fatal("Alloc failed even after EvictColdestPinned")
	}
	if got, want := pa.BackingBytes(), uint64(pa.Stats().BackingBytes); got != want {
		t.Fatalf("BackingBytes() = %d, want %d", got, want)
	}
	pa.Shrink(0)
	if got, want := pa.BackingBytes(), uint64(pa.Stats().BackingBytes); got != want {
		t.Fatalf("BackingBytes() after Shrink = %d, want %d", got, want)
	}

	re0 := pa.RepackEpoch()
	pa.ForceReset()
	if pa.RepackEpoch() != re0+1 {
		t.Fatalf("ForceReset did not increment RepackEpoch: %d -> %d", re0, pa.RepackEpoch())
	}
}

func TestPagedAtlasForceResetReleasesLazyFirstPagePix(t *testing.T) {
	pa := NewPaged(Options{
		BPP:           4,
		InitialSize:   128,
		MaxPageSize:   256,
		MaxPages:      4,
		LazyFirstPage: true,
	})
	slot, ok := pa.Alloc(32, 32, 1)
	if !ok || slot.Page != 0 {
		t.Fatalf("Alloc failed: %+v ok=%v", slot, ok)
	}
	pa.Put(slot, make([]byte, 32*32*4), 32*4)
	p0 := pa.Page(0)
	if p0 == nil || len(p0.Pix) == 0 {
		t.Fatal("expected active page 0 with backing Pix")
	}
	weakPix := weak.Make(&p0.Pix[0])
	weakPage := weak.Make(p0)
	p0 = nil

	pa.ForceReset()
	if pa.PageCount() != 0 || pa.BackingBytes() != 0 || pa.PageGenLockFree(0) != 0 {
		t.Fatalf("post-ForceReset state invalid: count=%d backing=%d gen=%d",
			pa.PageCount(), pa.BackingBytes(), pa.PageGenLockFree(0))
	}
	for range 4 {
		runtime.GC()
	}
	if weakPix.Value() != nil {
		t.Fatal("ForceReset on LazyFirstPage atlas retained Page.Pix buffer")
	}
	if weakPage.Value() != nil {
		t.Fatal("ForceReset on LazyFirstPage atlas retained *Page pointer in slice backing array")
	}
	runtime.KeepAlive(pa)
}

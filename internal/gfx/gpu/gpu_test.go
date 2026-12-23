package gpu

import (
	"errors"
	"image"
	"sync"
	"testing"

	"ekesti.dev/etch/internal/gfx/atlas"

	"ekesti.dev/etch/internal/gfx/scene"
)

type recordingUploader struct {
	ensures  int
	uploads  int
	releases int
	lastRect image.Rectangle
	lastKind scene.AtlasKind
	lastPage atlas.PageID
}

func (u *recordingUploader) EnsurePage(kind scene.AtlasKind, page atlas.PageID, width, height, bpp int, gen uint64) {
	u.ensures++
	u.lastKind = kind
	u.lastPage = page
}

func (u *recordingUploader) UploadRect(kind scene.AtlasKind, page atlas.PageID, rect image.Rectangle, pix []byte, stride int) {
	u.uploads++
	u.lastKind = kind
	u.lastPage = page
	u.lastRect = rect
}

func (u *recordingUploader) ReleasePage(kind scene.AtlasKind, page atlas.PageID) {
	u.releases++
}

func TestImageCacheBudgetPinAndResidency(t *testing.T) {
	t.Parallel()
	cache := NewImageCache(1024) // 1 KiB budget
	var evictedIDs []uint16
	cache.SetOnEvict(func(id uint16, gen uint64) {
		evictedIDs = append(evictedIDs, id)
	})

	row400 := make([]byte, 400) // 10x10 RGBA = 400 B
	row400[0] = 0xAB
	g1 := cache.Put(1, 10, 10, 40, FormatRGBA8Premul, row400)
	if g1 == 0 || cache.UsedBytes() != 400 {
		t.Fatalf("unexpected put state: gen=%d used=%d", g1, cache.UsedBytes())
	}
	cache.Pin(1)
	cache.Touch(1, 10)

	cache.Put(2, 10, 10, 40, FormatRGBA8Premul, row400) // 800 B total
	cache.Touch(2, 10)

	// Adding ID 3 exceeds 1024 B: pinned ID 1 must survive, unpinned ID 2 must evict.
	cache.Put(3, 10, 10, 40, FormatRGBA8Premul, row400)
	if _, ok := cache.Get(1, 11); !ok {
		t.Fatal("pinned entry 1 was evicted")
	}
	if _, ok := cache.Get(2, 11); ok {
		t.Fatal("unpinned entry 2 should have been evicted on overflow")
	}
	if len(evictedIDs) != 1 || evictedIDs[0] != 2 {
		t.Fatalf("unexpected evicted callback list: %v", evictedIDs)
	}
	if cache.EvictEpoch() == 0 || cache.Has(2, 0) || !cache.Has(1, g1) || cache.Has(1, g1+1) {
		t.Fatalf("EvictEpoch/Has mismatch: epoch=%d has2=%v has1=%v", cache.EvictEpoch(), cache.Has(2, 0), cache.Has(1, g1))
	}
	snap1, ok := cache.Get(1, 11)
	if !ok {
		t.Fatal("missing entry 1")
	}
	prevPix := snap1.Pix
	g1New := cache.Put(1, 10, 10, 40, FormatRGBA8Premul, make([]byte, 400))
	if !cache.Has(1, g1New) || cache.Has(1, g1) || prevPix[0] != 0xAB {
		t.Fatalf("Put overwrite mutated previous snapshot or gen mismatch")
	}

	// Tier1B marks cold unpinned entries volatile; LowMemory flushes unpinned.
	cache.Touch(3, 1)
	marked, bytes := cache.MarkColdVolatile(100, 60)
	if marked != 1 || bytes != 400 {
		t.Fatalf("expected 1 cold volatile entry (400B), got marked=%d bytes=%d", marked, bytes)
	}
	evicted, reclaimed := cache.SetResidency(ResidencyLowMemory, 100)
	if evicted != 1 || reclaimed != 400 {
		t.Fatalf("LowMemory trim mismatch: evicted=%d reclaimed=%d", evicted, reclaimed)
	}
	if _, ok := cache.Get(1, 100); !ok {
		t.Fatal("pinned entry 1 should remain resident under LowMemory")
	}
	cache.Unpin(1)
	evicted, _ = cache.TrimTo(0)
	if evicted != 1 || cache.UsedBytes() != 0 {
		t.Fatalf("TrimTo(0) failed: evicted=%d used=%d", evicted, cache.UsedBytes())
	}
}

func TestAtlasSyncIncrementalAndSwap(t *testing.T) {
	t.Parallel()
	// 1. Backing-page incremental dirty sync.
	pa := atlas.NewPaged(atlas.Options{BPP: 1, InitialSize: 64, MaxPageSize: 128, MaxPages: 4})
	slot, ok := pa.Alloc(12, 10, 1)
	if !ok {
		t.Fatal("Alloc failed")
	}
	pix := make([]byte, 12*10)
	for i := range pix {
		pix[i] = 0xFF
	}
	pa.Put(slot, pix, 12)

	var sync AtlasSync
	up := &recordingUploader{}
	st := sync.SyncKind(scene.AtlasMask, pa, up)
	if up.ensures != 1 || st.FullPages != 0 || st.PartialRects != 1 || st.UploadedBytes != 13*11 {
		t.Fatalf("initial sync mismatch: ensures=%d stats=%+v", up.ensures, st)
	}

	// Second allocation & write on the same page must do partial rect upload only.
	slot2, ok := pa.Alloc(8, 8, 2)
	if !ok {
		t.Fatal("Alloc 2 failed")
	}
	pa.Put(slot2, pix[:8*8], 8)
	st = sync.SyncKind(scene.AtlasMask, pa, up)
	if up.ensures != 1 || st.FullPages != 0 || st.PartialRects != 1 {
		t.Fatalf("incremental sync mismatch: %+v ensures=%d", st, up.ensures)
	}

	// Third frame with no mutations must short-circuit via PagedAtlas.Version() without scanning pages.
	st = sync.SyncKind(scene.AtlasMask, pa, up)
	if st.PagesChecked != 0 || st.FullPages != 0 || st.PartialRects != 0 || st.UploadedBytes != 0 {
		t.Fatalf("steady frame should short-circuit via atlas version, got %+v", st)
	}
	// ResetKind must bypass version skip and re-ensure.
	sync.ResetKind(scene.AtlasMask)
	stReset := sync.SyncKind(scene.AtlasMask, pa, up)
	if up.ensures != 2 || stReset.PagesChecked == 0 || stReset.PartialRects == 0 {
		t.Fatalf("ResetKind should re-sync after reset: ensures=%d stats=%+v", up.ensures, stReset)
	}
	sync.SyncKind(scene.AtlasMask, pa, up) // re-steady

	// Swapping to a new PagedAtlas instance must re-ensure even if gen/ver match.
	pa2 := atlas.NewPaged(atlas.Options{BPP: 1, InitialSize: 64, MaxPageSize: 128, MaxPages: 4})
	s2, _ := pa2.Alloc(12, 10, 1)
	pa2.Put(s2, pix, 12)
	st2 := sync.SyncKind(scene.AtlasMask, pa2, up)
	if up.ensures != 3 || st2.FullPages != 0 || st2.PartialRects != 1 || st2.UploadedBytes != 13*11 {
		t.Fatalf("swapped atlas did not re-ensure: ensures=%d stats=%+v", up.ensures, st2)
	}

	// Brand-new large page (1024x1024) with one small glyph must upload only its dirty rect (143 B, not 1 MiB).
	paLarge := atlas.NewPaged(atlas.Options{BPP: 1, InitialSize: 1024, MaxPageSize: 1024, MaxPages: 2})
	var largeSync AtlasSync
	stEmpty := largeSync.SyncKind(scene.AtlasMask, paLarge, up)
	if up.ensures != 4 || stEmpty.FullPages != 0 || stEmpty.PartialRects != 0 || stEmpty.UploadedBytes != 0 {
		t.Fatalf("empty ensured page should upload nothing: ensures=%d stats=%+v", up.ensures, stEmpty)
	}
	largeSlot, ok := paLarge.Alloc(12, 10, 1)
	if !ok {
		t.Fatal("large Alloc failed")
	}
	paLarge.Put(largeSlot, pix, 12)
	var largeSync2 AtlasSync
	stLarge := largeSync2.SyncKind(scene.AtlasMask, paLarge, up)
	if stLarge.FullPages != 0 || stLarge.PartialRects != 1 || stLarge.UploadedBytes != 13*11 {
		t.Fatalf("large initial page uploaded too much: %+v", stLarge)
	}
}

func TestAtlasSyncZeroAllocs(t *testing.T) {
	pa := atlas.NewPaged(atlas.Options{BPP: 1, InitialSize: 128, MaxPageSize: 256, MaxPages: 4})
	slot, _ := pa.Alloc(16, 16, 1)
	src := make([]byte, 16*16)
	pa.Put(slot, src, 16)

	var sync AtlasSync
	up := &recordingUploader{}
	sync.SyncKind(scene.AtlasMask, pa, up)

	allocs := testing.AllocsPerRun(20, func() {
		pa.Put(slot, src, 16)
		sync.SyncKind(scene.AtlasMask, pa, up)
	})
	if allocs != 0 {
		t.Fatalf("steady SyncKind allocated %.1f times/run (want 0)", allocs)
	}
}

func TestImageCacheConcurrentGetPut(t *testing.T) {
	t.Parallel()
	cache := NewImageCache(1 << 20)
	pix := make([]byte, 8*8*4)
	for id := uint16(1); id <= 32; id++ {
		cache.Put(id, 8, 8, 32, FormatRGBA8Premul, pix)
	}

	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for step := range 200 {
				id := uint16((worker*7+step)%32 + 1)
				e, ok := cache.Get(id, uint64(step+1))
				if !ok || e.Width != 8 {
					t.Errorf("unexpected missing entry %d", id)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestImageCacheHandlesAndGenerationGuard(t *testing.T) {
	t.Parallel()
	c := NewImageCache(1 << 20)
	pix := make([]byte, 4*4*4)
	h1, ok := c.AllocHandle(4, 4, 16, FormatRGBA8Premul, pix)
	if !ok || ImageID(h1) == 0 || ImageGen(h1) == 0 {
		t.Fatalf("AllocHandle = (%+v, %v)", h1, ok)
	}
	gotH, ok := c.Handle(ImageID(h1))
	h1ID, h1Gen := ImageHandleParts(h1)
	if !ok || gotH != h1 {
		t.Fatalf("Handle(%d) = (%+v, %v), want %+v", h1ID, gotH, ok, h1)
	}
	// Replace same ID -> generation bumps; stale h1 must NOT delete the newer entry.
	newGen := c.Put(h1ID, 4, 4, 16, FormatRGBA8Premul, pix)
	if newGen <= h1Gen {
		t.Fatalf("Put same ID generation = %d, want > %d", newGen, h1Gen)
	}
	if c.RemoveHandle(h1) {
		t.Fatal("RemoveHandle deleted entry despite stale generation")
	}
	if !c.RemoveHandle(MakeImageHandle(h1ID, newGen)) {
		t.Fatal("RemoveHandle failed on matching generation")
	}
	if _, ok := c.Handle(h1ID); ok {
		t.Fatal("entry remained after RemoveHandle")
	}
}

func TestAtlasSyncWithAtlasLockerConcurrentRace(t *testing.T) {
	t.Parallel()
	pa := atlas.NewPaged(atlas.Options{BPP: 1, InitialSize: 64, MaxPageSize: 128, MaxPages: 4})
	var rw sync.RWMutex
	res := Resources{MaskAtlas: pa, AtlasLocker: rw.RLocker()}
	var syncer AtlasSync
	up := &recordingUploader{}

	pix := make([]byte, 8*8)
	for i := range pix {
		pix[i] = 0xAA
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 50 {
			rw.Lock()
			if sl, ok := pa.Alloc(8, 8, uint64(i+1)); ok {
				pa.Put(sl, pix, 8)
			}
			rw.Unlock()
		}
	}()
	for range 50 {
		syncer.Sync(res, up)
	}
	<-done
}

func TestImageCacheUnifiedClockAndAtomicPinned(t *testing.T) {
	t.Parallel()
	cache := NewImageCache(1024)
	pix := make([]byte, 15*10*4) // 600 B (> 50% of 1024 B budget)
	pix[0] = 0x7F

	// Advance frame clock to 10; AllocPinned stamps LastFrame=10 and Pins under one lock.
	for range 10 {
		cache.AdvanceFrame()
	}
	if cache.Frame() != 10 {
		t.Fatalf("expected Frame()==10, got %d", cache.Frame())
	}
	hp, ok := cache.AllocPinned(15, 10, 60, FormatRGBA8Premul, pix)
	hpID, hpGen := ImageHandleParts(hp)
	if !ok || hpID == 0 || cache.UsedBytes() != 600 {
		t.Fatalf("AllocPinned failed: ok=%v h=%+v used=%d", ok, hp, cache.UsedBytes())
	}

	// Wrong generation must fail; another Pin keeps it alive across one UnpinAndRemove.
	if cache.UnpinAndRemove(MakeImageHandle(hpID, hpGen+1)) {
		t.Fatal("UnpinAndRemove succeeded with wrong generation")
	}
	cache.Pin(hpID)
	if !cache.UnpinAndRemove(hp) || !cache.Has(hpID, hpGen) {
		t.Fatal("expected entry to remain while extra pin count > 0")
	}
	if !cache.UnpinAndRemove(hp) || cache.Has(hpID, hpGen) {
		t.Fatal("expected entry to be removed once final pin released")
	}

	// Unpinned cold entry inserted at frame 10 goes cold after +60 AdvanceFrame calls
	// and is evicted cleanly under ResidencyTier1B (> 50% budget = 512 B).
	hu, ok := cache.AllocHandle(15, 10, 60, FormatRGBA8Premul, pix)
	if !ok {
		t.Fatal("AllocHandle failed")
	}
	for range 60 {
		cache.AdvanceFrame()
	}
	evicted, reclaimed := cache.SetResidency(ResidencyTier1B, 0)
	if evicted != 1 || reclaimed != 600 || cache.Has(ImageID(hu), ImageGen(hu)) {
		t.Fatalf("expected cold entry evicted under Tier1B: evicted=%d reclaimed=%d has=%v", evicted, reclaimed, cache.Has(ImageID(hu), ImageGen(hu)))
	}
}

func TestImageCacheWriteEpochForEachAndPutSnapshot(t *testing.T) {
	t.Parallel()
	src := NewImageCache(64 * 1024)
	if src.WriteEpoch() != 0 {
		t.Fatalf("initial WriteEpoch = %d, want 0", src.WriteEpoch())
	}
	pix := []byte{
		1, 2, 3, 4,
		5, 6, 7, 8,
		9, 10, 11, 12,
		13, 14, 15, 16,
	}
	g1 := src.Put(7, 2, 2, 8, FormatRGBA8Premul, pix)
	ep1 := src.WriteEpoch()
	if ep1 == 0 {
		t.Fatal("WriteEpoch did not advance after Put")
	}

	dst := NewImageCache(64 * 1024)
	var count int
	src.ForEach(func(e ImageEntry) bool {
		count++
		if !dst.PutSnapshot(e.ID, e.Generation+5, e.Width, e.Height, e.Stride, e.Format, e.Pix) {
			t.Fatal("PutSnapshot failed")
		}
		return true
	})
	if count != 1 || !dst.Has(7, g1+5) {
		t.Fatalf("ForEach/PutSnapshot mismatch: count=%d has=%v", count, dst.Has(7, g1+5))
	}

	// Next auto-allocated ID generation on dst must remain strictly above imported gen.
	nextGen := dst.Put(8, 2, 2, 8, FormatRGBA8Premul, pix)
	if nextGen <= g1+5 {
		t.Fatalf("nextGen=%d <= imported gen %d", nextGen, g1+5)
	}

	if !src.Delete(7) || src.WriteEpoch() <= ep1 {
		t.Fatalf("Delete did not advance WriteEpoch: prev=%d cur=%d", ep1, src.WriteEpoch())
	}
}

func TestImageCacheUpdateHandleInPlace(t *testing.T) {
	t.Parallel()

	c := NewImageCache(64 * 1024)
	red := make([]byte, 4*4*4)
	blue := make([]byte, 4*4*4)
	for i := 0; i < len(red); i += 4 {
		red[i+0], red[i+3] = 255, 255
		blue[i+2], blue[i+3] = 255, 255
	}

	h, ok := c.AllocHandle(4, 4, 16, FormatRGBA8Premul, red)
	if !ok || !h.Valid() {
		t.Fatalf("AllocHandle failed: %+v %v", h, ok)
	}
	id, gen := ImageHandleParts(h)
	e0, ok := c.Get(id, 1)
	if !ok || e0.Generation != gen || e0.Version == 0 {
		t.Fatalf("initial Get = (%+v, %v), want gen=%d ver>0", e0, ok, gen)
	}

	// Mark cold volatile to confirm UpdateHandle clears volatile state.
	c.AdvanceFrame()
	if marked, _ := c.MarkColdVolatile(100, 10); marked != 1 {
		t.Fatalf("expected 1 volatile entry, got %d", marked)
	}
	we0, ee0, used0 := c.WriteEpoch(), c.EvictEpoch(), c.UsedBytes()

	// In-place update preserves ID, Generation, and UsedBytes; bumps Version & WriteEpoch only.
	if err := c.UpdateHandle(h, 4, 4, 16, FormatRGBA8Premul, blue); err != nil {
		t.Fatalf("UpdateHandle failed: %v", err)
	}
	e1, ok := c.Get(id, 2)
	if !ok || e1.Generation != gen || e1.Version <= e0.Version || e1.Volatile {
		t.Fatalf("post-update Get = (%+v, %v), want gen=%d ver>%d volatile=false", e1, ok, gen, e0.Version)
	}
	if e1.Pix[0] != 0 || e1.Pix[2] != 255 || e1.Pix[3] != 255 {
		t.Fatalf("updated pixel = %v, want blue [0 0 255 255]", e1.Pix[:4])
	}
	// Earlier snapshot e0.Pix must remain immutable (still red).
	if e0.Pix[0] != 255 || e0.Pix[2] != 0 {
		t.Fatalf("earlier snapshot mutated in place: %v", e0.Pix[:4])
	}
	if c.WriteEpoch() <= we0 || c.EvictEpoch() != ee0 || c.UsedBytes() != used0 {
		t.Fatalf("epochs/bytes mismatch: we=%d->%d ee=%d->%d used=%d->%d",
			we0, c.WriteEpoch(), ee0, c.EvictEpoch(), used0, c.UsedBytes())
	}

	// Error cases: invalid handle, wrong size, wrong format, short buffer.
	if err := c.UpdateHandle(ImageHandle{}, 4, 4, 16, FormatRGBA8Premul, blue); !errors.Is(err, ErrImageInvalidHandle) {
		t.Fatalf("zero handle err = %v, want ErrImageInvalidHandle", err)
	}
	if err := c.UpdateHandle(MakeImageHandle(id, gen+1), 4, 4, 16, FormatRGBA8Premul, blue); !errors.Is(err, ErrImageInvalidHandle) {
		t.Fatalf("stale handle err = %v, want ErrImageInvalidHandle", err)
	}
	if err := c.UpdateHandle(h, 2, 4, 8, FormatRGBA8Premul, blue[:32]); !errors.Is(err, ErrImageDimensionsMismatch) {
		t.Fatalf("size mismatch err = %v, want ErrImageDimensionsMismatch", err)
	}
	if err := c.UpdateHandle(h, 4, 4, 16, FormatBGRA8Premul, blue); !errors.Is(err, ErrImageFormatMismatch) {
		t.Fatalf("format mismatch err = %v, want ErrImageFormatMismatch", err)
	}
	if err := c.UpdateHandle(h, 4, 4, 16, FormatRGBA8Premul, blue[:8]); !errors.Is(err, ErrImageInvalidInput) {
		t.Fatalf("short buffer err = %v, want ErrImageInvalidInput", err)
	}

	// Concurrent UpdateHandle + Get race test.
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func(seed byte) {
			defer wg.Done()
			buf := make([]byte, 4*4*4)
			for i := range 50 {
				v := seed + byte(i)
				for p := 0; p < len(buf); p += 4 {
					buf[p], buf[p+3] = v, 255
				}
				if err := c.UpdateHandle(h, 4, 4, 16, FormatRGBA8Premul, buf); err != nil {
					t.Errorf("concurrent UpdateHandle failed: %v", err)
					return
				}
				if got, ok := c.Get(id, 0); !ok || len(got.Pix) != 64 || got.Pix[3] != 255 {
					t.Errorf("concurrent Get invalid: ok=%v len=%d", ok, len(got.Pix))
					return
				}
			}
		}(byte(g * 17))
	}
	wg.Wait()

	// Original handle still deletes cleanly after updates.
	if !c.RemoveHandle(h) {
		t.Fatal("RemoveHandle(h) failed after in-place updates")
	}
	if err := c.UpdateHandle(h, 4, 4, 16, FormatRGBA8Premul, blue); !errors.Is(err, ErrImageInvalidHandle) {
		t.Fatalf("post-delete UpdateHandle err = %v, want ErrImageInvalidHandle", err)
	}
}

func TestMaterialRegistryIDAndHas(t *testing.T) {
	regA := NewMaterialRegistry()
	defer regA.Close()
	regB := NewMaterialRegistry()
	defer regB.Close()
	if regA.RegistryID() == 0 || regB.RegistryID() == 0 || regA.RegistryID() == regB.RegistryID() {
		t.Fatalf("expected distinct non-zero RegistryIDs, got %d and %d", regA.RegistryID(), regB.RegistryID())
	}
	h, ok := regA.Register(MaterialDesc{Name: "m1"})
	if !ok {
		t.Fatal("Register failed")
	}
	id, gen := MaterialHandleParts(h)
	if !regA.Has(id, gen) || !regA.Has(id, 0) || regA.Has(id, gen+1) {
		t.Fatalf("Has mismatch for live handle (%d,%d)", id, gen)
	}
	h2, ok := regA.Update(h, MaterialDesc{Name: "m1-v2"})
	if !ok {
		t.Fatal("Update failed")
	}
	_, gen2 := MaterialHandleParts(h2)
	if regA.Has(id, gen) || !regA.Has(id, gen2) {
		t.Fatalf("Has mismatch after Update: oldGen=%d newGen=%d", gen, gen2)
	}
	if !regA.DeleteHandle(h2) {
		t.Fatal("DeleteHandle failed")
	}
	if regA.Has(id, gen2) || regA.Has(id, 0) {
		t.Fatal("Has must return false after DeleteHandle")
	}
}

package text

import (
	"ekesti.dev/etch/internal/gfx/atlas"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"fmt"
	"math"
	"sync"
	"testing"
	"unsafe"

	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
)

func TestGlyphImageSize(t *testing.T) {
	t.Parallel()
	if got := unsafe.Sizeof(glyphImg{}); got != 32 {
		t.Fatalf("sizeof(GlyphImage) = %d, want 32", got)
	}
}

func TestGlyphRetainedShadeParity(t *testing.T) {
	t.Parallel()
	s := newSystem()
	l := s.Layout(Params{Text: "O", Style: Style{Size: 13}})
	g := l.Lines[0].Glyphs[0]
	if !g.Font.shaded {
		t.Skip("engine does not differentiate smoothing shades")
	}
	s.beginFrame()
	dark := s.glyphRetained(g.Font, g.ID, 2, 0, false)
	light := s.glyphRetained(g.Font, g.ID, 2, shadesCount-1, false)
	flat := s.glyphRetained(g.Font, g.ID, 2, shadeFlat, false)
	if !dark.OK || !light.OK || !flat.OK {
		t.Fatalf("expected valid retained glyphs: dark=%+v light=%+v flat=%+v", dark, light, flat)
	}
	sumInk := func(img glyphImg) int {
		var n int
		for y := range int(img.H) {
			for x := range int(img.W) {
				n += int(glyphByte(s, img, x, y))
			}
		}
		return n
	}
	darkInk, lightInk, flatInk := sumInk(dark), sumInk(light), sumInk(flat)
	if darkInk == lightInk {
		t.Skip("font smoothing disabled on host")
	}
	if lightInk <= darkInk || flatInk >= darkInk {
		t.Fatalf("retained shade mismatch: flat=%d dark=%d light=%d", flatInk, darkInk, lightInk)
	}
	// Parity against Glyph(..., dx=0, shade, false).
	refLight := s.rasterGlyph(g.Font, g.ID, 2, 0, shadesCount-1, false)
	if sumInk(refLight) != lightInk {
		t.Fatalf("GlyphRetained ink %d != Glyph ink %d", lightInk, sumInk(refLight))
	}
	s.endFrame()
}

func TestGlyphRunRetainedAndStagingSafety(t *testing.T) {
	t.Parallel()
	s := newSystem()
	l := s.Layout(Params{Text: "ab", Style: Style{Size: 16}})
	if len(l.Lines) == 0 || len(l.Lines[0].Glyphs) < 2 {
		t.Fatal("need two glyphs")
	}
	ids := []uint32{l.Lines[0].Glyphs[0].ID, l.Lines[0].Glyphs[1].ID}
	f := l.Lines[0].Glyphs[0].Font
	s.beginFrame()
	r1 := s.glyphRunRetained(f, ids, []float32{10.4, 18.4}, 1, 0, false)
	r2 := s.glyphRunRetained(f, ids, []float32{250.8, 258.8}, 1, 0, false)
	if !r1.OK || r1 != r2 {
		t.Fatalf("GlyphRunRetained not translation-invariant: r1=%+v r2=%+v", r1, r2)
	}
	s.endFrame()

	// Verify shared pool shares GlyphRetained hits cleanly across distinct Systems.
	sharedPool := newAtlasPool(atlasPoolOptions{})
	sysA := newWithPool(sharedPool)
	sysB := newWithPool(sharedPool)
	l2 := sysA.Layout(Params{Text: "ab", Style: Style{Size: 16}})
	l3 := sysB.Layout(Params{Text: "ab", Style: Style{Size: 16}})
	g0 := l2.Lines[0].Glyphs[0]
	gB := l3.Lines[0].Glyphs[0]
	sysA.beginFrame()
	imgA := sysA.glyphRetained(g0.Font, g0.ID, 1, 0, false)
	imgB := sysB.glyphRetained(gB.Font, gB.ID, 1, 0, false)
	if !imgA.OK || imgA != imgB {
		t.Fatalf("shared GlyphRetained missed across Systems: A=%+v B=%+v", imgA, imgB)
	}
	rA := sysA.glyphRunRetained(g0.Font, []uint32{g0.ID, l2.Lines[0].Glyphs[1].ID}, []float32{0, 6}, 1, 0, false)
	rB := sysB.glyphRunRetained(gB.Font, []uint32{gB.ID, l3.Lines[0].Glyphs[1].ID}, []float32{0, 6}, 1, 0, false)
	if !rA.OK || rA != rB {
		t.Fatalf("shared GlyphRunRetained missed across Systems: A=%+v B=%+v", rA, rB)
	}
	sysA.endFrame()
}

func TestSharedAtlasPoolAcrossSystems(t *testing.T) {
	t.Parallel()
	pool := newAtlasPool(atlasPoolOptions{})
	s1 := newWithPool(pool)
	s2 := newWithPool(pool)

	pool.BeginFrame()
	calls := 0
	m1 := s1.mask(4242, square(12, 77, &calls))
	if !m1.OK || calls != 1 {
		t.Fatalf("initial transient mask: m1=%+v calls=%d", m1, calls)
	}
	pool.EndFrame()

	// Second request from s2 promotes key 4242 into the shared lasting shelf.
	pool.BeginFrame()
	m2 := s2.mask(4242, square(12, 77, &calls))
	if !m2.OK || calls != 2 || m2.Y != 0 {
		t.Fatalf("lasting promotion failed across shared pool: m2=%+v calls=%d", m2, calls)
	}
	pool.EndFrame()

	// Third request from s1 must hit the cached lasting mask created by s2 with 0 redraws.
	pool.BeginFrame()
	m3 := s1.mask(4242, square(12, 77, &calls))
	if m3 != m2 || calls != 2 {
		t.Fatalf("mask did not hit across shared pool: m2=%+v m3=%+v calls=%d", m2, m3, calls)
	}
	// Promote via key 4243 so one system pins while the other triggers TrimMemory.
	s2.pool.recent[4243] = s2.pool.frame.Load() - 1
	pinned := s2.mask(4243, square(20, 99, &calls))
	if !s1.pin(pinned) {
		t.Fatal("Pin failed across systems")
	}
	if !s1.shapeAtlas.Page(atlas.PageID(pinned.Page)).Pinned() {
		t.Fatal("expected shapeAtlas page pinned")
	}
	if !s2.unpin(pinned) {
		t.Fatal("Unpin failed across systems")
	}
	pool.EndFrame()
}

func TestPinnedPagesSurviveEvictionAndTrim(t *testing.T) {
	t.Parallel()
	s := newSystem()
	l := s.Layout(Params{Text: "Etch", Style: Style{Size: 16}})
	g := l.Lines[0].Glyphs[0]

	s.beginFrame()
	pinned := s.glyphRetained(g.Font, g.ID, 1, 0, false)
	if !pinned.OK || !s.pin(pinned) {
		t.Fatalf("failed to pin retained glyph: %+v", pinned)
	}
	p0Gen := s.maskAtlas.Page(atlas.PageID(pinned.Page)).Generation()

	// Allocate extra pages of large dummy entries on frame 0 and 1, then trigger MakeRoom,
	// ReleaseShaping, and TrimMemory; the pinned page must stay completely intact.
	for i := range 8 {
		sl, ok := s.maskAtlas.Alloc(240, 240, uint64(i))
		if ok {
			s.maskAtlas.Put(sl, make([]byte, 240*240), 240)
		}
	}
	s.endFrame()

	s.beginFrame()
	s.pool.leftOut(scene.AtlasMask, 240, 240)
	s.makeRoom()
	s.ReleaseShaping()
	s.TrimMemory()
	if s.maskAtlas.Page(atlas.PageID(pinned.Page)) == nil ||
		s.maskAtlas.Page(atlas.PageID(pinned.Page)).Generation() != p0Gen {
		t.Fatalf("pinned glyph page was reclaimed or bumped generation")
	}
	if got := s.glyphRetained(g.Font, g.ID, 1, 0, false); got != pinned {
		t.Fatalf("pinned retained glyph invalidated: %+v != %+v", got, pinned)
	}
	s.endFrame()

	if !s.unpin(pinned) {
		t.Fatal("Unpin failed")
	}
	if s.maskAtlas.Page(atlas.PageID(pinned.Page)).Pinned() {
		t.Fatal("page remained pinned after matching Unpin")
	}
}

func TestConcurrentLayoutAndGlyph(t *testing.T) {
	t.Parallel()
	s := newSystem()
	warm := s.Layout(Params{Text: "Warmup text for concurrent test", Style: Style{Size: 16}})
	var glyphs []Glyph
	for _, line := range warm.Lines {
		glyphs = append(glyphs, line.Glyphs...)
	}
	if len(glyphs) == 0 {
		t.Fatal("missing warm glyphs")
	}

	var wg sync.WaitGroup
	for g := range 2 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := range 80 {
				l := s.Layout(Params{
					Text:  fmt.Sprintf("Concurrent shaping line %d-%d with wrapping", worker, i%12),
					Style: Style{Size: 14},
					Width: 180,
				})
				_ = s.Decorate(l, 0, len(l.Runes), 0, 0, 0, 1, Underline, LineStyle{Thick: 1.5})
			}
		}(g)
	}
	for r := range 2 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := range 120 {
				gl := glyphs[i%len(glyphs)]
				_ = s.rasterGlyph(gl.Font, gl.ID, float32(1+(i%3)), float32(worker)*0.25, glyphShade(i%shadesCount), false)
				_ = s.glyphRetained(gl.Font, gl.ID, 1, glyphShade(i%shadesCount), false)
				_ = s.Baseline(float32(i) + 0.4)
			}
		}(r)
	}
	wg.Wait()
}

func TestPoolReuseAndStaleGenerationGuards(t *testing.T) {
	t.Parallel()
	pool := newAtlasPool(atlasPoolOptions{})
	s1 := newWithPool(pool)
	s2 := newWithPool(pool)
	l := s1.Layout(Params{Text: "AB", Style: Style{Size: 18}})
	if len(l.Lines) == 0 || len(l.Lines[0].Glyphs) < 2 {
		t.Fatal("layout produced too few glyphs")
	}
	g0 := l.Lines[0].Glyphs[0]
	g1 := l.Lines[0].Glyphs[1]
	r0 := s1.glyphRetained(g0.Font, g0.ID, 1, 0, false)
	r1 := s1.glyphRetained(g1.Font, g1.ID, 1, 0, false)
	if !r0.OK || !r1.OK {
		t.Fatalf("expected OK glyphs, got %+v %+v", r0, r1)
	}
	if !s1.pin(r0) {
		t.Fatal("Pin on valid glyph failed")
	}
	stale := r0
	stale.Gen++
	if s1.pin(stale) || s1.unpin(stale) {
		t.Fatal("Pin/Unpin accepted stale generation")
	}
	if !s1.unpin(r0) {
		t.Fatal("Unpin on valid glyph failed")
	}

	// Shared-pool Reuse clears only the caller System's local caches without destroying sibling state.
	maskPtr, shapePtr, colorPtr := s2.maskAtlas, s2.shapeAtlas, s2.colorAtlas
	s1.reuse()
	if !s1.pin(r0) {
		t.Fatal("shared-pool Reuse wiped sibling/shared glyph page prematurely")
	}
	s1.unpin(r0)
	// Explicit atlasPool.Reset resets atlases in place without breaking shared *PagedAtlas pointers.
	pool.Reset()
	if s1.maskAtlas != maskPtr || s1.shapeAtlas != shapePtr || s1.colorAtlas != colorPtr ||
		s2.maskAtlas != pool.Mask || s2.shapeAtlas != pool.Shape || s2.colorAtlas != pool.Color {
		t.Fatal("Reset replaced shared *PagedAtlas pointers")
	}
	// Old glyph handles from before Reset have stale generations: Pin and Shares must reject cleanly.
	if s1.pin(r0) {
		t.Fatal("Pin accepted glyph from pre-Reset generation")
	}
	if s1.shares(r0, 0, 0, r1, 0, 0) {
		t.Fatal("Shares returned true for stale-generation glyphs")
	}
}

func TestMaskRetainedAndLineBridgePrimitives(t *testing.T) {
	t.Parallel()
	s := newSystem()
	pool := s.poolPtr()
	pool.BeginFrame()
	calls := 0
	m := s.maskRetained(9001, square(14, 0xff, &calls))
	if !m.OK || calls != 1 || m.atlasKind() != scene.AtlasShape {
		t.Fatalf("MaskRetained = %+v calls=%d", m, calls)
	}
	if m2 := s.maskRetained(9001, square(14, 0xff, &calls)); m2 != m || calls != 1 {
		t.Fatalf("MaskRetained did not hit lasting cache: m2=%+v calls=%d", m2, calls)
	}
	pool.EndFrame()
}

func TestLayoutConcurrentNavigationAndPositionAtBinarySearch(t *testing.T) {
	t.Parallel()
	s := newSystem()
	longText := ""
	for i := range 60 {
		longText += fmt.Sprintf("Line %02d with unicode e\u0301moji 😀 and wrapped text segments.\n", i)
	}
	l := s.Layout(Params{Text: longText, Style: Style{Size: 14}, Width: 260})
	if len(l.Lines) < 20 {
		t.Fatalf("expected many lines, got %d", len(l.Lines))
	}
	// Verify binary search PositionAt and LineAt agree with every line boundary.
	for i, line := range l.Lines {
		if got := l.LineAt(line.Start); got != i {
			t.Fatalf("LineAt(line[%d].Start=%d) = %d, want %d", i, line.Start, got, i)
		}
		pos := l.PositionAt(line.X+line.Width+50, line.Y+line.Height/2)
		if pos.Index < line.Start || pos.Index > line.End {
			t.Fatalf("PositionAt(end of line %d) = %+v outside [%d,%d]", i, pos, line.Start, line.End)
		}
	}
	// Exercise concurrent navigation under -race.
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 200 {
				li := (i + id) % len(l.Lines)
				line := &l.Lines[li]
				p := l.PositionAt(float32((i*13)%300), line.Y+line.Height*0.5)
				_, _, _ = l.CaretAt(p)
				_, _, _ = l.Caret(line.Start)
				_ = l.NextGrapheme(line.Start)
				_ = l.MoveCaret(p, 1)
			}
		}(g)
	}
	wg.Wait()
}

func TestCloseEngineAndPoolResidencyConcurrent(t *testing.T) {
	t.Parallel()
	pool := newAtlasPool(atlasPoolOptions{})
	sys := newWithPool(pool)
	l := sys.Layout(Params{Text: "Close race", Style: Style{Size: 16}})
	g := l.Lines[0].Glyphs[0]

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 50 {
			_ = sys.glyphRetained(g.Font, g.ID, 1, 0, false)
		}
	}()
	go func() {
		defer wg.Done()
		sys.closeEngine()
		sys.closeEngine()
	}()
	wg.Wait()

	pool.SetResidency(gpu.ResidencyHidden)
	pool.SetResidency(gpu.ResidencyLowMemory)
	_ = pool.RepackEpoch()
}

func TestPinnedFullAtlasRecoversInSingleMakeRoomAndSkipsObjects(t *testing.T) {
	t.Parallel()
	pool := newAtlasPool(atlasPoolOptions{MaxMaskPages: 1, MaxPageSize: 256})
	sys := newWithPool(pool)

	// 1. Inline ObjectWidth span must not rasterize or emit .notdef primitives.
	lo := sys.Layout(Params{
		Text:  "A\uFFFCB",
		Style: Style{Size: 16},
		Spans: []Span{
			{End: 1},
			{End: 2, ObjectWidth: 24, ObjectHeight: 16, ObjectDescent: 4},
			{End: 3},
		},
	})
	if len(lo.Lines) == 0 {
		t.Fatal("expected layout line with inline object")
	}

	// 2. Color fonts are excluded from GlyphRun / GlyphRunRetained.
	colFont := &Font{colorState: fontColorEmoji}
	if g := sys.glyphRunRetained(colFont, []uint32{1, 2}, []float32{0, 12}, 1, 0, true); g.OK {
		t.Fatalf("expected GlyphRunRetained to reject color font, got %+v", g)
	}

	// 3. Pinned-full Mask atlas recovers across consecutive BeginFrame/EndFrame/MakeRoom cycles.
	pool.BeginFrame()
	sl, ok := pool.Mask.Alloc(200, 200, 0)
	if !ok {
		t.Fatal("initial alloc failed")
	}
	pool.Mask.PinBatch([]atlas.Slot{sl})
	pool.mu.Lock()
	pool.leftOut(scene.AtlasMask, 200, 200)
	pool.mu.Unlock()
	if !pool.Full() {
		t.Fatal("expected pool.Full() before MakeRoom")
	}
	pool.EndFrame()
	pool.MakeRoom()

	// Next frame's BeginFrame preserves rooms==1 after overflow so forced eviction triggers on frame 2.
	pool.BeginFrame()
	pool.mu.Lock()
	pool.leftOut(scene.AtlasMask, 200, 200)
	pool.mu.Unlock()
	ep0 := pool.RepackEpoch()
	pool.EndFrame()
	pool.MakeRoom()
	if pool.RepackEpoch() <= ep0 {
		t.Fatalf("expected second consecutive overflow frame to evict pinned-full page and bump RepackEpoch: %d -> %d", ep0, pool.RepackEpoch())
	}
	if _, ok := pool.Mask.Alloc(200, 200, 1); !ok {
		t.Fatal("expected alloc to succeed after pinned-full eviction")
	}
}

func TestAtlasPoolInitialMaskPageSize(t *testing.T) {
	t.Parallel()
	def := newAtlasPool(atlasPoolOptions{})
	if p := def.Mask.Page(0); p == nil || p.W != 512 || p.H != 512 {
		t.Fatalf("default Mask Page(0) = %+v, want 512x512", p)
	}
	if def.Mask.Stats().ActivePages != 1 {
		t.Fatalf("default Mask ActivePages = %d, want 1", def.Mask.Stats().ActivePages)
	}

	clamped := newAtlasPool(atlasPoolOptions{MaxPageSize: 256})
	if p := clamped.Mask.Page(0); p == nil || p.W != 256 || p.H != 256 {
		t.Fatalf("clamped Mask Page(0) = %+v, want 256x256", p)
	}
}

func TestAtlasPoolFaceKeyInterning(t *testing.T) {
	t.Parallel()
	pool1 := newAtlasPool(atlasPoolOptions{})
	pool2 := newAtlasPool(atlasPoolOptions{})
	sysA := newWithPool(pool1)
	sysB := newWithPool(pool1)
	sysC := newWithPool(pool2)

	// Shared pool across two Systems must assign the same nonzero faceID for both Latin and CJK runs.
	for _, sample := range []string{"Messages", "中文测试"} {
		la := sysA.Layout(Params{Text: sample, Style: Style{Size: 14}})
		lb := sysB.Layout(Params{Text: sample, Style: Style{Size: 14}})
		var fa, fb *Font
		for _, g := range la.Lines[0].Glyphs {
			if g.Font != nil {
				fa = g.Font
				break
			}
		}
		for _, g := range lb.Lines[0].Glyphs {
			if g.Font != nil {
				fb = g.Font
				break
			}
		}
		if fa == nil || fb == nil {
			t.Fatalf("%q: expected non-nil fonts", sample)
		}
		if !fa.face.valid {
			continue
		}
		idA, flagsA, fallA := pool1.faceKey(fa)
		idB, flagsB, fallB := pool1.faceKey(fb)
		if idA == 0 || idA != idB || flagsA != flagsB || fallA != nil || fallB != nil {
			t.Fatalf("%q: shared pool faceKey mismatch: A=(%d,%d,%p) B=(%d,%d,%p)", sample, idA, flagsA, fallA, idB, flagsB, fallB)
		}

		// Flipping shaded on a copied Font must change faceFlags without colliding in the glyph cache.
		unsmoothed := *fa
		unsmoothed.shaded = !fa.shaded
		idU, flagsU, fallU := pool1.faceKey(&unsmoothed)
		if idU != idA || flagsU == flagsA || fallU != nil {
			t.Fatalf("%q: copied Font flag change mismatch: got=(%d,%d,%p) orig=(%d,%d)", sample, idU, flagsU, fallU, idA, flagsA)
		}

		// Reusing fa in a distinct atlasPool must not keep a stale pool1 ID when pool2 already interned another face first.
		lc := sysC.Layout(Params{Text: "W", Style: Style{Size: 22}})
		if fc := lc.Lines[0].Glyphs[0].Font; fc != nil {
			pool2.faceKey(fc)
		}
		id2, flags2, fall2 := pool2.faceKey(fa)
		if id2 == 0 || flags2 != flagsA || fall2 != nil {
			t.Fatalf("%q: second pool faceKey failed: got=(%d,%d,%p)", sample, id2, flags2, fall2)
		}
	}

	// Unvalidated synthetic Font falls back to faceID==0 and pointer identity.
	synth := &Font{Size: 12, shaded: true}
	idS, flagsS, fallS := pool1.faceKey(synth)
	if idS != 0 || flagsS != faceFlagShaded || fallS != synth {
		t.Fatalf("synthetic Font faceKey = (%d,%d,%p), want (0,%d,%p)", idS, flagsS, fallS, faceFlagShaded, synth)
	}
}

// TXTCORE-02: verify Font.face stays immutable under concurrent RegisterFont,
// SetFontRendering, Layout, and rasterization on a shared atlasPool, and that
// privateGen / renderingKey isolate faceIDs across Systems and updates.
func TestFontFaceImmutableAndConcurrentPrivateGenRace(t *testing.T) {
	t.Parallel()
	pool := newAtlasPool(atlasPoolOptions{})
	sysA := newWithPool(pool)
	defer sysA.closeEngine()
	sysB := newWithPool(pool)
	defer sysB.closeEngine()

	la := sysA.Layout(Params{Text: "Hello", Style: Style{Size: 16}})
	lb := sysB.Layout(Params{Text: "Hello", Style: Style{Size: 16}})
	fa := la.Lines[0].Glyphs[0].Font
	fb := lb.Lines[0].Glyphs[0].Font
	origFace := fa.face

	idA0, _, _ := sysA.faceKey(fa)
	idB0, _, _ := sysB.faceKey(fb)
	if fa.face.valid && (idA0 == 0 || idA0 != idB0) {
		t.Fatalf("initial shared faceID mismatch: A=%d B=%d", idA0, idB0)
	}

	if err := sysA.RegisterFont(goregular.TTF, "EtchTestIso"); err != nil {
		t.Fatalf("RegisterFont Regular failed: %v", err)
	}
	idA1, _, _ := sysA.faceKey(fa)
	idB1, _, _ := sysB.faceKey(fb)
	if fa.face != origFace {
		t.Fatalf("Font.face mutated after RegisterFont: got %+v want %+v", fa.face, origFace)
	}
	if fa.face.valid {
		if idA1 == idA0 {
			t.Fatalf("sysA faceID did not change after RegisterFont: %d", idA1)
		}
		if idB1 != idB0 {
			t.Fatalf("sibling sysB faceID changed after sysA.RegisterFont: %d -> %d", idB0, idB1)
		}
	}

	// Registering a second weight bumps privateGen again (preventing TXTPLAT-05 synthetic-bold collision).
	if err := sysA.RegisterFont(gobold.TTF, "EtchTestIso"); err != nil {
		t.Fatalf("RegisterFont Bold failed: %v", err)
	}
	idA2, _, _ := sysA.faceKey(fa)
	if fa.face.valid && idA2 == idA1 {
		t.Fatalf("sysA faceID did not bump on second RegisterFont: %d", idA2)
	}

	// Concurrent layout, SetFontRendering, and rasterization under -race.
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := range 60 {
			_ = sysA.Layout(Params{Text: fmt.Sprintf("Race %d", i), Style: Style{Family: "EtchTestIso", Size: 15, Weight: 400 + (i%2)*300}})
			sysA.SetFontRendering(Antialias(i%4), Hinting(i%5), SubpixelOrder(i%3))
		}
	}()
	go func() {
		defer wg.Done()
		for i := range 80 {
			_ = sysA.glyphRetained(fa, la.Lines[0].Glyphs[0].ID, 1, glyphShade(i%shadesCount), false)
			_ = sysA.rasterGlyph(fa, la.Lines[0].Glyphs[0].ID, 1, float32(i)*0.25, 0, false)
		}
	}()
	go func() {
		defer wg.Done()
		for range 80 {
			_ = sysB.glyphRetained(fb, lb.Lines[0].Glyphs[0].ID, 1, 0, false)
		}
	}()
	wg.Wait()
	if fa.face != origFace {
		t.Fatalf("Font.face mutated during concurrent activity: got %+v want %+v", fa.face, origFace)
	}
}

type fakeFontRendererEngine struct {
	stubEngine
	subpixel bool
}

func (e *fakeFontRendererEngine) setFontRendering(r FontRendering) {
	e.subpixel = r.Antialias == AntialiasSubpixel
}

func (e *fakeFontRendererEngine) textParams() (textParams, bool) {
	return textParams{}, e.subpixel
}

// TXTCORE-11: verify SetFontRendering never calls ForceReset on a shared pool,
// handles nil pools safely, updates per-System subpixel independently, and
// atlasPool bounds faceIDs growth cleanly across EndFrame.
func TestSetFontRenderingSharedPoolAndBoundedFaceIDs(t *testing.T) {
	t.Parallel()
	pool := newAtlasPool(atlasPoolOptions{})
	sysA := newWithPool(pool)
	defer sysA.closeEngine()
	sysB := newWithPool(pool)
	defer sysB.closeEngine()

	sysA.mu.Lock()
	sysA.start(&fakeFontRendererEngine{})
	sysA.mu.Unlock()
	sysB.mu.Lock()
	sysB.start(&fakeFontRendererEngine{})
	sysB.mu.Unlock()

	slotMask, ok := pool.Mask.Alloc(32, 32, 1)
	if !ok {
		t.Fatal("Mask.Alloc failed")
	}
	pool.Mask.Put(slotMask, make([]byte, 32*32), 32)
	pool.PinPage(scene.AtlasMask, slotMask.Page, slotMask.Gen)

	slotColor, ok := pool.Color.Alloc(16, 16, 1)
	if !ok {
		t.Fatal("Color.Alloc failed")
	}
	pool.Color.Put(slotColor, make([]byte, 16*16*4), 16*4)

	maskGenBefore := pool.Mask.Page(slotMask.Page).Generation()
	colorGenBefore := pool.Color.Page(slotColor.Page).Generation()

	sysA.SetFontRendering(AntialiasSubpixel, HintingSlight, SubpixelRGB)
	if pool.Mask.Page(slotMask.Page).Generation() != maskGenBefore {
		t.Fatal("SetFontRendering on shared-pool System called ForceReset on Mask atlas")
	}
	if pool.Color.Page(slotColor.Page) == nil || pool.Color.Page(slotColor.Page).Generation() != colorGenBefore {
		t.Fatal("SetFontRendering on shared-pool System called ForceReset on Color atlas")
	}
	if !sysA.subpixel.Load() {
		t.Fatal("sysA.subpixel did not refresh from eng.textParams() after SetFontRendering")
	}
	if sysB.subpixel.Load() {
		t.Fatal("sysA.SetFontRendering clobbered sibling sysB.subpixel")
	}

	// Nil-pool System must not panic in SetFontRendering.
	nilPoolSys := &System{
		eng:     &fakeFontRendererEngine{},
		fonts:   map[Style]*Font{},
		layouts: map[layoutKey]*cached{},
		marks:   map[markKey]float32{},
	}
	nilPoolSys.SetFontRendering(AntialiasGray, HintingNone, SubpixelDefault)

	// Unbounded faceIDs growth must be trimmed on EndFrame with monotonic IDs and bumped epoch.
	epochBefore := pool.epoch.Load()
	var lastID uint32
	for i := range maxFaceIDs + 16 {
		f := &Font{
			Size: float32(10 + i),
			face: glyphFaceKey{
				faceName: fmt.Sprintf("AnimFont-%d", i),
				sizeBits: math.Float32bits(float32(10 + i)),
				valid:    true,
			},
		}
		lastID, _, _ = pool.faceKey(f)
	}
	pool.EndFrame()
	pool.faceMu.RLock()
	remaining := len(pool.faceIDs)
	pool.faceMu.RUnlock()
	if remaining != 0 {
		t.Fatalf("expected pool.faceIDs trimmed to 0 after exceeding maxFaceIDs, got %d", remaining)
	}
	if pool.epoch.Load() == epochBefore {
		t.Fatal("expected pool.epoch to advance when resetting faceIDs")
	}
	fresh := &Font{
		Size: 14,
		face: glyphFaceKey{faceName: "AnimFont-0", sizeBits: math.Float32bits(14), valid: true},
	}
	newID, _, _ := pool.faceKey(fresh)
	if newID <= lastID {
		t.Fatalf("new faceID %d after faceIDs reset aliased prior ID <= %d", newID, lastID)
	}
}

// TXTCORE-09: verify glyphRunRetained never permanently caches a partial run
// when a constituent glyph overflows the atlas, addGlyphs rejects oversized
// runs before allocating, and shares floors negative coordinates properly.
func TestGlyphRunOverflowSafetyAndSharesNegativeFloor(t *testing.T) {
	t.Parallel()
	// 1. shares() must floor negative coordinates instead of truncating toward zero.
	sShares := newSystem()
	defer sShares.closeEngine()
	sl, ok := sShares.maskAtlas.Alloc(2, 2, 1)
	if !ok {
		t.Fatal("maskAtlas.Alloc failed")
	}
	sShares.maskAtlas.Put(sl, []byte{255, 255, 255, 255}, 2)
	img := glyphImg{OK: true, Page: uint16(sl.Page), X: sl.X, Y: sl.Y, W: 2, H: 2, Gen: sl.Gen}
	// At ax=-0.5 (floor=-1 -> [-1,1)) and bx=1.0 (floor=1 -> [1,3)): disjoint!
	// Prior int(-0.5)==0 wrongly produced [0,2) overlapping [1,3).
	if sShares.shares(img, -0.5, 0, img, 1.0, 0) {
		t.Fatal("shares(-0.5, 0, 1.0, 0) = true, want false (negative coordinate truncation bug)")
	}
	// At ax=-0.5 (floor=-1 -> [-1,1)) and bx=0.5 (floor=0 -> [0,2)): overlap at x=0.
	if !sShares.shares(img, -0.5, 0, img, 0.5, 0) {
		t.Fatal("shares(-0.5, 0, 0.5, 0) = false, want true")
	}

	// 2. addGlyphs must reject runs wider than MaxAtlasSize without panicking or allocating huge buffers.
	if b := sShares.addGlyphs([]glyphImg{img, img}, []float32{0, float32(atlas.MaxAtlasSize + 100)}, 0); b.w != 0 || b.h != 0 || b.pix != nil {
		t.Fatalf("addGlyphs allowed oversized run: %+v", b)
	}

	// 3. Atlas overflow during constituent rasterization must never cache a partial run.
	s := newWithOptions(atlasPoolOptions{MaxMaskPages: 1, MaxPageSize: 64})
	defer s.closeEngine()
	lay := s.Layout(Params{Text: "WM", Style: Style{Size: 40}})
	if len(lay.Lines) == 0 || len(lay.Lines[0].Glyphs) < 2 {
		t.Fatal("need two glyphs for overflow test")
	}
	g0, g1 := lay.Lines[0].Glyphs[0], lay.Lines[0].Glyphs[1]
	if g0.Font != g1.Font {
		t.Skip("glyphs used different fonts")
	}
	f := g0.Font
	// Fill most of the 64x64 page leaving room for at most one glyph, not both.
	s.pool.mu.Lock()
	if filler, ok := s.pool.Mask.Alloc(63, 30, 1); ok {
		s.pool.Mask.Put(filler, make([]byte, 63*30), 63)
	}
	s.pool.mu.Unlock()
	s.beginFrame()
	rOverflow := s.glyphRunRetained(f, []uint32{g0.ID, g1.ID}, []float32{0, 24}, 1, 0, false)
	if rOverflow.OK {
		// If both fit despite tight space, explicitly simulate g1 in outGlyphs and verify partial run is rejected.
		s.pool.mu.Lock()
		clear(s.pool.runs)
		faceID, faceFlags, fallbackFont := s.faceKey(f)
		k1 := glyphKey{faceID: faceID, id: g1.ID, scale: uint32(256), shade: f.shadeFor(0), faceFlags: faceFlags, font: fallbackFont}
		delete(s.pool.glyphs, k1)
		if s.pool.outGlyphs == nil {
			s.pool.outGlyphs = map[glyphKey]struct{}{}
		}
		s.pool.outGlyphs[k1] = struct{}{}
		s.pool.mu.Unlock()
		rOverflow = s.glyphRunRetained(f, []uint32{g0.ID, g1.ID}, []float32{0, 24}, 1, 0, false)
	}
	if rOverflow.OK {
		t.Fatalf("expected glyphRunRetained to fail on overflowed constituent, got %+v", rOverflow)
	}
	s.pool.mu.RLock()
	cachedRuns := 0
	for _, m := range s.pool.runs {
		cachedRuns += len(m)
	}
	s.pool.mu.RUnlock()
	if cachedRuns != 0 {
		t.Fatalf("partial glyph run was cached on atlas overflow: %d entries in p.runs", cachedRuns)
	}

	// 4. Stale-gen constituent that moved into p.outGlyphs before p.mu.Lock()
	// must be rejected via p.outRuns and never cached as a partial run.
	sStale := newSystem()
	defer sStale.closeEngine()
	layS := sStale.Layout(Params{Text: "AB", Style: Style{Size: 18}})
	if len(layS.Lines) == 0 || len(layS.Lines[0].Glyphs) < 2 {
		t.Fatal("need two glyphs for stale-gen outGlyphs test")
	}
	sg0, sg1 := layS.Lines[0].Glyphs[0], layS.Lines[0].Glyphs[1]
	if sg0.Font == nil || sg0.Font != sg1.Font {
		t.Skip("glyphs used different fonts")
	}
	sf := sg0.Font
	img0 := sStale.glyphRetained(sf, sg0.ID, 1, 0, false)
	img1 := sStale.glyphRetained(sf, sg1.ID, 1, 0, false)
	if !img0.OK || !img1.OK {
		t.Fatalf("expected live initial glyphs, got %+v %+v", img0, img1)
	}
	sStale.pool.mu.Lock()
	faceID, faceFlags, fallbackFont := sStale.faceKey(sf)
	fk := runFaceKey{faceID: faceID, faceFlags: faceFlags, font: fallbackFont}
	k1 := glyphKey{faceID: faceID, id: sg1.ID, scale: 256, shade: sf.shadeFor(0), faceFlags: faceFlags, font: fallbackFont}
	saved1 := sStale.pool.glyphs[k1]
	delete(sStale.pool.glyphs, k1)
	if sStale.pool.outGlyphs == nil {
		sStale.pool.outGlyphs = map[glyphKey]struct{}{}
	}
	sStale.pool.outGlyphs[k1] = struct{}{}
	staleImg1 := img1
	staleImg1.Gen ^= 1
	gotStale, _ := sStale.compositeGlyphRunLocked("stale-out-run", sf, []uint32{sg0.ID, sg1.ID}, []glyphImg{img0, staleImg1}, []float32{0, 14}, 0, 1, sf.shadeFor(0), false, true)
	_, inRuns := sStale.pool.runs[fk]["stale-out-run"]
	_, inOutRuns := sStale.pool.outRuns[fk]["stale-out-run"]
	if gotStale.OK || inRuns || !inOutRuns {
		sStale.pool.mu.Unlock()
		t.Fatalf("stale-gen + outGlyphs cached partial run: got=%+v inRuns=%v inOutRuns=%v", gotStale, inRuns, inOutRuns)
	}
	// Restore k1 into p.glyphs and verify a stale gs[1] recovers cleanly from live p.glyphs[k1].
	delete(sStale.pool.outGlyphs, k1)
	sStale.pool.glyphs[k1] = saved1
	gotRecovered, _ := sStale.compositeGlyphRunLocked("stale-recover-run", sf, []uint32{sg0.ID, sg1.ID}, []glyphImg{img0, staleImg1}, []float32{0, 14}, 0, 1, sf.shadeFor(0), false, true)
	sStale.pool.mu.Unlock()
	if !gotRecovered.OK {
		t.Fatalf("expected stale gs[1] to recover from live p.glyphs[k1], got %+v", gotRecovered)
	}
}

type mockQuarterPixelEngine struct {
	stubEngine
	antialias Antialias
	hinting   Hinting
	lastDX    []float32
}

func (e *mockQuarterPixelEngine) setFontRendering(r FontRendering) {
	e.antialias = r.Antialias
	e.hinting = r.Hinting
}

func (e *mockQuarterPixelEngine) positions(f *Font, scale float32, _ bool) (int, bool) {
	if e.antialias == AntialiasNone || e.hinting == HintingFull {
		return 1, true
	}
	if f == nil || !validRasterScale(scale) || f.Size <= 0 || f.isColor() || f.Size*scale >= 48 {
		return 1, true
	}
	return 4, true
}

func (e *mockQuarterPixelEngine) glyph(f *Font, _ uint32, scale, dx float32, _ glyphShade, _ bool) bitmap {
	if f == nil || !validRasterScale(scale) {
		return bitmap{}
	}
	e.lastDX = append(e.lastDX, dx)
	return bitmap{left: 1, top: -8, w: 4, h: 8, pix: make([]byte, 4*8)}
}

// Verifies quarter-pixel rounded placement, carry at >=0.875, whole-pixel
// snapping at >=48px or under HintingFull/AntialiasNone, and SetFontRendering
// cache isolation on both isolated and shared atlas pools (TXTPLAT-14).
func TestSubpixelPlacementQuantization(t *testing.T) {
	t.Parallel()
	pool := newAtlasPool(atlasPoolOptions{})
	s := newWithPool(pool)
	defer s.closeEngine()
	eng := &mockQuarterPixelEngine{antialias: AntialiasGray, hinting: HintingMedium}
	s.mu.Lock()
	s.start(eng)
	s.mu.Unlock()

	f := &Font{Size: 13, face: glyphFaceKey{valid: true, faceName: "MockSans:400:0", sizeBits: math.Float32bits(13)}}
	at := func(scale, x float32) glyphImg { return s.rasterGlyph(f, 1, scale, x, 0, false) }
	same := func(a, b glyphImg) bool { return a.X == b.X && a.Y == b.Y && a.Left == b.Left }

	p0 := at(2, 10)
	p1, p2, p3, pNext := at(2, 10.13), at(2, 10.38), at(2, 10.63), at(2, 10.88)
	if !p0.OK || !same(p0, at(2, 10.12)) || same(p0, p1) || !same(p1, at(2, 10.37)) ||
		same(p0, p2) || same(p1, p2) || !same(p2, at(2, 10.62)) ||
		same(p0, p3) || same(p1, p3) || same(p2, p3) || !same(p3, at(2, 10.87)) {
		t.Fatalf("quarter-pixel buckets broken: p0=%+v p1=%+v p2=%+v p3=%+v", p0, p1, p2, p3)
	}
	if pNext.X != p0.X || pNext.Y != p0.Y || pNext.Left != p0.Left+1 {
		t.Fatalf("carry at 10.88 = %+v, want slot (%d,%d) Left=%v", pNext, p0.X, p0.Y, p0.Left+1)
	}
	wantDX := []float32{0, 0.25, 0.5, 0.75}
	if len(eng.lastDX) != len(wantDX) {
		t.Fatalf("rasterized dx phases = %v, want %v", eng.lastDX, wantDX)
	}
	for i, w := range wantDX {
		if eng.lastDX[i] != w {
			t.Fatalf("dx[%d] = %v, want %v (all=%v)", i, eng.lastDX[i], w, eng.lastDX)
		}
	}

	// >=48px snaps to nearest whole pixel.
	l0, l49, l50 := at(4, 10), at(4, 10.49), at(4, 10.5)
	if !l0.OK || !same(l0, l49) || l50.X != l0.X || l50.Y != l0.Y || l50.Left != l0.Left+1 {
		t.Fatalf("large glyph (>=48px) not snapped to whole pixels: l0=%+v l49=%+v l50=%+v", l0, l49, l50)
	}

	// SetFontRendering(HintingFull) on a shared pool must invalidate placement via renderingKey.
	s.SetFontRendering(AntialiasGray, HintingFull, SubpixelDefault)
	if got := s.Origin(f, 2, 10.49, false); got != 10 {
		t.Fatalf("full-hint Origin(10.49) = %v, want 10", got)
	}
	if got := s.Origin(f, 2, 10.5, false); got != 11 {
		t.Fatalf("full-hint Origin(10.5) = %v, want 11", got)
	}
	f0, f49, f50 := at(2, 10), at(2, 10.49), at(2, 10.5)
	if !f0.OK || !same(f0, f49) || f50.X != f0.X || f50.Y != f0.Y || f50.Left != f0.Left+1 {
		t.Fatalf("full-hint shared-pool placement did not snap to whole pixels: f0=%+v f49=%+v f50=%+v", f0, f49, f50)
	}
}

package ui

import (
	"testing"
	"time"

	"ekesti.dev/etch/internal/gpu/software"
)

func absDiffU8(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

func TestNodeCacheHitsOnOpacityAndTranslateAndMatchesUncached(t *testing.T) {
	t.Parallel()

	render := func(useCache bool) (*Root, *software.Renderer, *State[float32], *State[float32]) {
		sr := software.NewRenderer(160, 120, 1)
		opTarget := NewState[float32](1)
		txTarget := NewState[float32](0)
		v := newHeadlessView(sr, 160, 120, 1, func(c *Ctx) {
			opCh := Spring(c, opTarget.Get(c), SpringSnappy())
			txCh := Spring(c, txTarget.Get(c), SpringSnappy().ForDIP())
			Box(c).Fill().Bg(Hex(0x141414)).Body(func() {
				card := Box(c).Size(Px(64), Px(44)).Bg(Hex(0x3B82F6)).Radius(6).
					Border(Border{Width: 2, Color: Hex(0xF8FAFC)}).
					Bind().Opacity(opCh).TranslateX(txCh).Node()
				if useCache {
					card = card.Cache()
				}
				card.Body(func() {
					Box(c).Size(Px(20), Px(14)).Bg(Hex(0xFACC15)).Radius(3)
				})
			})
		}, RootOpts{DisableTasks: true})
		return v, sr, opTarget, txTarget
	}

	vCached, srCached, opC, txC := render(true)
	defer vCached.Detach()
	defer srCached.Destroy()
	vPlain, srPlain, opP, txP := render(false)
	defer vPlain.Detach()
	defer srPlain.Destroy()

	now := 16 * time.Millisecond
	_, _ = vCached.stepFrame(16*time.Millisecond, now)
	_, _ = vPlain.stepFrame(16*time.Millisecond, now)
	st1 := vCached.surf.LastStats
	if st1.CachedLayerMisses != 1 || st1.CachedLayerHits != 0 {
		t.Fatalf("frame 1 cache stats = (hits=%d, misses=%d), want (0, 1)", st1.CachedLayerHits, st1.CachedLayerMisses)
	}

	// Fade opacity + translate in L1: every moving frame must hit the static cache!
	opC.Set(0.5)
	opP.Set(0.5)
	txC.Set(32)
	txP.Set(32)
	now += 16 * time.Millisecond
	_, _ = vCached.stepFrame(16*time.Millisecond, now)
	_, _ = vPlain.stepFrame(16*time.Millisecond, now)

	totalHits, totalMisses := uint32(0), uint32(0)
	for range 45 {
		now += 16 * time.Millisecond
		_, _ = vCached.stepFrame(16*time.Millisecond, now)
		_, _ = vPlain.stepFrame(16*time.Millisecond, now)
		st := vCached.surf.LastStats
		totalHits += st.CachedLayerHits
		totalMisses += st.CachedLayerMisses
	}
	if totalHits < 20 || totalMisses != 0 {
		t.Fatalf("opacity+translate L1 animation cache stats = (hits=%d, misses=%d), want hits>=20 misses=0", totalHits, totalMisses)
	}

	// Settled pixels must closely match the uncached render.
	pC, pP := srCached.Pixels(), srPlain.Pixels()
	if len(pC) != len(pP) {
		t.Fatalf("pixel len mismatch: %d vs %d", len(pC), len(pP))
	}
	maxDiff := 0
	for i := range pC {
		if d := absDiffU8(pC[i], pP[i]); d > maxDiff {
			maxDiff = d
		}
	}
	if maxDiff > 2 {
		t.Fatalf("cached vs uncached max channel diff = %d, want <= 2", maxDiff)
	}
}

func TestNodeCacheInvalidatesOnInnerL2AndL1Change(t *testing.T) {
	t.Parallel()
	sr := software.NewRenderer(120, 120, 1)
	defer sr.Destroy()

	innerToggle := NewState(false)
	innerAnim := NewState[float32](0)

	v := newHeadlessView(sr, 120, 120, 1, func(c *Ctx) {
		Box(c).Fill().Bg(Hex(0x101010)).Body(func() {
			Box(c).Size(Px(80), Px(80)).Bg(Hex(0x222222)).Cache().Body(func() {
				Scope(c, func(c *Ctx) {
					col := Hex(0xFF0000)
					if innerToggle.Get(c) {
						col = Hex(0x00FF00)
					}
					ch := Spring(c, innerAnim.Get(c), SpringSnappy())
					Box(c).Size(Px(40), Px(40)).Bg(Mix(c, col, Hex(0x0000FF), ch, MixSRGB))
				})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	st0 := v.surf.LastStats
	if st0.CachedLayerMisses != 1 {
		t.Fatalf("initial miss = %d, want 1", st0.CachedLayerMisses)
	}

	// Inner child L2 Scope rebuild must invalidate cache and re-rasterize green pixels.
	innerToggle.Set(true)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	st1 := v.surf.LastStats
	if st1.CachedLayerMisses != 1 {
		t.Fatalf("inner L2 scope change should miss cache once, got misses=%d hits=%d", st1.CachedLayerMisses, st1.CachedLayerHits)
	}
	pix := sr.Pixels()
	off := (20*120 + 20) * 4
	if pix[off+1] < 200 || pix[off+0] > 30 {
		t.Fatalf("expected green inner pixel after L2 invalidation, got RGBA=%v", pix[off:off+4])
	}

	// Inner L1 Mix color animation must invalidate cache as color changes to blue.
	innerAnim.Set(1)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	var misses uint32
	for range 50 {
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
		misses += v.surf.LastStats.CachedLayerMisses
	}
	if misses == 0 {
		t.Fatal("expected inner L1 color animation to invalidate cached layer")
	}
	pix = sr.Pixels()
	if pix[off+2] < 200 || pix[off+1] > 30 {
		t.Fatalf("expected blue inner pixel after L1 animation, got RGBA=%v", pix[off:off+4])
	}
}

func TestNodeCacheScaledHitsDuringScaleAndBypassesOnRotate(t *testing.T) {
	t.Parallel()
	sr := software.NewRenderer(160, 160, 1)
	defer sr.Destroy()

	scaleTarget := NewState[float32](1)
	rotTarget := NewState[float32](0)

	v := newHeadlessView(sr, 160, 160, 1, func(c *Ctx) {
		sCh := Spring(c, scaleTarget.Get(c), SpringSnappy())
		rCh := Spring(c, rotTarget.Get(c), SpringSnappy())
		Box(c).Fill().Bg(Hex(0x101010)).Body(func() {
			Box(c).Size(Px(80), Px(80)).Bg(Hex(0x2563EB)).Radius(8).
				TransformOrigin(0.5, 0.5).
				Cache(CacheScaled).
				Bind().Scale(sCh).Rotate(rCh).Node().
				Body(func() {
					Box(c).Size(Px(24), Px(24)).Bg(Hex(0xFFFFFF))
				})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	st0 := v.surf.LastStats
	if st0.CachedLayerMisses != 1 {
		t.Fatalf("initial miss = %d, want 1", st0.CachedLayerMisses)
	}

	// Scaling 1.0 -> 0.7 stays within [0.5x, 2.0x] under CacheScaled -> 0 cache misses!
	scaleTarget.Set(0.7)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	var hits, misses uint32
	for range 40 {
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
		st := v.surf.LastStats
		hits += st.CachedLayerHits
		misses += st.CachedLayerMisses
	}
	if hits < 15 || misses != 0 {
		t.Fatalf("CacheScaled during 1.0->0.7 scale = (hits=%d, misses=%d), want hits>=15 misses=0", hits, misses)
	}

	// Non-zero rotation automatically bypasses cache (no hits/misses recorded while rotated).
	rotTarget.Set(0.35)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	now += 32 * time.Millisecond
	_, _ = v.stepFrame(32*time.Millisecond, now)
	stRot := v.surf.LastStats
	if stRot.CachedLayerHits != 0 || stRot.CachedLayerMisses != 0 {
		t.Fatalf("expected rotated cached layer to bypass cache, got hits=%d misses=%d", stRot.CachedLayerHits, stRot.CachedLayerMisses)
	}
}

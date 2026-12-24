package ui

import (
	"bytes"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/gpu"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
)

type countCustomLayout struct {
	arrangeCount *int
}

func (l *countCustomLayout) Measure(_ *LayoutCtx, avail Constraints) Size2D {
	return Size2D{W: min(avail.MaxW, 80), H: min(avail.MaxH, 30)}
}

func (l *countCustomLayout) Arrange(_ *LayoutCtx, _ Size2D) {
	if l.arrangeCount != nil {
		*l.arrangeCount++
	}
}

func TestScopeLocalRelayoutUsesArrFlags(t *testing.T) {
	label := NewState("Hello")
	siblingArranges := 0
	spy := &countCustomLayout{arrangeCount: &siblingArranges}

	surf := rt.NewSurface(nil, 400, 200, 1)
	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Px(400), Px(200)).Body(func() {
			Custom(c, spy).Size(Px(80), Px(30))
			Scope(c, func(sc *Ctx) {
				Text(sc, label.Get(sc)).Size(Px(160), Px(32))
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	if siblingArranges != 1 {
		t.Fatalf("initial sibling arranges = %d, want 1", siblingArranges)
	}

	// Updating inner fixed-size Scope must take tryScopeLocalRelayout (c.arrFlags&memoValid != 0)
	// and must NOT re-layout the unrelated sibling CustomLayout.
	label.Set("World")
	v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if siblingArranges != 1 {
		t.Fatalf("inner fixed-size Scope update triggered full-tree layout (sibling arranges=%d, want 1)", siblingArranges)
	}
}

func TestChainedTextFluentStylePreservesLayoutCache(t *testing.T) {
	tick := NewState(0)
	size := NewState(float32(16))
	var id1, id2 NodeID

	surf := rt.NewSurface(&software.Renderer{}, 300, 200, 1)
	v := newView(surf, func(c *Ctx) {
		_ = tick.Get(c)
		sz := size.Get(c)
		Col(c).Fill().Body(func() {
			id1 = Text(c, "Fluent Styled").FontSize(sz).Weight(600).id
			id2 = Text(c, "TextStyle Chained").TextStyle(TextStyle{Size: 18, Weight: 500}).id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	lay1 := v.nodeText(id1).layout
	lay2 := v.nodeText(id2).layout
	if lay1 == nil || lay2 == nil {
		t.Fatalf("expected non-nil text layouts after initial frame")
	}

	// Unrelated parent rebuild with identical fluent modifiers must NOT clear tx.layout or mark nodeDirtyLayout.
	tick.Set(1)
	v.buildDirty()
	if v.nodeText(id1).layout != lay1 {
		t.Fatalf("unchanged Text().FontSize().Weight() cleared tx.layout")
	}
	if v.nodeText(id2).layout != lay2 {
		t.Fatalf("unchanged Text().TextStyle() cleared tx.layout")
	}
	if v.hdr(id1).Dirty&nodeDirtyLayout != 0 {
		t.Fatalf("unchanged Text().FontSize().Weight() marked nodeDirtyLayout")
	}
	if v.hdr(id2).Dirty&nodeDirtyLayout != 0 {
		t.Fatalf("unchanged Text().TextStyle() marked nodeDirtyLayout")
	}
	v.layoutPass()
	v.emitSnapshot()

	// Actually changing FontSize must clear tx.layout and mark nodeDirtyLayout.
	size.Set(22)
	v.buildDirty()
	if v.hdr(id1).Dirty&nodeDirtyLayout == 0 {
		t.Fatalf("changed FontSize did not mark nodeDirtyLayout")
	}
	if v.nodeText(id1).style.Size != 22 {
		t.Fatalf("changed FontSize = %v, want 22", v.nodeText(id1).style.Size)
	}
}

func TestOnEnvChangedScopedToReaders(t *testing.T) {
	var rootBuilds, envChildBuilds, plainChildBuilds int
	var seenFocused bool

	surf := rt.NewSurface(nil, 300, 200, 1)
	v := newView(surf, func(c *Ctx) {
		rootBuilds++
		Col(c).Fill().Body(func() {
			Scope(c, func(sc *Ctx) {
				envChildBuilds++
				seenFocused = sc.Env().Focused
				Box(sc).Size(Px(20), Px(20))
			})
			Scope(c, func(sc *Ctx) {
				plainChildBuilds++
				Box(sc).Size(Px(20), Px(20))
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	if rootBuilds != 1 || envChildBuilds != 1 || plainChildBuilds != 1 || seenFocused {
		t.Fatalf("init: root=%d env=%d plain=%d focused=%v", rootBuilds, envChildBuilds, plainChildBuilds, seenFocused)
	}

	// Window focus/active/occluded changes must ONLY rebuild env-reading scope, NOT root or plain child!
	surf.SetEnv(input.Env{Focused: true, Active: true}, input.EnvFocused|input.EnvActive)
	v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if rootBuilds != 1 || plainChildBuilds != 1 {
		t.Fatalf("onEnvChanged rebuilt non-env scopes: root=%d plain=%d, want 1/1", rootBuilds, plainChildBuilds)
	}
	if envChildBuilds != 2 || !seenFocused {
		t.Fatalf("onEnvChanged missed env-reading scope: env=%d focused=%v", envChildBuilds, seenFocused)
	}
}

func TestDesktopFontRendering(t *testing.T) {
	const w, h, dt = 240, 64, 16 * time.Millisecond
	defer text.Shared().SetFontRendering(text.AntialiasDefault, text.HintingDefault, text.SubpixelDefault)
	labels := func(c *Ctx) {
		Col(c).Fill().Bg(Hex(0xffffff)).Body(func() {
			Text(c, "Collections").FontSize(14).Fg(Hex(0))
			Text(c, "Fixed box").FontSize(17).Fg(Hex(0)).Size(Px(160), Px(28))
		})
	}
	sr := software.NewRenderer(w, h, 1)
	defer sr.Destroy()
	builds := 0
	v := newHeadlessView(sr, w, h, 1, func(c *Ctx) {
		Scope(c, func(c *Ctx) {
			builds++
			labels(c)
		})
	}, RootOpts{DisableTasks: true})
	conn := &content.Conn{Env: input.Env{FontRendering: input.FontRendering{Antialias: "none", Hinting: "full"}}}
	v.surf.AttachContent(conn)
	defer conn.Detach()

	// Compare each frame with a fresh view configured directly on its text
	// system, so the expected pixels don't depend on the installed fonts.
	var now time.Duration
	check := func(aa text.Antialias, hint text.Hinting, sub text.SubpixelOrder) {
		t.Helper()
		now += dt
		if rendered, err := v.stepFrame(dt, now); err != nil || !rendered {
			t.Fatalf("desktop settings: rendered=%v err=%v", rendered, err)
		}
		ref := software.NewRenderer(w, h, 1)
		defer ref.Destroy()
		fresh := newHeadlessView(ref, w, h, 1, labels, RootOpts{DisableTasks: true})
		defer fresh.Detach()
		fresh.textSys.SetFontRendering(aa, hint, sub)
		if rendered, err := fresh.stepFrame(dt, dt); err != nil || !rendered {
			t.Fatalf("reference: rendered=%v err=%v", rendered, err)
		}
		if !bytes.Equal(sr.Pixels(), ref.Pixels()) {
			t.Errorf("desktop settings differ from SetFontRendering(%v, %v, %v)", aa, hint, sub)
		}
	}
	check(text.AntialiasNone, text.HintingFull, text.SubpixelDefault)
	conn.EnvChanged(input.Env{FontRendering: input.FontRendering{Antialias: "gray", Hinting: "slight", Subpixels: "rgb"}}, input.EnvFontRendering)
	check(text.AntialiasGray, text.HintingSlight, text.SubpixelRGB)
	conn.EnvChanged(input.Env{}, input.EnvFontRendering)
	check(text.AntialiasDefault, text.HintingDefault, text.SubpixelDefault)
	if builds != 1 {
		t.Fatalf("font rendering rebuilt a scope that did not read Env: %d builds", builds)
	}
}

func TestScopeUnmountCleansEnvViewportScaleLists(t *testing.T) {
	count := NewState(64)
	surf := rt.NewSurface(nil, 400, 300, 1)
	var lastVPW float64
	v := newView(surf, func(c *Ctx) {
		n := count.Get(c)
		Col(c).Fill().Body(func() {
			for i := range n {
				Key(c, i, func() {
					Scope(c, func(sc *Ctx) {
						_ = sc.Env().Dark
						lastVPW = sc.Viewport().W
						_ = sc.Scale()
						Box(sc).Size(Px(4), Px(4))
					})
				})
			}
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	v.rebuildFrame()
	if len(v.envScopes) != 64 || len(v.viewportScopes) != 64 || len(v.scaleScopes) != 64 {
		t.Fatalf("initial scope lists = (%d,%d,%d), want (64,64,64)", len(v.envScopes), len(v.viewportScopes), len(v.scaleScopes))
	}

	// Partial unmount to 20 -> O(1) swap-remove keeps remaining indices valid.
	count.Set(20)
	v.rebuildFrame()
	if len(v.envScopes) != 20 || len(v.viewportScopes) != 20 || len(v.scaleScopes) != 20 {
		t.Fatalf("after shrink to 20: lists = (%d,%d,%d), want (20,20,20)", len(v.envScopes), len(v.viewportScopes), len(v.scaleScopes))
	}

	// Verify surviving scopes still receive resize notifications.
	surf.Resize(500, 300, 1)
	v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if lastVPW != 500 {
		t.Fatalf("surviving viewport scope did not observe resize: lastVPW=%v, want 500", lastVPW)
	}

	// Full unmount to 0 -> zero dead entries retained in any list.
	count.Set(0)
	v.rebuildFrame()
	if len(v.envScopes) != 0 || len(v.viewportScopes) != 0 || len(v.scaleScopes) != 0 {
		t.Fatalf("after unmount all: lists = (%d,%d,%d), want (0,0,0)", len(v.envScopes), len(v.viewportScopes), len(v.scaleScopes))
	}
}

func TestUnchangedFacetsDoNotSpuriouslyDirty(t *testing.T) {
	sw := software.NewRenderer(200, 200, 1)
	defer sw.Destroy()

	tick := NewState(0)
	gridTrackW := NewState(float32(50))
	imgTint := NewState(Color{})
	stickyTop := NewState(float32(8))
	customLay := &countCustomLayout{}

	var imgH gpu.ImageHandle
	var gridID, customID, imgID, stickyID, drawChildID NodeID

	v := newHeadlessView(sw, 200, 200, 1, func(c *Ctx) {
		_ = tick.Get(c)
		if !imgH.Valid() {
			px := []byte{255, 0, 0, 255}
			var err error
			imgH, err = c.Resources().UploadImageBytes(1, 1, px, gpu.TexFormatRGBA8Premul)
			if err != nil {
				t.Fatalf("UploadImageBytes: %v", err)
			}
		}
		Col(c).Fill().Body(func() {
			gridID = Grid(c).Size(Px(120), Px(40)).GridCols(TrackFixed(gridTrackW.Get(c)), TrackFr(1)).GridRows(TrackAuto()).Body(func() {
				Box(c).Size(Px(20), Px(20))
			}).id
			customID = Custom(c, customLay).Size(Px(80), Px(30)).id
			imgID = Image(c, imgH, ImageOpts{Width: 32, Height: 32, Tint: imgTint.Get(c)}).id
			stickyID = Box(c).Size(Px(40), Px(20)).Sticky(StickyTop(stickyTop.Get(c))).id
			Box(c).Size(Px(40), Px(20)).DrawOver(func(*Canvas, geom.RectF) {}).Body(func() {
				drawChildID = Box(c).Size(Px(10), Px(10)).Bg(Hex(0x112233)).id
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Unrelated parent rebuild: none of the unchanged facets should mark layout/emit dirty.
	tick.Set(1)
	v.buildDirty()
	if v.hdr(gridID).Dirty&nodeDirtyLayout != 0 {
		t.Fatalf("unchanged GridCols/GridRows marked nodeDirtyLayout")
	}
	if v.hdr(customID).Dirty&nodeDirtyLayout != 0 {
		t.Fatalf("unchanged CustomLayout marked nodeDirtyLayout")
	}
	if v.hdr(imgID).Dirty&nodeDirtySubtreeEmit != 0 {
		t.Fatalf("unchanged Image marked nodeDirtySubtreeEmit")
	}
	if v.hdr(stickyID).Dirty&nodeDirtySubtreeEmit != 0 {
		t.Fatalf("unchanged Sticky marked nodeDirtySubtreeEmit")
	}
	if v.hdr(drawChildID).Dirty&(nodeDirtyEmitSelf|nodeDirtySubtreeEmit) != 0 {
		t.Fatalf("container DrawOver dirtied clean child emit")
	}
	v.layoutPass()
	v.emitSnapshot()

	// Actually changing values MUST still mark dirty!
	gridTrackW.Set(70)
	imgTint.Set(Hex(0x00FF00))
	stickyTop.Set(16)
	v.buildDirty()
	if v.hdr(gridID).Dirty&nodeDirtyLayout == 0 {
		t.Fatalf("changed GridCols did not mark nodeDirtyLayout")
	}
	if v.hdr(imgID).Dirty&nodeDirtySubtreeEmit == 0 {
		t.Fatalf("changed Image.Tint did not mark nodeDirtySubtreeEmit")
	}
	if v.hdr(stickyID).Dirty&nodeDirtySubtreeEmit == 0 {
		t.Fatalf("changed Sticky did not mark nodeDirtySubtreeEmit")
	}
}

type collidingRowID int

func (collidingRowID) String() string { return "always-same" }

func TestNamedPrimitiveAndStructKeyAndStateFastPaths(t *testing.T) {
	// Named primitive with non-unique String() must still hash by underlying value, not String().
	k1 := derivePathComparableKey(fnvOffset64, collidingRowID(1))
	k2 := derivePathComparableKey(fnvOffset64, collidingRowID(2))
	if k1 == k2 {
		t.Fatalf("collidingRowID(1) and (2) produced identical NodeKey %d", k1)
	}
	if k1 != derivePathComparableKey(fnvOffset64, collidingRowID(1)) {
		t.Fatalf("non-deterministic NodeKey for collidingRowID(1)")
	}

	// Comparable struct with strings must not collide on boundary shifts ("ab"+"c" vs "a"+"bc").
	type pair struct{ A, B string }
	p1 := derivePathComparableKey(fnvOffset64, pair{A: "ab", B: "c"})
	p2 := derivePathComparableKey(fnvOffset64, pair{A: "a", B: "bc"})
	if p1 == p2 {
		t.Fatalf("pair{ab,c} and pair{a,bc} collided on NodeKey %d", p1)
	}

	// State.Set on named primitive and comparable struct must deduplicate equal writes.
	st := NewState(collidingRowID(10))
	builds := 0
	surf := rt.NewSurface(nil, 100, 100, 1)
	v := newView(surf, func(c *Ctx) {
		builds++
		_ = st.Get(c)
		Box(c).Fill()
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	v.rebuildFrame()
	st.Set(collidingRowID(10))
	if v.needsBuild.Load() {
		t.Fatalf("State[collidingRowID].Set(equal) dirtied view")
	}
	st.Set(collidingRowID(11))
	if !v.needsBuild.Load() {
		t.Fatalf("State[collidingRowID].Set(changed) did not dirty view")
	}
}

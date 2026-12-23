package host

import (
	"testing"
	"time"

	"ekesti.dev/etch/internal/devhost/devtools"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

func TestDEVHOST13MatchCaptureForJankClientTimestampAndUnmatchedNil(t *testing.T) {
	caps := []ctl.FrameCaptureSummary{
		{
			CaptureID:         1,
			TimestampNS:       1_770_000_000_000_000_000, // wall-clock Unix ns
			ClientTimestampNS: int64(500 * time.Millisecond),
			FrameSeq:          10,
		},
		{
			CaptureID:         2,
			TimestampNS:       1_770_000_001_000_000_000,
			ClientTimestampNS: int64(1500 * time.Millisecond),
			FrameSeq:          20,
		},
	}

	got := matchCaptureForJank(10, int64(505*time.Millisecond), caps)
	if got == nil || got.CaptureID != 1 {
		t.Fatalf("matchCaptureForJank = %+v, want CaptureID=1", got)
	}

	// Out-of-window jank frame must return nil, never silently attach newest capture.
	if miss := matchCaptureForJank(99, int64(5000*time.Millisecond), caps); miss != nil {
		t.Fatalf("expected nil for unmatched jank timestamp, got %+v", miss)
	}
}

func TestDEVHOST15HostAtlasTelemetryAndPerfLivePause(t *testing.T) {
	h, err := New(Config{AppName: "AtlasPerfLiveTest", CtlAddr: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer h.Quit()

	// Allocate 1 atlas slot + 1 image on host resources so snapshotAtlasStatsOnMain sees live usage.
	if slot, ok := h.res.MaskAtlas.Alloc(16, 16, 1); ok {
		h.res.MaskAtlas.Put(slot, make([]byte, 16*16), 16)
	}
	_, _ = h.res.Images.AllocHandle(4, 4, 16, gpu.FormatRGBA8Premul, make([]byte, 64))

	xb, err := h.bridge.handleXrayBundle()
	if err != nil {
		t.Fatalf("handleXrayBundle: %v", err)
	}
	if xb.Atlas == nil || xb.Atlas.ImageCount != 1 || xb.Atlas.ImageBytes == 0 || xb.Atlas.TotalBytes == 0 {
		t.Fatalf("expected live Atlas stats on XrayBundle, got %+v", xb.Atlas)
	}

	// PerfLive == false pauses mountManager live tab refresh on TabPerf.
	h.mount.mu.Lock()
	h.mount.cfg.Open = true
	h.mount.mu.Unlock()
	h.mount.st.ActiveTab.Set(devtools.TabPerf)
	h.mount.st.PerfLive.Set(false)
	if h.mount.wantLiveTabRefresh() {
		t.Fatal("expected wantLiveTabRefresh == false when TabPerf has PerfLive paused")
	}
	h.mount.st.PerfLive.Set(true)
	if !h.mount.wantLiveTabRefresh() {
		t.Fatal("expected wantLiveTabRefresh == true when TabPerf has PerfLive active")
	}
}

func TestDEVHOST20CompositeSameEpochOverlayChangeForcesFullPoolDirty(t *testing.T) {
	h, err := New(Config{AppName: "PoolEpochCompTest"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer h.Quit()

	now := time.Unix(1_700_000_000, 0)
	h.overlay = NewOverlay(func() time.Time { return now })
	h.overlay.SetAlwaysShowPill(true)
	h.overlay.RenderForBackend(400, 300, 1, gpu.BackendSoftware, now)
	h.overlayTex = gpu.MakeTextureHandle(77, 1)

	sc := &scene.GPUScene{
		LayoutWidth:          400,
		LayoutHeight:         300,
		Scale:                1,
		StoreVersion:         1,
		PoolEpoch:            10,
		DirtyTracked:         scene.DirtyTrackTransforms,
		DirtyTransformRanges: []scene.PoolRange{{Start: 0, Count: 1}},
		Items:                []scene.Item{{Geom: [4]float32{0, 0, 10, 10}, Color0: [4]float32{1, 1, 1, 1}, ClipIdx: scene.ClipNone}},
		Bounds:               []scene.CullBounds{{LX0: 0, LY0: 0, LX1: 10, LY1: 10}},
		Transforms:           []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
		Spans:                []scene.SpanDesc{{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1}},
	}

	// Simulate Frame 1 rendered non-composite at PoolEpoch 10.
	h.lastRenderedPoolEpoch = 10
	h.lastCompOverlayID = 0

	// Overlay activates on the SAME PoolEpoch 10 -> must set FullPoolDirty=true so PoolSync won't skip.
	// Simulate ErrFrameSkipped (no commitCompositeRenderOnMain): retry must STILL see FullPoolDirty=true!
	commit1 := h.buildCompositeSceneOnMain(sc, 400, 300, 1, 1)
	if !h.compositeScene.FullPoolDirty || !commit1.triggerFull {
		t.Fatalf("expected FullPoolDirty=true & triggerFull=true on same-epoch overlay activation, got full=%v commit=%+v", h.compositeScene.FullPoolDirty, commit1)
	}
	if h.lastCompOverlayID != 0 || h.lastCompScale != 0 {
		t.Fatalf("buildCompositeSceneOnMain mutated lastComp state before Present commit: id=%d scale=%v", h.lastCompOverlayID, h.lastCompScale)
	}

	// Retry after ErrFrameSkipped -> still FullPoolDirty=true; now commit successful present.
	commit1 = h.buildCompositeSceneOnMain(sc, 400, 300, 1, 1)
	if !h.compositeScene.FullPoolDirty {
		t.Fatal("expected retry after ErrFrameSkipped to keep FullPoolDirty=true")
	}
	h.commitCompositeRenderOnMain(commit1)
	h.lastRenderedPoolEpoch = sc.PoolEpoch

	// Remaining 3 swapchain slots (total 4 matching poolSyncHistory) must also get FullPoolDirty=true,
	// and a skipped frame in the middle must not consume the countdown.
	skipped := h.buildCompositeSceneOnMain(sc, 400, 300, 1, 1)
	if !h.compositeScene.FullPoolDirty || skipped.triggerFull {
		t.Fatalf("expected latched FullPoolDirty=true on slot 2 before commit, got full=%v commit=%+v", h.compositeScene.FullPoolDirty, skipped)
	}
	for slot := 2; slot <= compFullPoolHistory; slot++ {
		c := h.buildCompositeSceneOnMain(sc, 400, 300, 1, 1)
		if !h.compositeScene.FullPoolDirty {
			t.Fatalf("slot %d/%d: expected FullPoolDirty=true while compFullPoolFrames countdown active", slot, compFullPoolHistory)
		}
		h.commitCompositeRenderOnMain(c)
		h.lastRenderedPoolEpoch = sc.PoolEpoch
	}

	// Once all 4 swapchain slots have synced, next frame preserves incremental DirtyTransformRanges!
	sc.PoolEpoch = 11
	sc.StoreVersion = 2
	cInc := h.buildCompositeSceneOnMain(sc, 400, 300, 1, 1)
	if h.compositeScene.FullPoolDirty {
		t.Fatal("expected FullPoolDirty=false after 4-slot countdown completed")
	}
	if len(h.compositeScene.DirtyTransformRanges) < 2 {
		t.Fatalf("expected app + overlay transform ranges, got %+v", h.compositeScene.DirtyTransformRanges)
	}
	h.commitCompositeRenderOnMain(cInc)
	h.lastRenderedPoolEpoch = sc.PoolEpoch

	// Changing scale on the SAME PoolEpoch re-latches FullPoolDirty across all 4 swapchain slots.
	cScale := h.buildCompositeSceneOnMain(sc, 400, 300, 2, 1)
	if !h.compositeScene.FullPoolDirty || !cScale.triggerFull {
		t.Fatalf("expected scale change on same PoolEpoch to force FullPoolDirty=true, got full=%v commit=%+v", h.compositeScene.FullPoolDirty, cScale)
	}
	h.commitCompositeRenderOnMain(cScale)
	if h.compFullPoolFrames != compFullPoolHistory-1 {
		t.Fatalf("expected compFullPoolFrames=%d after scale-change commit, got %d", compFullPoolHistory-1, h.compFullPoolFrames)
	}
}

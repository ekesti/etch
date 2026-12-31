//go:build darwin

package metal

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"ekesti.dev/etch/internal/capwarn"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/logging"
)

type captureLogHandler struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *captureLogHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *captureLogHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	h.records = append(h.records, r.Clone())
	h.mu.Unlock()
	return nil
}
func (h *captureLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureLogHandler) WithGroup(string) slog.Handler      { return h }

func (h *captureLogHandler) warnCount(substr string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, r := range h.records {
		if r.Level == slog.LevelWarn && strings.Contains(r.Message, substr) {
			n++
		}
	}
	return n
}

func TestMetalBoundTextureCapWarningAndStats(t *testing.T) {
	const W, H = 64, 64
	r, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	capH := &captureLogHandler{}
	logging.SetLogger(slog.New(capH))
	t.Cleanup(func() { logging.SetLogger(nil) })

	imgs := gpu.NewImageCache(4 << 20)
	pix := []byte{255, 0, 0, 255, 255, 0, 0, 255, 255, 0, 0, 255, 255, 0, 0, 255}
	const totalImages = maxBoundTextures + 4 // 52 unique images -> 4 dropped
	sc := testScene(W, H, 1)
	sc.SceneFlags = scene.SceneFlagHasImages
	for id := 1; id <= totalImages; id++ {
		imgs.Put(uint16(id), 2, 2, 8, gpu.FormatRGBA8Premul, pix)
		sc.Items = append(sc.Items, scene.Item{
			Geom:    [4]float32{0, 0, 8, 8},
			Color0:  [4]float32{1, 1, 1, 1},
			Param:   [4]float32{0, 0, 1, 1},
			Kind:    scene.PackItemKind(scene.KindImage, scene.ParamID(id), 0),
			ClipIdx: scene.ClipNone,
		})
	}
	// Duplicate reference to already-bound image #1 must NOT be counted as dropped.
	sc.Items = append(sc.Items, scene.Item{
		Geom:    [4]float32{8, 0, 8, 8},
		Color0:  [4]float32{1, 1, 1, 1},
		Param:   [4]float32{0, 0, 1, 1},
		Kind:    scene.PackItemKind(scene.KindImage, scene.ParamID(1), 0),
		ClipIdx: scene.ClipNone,
	})
	addTestBounds(sc)

	res := gpu.Resources{Images: imgs}
	plan := compileTestPlan(r, sc, scene.CullGPU, false)
	baseCap := capwarn.Count(capwarn.GPUTextures)

	st1, err := r.Render(sc, plan, res)
	if err != nil {
		t.Fatalf("Render frame 1: %v", err)
	}
	if err := r.Present(); err != nil {
		t.Fatalf("Present frame 1: %v", err)
	}
	if st1.DroppedTextures != 4 {
		t.Fatalf("frame 1 DroppedTextures = %d, want 4", st1.DroppedTextures)
	}
	if st1.CPUEncodeUS <= 0 {
		t.Fatalf("frame 1 CPUEncodeUS = %v, want > 0", st1.CPUEncodeUS)
	}
	if got := capH.warnCount("bound texture limit"); got != 1 {
		t.Fatalf("frame 1 bound-texture warn count = %d, want 1", got)
	}

	// Frame 2: DroppedTextures is still accurately reported, while log warning is rate-limited.
	st2, err := r.Render(sc, plan, res)
	if err != nil {
		t.Fatalf("Render frame 2: %v", err)
	}
	if err := r.Present(); err != nil {
		t.Fatalf("Present frame 2: %v", err)
	}
	if st2.DroppedTextures != 4 {
		t.Fatalf("frame 2 DroppedTextures = %d, want 4", st2.DroppedTextures)
	}
	if got := capH.warnCount("bound texture limit"); got != 1 {
		t.Fatalf("frame 2 bound-texture warn count = %d, want 1 (rate-limited)", got)
	}
	if got := capwarn.Count(capwarn.GPUTextures) - baseCap; got != 8 {
		t.Fatalf("capwarn GPUTextures delta = %d, want 8", got)
	}
}

package rt

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"reflect"
	"runtime"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/logging"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
)

type fakeSoftwareHost struct {
	w, h, scale float64
	lastPix     []byte
	lastStride  int
	lastW       int
	lastH       int
	firstCalls  int
}

func (f *fakeSoftwareHost) Native() driver.SurfaceNative      { return driver.SurfaceNative{} }
func (f *fakeSoftwareHost) Size() (float64, float64, float64) { return f.w, f.h, f.scale }
func (f *fakeSoftwareHost) Caps() driver.HostCaps             { return 0 }
func (f *fakeSoftwareHost) RefreshRate() float64              { return 60 }
func (f *fakeSoftwareHost) Occluded() bool                    { return false }
func (f *fakeSoftwareHost) WideGamut() bool                   { return false }
func (f *fakeSoftwareHost) ShowsMaterial() bool               { return false }
func (f *fakeSoftwareHost) RequestFrame(driver.FrameUrgency)  {}
func (f *fakeSoftwareHost) FrameNow()                         {}
func (f *fakeSoftwareHost) SetFrameRate(float64)              {}
func (f *fakeSoftwareHost) SetResidency(driver.ResidencyTier) {}
func (f *fakeSoftwareHost) SetOpaque(bool)                    {}
func (f *fakeSoftwareHost) SetBackground(driver.Color)        {}
func (f *fakeSoftwareHost) FirstFrame()                       { f.firstCalls++ }
func (f *fakeSoftwareHost) PresentPixels(pix []byte, st, w, h int) {
	f.lastPix = append(f.lastPix[:0], pix...)
	f.lastStride, f.lastW, f.lastH = st, w, h
}

func TestSoftwareHostRendererSwizzlesBGRAAndSignalsFirstFrame(t *testing.T) {
	host := &fakeSoftwareHost{w: 4, h: 2, scale: 1}
	r := newSoftwareHostRenderer(host)
	defer r.Destroy()

	sc := &scene.GPUScene{
		Scale:        1,
		LayoutWidth:  4,
		LayoutHeight: 2,
		// Clear to pure opaque red (RGBA = 255, 0, 0, 255 -> BGRA = 0, 0, 255, 255).
		ClearColor: [4]float32{1, 0, 0, 1},
	}
	var comp gpu.RDGCompiler
	var plan gpu.RDGPlan
	comp.Compile(sc, r.Caps(), scene.CullCPU, geom.RectF{W: 4, H: 2}, &plan)

	if _, err := r.Render(sc, &plan, gpu.Resources{}); err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	if err := r.Present(); err != nil {
		t.Fatalf("Present failed: %v", err)
	}
	if host.firstCalls != 1 {
		t.Fatalf("FirstFrame calls = %d, want 1", host.firstCalls)
	}
	if host.lastW != 4 || host.lastH != 2 || host.lastStride != 16 || len(host.lastPix) != 32 {
		t.Fatalf("unexpected presented geometry: %dx%d stride=%d len=%d", host.lastW, host.lastH, host.lastStride, len(host.lastPix))
	}
	if got := host.lastPix[:4]; got[0] != 0 || got[1] != 0 || got[2] != 255 || got[3] != 255 {
		t.Fatalf("pixel[0] BGRA = %v, want [0 0 255 255]", got)
	}

	// Second present must not call FirstFrame again; ResetSession resets it.
	if err := r.Present(); err != nil {
		t.Fatalf("second Present failed: %v", err)
	}
	if host.firstCalls != 1 {
		t.Fatalf("FirstFrame calls after second Present = %d, want 1", host.firstCalls)
	}
	r.ResetSession()
	if err := r.Present(); err != nil {
		t.Fatalf("Present after ResetSession failed: %v", err)
	}
	if host.firstCalls != 2 {
		t.Fatalf("FirstFrame calls after ResetSession = %d, want 2", host.firstCalls)
	}
}

type mockDeviceLostRenderer struct {
	backend    gpu.BackendKind
	renderErr  error
	presentErr error
	resizeErr  error
	destroyed  *int
	order      *[]string
	name       string
	renders    int
	presents   int
}

func (m *mockDeviceLostRenderer) Caps() gpu.Caps {
	return gpu.Caps{Backend: m.backend, PartialDamage: true}
}
func (m *mockDeviceLostRenderer) Resize(_, _ int, _ float32) error { return m.resizeErr }
func (m *mockDeviceLostRenderer) BufferAge() uint32                { return 0 }
func (m *mockDeviceLostRenderer) Render(_ *scene.GPUScene, _ *gpu.RDGPlan, _ gpu.Resources) (gpu.FrameStats, error) {
	m.renders++
	if m.renderErr != nil {
		return gpu.FrameStats{}, m.renderErr
	}
	return gpu.FrameStats{}, nil
}
func (m *mockDeviceLostRenderer) Present() error {
	m.presents++
	return m.presentErr
}
func (m *mockDeviceLostRenderer) SetResidency(gpu.ResidencyTier) {}
func (m *mockDeviceLostRenderer) Destroy() {
	if m.destroyed != nil {
		*m.destroyed++
	}
	if m.order != nil {
		*m.order = append(*m.order, "destroy:"+m.name)
	}
}

type fakeRecreatingSurface struct {
	driver.Surface
	host    fakeSoftwareHost
	factory func() gpu.Renderer
}

func (f *fakeRecreatingSurface) Native() driver.SurfaceNative      { return f.host.Native() }
func (f *fakeRecreatingSurface) Size() (float64, float64, float64) { return f.host.Size() }
func (f *fakeRecreatingSurface) Caps() driver.HostCaps             { return f.host.Caps() }
func (f *fakeRecreatingSurface) RefreshRate() float64              { return f.host.RefreshRate() }
func (f *fakeRecreatingSurface) Occluded() bool                    { return f.host.Occluded() }
func (f *fakeRecreatingSurface) WideGamut() bool                   { return f.host.WideGamut() }
func (f *fakeRecreatingSurface) ShowsMaterial() bool               { return f.host.ShowsMaterial() }
func (f *fakeRecreatingSurface) RequestFrame(u driver.FrameUrgency) {
	f.host.RequestFrame(u)
}
func (f *fakeRecreatingSurface) FrameNow()                        { f.host.FrameNow() }
func (f *fakeRecreatingSurface) SetFrameRate(r float64)           { f.host.SetFrameRate(r) }
func (f *fakeRecreatingSurface) SetResidency(t driver.ResidencyTier) { f.host.SetResidency(t) }
func (f *fakeRecreatingSurface) SetOpaque(b bool)                 { f.host.SetOpaque(b) }
func (f *fakeRecreatingSurface) SetBackground(c driver.Color)     { f.host.SetBackground(c) }
func (f *fakeRecreatingSurface) FirstFrame()                      { f.host.FirstFrame() }
func (f *fakeRecreatingSurface) PresentPixels(pix []byte, st, w, h int) {
	f.host.PresentPixels(pix, st, w, h)
}
func (f *fakeRecreatingSurface) NewGPURenderer() gpu.Renderer { return f.factory() }

func TestFirstFrameFallbackWarnsOnce(t *testing.T) {
	var out bytes.Buffer
	logging.SetLogger(slog.New(slog.NewJSONHandler(&out, nil)))
	t.Cleanup(func() { logging.SetLogger(nil) })

	window := &fakeRecreatingSurface{host: fakeSoftwareHost{w: 64, h: 64, scale: 1}}
	failure := errors.New("swapchain unavailable")
	surf := NewSurface(&mockDeviceLostRenderer{backend: gpu.BackendD3D12, renderErr: failure}, 64, 64, 1)
	defer surf.Destroy()
	surf.AttachConn(&content.Conn{Surface: window})
	testCommitSurface(surf, 1, 1, 64, 64, 1, [4]float32{0, 0, 0, 1}, true, nil)
	if rendered, err := surf.StepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil || !rendered || len(window.host.lastPix) == 0 {
		t.Fatalf("software fallback: rendered=%v, err=%v, pixels=%d", rendered, err, len(window.host.lastPix))
	}
	var record map[string]any
	if err := json.Unmarshal(out.Bytes(), &record); err != nil {
		t.Fatalf("expected one fallback warning, got %q: %v", out.String(), err)
	}
	if record["level"] != "WARN" || record["subsystem"] != "gpu" || record["error"] != failure.Error() {
		t.Errorf("unexpected fallback warning: %v", record)
	}
}

func TestSurfaceDeviceLostRecreatesHostRendererAndFallsBackToSoftware(t *testing.T) {
	var order []string
	var destroyed int
	var nextRenderer gpu.Renderer

	host := &fakeRecreatingSurface{
		host: fakeSoftwareHost{w: 64, h: 64, scale: 1},
		factory: func() gpu.Renderer {
			r := nextRenderer
			if r != nil {
				if mr, ok := r.(*mockDeviceLostRenderer); ok {
					order = append(order, "create:"+mr.name)
				}
			}
			return r
		},
	}

	r1 := &mockDeviceLostRenderer{backend: gpu.BackendD3D12, name: "r1", destroyed: &destroyed, order: &order}
	r2 := &mockDeviceLostRenderer{backend: gpu.BackendD3D12, name: "r2", destroyed: &destroyed, order: &order}
	r3 := &mockDeviceLostRenderer{backend: gpu.BackendD3D12, name: "r3", destroyed: &destroyed, order: &order}
	r4Dead := &mockDeviceLostRenderer{backend: gpu.BackendD3D12, name: "r4dead", renderErr: gpu.ErrDeviceLost, destroyed: &destroyed, order: &order}

	nextRenderer = r1
	surf := NewSurface(nil, 64, 64, 1)
	defer surf.Destroy()
	surf.AttachContent(&content.Conn{Surface: host})
	testCommitSurface(surf, 1, 1, 64, 64, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		enc.FillRect(geom.RectF{X: 4, Y: 4, W: 16, H: 16}, [4]float32{}, [4]float32{1, 0, 0, 1}, 0, scene.KindRect, 0)
	})

	// Baseline first frame succeeds (marks firstPresented = true).
	if rendered, err := surf.StepFrame(16*time.Millisecond, 16*time.Millisecond); !rendered || err != nil {
		t.Fatalf("baseline StepFrame failed: rendered=%v err=%v", rendered, err)
	}

	// 1. ErrDeviceLost on Render destroys r1 BEFORE creating r2 and succeeds.
	r1.renderErr = gpu.ErrDeviceLost
	nextRenderer = r2
	surf.dirtyRender = true
	if rendered, err := surf.StepFrame(16*time.Millisecond, 32*time.Millisecond); !rendered || err != nil {
		t.Fatalf("Render ErrDeviceLost recovery failed: rendered=%v err=%v", rendered, err)
	}
	if destroyed != 1 || r2.renders != 1 || r2.presents != 1 {
		t.Fatalf("unexpected r1->r2 state: destroyed=%d r2.renders=%d r2.presents=%d", destroyed, r2.renders, r2.presents)
	}
	if len(order) < 3 || order[1] != "destroy:r1" || order[2] != "create:r2" {
		t.Fatalf("old renderer must be destroyed before new renderer created, got order=%v", order)
	}

	// 2. ErrDeviceLost on Resize destroys r2 and recreates r3 cleanly.
	r2.resizeErr = gpu.ErrDeviceLost
	nextRenderer = r3
	surf.Resize(80, 64, 1)
	if destroyed != 2 {
		t.Fatalf("Resize ErrDeviceLost destroyed=%d, want 2", destroyed)
	}

	// 3. Repeated ErrDeviceLost on Present (even after firstPresented) falls back to software renderer.
	r3.presentErr = gpu.ErrDeviceLost
	nextRenderer = r4Dead
	surf.dirtyRender = true
	if rendered, err := surf.StepFrame(16*time.Millisecond, 48*time.Millisecond); !rendered || err != nil {
		t.Fatalf("repeated ErrDeviceLost software fallback failed: rendered=%v err=%v", rendered, err)
	}
	if surf.renderer == nil || surf.renderer.Caps().Backend != gpu.BackendSoftware {
		t.Fatalf("expected software fallback backend after repeated GPU loss, got %v", surf.renderer)
	}
}

func TestNativeGPUBackendOrderAndFactories(t *testing.T) {
	if got, want := nativeGPUBackendOrder("darwin"), []string{"metal", "vulkan"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("darwin order = %v, want %v", got, want)
	}
	if got, want := nativeGPUBackendOrder("linux"), []string{"vulkan"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("linux order = %v, want %v", got, want)
	}
	if got, want := nativeGPUBackendOrder("windows"), []string{"d3d12"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("windows order = %v, want %v", got, want)
	}

	// Headless nil surface falls back cleanly to software renderer.
	swNil := NewHostRenderer("auto", nil, 64, 48, 2)
	if swNil == nil || swNil.Caps().Backend != gpu.BackendSoftware {
		t.Fatalf("NewHostRenderer(auto, nil) = %v, want software", swNil)
	}
	swNil.Destroy()

	// Explicit software pref bypasses custom GPU factory on surface.
	host := &fakeRecreatingSurface{
		host:    fakeSoftwareHost{w: 32, h: 32, scale: 1},
		factory: func() gpu.Renderer { return &mockDeviceLostRenderer{backend: gpu.BackendMetal} },
	}
	swExplicit := NewHostRenderer("software", host, 40, 30, 1)
	if swExplicit == nil || swExplicit.Caps().Backend != gpu.BackendSoftware {
		t.Fatalf("NewHostRenderer(software, host) = %v, want software", swExplicit)
	}
	swExplicit.Destroy()

	// Auto pref honors surface NewGPURenderer factory.
	gpuAuto := NewHostRenderer("auto", host, 40, 30, 1)
	if gpuAuto == nil || gpuAuto.Caps().Backend != gpu.BackendMetal {
		t.Fatalf("NewHostRenderer(auto, host) = %v, want metal mock", gpuAuto)
	}
	gpuAuto.Destroy()

	// ProbeHostCaps respects explicit software pref and auto pref without importing gpu backends.
	swCaps := ProbeHostCaps("software")
	if swCaps.Backend != gpu.BackendSoftware {
		t.Fatalf("ProbeHostCaps(software) backend = %v, want software", swCaps.Backend)
	}
	autoCaps := ProbeHostCaps("auto")
	if runtime.GOOS == "darwin" && autoCaps.Backend != gpu.BackendMetal && autoCaps.Backend != gpu.BackendVulkan && autoCaps.Backend != gpu.BackendSoftware {
		t.Fatalf("unexpected darwin auto caps backend: %v", autoCaps.Backend)
	}
	offAuto, err := NewOffscreenRenderer("auto", 32, 32, 1)
	if err != nil || offAuto == nil {
		t.Fatalf("NewOffscreenRenderer(auto) failed: r=%v err=%v", offAuto, err)
	}
	if offAuto.Caps().Backend != autoCaps.Backend {
		t.Fatalf("ProbeHostCaps(auto) backend %v != NewOffscreenRenderer(auto) backend %v", autoCaps.Backend, offAuto.Caps().Backend)
	}
	offAuto.Destroy()
}

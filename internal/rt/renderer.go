package rt

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"

	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gpu/d3d12"
	"ekesti.dev/etch/internal/gpu/metal"
	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/gpu/vulkan"
	"ekesti.dev/etch/internal/logging"
	"ekesti.dev/etch/internal/os/driver"
)

var log = logging.New("GPU")

func init() {
	if os.Getenv("ETCH_NO_GPU_PREWARM") == "1" || testing.Testing() {
		return
	}
	switch runtime.GOOS {
	case "darwin":
		// Asynchronously prewarm the shared Metal device and core/compute/TBDR PSOs without blocking frame 1.
		metal.PrewarmSharedDevice()
	case "windows":
		// Asynchronously prewarm the shared D3D12 device and SM 5.1 pipelines without blocking window show.
		d3d12.PrewarmSharedDevice()
	case "linux":
		// Asynchronously prewarm the shared Vulkan device and pipeline cache while Wayland + UI init run.
		vulkan.PrewarmSharedDevice()
	}
}

func canRecreateHostRenderer(surf driver.Surface) bool {
	if surf == nil {
		return false
	}
	if _, ok := any(surf).(interface{ NewGPURenderer() gpu.Renderer }); ok {
		return true
	}
	_, ok := any(surf).(driver.RenderHost)
	return ok
}

func nativeGPUBackendOrder(goos string) []string {
	switch goos {
	case "darwin":
		return []string{"metal", "vulkan"}
	case "linux":
		return []string{"vulkan"}
	case "windows":
		return []string{"d3d12"}
	default:
		return nil
	}
}

func normalizeBackendPref(pref string) string {
	switch strings.ToLower(strings.TrimSpace(pref)) {
	case "", "auto":
		return "auto"
	case "software", "sw":
		return "software"
	case "metal":
		return "metal"
	case "vulkan", "vk":
		return "vulkan"
	case "d3d12":
		return "d3d12"
	default:
		return strings.ToLower(strings.TrimSpace(pref))
	}
}

// NewHostRenderer is the single L0->L1 factory constructing a host gpu.Renderer
// for surf according to pref (""/"auto" for OS-native GPU order with software
// fallback, or explicit "metal", "vulkan", "d3d12", or "software").
func NewHostRenderer(pref string, surf driver.Surface, pxW, pxH int, scale float32) gpu.Renderer {
	if scale <= 0 {
		scale = 1
	}
	fallbackSW := func() gpu.Renderer {
		if surf != nil {
			if rh, ok := any(surf).(driver.RenderHost); ok {
				sw := newSoftwareHostRenderer(rh)
				if pxW > 0 && pxH > 0 {
					_ = sw.Resize(pxW, pxH, scale)
				}
				return sw
			}
		}
		return software.NewRenderer(max(pxW, 1), max(pxH, 1), scale)
	}

	norm := normalizeBackendPref(pref)
	if norm == "software" || surf == nil {
		return fallbackSW()
	}
	if norm == "auto" {
		if p, ok := any(surf).(interface{ NewGPURenderer() gpu.Renderer }); ok {
			if r := p.NewGPURenderer(); r != nil {
				return r
			}
		}
	}
	rh, ok := any(surf).(driver.RenderHost)
	if !ok {
		return fallbackSW()
	}

	var order []string
	switch norm {
	case "auto":
		order = nativeGPUBackendOrder(runtime.GOOS)
	case "metal", "vulkan", "d3d12":
		order = []string{norm}
	default:
		order = nativeGPUBackendOrder(runtime.GOOS)
	}

	var errs []string
	for _, b := range order {
		var (
			r   gpu.Renderer
			err error
		)
		switch b {
		case "metal":
			r, err = metal.NewHostRenderer(rh)
		case "vulkan":
			r, err = vulkan.NewHostRenderer(rh)
		case "d3d12":
			r, err = d3d12.NewHostRenderer(rh)
		}
		if err == nil && r != nil {
			return r
		}
		if err != nil {
			errs = append(errs, b+": "+err.Error())
		}
	}
	if len(errs) > 0 && hasNativeRenderHandle(rh.Native()) {
		log.Warn("hardware renderer unavailable; using software rendering", "error", strings.Join(errs, "; "))
	}
	return fallbackSW()
}

func attachDefaultHostRenderer(surf driver.Surface) gpu.Renderer {
	if surf == nil {
		return nil
	}
	return NewHostRenderer("auto", surf, 0, 0, 0)
}

func hasNativeRenderHandle(n driver.SurfaceNative) bool {
	return n.HWND != 0 || n.View != 0 || n.Layer != 0 || n.MetalLayer != 0 || n.WaylandSurface != 0 || n.X11Window != 0 || n.Widget != 0
}

// NewOffscreenRenderer constructs an offscreen gpu.Renderer for tests,
// DevHost overlays, and ui/offscreen without exposing internal/gpu/* types across tier boundaries.
func NewOffscreenRenderer(backend string, w, h int, scale float32) (gpu.Renderer, error) {
	b := strings.ToLower(strings.TrimSpace(backend))
	switch b {
	case "", "software", "sw":
		return software.NewRenderer(w, h, scale), nil
	case "metal":
		return metal.NewOffscreenRenderer(w, h, scale)
	case "vulkan", "vk":
		return vulkan.NewOffscreenRenderer(w, h, scale)
	case "d3d12":
		return d3d12.NewOffscreenRenderer(w, h, scale)
	case "gpu", "auto":
		for _, cand := range nativeGPUBackendOrder(runtime.GOOS) {
			var (
				r   gpu.Renderer
				err error
			)
			switch cand {
			case "metal":
				r, err = metal.NewOffscreenRenderer(w, h, scale)
			case "vulkan":
				r, err = vulkan.NewOffscreenRenderer(w, h, scale)
			case "d3d12":
				r, err = d3d12.NewOffscreenRenderer(w, h, scale)
			}
			if err == nil && r != nil {
				return r, nil
			}
		}
		if b == "auto" {
			return software.NewRenderer(w, h, scale), nil
		}
		return nil, fmt.Errorf("rt: no GPU offscreen backend available")
	default:
		return nil, fmt.Errorf("rt: unsupported offscreen backend %q", backend)
	}
}

// ProbeHostCaps probes GPU capabilities for pref using NewOffscreenRenderer so
// higher-tier callers never import internal/gpu/* backend packages directly.
func ProbeHostCaps(pref string) gpu.Caps {
	b := normalizeBackendPref(pref)
	r, err := NewOffscreenRenderer(b, 1, 1, 1)
	if err != nil || r == nil {
		r, _ = NewOffscreenRenderer("software", 1, 1, 1)
	}
	caps := r.Caps()
	r.Destroy()
	return caps
}

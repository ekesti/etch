package gpu

import (
	"errors"
	"sync"

	"ekesti.dev/etch/internal/gfx/atlas"

	"ekesti.dev/etch/internal/gfx/scene"
)

var (
	// ErrDeviceLost indicates the underlying GPU device or surface context was
	// reset and must be recreated before rendering further frames.
	ErrDeviceLost = errors.New("gpu: device lost")
	// ErrFrameSkipped indicates a transient swapchain condition (zero-sized
	// viewport, minimized drawable, or timeout) where no frame was presented.
	ErrFrameSkipped = errors.New("gpu: frame skipped")
)

// Renderer is the Etch 1.0 low-level GPU backend SPI implemented by Metal 3,
// Vulkan 1.3, D3D12, and the Software Reference Oracle.
type Renderer interface {
	Caps() Caps
	Resize(width, height int, scale float32) error
	BufferAge() uint32
	Render(sc *scene.GPUScene, plan *RDGPlan, res Resources) (FrameStats, error)
	Present() error
	SetResidency(tier ResidencyTier)
	Destroy()
}

type Resources struct {
	MaskAtlas   *atlas.PagedAtlas
	ShapeAtlas  *atlas.PagedAtlas
	ColorAtlas  *atlas.PagedAtlas
	Images      *ImageCache
	Textures    *TextureRegistry
	Materials   *MaterialRegistry
	AtlasLocker sync.Locker
}

// AtlasFor returns the PagedAtlas backing kind.
func (r Resources) AtlasFor(kind scene.AtlasKind) *atlas.PagedAtlas {
	switch kind {
	case scene.AtlasMask:
		return r.MaskAtlas
	case scene.AtlasShape:
		return r.ShapeAtlas
	case scene.AtlasColor:
		return r.ColorAtlas
	default:
		return nil
	}
}

// ReadbackRenderer is an optional interface for backends supporting CPU pixel
// readback (primarily software reference rendering and headless GPU parity tests).
// Pixels are returned in premultiplied RGBA8 order when possible; ReadbackBGRA
// reports premultiplied BGRA8 when preferred.
type ReadbackRenderer interface {
	Readback(dst []byte) (stride, width, height int, ok bool)
}

// ReadbackPixels reads tightly packed premultiplied RGBA8 pixels from r, growing *buf as needed.
func ReadbackPixels(r Renderer, pxW, pxH int, buf *[]byte) (w, h int, rgba []byte) {
	rr, ok := r.(ReadbackRenderer)
	if r == nil || !ok {
		return 0, 0, nil
	}
	need := max(pxW*pxH*4, 4)
	if cap(*buf) < need {
		*buf = make([]byte, need)
	} else {
		*buf = (*buf)[:need]
	}
	stride, rw, rh, ok := rr.Readback(*buf)
	if !ok && stride > 0 && rh > 0 && stride*rh > len(*buf) {
		*buf = make([]byte, stride*rh)
		stride, rw, rh, ok = rr.Readback(*buf)
	}
	if !ok || rw <= 0 || rh <= 0 {
		return 0, 0, nil
	}
	rowBytes := rw * 4
	if stride == rowBytes {
		return rw, rh, (*buf)[:rowBytes*rh]
	}
	out := make([]byte, rowBytes*rh)
	for y := range rh {
		copy(out[y*rowBytes:(y+1)*rowBytes], (*buf)[y*stride:y*stride+rowBytes])
	}
	return rw, rh, out
}

// FrameWaiter is an optional interface implemented by GPU renderers whose
// swapchain acquire can report readiness without blocking the main thread.
type FrameWaiter interface {
	Ready(wake func()) bool
}

// PostPresentAgeReporter is an optional interface implemented by GPU renderers
// that can report the expected next-frame swapchain buffer age immediately after
// Present() without blocking on or eagerly acquiring the next swapchain drawable.
type PostPresentAgeReporter interface {
	PostPresentBufferAge() uint32
}

// MotionHint is an optional interface implemented by renderers that prefetch
// upcoming swapchain drawables while continuous motion or scrolling is active.
type MotionHint interface {
	SetMotionActive(active bool)
}

// OffscreenTargetExporter is an optional interface implemented by offscreen
// Renderers that expose their rendered target texture for zero-copy compositing
// or cross-surface GPU sharing.
type OffscreenTargetExporter interface {
	ExportOffscreenTexture() (ExternalTextureDesc, bool)
}

// ExportPassReader is an optional interface implemented by Renderers supporting
// PassExport subtree-to-texture export (both zero-copy texture export and CPU readback).
type ExportPassReader interface {
	ExportPassTexture(exportID uint16) (ExternalTextureDesc, bool)
	ReadbackExportPass(exportID uint16, dst []byte) (stride, width, height int, ok bool)
}

// SessionResetter is an optional interface implemented by Renderers supporting
// persistent-host session resets (e.g. Process B live-reload replacement) without
// tearing down the underlying native swapchain or device.
type SessionResetter interface {
	ResetSession()
}

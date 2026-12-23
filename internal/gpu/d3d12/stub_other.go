//go:build !windows || (!amd64 && !arm64)

package d3d12

import (
	"errors"

	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/driver"
)

// ErrUnsupported is returned by the D3D12 backend on non-Windows platforms.
var ErrUnsupported = errors.New("d3d12: backend requires windows")

// Device is a placeholder D3D12 device type on non-Windows targets.
type Device struct{}

// Renderer is a placeholder D3D12 renderer type on non-Windows targets.
type Renderer struct{}

var _ gpu.Renderer = (*Renderer)(nil)

func (*Renderer) Caps() gpu.Caps                   { return gpu.Caps{} }
func (*Renderer) Resize(_, _ int, _ float32) error { return ErrUnsupported }
func (*Renderer) BufferAge() uint32                { return 0 }
func (*Renderer) Present() error                   { return ErrUnsupported }
func (*Renderer) SetResidency(_ gpu.ResidencyTier) {}
func (*Renderer) Destroy()                         {}
func (*Renderer) Render(_ *scene.GPUScene, _ *gpu.RDGPlan, _ gpu.Resources) (gpu.FrameStats, error) {
	return gpu.FrameStats{}, ErrUnsupported
}
func (*Renderer) Ready(_ func()) bool                     { return true }
func (*Renderer) SetMotionActive(_ bool)                  {}
func (*Renderer) LastGPUDurationUS() float64              { return 0 }
func (*Renderer) LastCPUEncodeUS() float64                { return 0 }
func (*Renderer) Readback(_ []byte) (int, int, int, bool) { return 0, 0, 0, false }
func (*Renderer) ExportOffscreenTexture() (gpu.ExternalTextureDesc, bool) {
	return gpu.ExternalTextureDesc{}, false
}
func (*Renderer) ExportPassTexture(_ uint16) (gpu.ExternalTextureDesc, bool) {
	return gpu.ExternalTextureDesc{}, false
}
func (*Renderer) ReadbackExportPass(_ uint16, _ []byte) (int, int, int, bool) {
	return 0, 0, 0, false
}

func PrewarmSharedDevice()                                          {}
func SharedDevice() (*Device, error)                                { return nil, ErrUnsupported }
func NewDevice() (*Device, error)                                   { return nil, ErrUnsupported }
func NewHostRenderer(_ driver.RenderHost) (*Renderer, error)        { return nil, ErrUnsupported }
func NewRenderer(_ *Device, _ driver.RenderHost) (*Renderer, error) { return nil, ErrUnsupported }
func NewOffscreenRenderer(_, _ int, _ float32) (*Renderer, error)   { return nil, ErrUnsupported }

func (*Device) Close()                                                   {}
func (*Device) Release()                                                 {}
func (*Device) WaitIdle()                                                {}
func (*Device) IsLost() bool                                             { return true }
func (*Device) MarkLost()                                                {}
func (*Device) Software() bool                                           { return false }
func (*Device) D3D12Device() uintptr                                     { return 0 }
func (*Device) CommandQueue() uintptr                                    { return 0 }
func (*Device) DXGIAdapter() uintptr                                     { return 0 }
func (*Device) DXGIFactory() uintptr                                     { return 0 }
func (*Device) DeviceRemovedReason() uintptr                             { return 0 }
func (*Device) UploadToTexture2D(_ uintptr, _ []byte, _, _, _ int) error { return ErrUnsupported }

func CreateSharedTextureBGRA(_, _ int) (uintptr, uintptr, uintptr) { return 0, 0, 0 }
func CreateSharedTextureRGBA(_, _ int) (uintptr, uintptr, uintptr) { return 0, 0, 0 }
func ReleaseSharedTexture(_, _ uintptr)                            {}

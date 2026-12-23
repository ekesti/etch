//go:build !((linux || darwin) && !android && (amd64 || arm64))

package vulkan

import (
	"errors"

	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/driver"
)

var ErrUnsupported = errors.New("vulkan: backend requires linux or darwin (amd64/arm64)")

type (
	DeviceOptions struct{ Validation bool }
	Device        struct{}
	Renderer      struct{}
)

var (
	_ gpu.Renderer                = (*Renderer)(nil)
	_ gpu.ReadbackRenderer        = (*Renderer)(nil)
	_ gpu.FrameWaiter             = (*Renderer)(nil)
	_ gpu.MotionHint              = (*Renderer)(nil)
	_ gpu.OffscreenTargetExporter = (*Renderer)(nil)
	_ gpu.ExportPassReader        = (*Renderer)(nil)
)

func PrewarmSharedDevice()                                          {}
func SharedDevice() (*Device, error)                                { return nil, ErrUnsupported }
func NewDevice() (*Device, error)                                   { return nil, ErrUnsupported }
func NewDeviceWithOptions(_ DeviceOptions) (*Device, error)         { return nil, ErrUnsupported }
func NewHostRenderer(_ driver.RenderHost) (*Renderer, error)        { return nil, ErrUnsupported }
func NewRenderer(_ *Device, _ driver.RenderHost) (*Renderer, error) { return nil, ErrUnsupported }
func NewOffscreenRenderer(_, _ int, _ float32) (*Renderer, error)   { return nil, ErrUnsupported }

func (*Device) Close()                    {}
func (*Device) Closed() bool              { return true }
func (*Device) Lost() bool                { return false }
func (*Device) ValidationErrors() uint64  { return 0 }
func (*Device) VkInstance() uintptr       { return 0 }
func (*Device) VkPhysicalDevice() uintptr { return 0 }
func (*Device) VkDevice() uintptr         { return 0 }
func (*Device) VkQueue() uintptr          { return 0 }
func (*Device) QueueFamilyIndex() uint32  { return 0 }
func (*Device) LockQueue()                {}
func (*Device) UnlockQueue()              {}
func (*Device) SupportsDMABuf() bool      { return false }

func (*Renderer) Caps() gpu.Caps                   { return gpu.Caps{} }
func (*Renderer) Resize(_, _ int, _ float32) error { return ErrUnsupported }
func (*Renderer) BufferAge() uint32                { return 0 }
func (*Renderer) Render(_ *scene.GPUScene, _ *gpu.RDGPlan, _ gpu.Resources) (gpu.FrameStats, error) {
	return gpu.FrameStats{}, ErrUnsupported
}
func (*Renderer) Present() error                          { return ErrUnsupported }
func (*Renderer) SetResidency(_ gpu.ResidencyTier)        {}
func (*Renderer) Destroy()                                {}
func (*Renderer) Ready(_ func()) bool                     { return true }
func (*Renderer) SetMotionActive(_ bool)                  {}
func (*Renderer) Readback(_ []byte) (int, int, int, bool) { return 0, 0, 0, false }
func (*Renderer) ExportOffscreenTexture() (gpu.ExternalTextureDesc, bool) {
	return gpu.ExternalTextureDesc{}, false
}
func (*Renderer) ExportPassTexture(_ uint16) (gpu.ExternalTextureDesc, bool) {
	return gpu.ExternalTextureDesc{}, false
}
func (*Renderer) ReadbackExportPass(_ uint16, _ []byte) (int, int, int, bool) { return 0, 0, 0, false }

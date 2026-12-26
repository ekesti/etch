//go:build windows && (amd64 || arm64)

package windows

import (
	"errors"
	"time"
	"unsafe"

	"ekesti.dev/etch/internal/gpu/d3d12"
)

var (
	dxgi  = systemDLL("dxgi.dll")
	dcomp = systemDLL("dcomp.dll")

	procCreateDXGIFactory1        = dxgi.NewProc("CreateDXGIFactory1")
	procDCompositionCreateDevice2 = dcomp.NewProc("DCompositionCreateDevice2")
	procSetTimer                  = user32.NewProc("SetTimer")
	procKillTimer                 = user32.NewProc("KillTimer")
)

var (
	iidIDXGIFactory1       = guid("770aae78-f26f-4dba-a829-253c83d1b387")
	iidIDXGIFactory2       = guid("50c83a1c-e072-4c48-87b0-3630fa36a6d0")
	iidIDXGISwapChain3     = guid("94d99bdb-f1f8-4ab0-b236-7da0170edab1")
	iidID3D12Resource      = guid("696442be-a72e-4059-bc79-5b5c98040fad")
	iidIDCompositionDevice = guid("c37ea93a-e7aa-450d-b16f-9746cb0407f3")
)

// Win32 timer IDs and DirectComposition / DXGI constants used by compositor.go
// and sibling files in package windows (app.go, overlay.go).
const (
	wmTimer      = 0x0113
	timerCompose = 1

	dcompDevCommit              = 3
	dcompDevCreateTargetForHwnd = 6
	dcompDevCreateVisual        = 7
	dcompDevCreateSurface       = 8
	dcompDevCheckDeviceState    = 26

	dcompTargetSetRoot    = 3
	dcompVisualSetContent = 15

	dxgiFormatB8G8R8A8       = 87
	dxgiAlphaPremultiplied   = 1
	dxgiUsageRenderTargetOut = 1 << 5
	dxgiSwapEffectFlipSeq    = 3

	dxgiFactory2CreateSwapChainForComposition = 24
	dxgiSwapChainPresent                      = 8
	dxgiSwapChainGetBuffer                    = 9
	dxgiSwapChainResizeBuffers                = 13
	dxgiSwapChain3GetCurrentBackBufferIndex   = 36

	dxgiErrDeviceRemoved = 0x887A0005
	dxgiErrDeviceReset   = 0x887A0007
)

type dxgiCompSwapChainDesc1 struct {
	Width       uint32
	Height      uint32
	Format      uint32
	Stereo      int32
	SampleDesc  [2]uint32
	BufferUsage uint32
	BufferCount uint32
	Scaling     uint32
	SwapEffect  uint32
	AlphaMode   uint32
	Flags       uint32
}

// composition holds the process-shared DirectComposition device, the DXGI
// factory used for per-HWND composition swap chains, and the D3D12 core device
// backing GPU uploads without any D3D11 dependency.
type composition struct {
	core    *d3d12.Device
	dcomp   uintptr // IDCompositionDevice*
	factory uintptr // IDXGIFactory2*
	event   uintptr
	invalid bool
	lostFn  func() bool // test hook when non-nil
}

func (c *composition) lost() bool {
	if c == nil || c.invalid {
		return true
	}
	if c.lostFn != nil {
		if c.lostFn() {
			c.invalid = true
			return true
		}
		return false
	}
	if c.dcomp == 0 || c.core == nil || c.core.IsLost() {
		return true
	}
	var valid int32
	hr := comCall(c.dcomp, dcompDevCheckDeviceState, uintptr(unsafe.Pointer(&valid)))
	if failed(hr) || valid == 0 {
		c.invalid = true
		return true
	}
	return false
}

func (c *composition) release() {
	if c == nil {
		return
	}
	if c.core != nil {
		c.core.WaitIdle()
	}
	if c.dcomp != 0 {
		release(c.dcomp)
		c.dcomp = 0
	}
	if c.factory != 0 {
		release(c.factory)
		c.factory = 0
	}
	if c.core != nil {
		c.core.Release()
		c.core = nil
	}
	c.invalid = true
}

func newCompositionDevice() (*composition, error) {
	if !has(procDCompositionCreateDevice2) {
		return nil, errors.New("etch: DCompositionCreateDevice2 unavailable")
	}
	if !has(procCreateDXGIFactory1) {
		return nil, errors.New("etch: CreateDXGIFactory1 unavailable")
	}
	core, err := d3d12.SharedDevice()
	if err != nil {
		return nil, err
	}
	var factory uintptr
	hr, _, _ := procCreateDXGIFactory1.Call(uintptr(unsafe.Pointer(&iidIDXGIFactory2)), uintptr(unsafe.Pointer(&factory)))
	if failed(hr) || factory == 0 {
		core.Release()
		return nil, hresultError("CreateDXGIFactory1(IDXGIFactory2)", hr)
	}
	var dc uintptr
	hr, _, _ = procDCompositionCreateDevice2.Call(0, uintptr(unsafe.Pointer(&iidIDCompositionDevice)), uintptr(unsafe.Pointer(&dc)))
	if failed(hr) || dc == 0 {
		release(factory)
		core.Release()
		return nil, hresultError("DCompositionCreateDevice2", hr)
	}
	return &composition{
		core:    core,
		dcomp:   dc,
		factory: factory,
	}, nil
}

// composition returns the active DirectComposition + D3D12 composition state,
// lazily initializing it and respecting device-loss retry backoff.
func (b *Backend) composition() *composition {
	if b == nil {
		return nil
	}
	if b.comp != nil {
		if !b.comp.lost() {
			return b.comp
		}
		b.loseComposition(errors.New("etch: D3D12/DirectComposition device lost"))
	}
	if b.exiting {
		return nil
	}
	now := time.Now()
	if !b.compRetry.IsZero() && now.Before(b.compRetry) {
		return nil
	}
	c, err := newCompositionDevice()
	if err != nil {
		b.compFails++
		delay := min(time.Duration(1<<min(b.compFails-1, 5))*50*time.Millisecond, 2*time.Second)
		b.compRetry = now.Add(delay)
		log.Warn("DirectComposition initialization failed; retrying", "delay", delay, "error", err)
		b.scheduleCompose(delay)
		return nil
	}
	b.comp = c
	b.compFails = 0
	b.compRetry = time.Time{}
	return b.comp
}

// loseComposition tears down all DirectComposition visuals and composition swap
// chains, marks the device lost, and schedules a retry timer.
func (b *Backend) loseComposition(err error) {
	if b == nil {
		return
	}
	if err != nil {
		log.Warn("resetting DirectComposition", "error", err)
	}
	for _, c := range b.captions {
		if c != nil {
			c.painted = captionPaintKey{}
			if c.comp != nil {
				c.comp.dropCOM()
			}
		}
	}
	for _, s := range b.surfaces {
		if s != nil && s.comp != nil {
			s.comp.dropCOM()
		}
		if s != nil && s.overlay != nil {
			s.overlay.freeDeviceResources()
		}
		if s != nil && s.embed != nil && !s.embed.isValid() {
			s.invalidateEmbedLayer()
		}
	}
	if b.comp != nil {
		if b.comp.core != nil {
			b.comp.core.MarkLost()
		}
		b.comp.release()
		b.comp = nil
	}
	b.compFails++
	delay := min(time.Duration(1<<min(b.compFails-1, 5))*50*time.Millisecond, 2*time.Second)
	b.compRetry = time.Now().Add(delay)
	b.scheduleCompose(delay)
}

func (b *Backend) scheduleCompose(delay time.Duration) {
	if b == nil || b.exiting {
		return
	}
	hwnd := b.appHwnd.Load()
	if hwnd == 0 {
		return
	}
	if delay < 16*time.Millisecond {
		delay = 16 * time.Millisecond
	}
	target := time.Now().Add(delay)
	if !b.composeAt.IsZero() && !target.Before(b.composeAt) {
		return
	}
	b.composeAt = target
	ms := max(uint32(delay/time.Millisecond), 16)
	procSetTimer.Call(hwnd, timerCompose, uintptr(ms), 0)
}

// recompose retries painting compositors whose previous frame could not be
// presented while the composition device was unavailable or resetting.
func (b *Backend) recompose() {
	if b == nil {
		return
	}
	if hwnd := b.appHwnd.Load(); hwnd != 0 {
		procKillTimer.Call(hwnd, timerCompose)
	}
	b.composeAt = time.Time{}
	anyEmbedFailed := false
	for _, s := range b.surfaces {
		if s != nil && s.embedNeedsRecover && !s.recoverEmbedLayer() {
			anyEmbedFailed = true
		}
	}
	dev := b.composition()
	if dev == nil {
		if b.composeAt.IsZero() && !b.compRetry.IsZero() {
			delay := time.Until(b.compRetry)
			if delay < 16*time.Millisecond {
				delay = 16 * time.Millisecond
			}
			b.scheduleCompose(delay)
		} else if anyEmbedFailed && b.composeAt.IsZero() {
			b.scheduleCompose(50 * time.Millisecond)
		}
		return
	}
	anyFailed := anyEmbedFailed
	for hwnd, c := range b.captions {
		if b.comp != dev || (dev.core != nil && dev.core.IsLost()) {
			break
		}
		if c == nil || hwnd != c.buttons || c.comp == nil {
			continue
		}
		if len(c.comp.last) > 0 {
			if c.comp.drawFrame(dev, c.comp.last, c.comp.stride, c.comp.w, c.comp.h) {
				c.comp.last = nil
			} else {
				anyFailed = true
			}
		} else if c.comp.swapChain == 0 && c.w != nil && !c.w.closed && c.buttons != 0 {
			c.paint()
			if len(c.comp.last) > 0 {
				anyFailed = true
			}
		}
	}
	for _, s := range b.surfaces {
		if b.comp != dev || (dev.core != nil && dev.core.IsLost()) {
			break
		}
		if s == nil || s.comp == nil || len(s.comp.last) == 0 {
			continue
		}
		if s.comp.drawFrame(dev, s.comp.last, s.comp.stride, s.comp.w, s.comp.h) {
			s.comp.last = nil
		} else {
			anyFailed = true
		}
	}
	// Never overwrite loseComposition()'s exponential backoff when device loss
	// occurred mid-recompose (b.comp == nil).
	if anyFailed && b.comp != nil {
		b.scheduleCompose(32 * time.Millisecond)
	}
}

// deviceRemoved handles wmAppDeviceRemoved on the UI thread.
func (b *Backend) deviceRemoved(event uintptr) {
	if b == nil || b.comp == nil {
		return
	}
	if event == 0 || b.comp.event == event || b.comp.lost() {
		b.loseComposition(errors.New("etch: DirectComposition GPU device removed"))
	}
}

// compositor binds one HWND's DirectComposition visual + flip-model DXGI
// composition swap chain backed by D3D12 CommandQueue uploads.
type compositor struct {
	b         *Backend
	hwnd      uintptr
	target    uintptr // IDCompositionTarget*
	visual    uintptr // IDCompositionVisual*
	swapChain uintptr // IDXGISwapChain3*
	scW       int32
	scH       int32

	buf    []uint32
	last   []byte
	stride int
	w, h   int32
	drawFn func(*composition, []byte, int, int32, int32) bool // test hook when non-nil
}

func (c *compositor) drawFrame(dev *composition, pix []byte, stride int, w, h int32) bool {
	if c.drawFn != nil {
		return c.drawFn(dev, pix, stride, w, h)
	}
	return c.draw(dev, pix, stride, w, h)
}

func newCompositor(b *Backend, hwnd uintptr) *compositor {
	return &compositor{b: b, hwnd: hwnd}
}

func (c *compositor) pixels(n int) []uint32 {
	if n <= 0 {
		return nil
	}
	if cap(c.buf) < n {
		c.buf = make([]uint32, n)
	}
	return c.buf[:n]
}

func (c *compositor) show(px []uint32, w, h int32) {
	if c == nil || w <= 0 || h <= 0 || len(px) < int(w)*int(h) {
		return
	}
	bytes := unsafe.Slice((*byte)(unsafe.Pointer(&px[0])), int(w)*int(h)*4)
	c.showBytes(bytes, int(w)*4, w, h)
}

func (c *compositor) showBytes(pix []byte, stride int, w, h int32) {
	if c == nil || w <= 0 || h <= 0 || stride < int(w)*4 || len(pix) < stride*(int(h)-1)+int(w)*4 {
		return
	}
	dev := c.b.composition()
	if dev != nil && c.drawFrame(dev, pix, stride, w, h) {
		c.last = nil
		return
	}
	need := stride * int(h)
	if len(pix) < need {
		need = len(pix)
	}
	if cap(c.last) < need {
		c.last = make([]byte, need)
	} else {
		c.last = c.last[:need]
	}
	copy(c.last, pix[:need])
	c.stride = stride
	c.w = w
	c.h = h
	if c.b.comp != nil {
		c.b.scheduleCompose(32 * time.Millisecond)
	} else if c.b.composeAt.IsZero() {
		delay := 32 * time.Millisecond
		if !c.b.compRetry.IsZero() {
			if rem := time.Until(c.b.compRetry); rem > delay {
				delay = rem
			}
		}
		c.b.scheduleCompose(delay)
	}
}

func (c *compositor) draw(dev *composition, pix []byte, stride int, w, h int32) bool {
	if c == nil || dev == nil || dev.dcomp == 0 || dev.factory == 0 || dev.core == nil || dev.core.IsLost() {
		return false
	}
	if c.target == 0 {
		if hr := comCall(dev.dcomp, dcompDevCreateTargetForHwnd, c.hwnd, 1, uintptr(unsafe.Pointer(&c.target))); failed(hr) || c.target == 0 {
			c.dropCOM()
			if dev.lost() {
				c.b.loseComposition(hresultError("IDCompositionDevice::CreateTargetForHwnd", hr))
			}
			return false
		}
	}
	if c.visual == 0 {
		if hr := comCall(dev.dcomp, dcompDevCreateVisual, uintptr(unsafe.Pointer(&c.visual))); failed(hr) || c.visual == 0 {
			c.dropCOM()
			if dev.lost() {
				c.b.loseComposition(hresultError("IDCompositionDevice::CreateVisual", hr))
			}
			return false
		}
		if hr := comCall(c.target, dcompTargetSetRoot, c.visual); failed(hr) {
			c.dropCOM()
			return false
		}
	}
	if c.swapChain == 0 {
		desc := dxgiCompSwapChainDesc1{
			Width:       uint32(w),
			Height:      uint32(h),
			Format:      dxgiFormatB8G8R8A8,
			SampleDesc:  [2]uint32{1, 0},
			BufferUsage: dxgiUsageRenderTargetOut,
			BufferCount: 2,
			SwapEffect:  dxgiSwapEffectFlipSeq,
			AlphaMode:   dxgiAlphaPremultiplied,
		}
		var sc1 uintptr
		hr := comCall(dev.factory, dxgiFactory2CreateSwapChainForComposition,
			dev.core.CommandQueue(), uintptr(unsafe.Pointer(&desc)), 0, uintptr(unsafe.Pointer(&sc1)))
		if failed(hr) || sc1 == 0 {
			c.dropSwapChain()
			if isDXGIDeviceLost(hr) || dev.lost() {
				c.b.loseComposition(hresultError("IDXGIFactory2::CreateSwapChainForComposition", hr))
			}
			return false
		}
		sc3 := queryInterface(sc1, &iidIDXGISwapChain3)
		release(sc1)
		if sc3 == 0 {
			c.dropSwapChain()
			return false
		}
		c.swapChain = sc3
		c.scW = w
		c.scH = h
		if hr := comCall(c.visual, dcompVisualSetContent, c.swapChain); failed(hr) {
			c.dropSwapChain()
			return false
		}
	} else if c.scW != w || c.scH != h {
		dev.core.WaitIdle()
		hr := comCall(c.swapChain, dxgiSwapChainResizeBuffers, 2, uintptr(w), uintptr(h), dxgiFormatB8G8R8A8, 0)
		if failed(hr) {
			c.dropSwapChain()
			if isDXGIDeviceLost(hr) || dev.lost() {
				c.b.loseComposition(hresultError("IDXGISwapChain::ResizeBuffers", hr))
			}
			return false
		}
		c.scW = w
		c.scH = h
	}

	idx := comCall(c.swapChain, dxgiSwapChain3GetCurrentBackBufferIndex)
	var tex uintptr
	hr := comCall(c.swapChain, dxgiSwapChainGetBuffer, idx, uintptr(unsafe.Pointer(&iidID3D12Resource)), uintptr(unsafe.Pointer(&tex)))
	if failed(hr) || tex == 0 {
		c.dropSwapChain()
		if isDXGIDeviceLost(hr) || dev.lost() {
			c.b.loseComposition(hresultError("IDXGISwapChain::GetBuffer", hr))
		}
		return false
	}
	err := dev.core.UploadToTexture2D(tex, pix, stride, int(w), int(h))
	release(tex)
	if err != nil {
		if dev.lost() {
			c.b.loseComposition(err)
		}
		return false
	}
	if hr := comCall(c.swapChain, dxgiSwapChainPresent, 0, 0); failed(hr) {
		c.dropSwapChain()
		if isDXGIDeviceLost(hr) || dev.lost() {
			c.b.loseComposition(hresultError("IDXGISwapChain::Present", hr))
		}
		return false
	}
	if hr := comCall(dev.dcomp, dcompDevCommit); failed(hr) {
		if dev.lost() {
			c.b.loseComposition(hresultError("IDCompositionDevice::Commit", hr))
		}
		return false
	}
	return true
}

func (c *compositor) dropSwapChain() {
	if c == nil || c.swapChain == 0 {
		return
	}
	if c.visual != 0 {
		comCall(c.visual, dcompVisualSetContent, 0)
	}
	if c.b != nil && c.b.comp != nil && c.b.comp.core != nil {
		c.b.comp.core.WaitIdle()
	}
	release(c.swapChain)
	c.swapChain = 0
	c.scW = 0
	c.scH = 0
}

func (c *compositor) dropCOM() {
	if c == nil {
		return
	}
	c.dropSwapChain()
	if c.visual != 0 {
		release(c.visual)
		c.visual = 0
	}
	if c.target != 0 {
		release(c.target)
		c.target = 0
	}
}

func (c *compositor) free() {
	if c == nil {
		return
	}
	c.dropCOM()
	c.buf = nil
	c.last = nil
}

func isDXGIDeviceLost(hr uintptr) bool {
	code := uint32(hr)
	return code == dxgiErrDeviceRemoved || code == dxgiErrDeviceReset
}

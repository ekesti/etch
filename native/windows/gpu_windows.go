//go:build windows && (amd64 || arm64)

package windows

import (
	"ekesti.dev/etch/gfx/gpu"
	"ekesti.dev/etch/internal/gpu/d3d12"
)

// D3D12Device returns Etch's shared ID3D12Device* pointer for zero-copy native
// Direct3D 12 / DXGI interop, or 0 if D3D12 is unavailable.
func D3D12Device() uintptr {
	dev, err := d3d12.SharedDevice()
	if err != nil || dev == nil {
		return 0
	}
	defer dev.Release()
	return dev.D3D12Device()
}

// D3D12CommandQueue returns Etch's shared direct ID3D12CommandQueue* pointer,
// or 0 if unavailable.
func D3D12CommandQueue() uintptr {
	dev, err := d3d12.SharedDevice()
	if err != nil || dev == nil {
		return 0
	}
	defer dev.Release()
	return dev.CommandQueue()
}

// D3D12Handles returns Etch's shared ID3D12Device*, direct ID3D12CommandQueue*,
// IDXGIAdapter1*, and IDXGIFactory4* handles for native D3D12/DXGI interop.
func D3D12Handles() (D3D12Context, bool) {
	dev, err := d3d12.SharedDevice()
	if err != nil || dev == nil || dev.D3D12Device() == 0 {
		if dev != nil {
			dev.Release()
		}
		return D3D12Context{}, false
	}
	defer dev.Release()
	return D3D12Context{
		Device:       dev.D3D12Device(),
		CommandQueue: dev.CommandQueue(),
		Adapter:      dev.DXGIAdapter(),
		Factory:      dev.DXGIFactory(),
	}, true
}

// CreateSharedTextureBGRA allocates a shared BGRA8 D3D12 Texture2D with an NT
// DXGI shared handle for cross-API or cross-process zero-copy exchange.
// Caller releases it via ReleaseSharedTexture.
func CreateSharedTextureBGRA(width, height int) SharedTexture {
	res, sh, aux := d3d12.CreateSharedTextureBGRA(width, height)
	if res == 0 || sh == 0 {
		return SharedTexture{}
	}
	return SharedTexture{
		Resource:     res,
		SharedHandle: sh,
		AuxHandle:    aux,
		Width:        width,
		Height:       height,
		Format:       gpu.TexFormatBGRA8Premul,
	}
}

// CreateSharedTextureRGBA allocates a shared RGBA8 D3D12 Texture2D with an NT
// DXGI shared handle for cross-API or cross-process zero-copy exchange.
// Caller releases it via ReleaseSharedTexture.
func CreateSharedTextureRGBA(width, height int) SharedTexture {
	res, sh, aux := d3d12.CreateSharedTextureRGBA(width, height)
	if res == 0 || sh == 0 {
		return SharedTexture{}
	}
	return SharedTexture{
		Resource:     res,
		SharedHandle: sh,
		AuxHandle:    aux,
		Width:        width,
		Height:       height,
		Format:       gpu.TexFormatRGBA8Premul,
	}
}

// ReleaseSharedTexture closes tex's NT shared handle and releases its
// ID3D12Resource COM reference. Safe to call with a zero SharedTexture.
func ReleaseSharedTexture(tex SharedTexture) {
	if tex.Resource != 0 || tex.SharedHandle != 0 {
		d3d12.ReleaseSharedTexture(tex.Resource, tex.SharedHandle)
	}
}

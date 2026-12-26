package ui

import (
	"errors"
	"fmt"
	"image"
	"image/draw"
	"sync"

	"ekesti.dev/etch/gfx/gpu"
	igpu "ekesti.dev/etch/internal/gfx/gpu"
)

type shaderAssetKey struct {
	hash            uint64
	swID            uintptr
	name            string
	blend           gpu.MaterialBlendMode
	expectsTextures int
	readsBackdrop   bool
}

var shaderAssetSlots struct {
	mu    sync.RWMutex
	byKey map[shaderAssetKey]uint16
	list  []gpu.ShaderAsset // 1-based; index 0 is unused
}

func makeShaderAssetKey(asset gpu.ShaderAsset, desc gpu.MaterialDesc, swID uintptr) shaderAssetKey {
	return shaderAssetKey{
		hash:            asset.Hash(),
		swID:            swID,
		name:            desc.Name,
		blend:           desc.BlendMode,
		expectsTextures: desc.ExpectsTextures,
		readsBackdrop:   desc.ReadsBackdrop,
	}
}

func internShaderAssetSlot(asset gpu.ShaderAsset) uint16 {
	desc, swID, ok := igpu.ShaderAssetMaterialDesc(asset)
	if !ok {
		return 0
	}
	key := makeShaderAssetKey(asset, desc, swID)
	shaderAssetSlots.mu.RLock()
	if slot, exists := shaderAssetSlots.byKey[key]; exists {
		shaderAssetSlots.mu.RUnlock()
		return slot
	}
	shaderAssetSlots.mu.RUnlock()

	shaderAssetSlots.mu.Lock()
	defer shaderAssetSlots.mu.Unlock()
	if slot, exists := shaderAssetSlots.byKey[key]; exists {
		return slot
	}
	if shaderAssetSlots.byKey == nil {
		shaderAssetSlots.byKey = make(map[shaderAssetKey]uint16, 16)
		shaderAssetSlots.list = make([]gpu.ShaderAsset, 1, 16)
	}
	if len(shaderAssetSlots.list) >= 65536 {
		return 0
	}
	slot := uint16(len(shaderAssetSlots.list))
	shaderAssetSlots.list = append(shaderAssetSlots.list, asset)
	shaderAssetSlots.byKey[key] = slot
	return slot
}

func lookupShaderAssetSlot(slot uint16) (gpu.ShaderAsset, bool) {
	if slot == 0 {
		return gpu.ShaderAsset{}, false
	}
	shaderAssetSlots.mu.RLock()
	defer shaderAssetSlots.mu.RUnlock()
	if int(slot) >= len(shaderAssetSlots.list) {
		return gpu.ShaderAsset{}, false
	}
	return shaderAssetSlots.list[slot], true
}

var (
	errViewNotAttached = errors.New("ui: view is not attached to a surface")
)

func releaseMaterialOnErr(desc gpu.MaterialDesc) {
	if desc.OnRelease != nil {
		desc.OnRelease()
	}
}

func releaseTextureOnErr(desc gpu.ExternalTextureDesc) {
	if desc.OnRelease != nil {
		desc.OnRelease()
	}
}

func validateExternalTextureDesc(desc *gpu.ExternalTextureDesc) error {
	if desc.Width <= 0 || desc.Height <= 0 {
		return fmt.Errorf("ui: invalid texture dimensions %dx%d", desc.Width, desc.Height)
	}
	switch desc.Kind {
	case gpu.ExternalHandleSoftwareBuffer:
		if _, ok := igpu.CPUPlanes(desc); !ok {
			return fmt.Errorf("ui: software texture buffer too small for %dx%d %s", desc.Width, desc.Height, desc.Format)
		}
	case gpu.ExternalHandleDMABuf:
		if _, err := igpu.DMABufPlanes(desc); err != nil {
			return fmt.Errorf("ui: invalid DMA-BUF texture descriptor for %dx%d %s: %w", desc.Width, desc.Height, desc.Format, err)
		}
	}
	return nil
}

// RegisterMaterial registers a custom shader material with the view's GPU registry.
func (v *Root) RegisterMaterial(desc gpu.MaterialDesc) (gpu.MaterialHandle, error) {
	if v == nil || v.surf == nil {
		releaseMaterialOnErr(desc)
		return gpu.MaterialHandle{}, errViewNotAttached
	}
	h, ok := v.surf.Resources().Materials.Register(desc)
	if !ok {
		return gpu.MaterialHandle{}, fmt.Errorf("ui: register material %q failed: registry closed or full", desc.Name)
	}
	return h, nil
}

// UpdateMaterial replaces the descriptor on an existing material handle, returning
// the updated generational handle or a descriptive error if h is invalid or stale.
func (v *Root) UpdateMaterial(h gpu.MaterialHandle, desc gpu.MaterialDesc) (gpu.MaterialHandle, error) {
	if v == nil || v.surf == nil {
		releaseMaterialOnErr(desc)
		return gpu.MaterialHandle{}, errViewNotAttached
	}
	if !h.Valid() {
		releaseMaterialOnErr(desc)
		return gpu.MaterialHandle{}, errors.New("ui: update material failed: invalid handle")
	}
	out, ok := v.surf.Resources().Materials.Update(h, desc)
	if !ok {
		return gpu.MaterialHandle{}, fmt.Errorf("ui: update material %q failed: stale handle or registry closed", desc.Name)
	}
	return out, nil
}

// DeleteMaterial removes a registered material handle.
func (v *Root) DeleteMaterial(h gpu.MaterialHandle) bool {
	if v == nil || v.surf == nil {
		return false
	}
	mats := v.surf.ResolvedResources().Materials
	return mats != nil && mats.DeleteHandle(h)
}

// UseShader lazily registers an AOT-compiled ShaderAsset with the view's GPU
// material registry on first use and caches the resulting MaterialHandle for
// the lifetime of the view (automatically released on Detach).
func (v *Root) UseShader(asset gpu.ShaderAsset) gpu.MaterialHandle {
	if v == nil || v.surf == nil || v.detached.Load() || !asset.Valid() {
		return gpu.MaterialHandle{}
	}
	desc, swID, ok := igpu.ShaderAssetMaterialDesc(asset)
	if !ok {
		return gpu.MaterialHandle{}
	}
	key := makeShaderAssetKey(asset, desc, swID)

	v.shaderAssetsMu.Lock()
	if h, exists := v.shaderAssets[key]; exists && h.Valid() {
		v.shaderAssetsMu.Unlock()
		return h
	}
	v.shaderAssetsMu.Unlock()

	h, regOK := v.surf.Resources().Materials.Register(desc)
	if !regOK || !h.Valid() {
		return gpu.MaterialHandle{}
	}

	v.shaderAssetsMu.Lock()
	if v.detached.Load() {
		v.shaderAssetsMu.Unlock()
		v.surf.Resources().Materials.DeleteHandle(h)
		return gpu.MaterialHandle{}
	}
	if v.shaderAssets == nil {
		v.shaderAssets = make(map[shaderAssetKey]gpu.MaterialHandle, 4)
	}
	if existing, exists := v.shaderAssets[key]; exists && existing.Valid() {
		v.shaderAssetsMu.Unlock()
		v.surf.Resources().Materials.DeleteHandle(h)
		return existing
	}
	v.shaderAssets[key] = h
	v.shaderAssetsMu.Unlock()
	return h
}

func (v *Root) resolveShaderSource(src gpu.ShaderSource) gpu.MaterialHandle {
	if src == nil || !src.Valid() {
		return gpu.MaterialHandle{}
	}
	switch s := src.(type) {
	case gpu.MaterialHandle:
		return s
	case gpu.ShaderAsset:
		return v.UseShader(s)
	default:
		return gpu.MaterialHandle{}
	}
}

func (v *Root) releaseShaderAssets() {
	if v == nil {
		return
	}
	v.shaderAssetsMu.Lock()
	assets := v.shaderAssets
	v.shaderAssets = nil
	v.shaderAssetsMu.Unlock()
	if len(assets) == 0 || v.surf == nil {
		return
	}
	mats := v.surf.ResolvedResources().Materials
	if mats == nil {
		return
	}
	for _, h := range assets {
		mats.DeleteHandle(h)
	}
}

// RegisterTexture registers an external GPU or CPU-backed texture with the view's registry.
func (v *Root) RegisterTexture(desc gpu.ExternalTextureDesc) (gpu.TextureHandle, error) {
	if v == nil || v.surf == nil {
		releaseTextureOnErr(desc)
		return gpu.TextureHandle{}, errViewNotAttached
	}
	if err := validateExternalTextureDesc(&desc); err != nil {
		releaseTextureOnErr(desc)
		return gpu.TextureHandle{}, err
	}
	h, ok := v.surf.Resources().Textures.Register(desc)
	if !ok {
		return gpu.TextureHandle{}, errors.New("ui: register texture failed: registry closed or full")
	}
	return h, nil
}

// UpdateTexture swaps the backing descriptor on an existing texture handle,
// returning the updated generational handle or an error if h is invalid or stale.
func (v *Root) UpdateTexture(h gpu.TextureHandle, desc gpu.ExternalTextureDesc) (gpu.TextureHandle, error) {
	if v == nil || v.surf == nil {
		releaseTextureOnErr(desc)
		return gpu.TextureHandle{}, errViewNotAttached
	}
	if !h.Valid() {
		releaseTextureOnErr(desc)
		return gpu.TextureHandle{}, errors.New("ui: update texture failed: invalid handle")
	}
	if err := validateExternalTextureDesc(&desc); err != nil {
		releaseTextureOnErr(desc)
		return gpu.TextureHandle{}, err
	}
	out, ok := v.surf.Resources().Textures.Update(h, desc)
	if !ok {
		return gpu.TextureHandle{}, errors.New("ui: update texture failed: stale handle or registry closed")
	}
	return out, nil
}

// DeleteTexture removes a registered external texture handle.
func (v *Root) DeleteTexture(h gpu.TextureHandle) bool {
	if v == nil || v.surf == nil {
		return false
	}
	texs := v.surf.ResolvedResources().Textures
	return texs != nil && texs.DeleteHandle(h)
}

func imageToPremulRGBA(img image.Image) (w, h int, pix []byte, err error) {
	if img == nil {
		return 0, 0, nil, errors.New("nil image")
	}
	b := img.Bounds()
	w, h = b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return 0, 0, nil, fmt.Errorf("invalid dimensions %dx%d", w, h)
	}
	if rgba, ok := img.(*image.RGBA); ok && b.Min == (image.Point{}) && rgba.Stride == w*4 && len(rgba.Pix) >= w*h*4 {
		return w, h, rgba.Pix[:w*h*4], nil
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
	return w, h, dst.Pix, nil
}

func imageBytesFormat(format gpu.TextureFormat) (igpu.ImageFormat, error) {
	switch format {
	case gpu.TexFormatRGBA8Premul:
		return igpu.FormatRGBA8Premul, nil
	case gpu.TexFormatBGRA8Premul:
		return igpu.FormatBGRA8Premul, nil
	default:
		return 0, fmt.Errorf("unsupported format %s", format)
	}
}

// UploadImage uploads img into the view's GPU image cache, automatically converting
// non-premultiplied or arbitrary image.Image implementations to premultiplied RGBA8.
func (v *Root) UploadImage(img image.Image) (gpu.ImageHandle, error) {
	if v == nil || v.surf == nil {
		return gpu.ImageHandle{}, errViewNotAttached
	}
	w, h, pix, err := imageToPremulRGBA(img)
	if err != nil {
		return gpu.ImageHandle{}, fmt.Errorf("ui: upload image failed: %w", err)
	}
	out, ok := v.surf.Resources().Images.AllocHandle(w, h, w*4, igpu.FormatRGBA8Premul, pix)
	if !ok {
		return gpu.ImageHandle{}, fmt.Errorf("ui: upload image (%dx%d) failed: image cache full", w, h)
	}
	return out, nil
}

// UploadImageBytes uploads tightly-packed premultiplied RGBA8 or BGRA8 pixel bytes
// into the view's GPU image cache. len(data) must equal w*h*4.
func (v *Root) UploadImageBytes(w, h int, data []byte, format gpu.TextureFormat) (gpu.ImageHandle, error) {
	if v == nil || v.surf == nil {
		return gpu.ImageHandle{}, errViewNotAttached
	}
	if w <= 0 || h <= 0 {
		return gpu.ImageHandle{}, fmt.Errorf("ui: upload image bytes failed: invalid dimensions %dx%d", w, h)
	}
	imgFmt, err := imageBytesFormat(format)
	if err != nil {
		return gpu.ImageHandle{}, fmt.Errorf("ui: upload image bytes failed: %w", err)
	}
	want := int64(w) * int64(h) * 4
	if int64(len(data)) != want {
		return gpu.ImageHandle{}, fmt.Errorf("ui: upload image bytes failed: buffer length %d != %dx%dx4 (%d)", len(data), w, h, want)
	}
	out, ok := v.surf.Resources().Images.AllocHandle(w, h, w*4, imgFmt, data)
	if !ok {
		return gpu.ImageHandle{}, fmt.Errorf("ui: upload image bytes (%dx%d) failed: image cache full", w, h)
	}
	return out, nil
}

// UpdateImage replaces the pixel payload of an existing uploaded image handle in
// place without reallocating its GPU texture or changing h. img is converted to
// premultiplied RGBA8 (matching UploadImage) and must match h's existing
// dimensions and RGBA8Premul format. On success, the owning surface is marked
// dirty and woken so existing ui.Image nodes redraw the updated pixels.
func (v *Root) UpdateImage(h gpu.ImageHandle, img image.Image) error {
	if v == nil || v.surf == nil {
		return errViewNotAttached
	}
	if !h.Valid() {
		return errors.New("ui: update image failed: invalid handle")
	}
	w, hgt, pix, err := imageToPremulRGBA(img)
	if err != nil {
		return fmt.Errorf("ui: update image failed: %w", err)
	}
	imgs := v.surf.ResolvedResources().Images
	if imgs == nil {
		return fmt.Errorf("ui: update image failed: %w", igpu.ErrImageInvalidHandle)
	}
	if err := imgs.UpdateHandle(h, w, hgt, w*4, igpu.FormatRGBA8Premul, pix); err != nil {
		return fmt.Errorf("ui: update image failed: %w", err)
	}
	if !v.detached.Load() {
		v.surf.InvalidateResources()
	}
	return nil
}

// UpdateImageBytes replaces the pixel payload of an existing uploaded image handle
// in place without reallocating its GPU texture or changing h. w, hgt, and format
// must match h's existing dimensions and format, and len(data) must equal w*hgt*4.
// On success, the owning surface is marked dirty and woken so existing ui.Image
// nodes redraw the updated pixels.
func (v *Root) UpdateImageBytes(h gpu.ImageHandle, w, hgt int, data []byte, format gpu.TextureFormat) error {
	if v == nil || v.surf == nil {
		return errViewNotAttached
	}
	if !h.Valid() {
		return errors.New("ui: update image bytes failed: invalid handle")
	}
	if w <= 0 || hgt <= 0 {
		return fmt.Errorf("ui: update image bytes failed: invalid dimensions %dx%d", w, hgt)
	}
	imgFmt, err := imageBytesFormat(format)
	if err != nil {
		return fmt.Errorf("ui: update image bytes failed: %w", err)
	}
	want := int64(w) * int64(hgt) * 4
	if int64(len(data)) != want {
		return fmt.Errorf("ui: update image bytes failed: buffer length %d != %dx%dx4 (%d)", len(data), w, hgt, want)
	}
	imgs := v.surf.ResolvedResources().Images
	if imgs == nil {
		return fmt.Errorf("ui: update image bytes failed: %w", igpu.ErrImageInvalidHandle)
	}
	if err := imgs.UpdateHandle(h, w, hgt, w*4, imgFmt, data); err != nil {
		return fmt.Errorf("ui: update image bytes failed: %w", err)
	}
	if !v.detached.Load() {
		v.surf.InvalidateResources()
	}
	return nil
}

// DeleteImage removes a retained uploaded image handle.
func (v *Root) DeleteImage(h gpu.ImageHandle) bool {
	if v == nil || v.surf == nil {
		return false
	}
	imgs := v.surf.ResolvedResources().Images
	return imgs != nil && imgs.RemoveHandle(h)
}

// Resources manages GPU materials, shaders, external textures, and images for a View.
// All methods are safe for concurrent use across goroutines and remain valid across
// frames (including inside Use-retained Dispose hooks) until the owning View detaches.
type Resources interface {
	RegisterMaterial(desc gpu.MaterialDesc) (gpu.MaterialHandle, error)
	UpdateMaterial(h gpu.MaterialHandle, desc gpu.MaterialDesc) (gpu.MaterialHandle, error)
	DeleteMaterial(h gpu.MaterialHandle) bool
	UseShader(asset gpu.ShaderAsset) gpu.MaterialHandle
	RegisterTexture(desc gpu.ExternalTextureDesc) (gpu.TextureHandle, error)
	UpdateTexture(h gpu.TextureHandle, desc gpu.ExternalTextureDesc) (gpu.TextureHandle, error)
	DeleteTexture(h gpu.TextureHandle) bool
	UploadImage(img image.Image) (gpu.ImageHandle, error)
	UploadImageBytes(w, h int, data []byte, format gpu.TextureFormat) (gpu.ImageHandle, error)
	UpdateImage(h gpu.ImageHandle, img image.Image) error
	UpdateImageBytes(h gpu.ImageHandle, w, hgt int, data []byte, format gpu.TextureFormat) error
	DeleteImage(h gpu.ImageHandle) bool
}

// Resources returns the goroutine-safe GPU resource store for c's owning View,
// or nil if c is nil or detached. Unlike *Ctx itself, the returned Resources
// handle may be retained across frames and used from background goroutines or
// Use-disposal hooks.
func (c *Ctx) Resources() Resources {
	if c == nil || c.v == nil || c.v.detached.Load() {
		return nil
	}
	return c.v
}

package ui

import (
	"image"
	"image/color"
	"sync"
	"testing"

	"ekesti.dev/etch/gfx/gpu"
	igpu "ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/rt"
)

func TestColorExplicitTransparentAndIsZero(t *testing.T) {
	t.Parallel()
	var unset Color
	if !unset.IsZero() {
		t.Fatal("unset Color{} must have IsZero() == true")
	}
	if Transparent().IsZero() {
		t.Fatal("Transparent() must have IsZero() == false")
	}
	if RGBA(0, 0, 0, 0) != Transparent() {
		t.Fatalf("RGBA(0,0,0,0) = %+v != Transparent() %+v", RGBA(0, 0, 0, 0), Transparent())
	}
	if PremulRGBA(0, 0, 0, 0) != Transparent() {
		t.Fatalf("PremulRGBA(0,0,0,0) = %+v != Transparent() %+v", PremulRGBA(0, 0, 0, 0), Transparent())
	}
	if HexA(0x00000000) != Transparent() {
		t.Fatalf("HexA(0) = %+v != Transparent() %+v", HexA(0), Transparent())
	}
	if Hex(0xFF0000).WithAlpha(0) != Transparent() || Hex(0xFF0000).ScaleAlpha(0) != Transparent() {
		t.Fatal("WithAlpha(0)/ScaleAlpha(0) must equal Transparent()")
	}
	if bad, ok := ParseHex("not-a-color"); ok || !bad.IsZero() {
		t.Fatalf("ParseHex invalid returned (%+v, %v), want (zero, false)", bad, ok)
	}
	if Transparent() == unset {
		t.Fatal("Transparent() must not equal unset Color{}")
	}
}

func TestResourceErrorsAndUploadImagePremul(t *testing.T) {
	t.Parallel()

	// Unattached nil view returns descriptive errors and invokes OnRelease.
	var nilView *Root
	released := 0
	if _, err := nilView.RegisterMaterial(gpu.MaterialDesc{Name: "m", OnRelease: func() { released++ }}); err == nil {
		t.Fatal("expected error from nil View.RegisterMaterial")
	}
	if _, err := nilView.RegisterTexture(gpu.ExternalTextureDesc{Width: 1, Height: 1, OnRelease: func() { released++ }}); err == nil {
		t.Fatal("expected error from nil View.RegisterTexture")
	}
	if released != 2 {
		t.Fatalf("OnRelease called %d times, want 2", released)
	}

	surf := rt.NewSurface(nil, 100, 100, 1)
	v := newView(surf, func(c *Ctx) {}, RootOpts{DisableTasks: true})
	defer v.Detach()

	// Invalid texture dimensions & short software buffer return errors.
	if _, err := v.RegisterTexture(gpu.ExternalTextureDesc{Width: 0, Height: 4}); err == nil {
		t.Fatal("expected error for zero-width RegisterTexture")
	}
	if _, err := v.RegisterTexture(gpu.ExternalTextureDesc{
		Kind: gpu.ExternalHandleSoftwareBuffer, Width: 4, Height: 4,
		Format: gpu.TexFormatRGBA8Premul, CPUPixels: []byte{1, 2, 3, 4},
	}); err == nil {
		t.Fatal("expected error for short software texture buffer")
	}

	// DMA-BUF descriptor validation (single-plane legacy, NV12/I420 single-FD & per-plane FDs).
	dmaReleased := 0
	if _, err := v.RegisterTexture(gpu.ExternalTextureDesc{
		Kind: gpu.ExternalHandleDMABuf, Width: 16, Height: 16, Format: gpu.TexFormatRGBA8Premul,
		FD: -1, OnRelease: func() { dmaReleased++ },
	}); err == nil {
		t.Fatal("expected error for negative DMA-BUF FD")
	}
	if _, err := v.RegisterTexture(gpu.ExternalTextureDesc{
		Kind: gpu.ExternalHandleDMABuf, Width: 16, Height: 16, Format: gpu.TexFormatNV12,
		FD: 3, PlaneCount: 1, Strides: [4]uint32{16, 16}, OnRelease: func() { dmaReleased++ },
	}); err == nil {
		t.Fatal("expected error for NV12 DMA-BUF with PlaneCount=1")
	}
	if _, err := v.RegisterTexture(gpu.ExternalTextureDesc{
		Kind: gpu.ExternalHandleDMABuf, Width: 16, Height: 16, Format: gpu.TexFormatI420,
		HasPlaneFDs: true, PlaneFDs: [4]int32{3, 4, -1, -1}, Strides: [4]uint32{16, 8, 8},
		OnRelease: func() { dmaReleased++ },
	}); err == nil {
		t.Fatal("expected error for I420 DMA-BUF with invalid PlaneFDs[2]")
	}
	if dmaReleased != 3 {
		t.Fatalf("DMA-BUF validation failure OnRelease called %d times, want 3", dmaReleased)
	}
	thLegacy, err := v.RegisterTexture(gpu.ExternalTextureDesc{
		Kind: gpu.ExternalHandleDMABuf, Width: 16, Height: 16, Format: gpu.TexFormatBGRA8Premul, FD: 5,
	})
	if err != nil || !thLegacy.Valid() {
		t.Fatalf("legacy single-plane DMA-BUF RegisterTexture failed: %v", err)
	}
	thNV12, err := v.UpdateTexture(thLegacy, gpu.ExternalTextureDesc{
		Kind: gpu.ExternalHandleDMABuf, Width: 19, Height: 11, Format: gpu.TexFormatNV12,
		FD: 5, PlaneCount: 2, Strides: [4]uint32{32, 32}, Offsets: [4]uint32{0, 32 * 11},
		DRMModifier: 0, HasDRMModifier: true,
	})
	if err != nil || !thNV12.Valid() {
		t.Fatalf("NV12 single-FD DMA-BUF UpdateTexture failed: %v", err)
	}
	thI420, err := v.UpdateTexture(thNV12, gpu.ExternalTextureDesc{
		Kind: gpu.ExternalHandleDMABuf, Width: 19, Height: 11, Format: gpu.TexFormatI420,
		HasPlaneFDs: true, PlaneFDs: [4]int32{5, 6, 7, -1}, PlaneCount: 3,
		Strides: [4]uint32{32, 16, 16},
	})
	if err != nil || !thI420.Valid() {
		t.Fatalf("I420 per-plane FD DMA-BUF UpdateTexture failed: %v", err)
	}
	v.DeleteTexture(thI420)

	// Stale handle Update returns error.
	mat, err := v.RegisterMaterial(gpu.MaterialDesc{Name: "a"})
	if err != nil || !mat.Valid() {
		t.Fatalf("RegisterMaterial: %v", err)
	}
	if _, err := v.UpdateMaterial(gpu.MaterialHandle{}, gpu.MaterialDesc{Name: "bad"}); err == nil {
		t.Fatal("expected error for invalid handle UpdateMaterial")
	}
	mat2, err := v.UpdateMaterial(mat, gpu.MaterialDesc{Name: "b"})
	if err != nil || mat2 == mat {
		t.Fatalf("UpdateMaterial: err=%v mat=%+v mat2=%+v", err, mat, mat2)
	}
	if _, err := v.UpdateMaterial(mat, gpu.MaterialDesc{Name: "stale"}); err == nil {
		t.Fatal("expected error for stale handle UpdateMaterial")
	}

	// UploadImage converts non-premultiplied image.NRGBA to premultiplied RGBA8.
	if _, err := v.UploadImage(nil); err == nil {
		t.Fatal("expected error for nil UploadImage")
	}
	nrgba := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	nrgba.SetNRGBA(0, 0, color.NRGBA{R: 200, G: 100, B: 50, A: 128})
	ih, err := v.UploadImage(nrgba)
	if err != nil || !ih.Valid() {
		t.Fatalf("UploadImage(NRGBA): %v", err)
	}
	// Verify stored bytes are premultiplied (R≈100, G≈50, B≈25, A=128).
	var gotPix []byte
	v.surf.Resources().Images.ForEach(func(e igpu.ImageEntry) bool {
		gotPix = append([]byte(nil), e.Pix...)
		return false
	})
	if len(gotPix) != 4 || gotPix[3] != 128 || gotPix[0] < 98 || gotPix[0] > 102 || gotPix[1] < 48 || gotPix[1] > 52 {
		t.Fatalf("UploadImage(NRGBA) stored non-premultiplied pixels: %v, want ~[100 50 25 128]", gotPix)
	}

	// UploadImageBytes validates exact length and format.
	if _, err := v.UploadImageBytes(2, 2, make([]byte, 8), gpu.TexFormatRGBA8Premul); err == nil {
		t.Fatal("expected error for short UploadImageBytes buffer")
	}
	if _, err := v.UploadImageBytes(2, 2, make([]byte, 16), gpu.TexFormatNV12); err == nil {
		t.Fatal("expected error for YCbCr UploadImageBytes format")
	}
	ih2, err := v.UploadImageBytes(2, 2, make([]byte, 16), gpu.TexFormatBGRA8Premul)
	if err != nil || !ih2.Valid() {
		t.Fatalf("UploadImageBytes(BGRA8Premul): %v", err)
	}
}

func TestUpdateImageAndUpdateImageBytesAPIAndRace(t *testing.T) {
	t.Parallel()

	var nilView *Root
	if err := nilView.UpdateImage(gpu.ImageHandle{}, nil); err == nil {
		t.Fatal("expected error from nil View.UpdateImage")
	}
	if err := nilView.UpdateImageBytes(gpu.ImageHandle{}, 1, 1, make([]byte, 4), gpu.TexFormatRGBA8Premul); err == nil {
		t.Fatal("expected error from nil View.UpdateImageBytes")
	}

	surf := rt.NewSurface(nil, 100, 100, 1)
	v := newView(surf, func(c *Ctx) {}, RootOpts{DisableTasks: true})
	defer v.Detach()

	red := []byte{255, 0, 0, 255, 255, 0, 0, 255, 255, 0, 0, 255, 255, 0, 0, 255}
	blue := []byte{0, 0, 255, 255, 0, 0, 255, 255, 0, 0, 255, 255, 0, 0, 255, 255}
	h, err := v.UploadImageBytes(2, 2, red, gpu.TexFormatRGBA8Premul)
	if err != nil || !h.Valid() {
		t.Fatalf("UploadImageBytes: %v", err)
	}

	// Error paths: invalid handle, wrong dimensions, wrong format, short buffer, nil image.
	if err := v.UpdateImageBytes(gpu.ImageHandle{}, 2, 2, blue, gpu.TexFormatRGBA8Premul); err == nil {
		t.Fatal("expected error for invalid handle UpdateImageBytes")
	}
	if err := v.UpdateImageBytes(h, 4, 2, make([]byte, 32), gpu.TexFormatRGBA8Premul); err == nil {
		t.Fatal("expected error for mismatched dimensions UpdateImageBytes")
	}
	if err := v.UpdateImageBytes(h, 2, 2, blue, gpu.TexFormatBGRA8Premul); err == nil {
		t.Fatal("expected error for mismatched format UpdateImageBytes")
	}
	if err := v.UpdateImageBytes(h, 2, 2, blue, gpu.TexFormatNV12); err == nil {
		t.Fatal("expected error for unsupported format UpdateImageBytes")
	}
	if err := v.UpdateImageBytes(h, 2, 2, blue[:8], gpu.TexFormatRGBA8Premul); err == nil {
		t.Fatal("expected error for wrong buffer length UpdateImageBytes")
	}
	if err := v.UpdateImage(h, nil); err == nil {
		t.Fatal("expected error for nil UpdateImage")
	}
	if err := v.UpdateImage(h, image.NewRGBA(image.Rect(0, 0, 1, 1))); err == nil {
		t.Fatal("expected error for mismatched size UpdateImage")
	}

	// UpdateImageBytes in place preserves handle identity and updates bytes.
	if err := v.UpdateImageBytes(h, 2, 2, blue, gpu.TexFormatRGBA8Premul); err != nil {
		t.Fatalf("UpdateImageBytes: %v", err)
	}
	imgID := igpu.ImageID(h)
	ent, ok := v.surf.ResolvedResources().Images.Get(imgID, 0)
	if !ok || ent.Pix[0] != 0 || ent.Pix[2] != 255 || ent.Pix[3] != 255 {
		t.Fatalf("post-UpdateImageBytes entry = (%+v, %v), want blue", ent, ok)
	}

	// UpdateImage converts NRGBA to premultiplied RGBA8 in place.
	nrgba := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	for y := range 2 {
		for x := range 2 {
			nrgba.SetNRGBA(x, y, color.NRGBA{R: 200, G: 100, B: 50, A: 128})
		}
	}
	if err := v.UpdateImage(h, nrgba); err != nil {
		t.Fatalf("UpdateImage(NRGBA): %v", err)
	}
	ent2, ok := v.surf.ResolvedResources().Images.Get(imgID, 0)
	if !ok || ent2.Version <= ent.Version || ent2.Generation != ent.Generation ||
		ent2.Pix[3] != 128 || ent2.Pix[0] < 98 || ent2.Pix[0] > 102 {
		t.Fatalf("UpdateImage(NRGBA) entry = (%+v, %v), want premul ~[100 50 25 128]", ent2, ok)
	}

	// Concurrent goroutine-safe updates under -race.
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func(seed byte) {
			defer wg.Done()
			buf := make([]byte, 16)
			for i := range 40 {
				c := seed + byte(i)
				for p := 0; p < len(buf); p += 4 {
					buf[p], buf[p+1], buf[p+2], buf[p+3] = c, c, c, 255
				}
				if err := v.UpdateImageBytes(h, 2, 2, buf, gpu.TexFormatRGBA8Premul); err != nil {
					t.Errorf("concurrent UpdateImageBytes: %v", err)
					return
				}
			}
		}(byte(g * 29))
	}
	wg.Wait()

	// Original handle still deletes cleanly, and subsequent updates fail.
	if !v.DeleteImage(h) {
		t.Fatal("DeleteImage(h) failed after in-place updates")
	}
	if err := v.UpdateImageBytes(h, 2, 2, blue, gpu.TexFormatRGBA8Premul); err == nil {
		t.Fatal("expected error updating deleted image handle")
	}
	if err := v.UpdateImage(h, nrgba); err == nil {
		t.Fatal("expected error calling UpdateImage on deleted image handle")
	}
}

func TestDragPreviewBGRAConversion(t *testing.T) {
	t.Parallel()
	nrgba := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	nrgba.SetNRGBA(0, 0, color.NRGBA{R: 200, G: 100, B: 50, A: 128})
	bgra, w, h := dragPreviewBGRA(nrgba)
	if w != 1 || h != 1 || len(bgra) != 4 {
		t.Fatalf("dragPreviewBGRA dims=(%d,%d) len=%d", w, h, len(bgra))
	}
	// Expect premultiplied BGRA: B≈25, G≈50, R≈100, A=128.
	if bgra[3] != 128 || bgra[0] < 24 || bgra[0] > 26 || bgra[1] < 49 || bgra[1] > 51 || bgra[2] < 99 || bgra[2] > 101 {
		t.Fatalf("dragPreviewBGRA = %v, want ~[25 50 100 128]", bgra)
	}
}

type stubRTFlyout struct {
	onBeforeClose []func() bool
	onClosed      []func()
}

func (s *stubRTFlyout) Show(bool)                    {}
func (s *stubRTFlyout) Focus()                       {}
func (s *stubRTFlyout) SetAnchor([4]float64)         {}
func (s *stubRTFlyout) Invalidate()                  {}
func (s *stubRTFlyout) OnBeforeClose(fn func() bool) { s.onBeforeClose = append(s.onBeforeClose, fn) }
func (s *stubRTFlyout) OnClosed(fn func())           { s.onClosed = append(s.onClosed, fn) }
func (s *stubRTFlyout) Close() {
	for _, fn := range append([]func() bool{}, s.onBeforeClose...) {
		if !fn() {
			return
		}
	}
	for _, fn := range append([]func(){}, s.onClosed...) {
		fn()
	}
}

func TestFlyoutOnBeforeCloseAndOnClosedUnsubscribe(t *testing.T) {
	t.Parallel()
	sf := &stubRTFlyout{}
	v := newView(rt.NewSurface(nil, 100, 100, 1), func(c *Ctx) {}, RootOpts{DisableTasks: true})
	f := &Flyout{f: sf, view: v}
	sf.OnBeforeClose(f.handleBeforeClose)
	sf.OnClosed(f.handleClose)

	var a, b, beforeCalls int
	allowClose := false
	offBefore := f.OnBeforeClose(func() bool {
		beforeCalls++
		return allowClose
	})
	offA := f.OnClosed(func() { a++ })
	_ = f.OnClosed(func() { b++ })
	offA()

	// First Close is vetoed by OnBeforeClose returning false.
	f.Close()
	if beforeCalls != 1 || b != 0 || v.detached.Load() {
		t.Fatalf("expected vetoed close to keep flyout open: beforeCalls=%d b=%d detached=%v", beforeCalls, b, v.detached.Load())
	}

	// Unsubscribing the veto allows Close to proceed and fire OnClosed.
	offBefore()
	f.Close()

	if a != 0 || b != 1 || !v.detached.Load() {
		t.Fatalf("Flyout OnClosed counts: a=%d b=%d detached=%v, want a=0 b=1 detached=true", a, b, v.detached.Load())
	}
}

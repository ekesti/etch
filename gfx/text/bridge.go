package text

import (
	"sync"

	"ekesti.dev/etch/internal/gfx/atlas"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gfx/textbridge"
)

func init() {
	textbridge.Atlases = func(sys any) (mask, shape, color *atlas.PagedAtlas, locker sync.Locker) {
		s, _ := sys.(*System)
		if s == nil {
			return nil, nil, nil, nil
		}
		var l sync.Locker
		if s.pool != nil {
			l = s.pool.RLocker()
		}
		return s.maskAtlas, s.shapeAtlas, s.colorAtlas, l
	}
	textbridge.Lock = func(sys any) {
		if s, _ := sys.(*System); s != nil {
			s.lock()
		}
	}
	textbridge.Unlock = func(sys any) {
		if s, _ := sys.(*System); s != nil {
			s.unlock()
		}
	}
	textbridge.ShadeOf = func(r, g, b uint8) uint8 {
		return uint8(shadeOf(r, g, b))
	}
	packGlyph := func(s *System, img glyphImg) textbridge.GlyphRaster {
		if !img.OK || img.W == 0 || img.H == 0 {
			return textbridge.GlyphRaster{}
		}
		ak := img.atlasKind()
		pa := s.maskAtlas
		if ak == scene.AtlasColor {
			pa = s.colorAtlas
		} else if ak == scene.AtlasShape {
			pa = s.shapeAtlas
		}
		pw, ph := float32(1), float32(1)
		if pa != nil {
			if pg := pa.Page(atlas.PageID(img.Page)); pg != nil && pg.W > 0 && pg.H > 0 {
				pw, ph = float32(pg.W), float32(pg.H)
			}
		}
		return textbridge.GlyphRaster{
			X: img.X, Y: img.Y, W: img.W, H: img.H,
			PageW: pw, PageH: ph,
			Left: img.Left, Top: img.Top,
			Page: img.Page, AtlasKind: ak,
			Colored: img.Colored, Subpixel: img.Subpixel, OK: true,
		}
	}
	textbridge.GlyphRetainedLocked = func(sys any, font any, id uint32, scale float32, shade uint8, opaque bool) textbridge.GlyphRaster {
		s, _ := sys.(*System)
		f, _ := font.(*Font)
		if s == nil || f == nil {
			return textbridge.GlyphRaster{}
		}
		return packGlyph(s, s.glyphRetainedBatchLocked(f, id, scale, glyphShade(shade), opaque))
	}
	textbridge.GlyphAtLocked = func(sys any, font any, id uint32, scale, penPx float32, shade uint8, opaque bool) textbridge.GlyphRaster {
		s, _ := sys.(*System)
		f, _ := font.(*Font)
		if s == nil || f == nil {
			return textbridge.GlyphRaster{}
		}
		return packGlyph(s, s.glyphAtBatchLocked(f, id, scale, penPx, glyphShade(shade), opaque))
	}
	textbridge.BaselineLocked = func(sys any, yPx float32) float32 {
		s, _ := sys.(*System)
		if s == nil {
			return yPx
		}
		return s.baselineLocked(yPx)
	}
	textbridge.NewSystemWithPool = func(maxMaskPages, maxPageSize int) any {
		return newWithOptions(atlasPoolOptions{MaxMaskPages: maxMaskPages, MaxPageSize: maxPageSize})
	}
	textbridge.NewNonConcurrentSystem = func() any {
		s := New()
		s.mu.Lock()
		e := s.engine()
		s.concurrentRaster = false
		s.engBox.Store(&engineBox{e: e, concurrent: false})
		s.mu.Unlock()
		return s
	}
	textbridge.BeginPoolFrame = func(sys any) {
		if s, _ := sys.(*System); s != nil && s.pool != nil {
			s.pool.BeginFrame()
		}
	}
	textbridge.EndPoolFrame = func(sys any) {
		if s, _ := sys.(*System); s != nil && s.pool != nil {
			s.pool.EndFrame()
		}
	}
	textbridge.ResetUnpinnedMask = func(sys any) {
		if s, _ := sys.(*System); s != nil && s.pool != nil && s.pool.Mask != nil {
			s.pool.Mask.ResetUnpinnedPage()
		}
	}
	textbridge.BeginFrame = func(sys any) {
		if s, _ := sys.(*System); s != nil {
			s.beginFrame()
		}
	}
	textbridge.EndFrame = func(sys any) {
		if s, _ := sys.(*System); s != nil {
			s.endFrame()
		}
	}
	textbridge.Full = func(sys any) bool {
		if s, _ := sys.(*System); s != nil {
			return s.full()
		}
		return false
	}
	textbridge.MakeRoom = func(sys any) {
		if s, _ := sys.(*System); s != nil {
			s.makeRoom()
		}
	}
	textbridge.TransientUses = func(sys any) uint64 {
		if s, _ := sys.(*System); s != nil {
			return s.transientUses()
		}
		return 0
	}
	textbridge.RepackEpoch = func(sys any) uint64 {
		if s, _ := sys.(*System); s != nil {
			return s.repackEpoch()
		}
		return 0
	}
	textbridge.CloseEngine = func(sys any) {
		if s, _ := sys.(*System); s != nil {
			s.closeEngine()
		}
	}
	textbridge.Reuse = func(sys any) {
		if s, _ := sys.(*System); s != nil {
			s.reuse()
		}
	}
}

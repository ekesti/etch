// Package textbridge connects public gfx/text with internal rendering packages
// (ui, internal/rt) without exposing internal/gfx/atlas, internal/gfx/scene, or
// internal/gfx/gpu types on gfx/text's public API surface.
package textbridge

import (
	"log/slog"
	"sync"

	"ekesti.dev/etch/internal/gfx/atlas"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/logging"
)

// NewLogger binds the native backend without exposing a shared logger.
func NewLogger(backend string) *slog.Logger {
	return logging.New("Text").With("backend", backend)
}

// GlyphRaster holds atlas placement metrics for one rasterized glyph.
type GlyphRaster struct {
	X, Y, W, H   uint16
	PageW, PageH float32
	Left, Top    float32
	Page         uint16
	AtlasKind    scene.AtlasKind
	Colored      bool
	Subpixel     bool
	OK           bool
}

// Hooks registered by package gfx/text at init time.
var (
	Atlases             func(sys any) (mask, shape, color *atlas.PagedAtlas, locker sync.Locker)
	Lock                func(sys any)
	Unlock              func(sys any)
	ShadeOf             func(r, g, b uint8) uint8
	GlyphRetainedLocked func(sys any, font any, id uint32, scale float32, shade uint8, opaque bool) GlyphRaster
	GlyphAtLocked       func(sys any, font any, id uint32, scale, penPx float32, shade uint8, opaque bool) GlyphRaster
	BaselineLocked      func(sys any, yPx float32) float32
	NewSystemWithPool      func(maxMaskPages, maxPageSize int) any
	NewNonConcurrentSystem func() any
	BeginPoolFrame         func(sys any)
	EndPoolFrame           func(sys any)
	ResetUnpinnedMask      func(sys any)
	BeginFrame             func(sys any)
	EndFrame               func(sys any)
	Full                   func(sys any) bool
	MakeRoom               func(sys any)
	TransientUses          func(sys any) uint64
	RepackEpoch            func(sys any) uint64
	CloseEngine            func(sys any)
	Reuse                  func(sys any)
)

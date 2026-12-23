package gpu

import (
	"math"
	"testing"
)

func TestGFX17ImageCacheCloneVolatileNoUnderflowAndPutOverwriteEvict(t *testing.T) {
	c := NewImageCache(1 << 20)
	var evicted []struct {
		id  uint16
		gen uint64
	}
	c.SetOnEvict(func(id uint16, gen uint64) {
		evicted = append(evicted, struct {
			id  uint16
			gen uint64
		}{id: id, gen: gen})
	})

	pix := make([]byte, 4*4*4)
	gen1 := c.Put(1, 4, 4, 0, FormatRGBA8Premul, pix)
	if gen1 == 0 {
		t.Fatal("Put failed")
	}
	// Mark entry 1 volatile in source cache (Simulate TrimToBudget/DemoteToVolatile).
	c.mu.Lock()
	idx := c.index[1]
	c.nodes[idx].entry.Volatile = true
	c.volatileAmt += c.nodes[idx].entry.ByteSize
	c.mu.Unlock()

	// Clone must clear Volatile so Get/Touch on clone never underflows out.volatileAmt!
	clone := c.Clone()
	if _, ok := clone.Get(1, gen1); !ok {
		t.Fatal("clone.Get(1, gen1) failed")
	}
	clone.mu.RLock()
	volAmt := clone.volatileAmt
	clone.mu.RUnlock()
	if volAmt != 0 {
		t.Fatalf("clone.volatileAmt = %d, want 0 (must not underflow uint64)", volAmt)
	}

	// Put overwriting existing ID with new generation must notify onEvict with (id, gen1).
	gen2 := c.Put(1, 4, 4, 0, FormatRGBA8Premul, pix)
	if gen2 == gen1 {
		t.Fatal("expected Put overwrite to advance generation")
	}
	if len(evicted) != 1 || evicted[0].id != 1 || evicted[0].gen != gen1 {
		t.Fatalf("expected onEvict(1, %d) on Put overwrite, got %+v", gen1, evicted)
	}
}

func TestGFX18ImageAndExternalTextureOverflowDimensionsRejected(t *testing.T) {
	tiny := make([]byte, 16)
	// Overflowing width * bpp or stride * (height-1) must be rejected cleanly.
	if _, _, _, ok := validateImageInput(math.MaxInt/2, 2, 0, FormatRGBA8Premul, tiny); ok {
		t.Fatal("validateImageInput accepted overflowing width*bpp")
	}
	if _, _, _, ok := validateImageInput(1<<30, 1<<30, 0, FormatRGBA8Premul, tiny); ok {
		t.Fatal("validateImageInput accepted overflowing stride*height")
	}

	if _, ok := CPUPlanes(&ExternalTextureDesc{Width: math.MaxInt / 2, Height: 2, CPUPixels: tiny}); ok {
		t.Fatal("CPUPlanes accepted overflowing BGRA8 width")
	}
	if _, ok := CPUPlanes(&ExternalTextureDesc{Width: 1 << 30, Height: 1 << 30, CPUPixels: tiny}); ok {
		t.Fatal("CPUPlanes accepted overflowing BGRA8 buffer size")
	}
	if _, ok := CPUPlanes(&ExternalTextureDesc{Width: math.MaxInt, Height: 2, Format: TexFormatNV12, CPUPixels: tiny, CPUChroma: tiny}); ok {
		t.Fatal("CPUPlanes accepted overflowing NV12 chroma stride")
	}
}

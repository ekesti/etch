package gpu

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
)

var (
	// ErrImageInvalidHandle reports an invalid, stale, deleted, or evicted ImageHandle.
	ErrImageInvalidHandle = errors.New("gpu: invalid or stale image handle")
	// ErrImageInvalidInput reports invalid image dimensions, stride, or buffer length.
	ErrImageInvalidInput = errors.New("gpu: invalid image dimensions or buffer")
	// ErrImageDimensionsMismatch reports UpdateHandle dimensions differing from the resident entry.
	ErrImageDimensionsMismatch = errors.New("gpu: image dimensions mismatch")
	// ErrImageFormatMismatch reports UpdateHandle format differing from the resident entry.
	ErrImageFormatMismatch = errors.New("gpu: image format mismatch")
)

// DefaultImageCacheBudget caps decoded image backing storage at 128 MiB.
const DefaultImageCacheBudget uint64 = 128 * 1024 * 1024

// ImageFormat describes the channel layout of an ImageCache entry.
type ImageFormat uint8

const (
	FormatRGBA8Premul ImageFormat = iota
	FormatBGRA8Premul
	FormatA8
)

// BytesPerPixel returns the pixel stride in bytes for f.
func (f ImageFormat) BytesPerPixel() int {
	if f == FormatA8 {
		return 1
	}
	return 4
}

func (f ImageFormat) String() string {
	switch f {
	case FormatRGBA8Premul:
		return "rgba8"
	case FormatBGRA8Premul:
		return "bgra8"
	case FormatA8:
		return "a8"
	default:
		return fmt.Sprintf("format(%d)", f)
	}
}

// ImageEntry holds CPU-retained pixels and lifecycle metadata for an image ID.
type ImageEntry struct {
	Pix        []byte
	Generation uint64
	Version    uint64
	LastFrame  uint64
	ByteSize   uint64
	Width      int
	Height     int
	Stride     int
	Pinned     int32
	ID         uint16
	Format     ImageFormat
	Volatile   bool
}

type evictedItem struct {
	id  uint16
	gen uint64
}

type lruNode struct {
	entry ImageEntry
	prev  int32
	next  int32
	inUse bool
}

// ImageCache manages decoded image resources under a bounded byte budget with
// O(1) LRU tracking, explicit pinning, and residency-aware trimming.
type ImageCache struct {
	mu          sync.RWMutex
	budget      uint64
	usedBytes   uint64
	usedAtomic  atomic.Uint64
	frame       atomic.Uint64
	nextGen     uint64
	nextID      uint16
	evictions   uint64
	evictEpoch  atomic.Uint64
	writeEpoch  atomic.Uint64
	onEvict     func(id uint16, gen uint64)
	index       map[uint16]int32
	nodes       []lruNode
	freeList    []int32
	head        int32
	tail        int32
	volatileAmt uint64
}

// NewImageCache allocates an ImageCache bounded by budgetBytes (defaults to 128 MiB if <= 0).
func NewImageCache(budgetBytes uint64) *ImageCache {
	if budgetBytes == 0 {
		budgetBytes = DefaultImageCacheBudget
	}
	return &ImageCache{
		budget:  budgetBytes,
		nextGen: 1,
		nextID:  1,
		index:   make(map[uint16]int32, 64),
		head:    -1,
		tail:    -1,
	}
}

// SetOnEvict registers a callback invoked after internal eviction locks are released.
func (c *ImageCache) SetOnEvict(fn func(id uint16, gen uint64)) {
	c.mu.Lock()
	c.onEvict = fn
	c.mu.Unlock()
}

func notifyEvict(fn func(uint16, uint64), ev []evictedItem) {
	for _, it := range ev {
		fn(it.id, it.gen)
	}
}

// Budget returns the configured maximum cache size in bytes.
func (c *ImageCache) Budget() uint64 {
	c.mu.RLock()
	b := c.budget
	c.mu.RUnlock()
	return b
}

// UsedBytes returns the total pixel bytes currently stored lock-free in O(1).
func (c *ImageCache) UsedBytes() uint64 {
	if c == nil {
		return 0
	}
	return c.usedAtomic.Load()
}

// AdvanceFrame increments ImageCache's unified monotonic frame clock and returns
// the new frame number lock-free.
func (c *ImageCache) AdvanceFrame() uint64 {
	if c == nil {
		return 0
	}
	return c.frame.Add(1)
}

// Frame returns ImageCache's unified monotonic frame counter lock-free.
func (c *ImageCache) Frame() uint64 {
	if c == nil {
		return 0
	}
	return c.frame.Load()
}

// Evictions returns the cumulative count of evicted entries.
func (c *ImageCache) Evictions() uint64 {
	c.mu.RLock()
	e := c.evictions
	c.mu.RUnlock()
	return e
}

// EvictEpoch returns a monotonic counter incremented on every removal/eviction,
// letting GPU backends skip dead-texture map sweeps in steady state.
func (c *ImageCache) EvictEpoch() uint64 {
	return c.evictEpoch.Load()
}

// WriteEpoch returns a monotonic counter incremented on every insert, replace,
// removal, or eviction, letting stream observers skip image scans on steady frames.
func (c *ImageCache) WriteEpoch() uint64 {
	if c == nil {
		return 0
	}
	return c.writeEpoch.Load()
}

// Clone returns an independent shallow-pixel ImageCache snapshot safe for concurrent
// read-only rendering off the mutating thread (entries share immutable Pix backing slices).
func (c *ImageCache) Clone() *ImageCache {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := NewImageCache(c.budget)
	out.frame.Store(c.frame.Load())
	out.nextGen = c.nextGen
	out.nextID = c.nextID
	for _, node := range c.nodes {
		if !node.inUse {
			continue
		}
		e := node.entry
		idx := out.allocNode()
		out.nodes[idx].entry = e
		out.nodes[idx].entry.Pinned = 0
		out.nodes[idx].entry.Volatile = false
		out.index[e.ID] = idx
		out.insertFront(idx)
		out.usedBytes += e.ByteSize
	}
	out.usedAtomic.Store(out.usedBytes)
	return out
}

// ForEach iterates live entries in MRU-to-LRU order under RLock without mutating
// access timestamps or LRU ordering. Returning false from fn stops iteration early.
func (c *ImageCache) ForEach(fn func(ImageEntry) bool) {
	if c == nil || fn == nil {
		return
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	for cur := c.head; cur >= 0; cur = c.nodes[cur].next {
		if !fn(c.nodes[cur].entry) {
			return
		}
	}
}

// Has reports whether id is currently resident (and matches gen when gen != 0).
func (c *ImageCache) Has(id uint16, gen uint64) bool {
	c.mu.RLock()
	idx, ok := c.index[id]
	match := ok && (gen == 0 || c.nodes[idx].entry.Generation == gen)
	c.mu.RUnlock()
	return match
}

// Len returns the number of resident image entries.
func (c *ImageCache) Len() int {
	c.mu.RLock()
	n := len(c.index)
	c.mu.RUnlock()
	return n
}

func validateImageInput(width, height, stride int, format ImageFormat, pix []byte) (effStride, minStride int, byteSize uint64, ok bool) {
	if width <= 0 || height <= 0 {
		return 0, 0, 0, false
	}
	bpp := format.BytesPerPixel()
	if bpp <= 0 || width > math.MaxInt/bpp {
		return 0, 0, 0, false
	}
	minStride = width * bpp
	if stride <= 0 {
		stride = minStride
	}
	if stride < minStride {
		return 0, 0, 0, false
	}
	if height > 1 && uint64(height-1) > uint64(math.MaxUint64-uint64(minStride))/uint64(stride) {
		return 0, 0, 0, false
	}
	needed := uint64(stride)*uint64(height-1) + uint64(minStride)
	if uint64(len(pix)) < needed {
		return 0, 0, 0, false
	}
	if uint64(height) > math.MaxUint64/uint64(minStride) {
		return 0, 0, 0, false
	}
	return stride, minStride, uint64(minStride) * uint64(height), true
}

func (c *ImageCache) allocUnusedIDLocked() (uint16, bool) {
	start := c.nextID
	if start == 0 {
		start = 1
	}
	cand := start
	for range 65535 {
		if cand != 0 {
			if _, used := c.index[cand]; !used {
				next := cand + 1
				if next == 0 {
					next = 1
				}
				c.nextID = next
				return cand, true
			}
		}
		cand++
		if cand == 0 {
			cand = 1
		}
	}
	return 0, false
}

func (c *ImageCache) putLocked(id uint16, width, height, stride, minStride int, byteSize uint64, format ImageFormat, pix []byte, pinned bool, ev *[]evictedItem) uint64 {
	gen := c.nextGen
	c.nextGen++
	return c.putLockedWithGen(id, gen, width, height, stride, minStride, byteSize, format, pix, pinned, ev)
}

func (c *ImageCache) putLockedWithGen(id uint16, gen uint64, width, height, stride, minStride int, byteSize uint64, format ImageFormat, pix []byte, pinned bool, ev *[]evictedItem) uint64 {
	if gen == 0 {
		gen = c.nextGen
		c.nextGen++
	} else if gen >= c.nextGen {
		c.nextGen = gen + 1
	}

	var idx int32
	if existing, ok := c.index[id]; ok {
		idx = existing
		n := &c.nodes[idx]
		c.usedBytes -= n.entry.ByteSize
		if n.entry.Volatile {
			c.volatileAmt -= n.entry.ByteSize
			n.entry.Volatile = false
		}
		// Replacing an existing entry with a new generation invalidates prior generation references on backends.
		if n.entry.Generation != gen {
			c.evictEpoch.Add(1)
			if ev != nil && c.onEvict != nil {
				*ev = append(*ev, evictedItem{id: id, gen: n.entry.Generation})
			}
		}
		c.moveToFront(idx)
	} else {
		idx = c.allocNode()
		c.index[id] = idx
		c.insertFront(idx)
	}

	e := &c.nodes[idx].entry
	e.ID = id
	e.Width = width
	e.Height = height
	e.Stride = minStride
	e.Format = format
	e.Generation = gen
	if e.Version++; e.Version == 0 {
		e.Version = 1
	}
	e.LastFrame = c.frame.Load()
	e.ByteSize = byteSize
	if pinned {
		e.Pinned++
		e.Volatile = false
	}
	// Always allocate a fresh slice so concurrent snapshots returned by Get are never mutated in place.
	e.Pix = make([]byte, byteSize)
	if stride == minStride {
		copy(e.Pix, pix[:byteSize])
	} else {
		for y := 0; y < height; y++ {
			copy(e.Pix[y*minStride:(y+1)*minStride], pix[y*stride:y*stride+minStride])
		}
	}
	c.usedBytes += byteSize
	var evOut *[]evictedItem
	if c.onEvict != nil {
		evOut = ev
	}
	c.evictOverflowLocked(id, evOut)
	c.usedAtomic.Store(c.usedBytes)
	c.writeEpoch.Add(1)
	return gen
}

// PutSnapshot inserts or updates id with an explicit external generation (when
// nonzero) so a mirror/replay ImageCache stays generation-exact with its source.
func (c *ImageCache) PutSnapshot(id uint16, gen uint64, width, height, stride int, format ImageFormat, pix []byte) bool {
	if c == nil || id == 0 {
		return false
	}
	effStride, minStride, byteSize, ok := validateImageInput(width, height, stride, format, pix)
	if !ok {
		return false
	}
	var evBuf [16]evictedItem
	ev := evBuf[:0]

	c.mu.Lock()
	c.putLockedWithGen(id, gen, width, height, effStride, minStride, byteSize, format, pix, false, &ev)
	fn := c.onEvict
	c.mu.Unlock()

	if fn != nil && len(ev) > 0 {
		notifyEvict(fn, ev)
	}
	return true
}

func (c *ImageCache) allocAndPut(width, height, stride int, format ImageFormat, pix []byte, pinned bool) (ImageHandle, bool) {
	effStride, minStride, byteSize, ok := validateImageInput(width, height, stride, format, pix)
	if !ok {
		return ImageHandle{}, false
	}
	var evBuf [16]evictedItem
	ev := evBuf[:0]

	c.mu.Lock()
	picked, ok := c.allocUnusedIDLocked()
	if !ok {
		c.mu.Unlock()
		return ImageHandle{}, false
	}
	gen := c.putLocked(picked, width, height, effStride, minStride, byteSize, format, pix, pinned, &ev)
	fn := c.onEvict
	c.mu.Unlock()

	if fn != nil && len(ev) > 0 {
		notifyEvict(fn, ev)
	}
	return MakeImageHandle(picked, gen), true
}

// Put inserts or replaces image id, copying pix tightly and bumping Generation.
// When tight packing shrinks memory or existing capacity suffices, buffers are reused.
func (c *ImageCache) Put(id uint16, width, height, stride int, format ImageFormat, pix []byte) uint64 {
	if id == 0 {
		return 0
	}
	effStride, minStride, byteSize, ok := validateImageInput(width, height, stride, format, pix)
	if !ok {
		return 0
	}

	var evBuf [16]evictedItem
	ev := evBuf[:0]

	c.mu.Lock()
	gen := c.putLocked(id, width, height, effStride, minStride, byteSize, format, pix, false, &ev)
	fn := c.onEvict
	c.mu.Unlock()

	if fn != nil && len(ev) > 0 {
		notifyEvict(fn, ev)
	}
	return gen
}

// AllocHandle atomically selects an unused non-zero image ID, stores the decoded pixels,
// and returns a generational ImageHandle (false if invalid inputs or ID space full).
func (c *ImageCache) AllocHandle(width, height, stride int, format ImageFormat, pix []byte) (ImageHandle, bool) {
	return c.allocAndPut(width, height, stride, format, pix, false)
}

// AllocPinned atomically allocates an unused ID, inserts the pixels, and pins the entry
// under a single lock so concurrent trims cannot evict it before pinning.
func (c *ImageCache) AllocPinned(width, height, stride int, format ImageFormat, pix []byte) (ImageHandle, bool) {
	return c.allocAndPut(width, height, stride, format, pix, true)
}

// UpdateHandle replaces the pixel payload of an existing resident entry in place
// while preserving its ImageHandle (ID and Generation). Dimensions and format must
// match the resident entry; Version and WriteEpoch are incremented so GPU backends
// re-upload into their existing texture without reallocating handles or slots.
func (c *ImageCache) UpdateHandle(h ImageHandle, width, height, stride int, format ImageFormat, pix []byte) error {
	if c == nil {
		return ErrImageInvalidHandle
	}
	id, gen := ImageHandleParts(h)
	if id == 0 || gen == 0 {
		return ErrImageInvalidHandle
	}
	effStride, minStride, byteSize, ok := validateImageInput(width, height, stride, format, pix)
	if !ok {
		return ErrImageInvalidInput
	}

	c.mu.Lock()
	idx, exists := c.index[id]
	if !exists || c.nodes[idx].entry.Generation != gen {
		c.mu.Unlock()
		return ErrImageInvalidHandle
	}
	e := &c.nodes[idx].entry
	if e.Width != width || e.Height != height {
		wantW, wantH := e.Width, e.Height
		c.mu.Unlock()
		return fmt.Errorf("%w: got %dx%d, want %dx%d", ErrImageDimensionsMismatch, width, height, wantW, wantH)
	}
	if e.Format != format {
		wantFmt := e.Format
		c.mu.Unlock()
		return fmt.Errorf("%w: got %s, want %s", ErrImageFormatMismatch, format, wantFmt)
	}

	// Always allocate a fresh slice so concurrent snapshots returned by Get are never mutated in place.
	buf := make([]byte, byteSize)
	if effStride == minStride {
		copy(buf, pix[:byteSize])
	} else {
		for y := 0; y < height; y++ {
			copy(buf[y*minStride:(y+1)*minStride], pix[y*effStride:y*effStride+minStride])
		}
	}
	e.Pix = buf
	e.Stride = minStride
	if e.Version++; e.Version == 0 {
		e.Version = 1
	}
	e.LastFrame = c.frame.Load()
	if e.Volatile {
		c.volatileAmt -= e.ByteSize
		e.Volatile = false
	}
	c.moveToFront(idx)
	c.writeEpoch.Add(1)
	c.mu.Unlock()
	return nil
}

// Handle returns the current ImageHandle for id if resident.
func (c *ImageCache) Handle(id uint16) (ImageHandle, bool) {
	c.mu.RLock()
	idx, ok := c.index[id]
	if !ok {
		c.mu.RUnlock()
		return ImageHandle{}, false
	}
	gen := c.nodes[idx].entry.Generation
	c.mu.RUnlock()
	return MakeImageHandle(id, gen), true
}

// RemoveHandle deletes h only when its generation still matches the resident entry.
func (c *ImageCache) RemoveHandle(h ImageHandle) bool {
	id, gen := ImageHandleParts(h)
	if id == 0 || gen == 0 {
		return false
	}
	c.mu.Lock()
	idx, ok := c.index[id]
	if !ok || c.nodes[idx].entry.Generation != gen {
		c.mu.Unlock()
		return false
	}
	hasEvict := c.onEvict != nil
	item := c.removeNodeLocked(idx)
	c.compactEmptyLocked()
	fn := c.onEvict
	c.mu.Unlock()
	if hasEvict && fn != nil {
		fn(item.id, item.gen)
	}
	return true
}

// UnpinAndRemove atomically decrements h's pin count and removes it if unpinned,
// verifying generation match under a single lock.
func (c *ImageCache) UnpinAndRemove(h ImageHandle) bool {
	id, gen := ImageHandleParts(h)
	if c == nil || id == 0 || gen == 0 {
		return false
	}
	c.mu.Lock()
	idx, ok := c.index[id]
	if !ok || c.nodes[idx].entry.Generation != gen {
		c.mu.Unlock()
		return false
	}
	if c.nodes[idx].entry.Pinned > 0 {
		c.nodes[idx].entry.Pinned--
	}
	if c.nodes[idx].entry.Pinned > 0 {
		c.mu.Unlock()
		return true
	}
	hasEvict := c.onEvict != nil
	item := c.removeNodeLocked(idx)
	c.compactEmptyLocked()
	fn := c.onEvict
	c.mu.Unlock()
	if hasEvict && fn != nil {
		fn(item.id, item.gen)
	}
	return true
}

// Touch marks id as recently used at frame (or ImageCache.Frame() when 0) without mutating pixels.
func (c *ImageCache) Touch(id uint16, frame uint64) bool {
	if frame == 0 {
		frame = c.frame.Load()
	}
	c.mu.Lock()
	idx, ok := c.index[id]
	if !ok {
		c.mu.Unlock()
		return false
	}
	e := &c.nodes[idx].entry
	e.LastFrame = frame
	if e.Volatile {
		e.Volatile = false
		c.volatileAmt -= e.ByteSize
	}
	c.moveToFront(idx)
	c.mu.Unlock()
	return true
}

// Get returns a snapshot copy of the entry metadata (including its backing slice
// header) and updates LastFrame/LRU position. The returned Pix slice remains
// valid until the entry is updated or evicted.
func (c *ImageCache) Get(id uint16, frame uint64) (ImageEntry, bool) {
	if frame == 0 {
		frame = c.frame.Load()
	}
	c.mu.RLock()
	idx, ok := c.index[id]
	if !ok {
		c.mu.RUnlock()
		return ImageEntry{}, false
	}
	e := c.nodes[idx].entry
	c.mu.RUnlock()

	if frame != 0 && (e.Volatile || e.LastFrame == 0 || (frame > e.LastFrame && frame-e.LastFrame >= 16+uint64(id&15))) {
		c.Touch(id, frame)
		e.LastFrame = frame
		e.Volatile = false
	}
	return e, true
}

// Pin increments the refcount pin on id so budget trims skip it.
func (c *ImageCache) Pin(id uint16) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	idx, ok := c.index[id]
	if !ok {
		return false
	}
	c.nodes[idx].entry.Pinned++
	if c.nodes[idx].entry.Volatile {
		c.nodes[idx].entry.Volatile = false
		c.volatileAmt -= c.nodes[idx].entry.ByteSize
	}
	return true
}

// Unpin decrements the refcount pin on id (clamped at 0).
func (c *ImageCache) Unpin(id uint16) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	idx, ok := c.index[id]
	if !ok {
		return false
	}
	if c.nodes[idx].entry.Pinned > 0 {
		c.nodes[idx].entry.Pinned--
	}
	return true
}

// Delete removes id immediately.
func (c *ImageCache) Delete(id uint16) bool {
	c.mu.Lock()
	idx, ok := c.index[id]
	if !ok {
		c.mu.Unlock()
		return false
	}
	var item evictedItem
	hasEvict := c.onEvict != nil
	item = c.removeNodeLocked(idx)
	c.compactEmptyLocked()
	fn := c.onEvict
	c.mu.Unlock()
	if hasEvict && fn != nil {
		fn(item.id, item.gen)
	}
	return true
}

// MarkColdVolatile flags unpinned entries untouched for more than maxAge frames
// as Volatile and returns the count and bytes marked.
func (c *ImageCache) MarkColdVolatile(curFrame, maxAge uint64) (marked int, bytes uint64) {
	if curFrame == 0 {
		curFrame = c.frame.Load()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for cur := c.tail; cur >= 0; cur = c.nodes[cur].prev {
		e := &c.nodes[cur].entry
		if e.Pinned > 0 {
			continue
		}
		if curFrame >= e.LastFrame && curFrame-e.LastFrame >= maxAge && !e.Volatile {
			e.Volatile = true
			c.volatileAmt += e.ByteSize
			marked++
			bytes += e.ByteSize
		}
	}
	return marked, bytes
}

// TrimTo evicts LRU unpinned entries (preferring volatile entries first) until
// UsedBytes <= targetBytes or no unpinned entries remain.
func (c *ImageCache) TrimTo(targetBytes uint64) (evicted int, reclaimed uint64) {
	var evBuf [16]evictedItem
	ev := evBuf[:0]
	c.mu.Lock()
	var evOut *[]evictedItem
	if c.onEvict != nil {
		evOut = &ev
	}
	evicted, reclaimed = c.trimToLocked(targetBytes, 0, evOut)
	fn := c.onEvict
	c.mu.Unlock()
	if fn != nil && len(ev) > 0 {
		notifyEvict(fn, ev)
	}
	return evicted, reclaimed
}

// SetResidency applies tiered cache policy:
//   - Active / Tier1A: keep resident
//   - Tier1B: mark cold (> 60 frames) entries volatile and trim overflow > 50% budget
//   - Hidden: mark all unpinned entries volatile and trim to 25% budget
//   - LowMemory: flush all unpinned entries immediately
func (c *ImageCache) SetResidency(tier ResidencyTier, curFrame uint64) (evicted int, reclaimed uint64) {
	if curFrame == 0 {
		curFrame = c.frame.Load()
	}
	var evBuf [16]evictedItem
	ev := evBuf[:0]
	c.mu.Lock()
	var evOut *[]evictedItem
	if c.onEvict != nil {
		evOut = &ev
	}

	switch tier {
	case ResidencyActive, ResidencyTier1A:
		c.mu.Unlock()
		return 0, 0
	case ResidencyTier1B:
		for cur := c.tail; cur >= 0; cur = c.nodes[cur].prev {
			e := &c.nodes[cur].entry
			if e.Pinned == 0 && !e.Volatile && curFrame >= e.LastFrame && curFrame-e.LastFrame >= 60 {
				e.Volatile = true
				c.volatileAmt += e.ByteSize
			}
		}
		evicted, reclaimed = c.trimToLocked(c.budget/2, 0, evOut)
	case ResidencyHidden:
		for cur := c.tail; cur >= 0; cur = c.nodes[cur].prev {
			e := &c.nodes[cur].entry
			if e.Pinned == 0 && !e.Volatile {
				e.Volatile = true
				c.volatileAmt += e.ByteSize
			}
		}
		evicted, reclaimed = c.trimToLocked(c.budget/4, 0, evOut)
	case ResidencyLowMemory:
		evicted, reclaimed = c.trimToLocked(0, 0, evOut)
	default:
		c.mu.Unlock()
		return 0, 0
	}
	fn := c.onEvict
	c.mu.Unlock()
	if fn != nil && len(ev) > 0 {
		notifyEvict(fn, ev)
	}
	return evicted, reclaimed
}

func (c *ImageCache) evictOverflowLocked(keepID uint16, evOut *[]evictedItem) {
	if c.usedBytes <= c.budget {
		return
	}
	c.trimToLocked(c.budget, keepID, evOut)
}

func (c *ImageCache) trimToLocked(targetBytes uint64, skipID uint16, evOut *[]evictedItem) (evicted int, reclaimed uint64) {
	// Pass 1: reclaim Volatile unpinned LRU entries first when any are present.
	if c.volatileAmt > 0 {
		cur := c.tail
		for c.usedBytes > targetBytes && cur >= 0 {
			prev := c.nodes[cur].prev
			e := &c.nodes[cur].entry
			if e.ID != skipID && e.Pinned == 0 && e.Volatile {
				sz := e.ByteSize
				item := c.removeNodeLocked(cur)
				if evOut != nil {
					*evOut = append(*evOut, item)
				}
				evicted++
				reclaimed += sz
			}
			cur = prev
		}
	}
	// Pass 2: reclaim remaining unpinned LRU entries.
	cur := c.tail
	for c.usedBytes > targetBytes && cur >= 0 {
		prev := c.nodes[cur].prev
		e := &c.nodes[cur].entry
		if e.ID != skipID && e.Pinned == 0 {
			sz := e.ByteSize
			item := c.removeNodeLocked(cur)
			if evOut != nil {
				*evOut = append(*evOut, item)
			}
			evicted++
			reclaimed += sz
		}
		cur = prev
	}
	c.compactEmptyLocked()
	return evicted, reclaimed
}

func (c *ImageCache) compactEmptyLocked() {
	if len(c.index) == 0 && cap(c.nodes) > 64 {
		c.nodes = nil
		c.freeList = nil
		c.head = -1
		c.tail = -1
		c.index = make(map[uint16]int32, 64)
	}
}

func (c *ImageCache) removeNodeLocked(idx int32) evictedItem {
	n := &c.nodes[idx]
	item := evictedItem{id: n.entry.ID, gen: n.entry.Generation}
	sz := n.entry.ByteSize
	c.usedBytes -= sz
	c.usedAtomic.Store(c.usedBytes)
	if n.entry.Volatile {
		c.volatileAmt -= sz
	}
	c.evictions++
	c.evictEpoch.Add(1)
	c.writeEpoch.Add(1)
	delete(c.index, item.id)
	c.unlink(idx)
	n.entry = ImageEntry{}
	n.inUse = false
	c.freeList = append(c.freeList, idx)
	return item
}

func (c *ImageCache) allocNode() int32 {
	if n := len(c.freeList); n > 0 {
		idx := c.freeList[n-1]
		c.freeList = c.freeList[:n-1]
		c.nodes[idx] = lruNode{prev: -1, next: -1, inUse: true}
		return idx
	}
	idx := int32(len(c.nodes))
	c.nodes = append(c.nodes, lruNode{prev: -1, next: -1, inUse: true})
	return idx
}

func (c *ImageCache) insertFront(idx int32) {
	n := &c.nodes[idx]
	n.prev = -1
	n.next = c.head
	if c.head >= 0 {
		c.nodes[c.head].prev = idx
	}
	c.head = idx
	if c.tail < 0 {
		c.tail = idx
	}
}

func (c *ImageCache) unlink(idx int32) {
	n := &c.nodes[idx]
	if n.prev >= 0 {
		c.nodes[n.prev].next = n.next
	} else if c.head == idx {
		c.head = n.next
	}
	if n.next >= 0 {
		c.nodes[n.next].prev = n.prev
	} else if c.tail == idx {
		c.tail = n.prev
	}
	n.prev = -1
	n.next = -1
}

func (c *ImageCache) moveToFront(idx int32) {
	if c.head == idx {
		return
	}
	c.unlink(idx)
	c.insertFront(idx)
}

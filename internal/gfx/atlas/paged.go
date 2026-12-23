package atlas

import "sync/atomic"

// MaxPages is the hard upper bound on tracked pages inside a PagedAtlas so GPU
// texture tables stay fixed-size across backends.
const MaxPages = 64

// Options configures a PagedAtlas. Zero fields use defaults tuned for L0 glyph
// and shape sheets (InitialSize 256, MaxPageSize 1024, MaxPages 16, BPP 1).
type Options struct {
	BPP           int
	InitialSize   int
	MaxPageSize   int
	MaxPages      int
	LazyFirstPage bool
}

// Stats summarizes live geometry, pinning, and memory usage across all pages.
type Stats struct {
	Pages        int
	ActivePages  int
	PinnedPages  int
	PinnedSlots  int32
	UsedArea     int
	TotalArea    int
	BackingBytes int
	Evictions    uint64
}

// PagedAtlas manages a bounded set of shelf-packed CPU-backed texture pages
// with reference-counted page pinning and coalesced multi-rect dirty tracking.
// Caller synchronizes access (typically atlas pool mutex).
type PagedAtlas struct {
	opts         Options
	pages        []*Page
	nextGen      uint64
	version      uint64
	evictions    uint64
	repackEpoch  atomic.Uint64
	backingBytes atomic.Uint64
	pageGens     [MaxPages]atomic.Uint64
}

// NewPaged constructs a PagedAtlas with opts (MaxPages clamped to [1, MaxPages]).
func NewPaged(opts Options) *PagedAtlas {
	if opts.BPP != 1 && opts.BPP != 4 {
		opts.BPP = 1
	}
	if opts.InitialSize <= 0 {
		opts.InitialSize = 256
	}
	if opts.MaxPageSize <= 0 {
		opts.MaxPageSize = 1024
	}
	opts.MaxPageSize = min(opts.MaxPageSize, MaxAtlasSize)
	opts.InitialSize = min(opts.InitialSize, opts.MaxPageSize)
	if opts.MaxPages <= 0 {
		opts.MaxPages = 16
	}
	opts.MaxPages = min(opts.MaxPages, MaxPages)
	pa := &PagedAtlas{
		opts:    opts,
		nextGen: 1,
	}
	if !opts.LazyFirstPage {
		pa.addPage(opts.InitialSize, opts.InitialSize)
	}
	return pa
}

// Options returns the resolved configuration of the atlas.
func (pa *PagedAtlas) Options() Options { return pa.opts }

// Page returns the Page for id, or nil when id is out of range or inactive.
func (pa *PagedAtlas) Page(id PageID) *Page {
	if int(id) >= len(pa.pages) {
		return nil
	}
	p := pa.pages[id]
	if !p.Active() {
		return nil
	}
	return p
}

// PageCount returns the number of page slots currently tracked (check Active).
func (pa *PagedAtlas) PageCount() int { return len(pa.pages) }

// Version returns a monotonic counter incremented on every atlas page or pixel mutation.
func (pa *PagedAtlas) Version() uint64 {
	if pa == nil {
		return 0
	}
	return pa.version
}

func (pa *PagedAtlas) setPageGen(id PageID, gen uint64) {
	if int(id) < len(pa.pageGens) {
		pa.pageGens[id].Store(gen)
	}
}

// PageGenLockFree returns the active generation of id lock-free via atomic load,
// or 0 when id is inactive or out of range.
func (pa *PagedAtlas) PageGenLockFree(id PageID) uint64 {
	if pa == nil || int(id) >= len(pa.pageGens) {
		return 0
	}
	return pa.pageGens[id].Load()
}

func (pa *PagedAtlas) allocGen() uint64 {
	g := pa.nextGen
	pa.nextGen++
	return g
}

func (pa *PagedAtlas) activeCount() int {
	n := 0
	for _, p := range pa.pages {
		if p.Active() {
			n++
		}
	}
	return n
}

func (pa *PagedAtlas) pageSizeFor(activeIndex, minW, minH int) (int, int) {
	size := pa.opts.InitialSize << min(activeIndex, 8)
	size = min(size, pa.opts.MaxPageSize)
	need := max(minW, minH)
	for size < need && size < MaxAtlasSize {
		size = min(size*2, MaxAtlasSize)
	}
	return size, size
}

func (pa *PagedAtlas) addPage(w, h int) *Page {
	// Reuse the lowest inactive stub so PageIDs stay compact and stable.
	for _, p := range pa.pages {
		if !p.Active() {
			p.init(pa.opts.BPP, w, h, pa.allocGen())
			pa.setPageGen(p.ID, p.gen)
			pa.syncBackingBytes()
			pa.version++
			return p
		}
	}
	id := PageID(len(pa.pages))
	p := newPage(id, pa.opts.BPP, w, h, pa.allocGen())
	pa.pages = append(pa.pages, p)
	pa.setPageGen(p.ID, p.gen)
	pa.syncBackingBytes()
	pa.version++
	return p
}

func (pa *PagedAtlas) syncBackingBytes() {
	var total uint64
	for _, p := range pa.pages {
		if p.Active() {
			total += uint64(len(p.Pix))
		}
	}
	pa.backingBytes.Store(total)
}

// BackingBytes returns the total CPU pixel backing bytes across active pages lock-free in O(1).
func (pa *PagedAtlas) BackingBytes() uint64 {
	if pa == nil {
		return 0
	}
	return pa.backingBytes.Load()
}

func (pa *PagedAtlas) canFitAutoPage(w, h int) bool {
	return w > 0 && h > 0 && w+1 <= pa.opts.MaxPageSize && h+1 <= pa.opts.MaxPageSize
}

func (pa *PagedAtlas) canFitMaxPage(w, h int) bool {
	return w > 0 && h > 0 && w+1 <= MaxAtlasSize && h+1 <= MaxAtlasSize
}

func (pa *PagedAtlas) oversizedDims(minW, minH int) (int, int) {
	pw := min(max(nextPow2(minW), pa.opts.InitialSize), MaxAtlasSize)
	ph := min(max(nextPow2(minH), pa.opts.InitialSize), MaxAtlasSize)
	return pw, ph
}

func nextPow2(v int) int {
	p := 1
	for p < v && p < MaxAtlasSize {
		p <<= 1
	}
	return p
}

// Alloc reserves a lasting w×h rectangle on an existing active page or adds a
// new page (up to MaxPageSize) when below MaxPages, without relocating existing
// slots. Bitmaps exceeding all active pages and MaxPageSize return false so
// MakeRoom can open or expand a page explicitly.
func (pa *PagedAtlas) Alloc(w, h int, frame uint64) (Slot, bool) {
	if !pa.canFitMaxPage(w, h) {
		return Slot{}, false
	}
	// Prefer the newest active page first to keep active glyphs densely packed,
	// then scan older active pages that still have slack space.
	for i := len(pa.pages) - 1; i >= 0; i-- {
		p := pa.pages[i]
		if x, y, ok := p.allocLasting(w, h, frame); ok {
			return Slot{Gen: p.gen, Page: p.ID, X: uint16(x), Y: uint16(y), W: uint16(w), H: uint16(h)}, true
		}
	}
	if !pa.canFitAutoPage(w, h) {
		return Slot{}, false
	}
	active := pa.activeCount()
	if active >= pa.opts.MaxPages {
		return Slot{}, false
	}
	pw, ph := pa.pageSizeFor(active, w+1, h+1)
	p := pa.addPage(pw, ph)
	x, y, ok := p.allocLasting(w, h, frame)
	if !ok {
		return Slot{}, false
	}
	return Slot{Gen: p.gen, Page: p.ID, X: uint16(x), Y: uint16(y), W: uint16(w), H: uint16(h)}, true
}

// AllocTransient reserves a single-frame w×h rectangle in any existing active
// page's transient zone (opening page 0 only when LazyFirstPage has 0 pages).
// Transient misses never auto-open additional permanent GPU pages.
func (pa *PagedAtlas) AllocTransient(w, h int) (Slot, bool) {
	if !pa.canFitMaxPage(w, h) {
		return Slot{}, false
	}
	for i := len(pa.pages) - 1; i >= 0; i-- {
		p := pa.pages[i]
		if x, y, ok := p.allocTransient(w, h); ok {
			return Slot{Gen: p.gen, Page: p.ID, X: uint16(x), Y: uint16(y), W: uint16(w), H: uint16(h)}, true
		}
	}
	if pa.activeCount() == 0 && pa.opts.MaxPages > 0 && pa.canFitAutoPage(w, h) {
		pw, ph := pa.pageSizeFor(0, w+1, h+1)
		p := pa.addPage(pw, ph)
		if x, y, ok := p.allocTransient(w, h); ok {
			return Slot{Gen: p.gen, Page: p.ID, X: uint16(x), Y: uint16(y), W: uint16(w), H: uint16(h)}, true
		}
	}
	return Slot{}, false
}

// EnsurePageFor guarantees an active page can allocate a padded minW×minH box
// (clamped to MaxAtlasSize). It reports addedOrReclaimed=true only when it
// opened a new page or reclaimed/resized an existing page (so callers know room
// was actually created), and didReclaim=true with reclaimed set when an existing
// page's contents were discarded.
func (pa *PagedAtlas) EnsurePageFor(minW, minH int, curFrame uint64) (reclaimed PageID, didReclaim bool, addedOrReclaimed bool) {
	if minW <= 0 || minH <= 0 || minW > MaxAtlasSize || minH > MaxAtlasSize {
		return 0, false, false
	}
	for _, p := range pa.pages {
		if p.canFitPadded(minW, minH) {
			return 0, false, false
		}
	}
	pw, ph := pa.oversizedDims(minW, minH)
	if pa.activeCount() < pa.opts.MaxPages {
		pa.addPage(pw, ph)
		return 0, false, true
	}
	if id, okVictim := pa.findVictimPage(curFrame); okVictim {
		p := pa.pages[id]
		p.init(pa.opts.BPP, max(pw, p.W), max(ph, p.H), pa.allocGen())
		pa.setPageGen(id, p.gen)
		pa.evictions++
		pa.repackEpoch.Add(1)
		pa.syncBackingBytes()
		pa.version++
		return id, true, true
	}
	if id, okVictim := pa.findVictimPage(0); okVictim {
		p := pa.pages[id]
		p.init(pa.opts.BPP, max(pw, p.W), max(ph, p.H), pa.allocGen())
		pa.setPageGen(id, p.gen)
		pa.evictions++
		pa.repackEpoch.Add(1)
		pa.syncBackingBytes()
		pa.version++
		return id, true, true
	}
	return 0, false, false
}

// MaxPageDims returns the largest W and H among active pages (or 0, 0 if empty).
func (pa *PagedAtlas) MaxPageDims() (maxW, maxH int) {
	for _, p := range pa.pages {
		if p.Active() {
			maxW = max(maxW, p.W)
			maxH = max(maxH, p.H)
		}
	}
	return maxW, maxH
}

// ResetTransient frees transient shelves across all active pages in O(pages),
// clearing any dirty transient strip pixels and logging them for GPU upload.
func (pa *PagedAtlas) ResetTransient() {
	cleared := false
	for _, p := range pa.pages {
		if p.resetTransient() {
			cleared = true
		}
	}
	if cleared {
		pa.version++
	}
}

// Put copies src into slot on its target page and clears 1px right/bottom border
// padding in CPU Page.Pix.
func (pa *PagedAtlas) Put(slot Slot, src []byte, stride int) {
	p := pa.Page(slot.Page)
	if p == nil || p.gen != slot.Gen {
		return
	}
	p.put(int(slot.X), int(slot.Y), int(slot.W), int(slot.H), src, stride)
	pa.version++
}

// Touch updates page's last-used frame stamp without allocating or modifying pixels.
func (pa *PagedAtlas) Touch(page PageID, frame uint64) {
	if p := pa.Page(page); p != nil {
		p.touch(frame)
	}
}

// PinGen increments page's pin count only when page is active at generation gen.
func (pa *PagedAtlas) PinGen(page PageID, gen uint64) bool {
	p := pa.Page(page)
	if p == nil || p.gen != gen {
		return false
	}
	p.pins.Add(1)
	return true
}

// UnpinGen decrements page's pin count only when page is active at generation gen.
func (pa *PagedAtlas) UnpinGen(page PageID, gen uint64) bool {
	p := pa.Page(page)
	if p == nil || p.gen != gen {
		return false
	}
	for {
		cur := p.pins.Load()
		if cur <= 0 {
			return false
		}
		if p.pins.CompareAndSwap(cur, cur-1) {
			return true
		}
	}
}

// PinBatch increments pins for all valid slots whose page generation matches,
// returning how many pins succeeded.
func (pa *PagedAtlas) PinBatch(slots []Slot) int {
	pinned := 0
	for _, s := range slots {
		if pa.PinGen(s.Page, s.Gen) {
			pinned++
		}
	}
	return pinned
}

// UnpinBatch decrements pins for all valid slots whose page generation matches,
// returning how many unpins succeeded.
func (pa *PagedAtlas) UnpinBatch(slots []Slot) int {
	unpinned := 0
	for _, s := range slots {
		if pa.UnpinGen(s.Page, s.Gen) {
			unpinned++
		}
	}
	return unpinned
}

// RepackEpoch increments whenever a pinned page must be forcibly evicted so
// retained scene/text callers know to re-emit invalidatable chunks.
func (pa *PagedAtlas) RepackEpoch() uint64 {
	return pa.repackEpoch.Load()
}

// EvictColdestPinned reclaims the oldest pinned active page when all pages are
// pinned and allocation needs room, resetting its pins and advancing RepackEpoch.
func (pa *PagedAtlas) EvictColdestPinned(minW, minH int) (id PageID, repackEpoch uint64, ok bool) {
	var best *Page
	var bestUsed uint64
	for _, p := range pa.pages {
		if !p.Active() || p.pins.Load() <= 0 {
			continue
		}
		lu := p.lastUsed.Load()
		if best == nil || lu < bestUsed || (lu == bestUsed && p.ID < best.ID) {
			best = p
			bestUsed = lu
		}
	}
	if best == nil {
		return 0, pa.repackEpoch.Load(), false
	}
	best.pins.Store(0)
	if minW > 0 && minH > 0 && (best.W < minW || best.H < minH) {
		pw, ph := pa.oversizedDims(minW, minH)
		best.init(pa.opts.BPP, max(pw, best.W), max(ph, best.H), pa.allocGen())
		pa.setPageGen(best.ID, best.gen)
		pa.syncBackingBytes()
	} else {
		best.reset(pa.allocGen())
		pa.setPageGen(best.ID, best.gen)
	}
	pa.evictions++
	pa.version++
	return best.ID, pa.repackEpoch.Add(1), true
}

func (pa *PagedAtlas) findVictimPage(curFrame uint64) (PageID, bool) {
	var best *Page
	var bestUsed uint64
	for _, p := range pa.pages {
		if !p.Active() || p.pins.Load() > 0 {
			continue
		}
		lu := p.lastUsed.Load()
		if curFrame > 0 && lu >= curFrame {
			continue
		}
		if best == nil || lu < bestUsed || (lu == bestUsed && p.ID < best.ID) {
			best = p
			bestUsed = lu
		}
	}
	if best == nil {
		return 0, false
	}
	return best.ID, true
}

// ReclaimColdPage resets the oldest unpinned active page whose lastUsed < curFrame
// (or any oldest unpinned active page when curFrame == 0), incrementing only that
// page's generation while keeping all other pages' coordinates and pins untouched.
func (pa *PagedAtlas) ReclaimColdPage(curFrame uint64) (PageID, bool) {
	id, ok := pa.findVictimPage(curFrame)
	if !ok {
		return 0, false
	}
	pa.pages[id].reset(pa.allocGen())
	pa.setPageGen(id, pa.pages[id].gen)
	pa.evictions++
	pa.repackEpoch.Add(1)
	pa.version++
	return id, true
}

// ResetUnpinnedPage resets the oldest unpinned active page even if touched in
// the current frame, used only as a last resort when at MaxPages and no cold page exists.
func (pa *PagedAtlas) ResetUnpinnedPage() (PageID, bool) {
	return pa.ReclaimColdPage(0)
}

// Shrink releases cold unpinned active pages beyond keepPages (preferring oldest
// pages first) and downsizes an oversized unpinned page 0 back to InitialSize
// (or drops all unpinned pages when keepPages == 0 and LazyFirstPage is set).
// Pinned pages are never dropped or moved; reclaimed holds the cleared PageIDs.
func (pa *PagedAtlas) Shrink(keepPages int) (reclaimed []PageID) {
	keepPages = max(keepPages, 0)
	if keepPages == 0 && pa.opts.LazyFirstPage {
		for _, p := range pa.pages {
			if p.Active() && p.pins.Load() == 0 {
				p.release(pa.allocGen())
				pa.setPageGen(p.ID, 0)
				pa.evictions++
				reclaimed = append(reclaimed, p.ID)
			}
		}
		pa.trimTrailingInactive()
		pa.syncBackingBytes()
		if len(reclaimed) > 0 {
			pa.version++
			pa.repackEpoch.Add(1)
		}
		return reclaimed
	}

	// Count active pages; retain up to keepPages (always keeping all pinned
	// pages plus newest unpinned pages if active > keepPages).
	for pa.activeCount() > keepPages {
		var victim *Page
		var victimUsed uint64
		for _, p := range pa.pages {
			if !p.Active() || p.pins.Load() > 0 {
				continue
			}
			if keepPages > 0 && p.ID == 0 {
				// Keep page 0 unless forced to release all unpinned pages or downsize separately.
				continue
			}
			lu := p.lastUsed.Load()
			if victim == nil || lu < victimUsed || (lu == victimUsed && p.ID > victim.ID) {
				victim = p
				victimUsed = lu
			}
		}
		if victim == nil {
			break
		}
		victim.release(pa.allocGen())
		pa.setPageGen(victim.ID, 0)
		pa.evictions++
		reclaimed = append(reclaimed, victim.ID)
	}

	if p0 := pa.Page(0); p0 != nil && p0.pins.Load() == 0 && (p0.W > pa.opts.InitialSize || p0.H > pa.opts.InitialSize) {
		p0.init(pa.opts.BPP, pa.opts.InitialSize, pa.opts.InitialSize, pa.allocGen())
		pa.setPageGen(p0.ID, p0.gen)
		pa.evictions++
		reclaimed = append(reclaimed, p0.ID)
	}
	pa.trimTrailingInactive()
	pa.syncBackingBytes()
	if len(reclaimed) > 0 {
		pa.version++
		pa.repackEpoch.Add(1)
	}
	return reclaimed
}

func (pa *PagedAtlas) trimTrailingInactive() {
	n := len(pa.pages)
	for n > 0 && !pa.pages[n-1].Active() && pa.pages[n-1].pins.Load() == 0 {
		n--
	}
	clear(pa.pages[n:])
	pa.pages = pa.pages[:n]
}

// ForceReset clears every active page regardless of pins (used for explicit
// device loss / full font-rendering reconfiguration).
func (pa *PagedAtlas) ForceReset() {
	for _, p := range pa.pages {
		if p != nil {
			p.pins.Store(0)
		}
	}
	if pa.opts.LazyFirstPage {
		for _, p := range pa.pages {
			if p != nil {
				p.release(pa.allocGen())
				pa.setPageGen(p.ID, 0)
			}
		}
		clear(pa.pages)
		pa.pages = pa.pages[:0]
		pa.backingBytes.Store(0)
		pa.version++
		pa.repackEpoch.Add(1)
		return
	}
	for _, p := range pa.pages {
		if p.Active() {
			p.reset(pa.allocGen())
			pa.setPageGen(p.ID, p.gen)
		}
	}
	pa.version++
	pa.repackEpoch.Add(1)
}

// Stats returns aggregate page, pin, area, and memory counts across the atlas.
func (pa *PagedAtlas) Stats() Stats {
	var st Stats
	st.Pages = len(pa.pages)
	st.Evictions = pa.evictions
	for _, p := range pa.pages {
		if !p.Active() {
			continue
		}
		st.ActivePages++
		if pins := p.pins.Load(); pins > 0 {
			st.PinnedPages++
			st.PinnedSlots += pins
		}
		st.UsedArea += p.usedArea
		st.TotalArea += p.W * p.H
		st.BackingBytes += len(p.Pix)
	}
	return st
}

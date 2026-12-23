package atlas

import (
	"image"
	"sync/atomic"
)

// MaxAtlasSize is the largest width and height an atlas page grows to.
const MaxAtlasSize = 4096

const atlasLog = 512

// PageID stably identifies a page within a PagedAtlas.
type PageID uint16

// Slot identifies an allocated rectangle on a specific page and generation.
type Slot struct {
	Gen  uint64
	Page PageID
	X, Y uint16
	W, H uint16
}

type atlasChange struct {
	version uint64
	r       image.Rectangle
}

type shelf struct{ y, h, x int }

// Page is a single shelf-packed texture bitmap sheet inside a PagedAtlas.
// Lasting bitmaps allocate shelves down from the top; single-frame transient
// bitmaps allocate shelves up from the bottom.
type Page struct {
	ID  PageID
	BPP int
	W   int
	H   int
	Pix []byte

	active    bool
	gen       uint64
	version   uint64
	logMinVer uint64
	pins      atomic.Int32
	lastUsed  atomic.Uint64
	usedArea  int

	log                []atlasChange
	shelves            []shelf
	transient          []shelf
	bottom             int
	top                int
	transientDirtyY    int
	transientDirtyMaxX int
}

func newPage(id PageID, bpp, w, h int, gen uint64) *Page {
	p := &Page{ID: id}
	p.init(bpp, w, h, gen)
	return p
}

func (p *Page) init(bpp, w, h int, gen uint64) {
	p.BPP = bpp
	p.W = w
	p.H = h
	p.active = true
	p.gen = gen
	p.version = 0
	p.logMinVer = 0
	p.lastUsed.Store(0)
	p.usedArea = 0
	p.shelves = p.shelves[:0]
	p.transient = p.transient[:0]
	p.bottom = 0
	p.top = h
	p.transientDirtyY = h
	p.transientDirtyMaxX = 0
	p.log = p.log[:0]
	need := w * h * bpp
	if cap(p.Pix) >= need && cap(p.Pix) <= need*2 {
		p.Pix = p.Pix[:need]
		clear(p.Pix)
	} else {
		p.Pix = make([]byte, need)
	}
}

// Active reports whether the page currently holds backing/layout state.
func (p *Page) Active() bool { return p != nil && p.active }

// Pixels returns the backing pixel buffer, or nil when inactive.
func (p *Page) Pixels() []byte {
	if p == nil || !p.active {
		return nil
	}
	return p.Pix
}

// Generation increments whenever the page is reset or reallocated.
func (p *Page) Generation() uint64 { return p.gen }

// Version increments on every Put.
func (p *Page) Version() uint64 { return p.version }

// Pinned reports whether any retained GPU buffer pins this page against eviction.
func (p *Page) Pinned() bool { return p != nil && p.pins.Load() > 0 }

// Pins returns the current reference count of retained pins on this page.
func (p *Page) Pins() int32 {
	if p == nil {
		return 0
	}
	return p.pins.Load()
}

// LastUsed returns the highest frame stamp passed to Alloc or Touch.
func (p *Page) LastUsed() uint64 { return p.lastUsed.Load() }

// UsedArea returns the cumulative padded pixel area allocated in lasting shelves.
func (p *Page) UsedArea() int { return p.usedArea }

// TotalArea returns W*H when active, or 0 when inactive.
func (p *Page) TotalArea() int {
	if p == nil || !p.active {
		return 0
	}
	return p.W * p.H
}

func (p *Page) touch(frame uint64) {
	for {
		cur := p.lastUsed.Load()
		if frame <= cur {
			return
		}
		if p.lastUsed.CompareAndSwap(cur, frame) {
			return
		}
	}
}

func (p *Page) allocLasting(w, h int, frame uint64) (x, y int, ok bool) {
	if !p.active {
		return 0, 0, false
	}
	x, y, ok = p.alloc(&p.shelves, false, w, h)
	if ok {
		p.touch(frame)
		p.usedArea += (w + 1) * (h + 1)
	}
	return x, y, ok
}

func (p *Page) allocTransient(w, h int) (x, y int, ok bool) {
	if !p.active {
		return 0, 0, false
	}
	return p.alloc(&p.transient, true, w, h)
}

func (p *Page) alloc(shelves *[]shelf, up bool, w, h int) (x, y int, ok bool) {
	if w <= 0 || h <= 0 {
		return 0, 0, false
	}
	pw, ph := w+1, h+1
	if pw > p.W || ph > p.H {
		return 0, 0, false
	}
	best := -1
	list := *shelves
	for i := range list {
		s := list[i]
		if s.h >= ph && s.h <= ph+ph/4+2 && p.W-s.x >= pw && (best < 0 || s.h < list[best].h) {
			best = i
		}
	}
	if best < 0 {
		if p.bottom+ph > p.top {
			return 0, 0, false
		}
		step := max(4, ph/8)
		sh := min((ph+step-1)/step*step, p.top-p.bottom)
		y := p.bottom
		if up {
			p.top -= sh
			y = p.top
		} else {
			p.bottom += sh
		}
		*shelves = append(*shelves, shelf{y: y, h: sh})
		best = len(*shelves) - 1
	}
	s := &(*shelves)[best]
	x, y = s.x, s.y
	s.x += pw
	return x, y, true
}

func (p *Page) resetTransient() bool {
	if p == nil || !p.active {
		return false
	}
	p.transient = p.transient[:0]
	p.top = p.H
	if p.Pix == nil || p.transientDirtyY >= p.H || p.transientDirtyMaxX <= 0 {
		p.transientDirtyY = p.H
		p.transientDirtyMaxX = 0
		return false
	}
	y0 := max(p.transientDirtyY, 0)
	maxX := min(p.transientDirtyMaxX, p.W)
	bpp := p.BPP
	rowBytes := maxX * bpp
	for rowY := y0; rowY < p.H; rowY++ {
		off := rowY * p.W * bpp
		clear(p.Pix[off : off+rowBytes])
	}
	r := image.Rect(0, y0, maxX, p.H)
	p.transientDirtyY = p.H
	p.transientDirtyMaxX = 0
	p.version++
	p.log = append(p.log, atlasChange{p.version, r})
	if len(p.log) > atlasLog {
		p.compactLog()
	}
	return true
}

func (p *Page) canFitPadded(pw, ph int) bool {
	if !p.active || pw <= 0 || ph <= 0 || pw > p.W || ph > p.H {
		return false
	}
	for _, s := range p.shelves {
		if s.h >= ph && s.h <= ph+ph/4+2 && p.W-s.x >= pw {
			return true
		}
	}
	return p.bottom+ph <= p.top
}

func (p *Page) put(x, y, w, h int, src []byte, stride int) {
	if !p.active || p.Pix == nil || w <= 0 || h <= 0 {
		return
	}
	bpp := p.BPP
	row := w * bpp
	rx := min(x+w+1, p.W)
	ry := min(y+h+1, p.H)
	r := image.Rect(x, y, rx, ry)

	for j := range h {
		i := ((y+j)*p.W + x) * bpp
		copy(p.Pix[i:][:row], src[j*stride:][:row])
		if x+w < p.W {
			clear(p.Pix[i+row:][:bpp])
		}
	}
	if y+h < p.H {
		i := ((y+h)*p.W + x) * bpp
		clear(p.Pix[i:][:r.Dx()*bpp])
	}
	if p.top < p.H && y >= p.top {
		if y < p.transientDirtyY {
			p.transientDirtyY = y
		}
		if rx > p.transientDirtyMaxX {
			p.transientDirtyMaxX = rx
		}
	}
	p.version++
	p.log = append(p.log, atlasChange{p.version, r})
	if len(p.log) > atlasLog {
		p.compactLog()
	}
}

// compactLog coalesces the older prefix of p.log in-place into <= maxCoalesceRects
// buckets while keeping the tail exact and preserving logMinVer so incremental
// consumers never experience false full-page re-uploads under heavy bursts.
func (p *Page) compactLog() {
	keepTail := atlasLog / 4
	split := len(p.log) - keepTail
	if split <= maxCoalesceRects {
		return
	}
	var rectsBuf [maxCoalesceRects]image.Rectangle
	var areas [maxCoalesceRects]int
	merged := coalesceRects(rectsBuf[:0], &areas, p.log[:split])
	prefixVer := p.log[split-1].version
	out := p.log[:0]
	for _, mr := range merged {
		out = append(out, atlasChange{version: prefixVer, r: mr})
	}
	out = append(out, p.log[split:]...)
	p.log = out
}

func (p *Page) reset(nextGen uint64) {
	if p.Pix != nil {
		clear(p.Pix)
	}
	p.shelves = p.shelves[:0]
	p.transient = p.transient[:0]
	p.bottom = 0
	p.top = p.H
	p.transientDirtyY = p.H
	p.transientDirtyMaxX = 0
	p.usedArea = 0
	p.lastUsed.Store(0)
	p.gen = nextGen
	p.version++
	p.logMinVer = p.version
	p.log = p.log[:0]
}

func (p *Page) release(nextGen uint64) {
	p.Pix = nil
	p.active = false
	p.W, p.H = 0, 0
	p.shelves = nil
	p.transient = nil
	p.bottom, p.top = 0, 0
	p.transientDirtyY, p.transientDirtyMaxX = 0, 0
	p.usedArea = 0
	p.lastUsed.Store(0)
	p.gen = nextGen
	p.version++
	p.logMinVer = p.version
	p.log = nil
}

package hit

import (
	"cmp"
	"slices"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/os/input"
)

type NodeFlags uint16

const (
	FlagHoverable NodeFlags = 1 << iota
	FlagPressable
	FlagFocusable
	FlagCapturable
	FlagDraggable
	FlagOpaque
	FlagExplicitZ
	FlagPassThrough
	FlagScrollable
	FlagPreserveFocus
	FlagDropTarget
	FlagScrollHandler
	FlagDragWindow
	FlagModalExempt
	FlagPortalBarrier
)

type Region struct {
	NodeID               uint64
	Gen                  uint32
	XFIdx                uint16
	ClipIdx              int32 // -1 = none
	Bounds               geom.RectF
	HitSlop, Radii       [4]float32
	Cursor               input.Cursor
	Flags                NodeFlags
	ZOrder               int32
	Order                uint32
	ScrollChX, ScrollChY uint32
	HasHandler           bool
	CustomHit            func(localX, localY float32) bool
}
type hitRegionCore struct {
	NodeID                                        uint64
	Gen, Order, CustomHitID, ScrollChX, ScrollChY uint32
	ClipIdx, ZOrder                               int32
	XFIdx                                         uint16
	Flags                                         NodeFlags
	Bounds                                        geom.RectF
	HitSlop, Radii                                [4]float32
	Cursor                                        input.Cursor
	HasHandler                                    bool
}
type Index struct {
	regions      []hitRegionCore
	customHits   []func(localX, localY float32) bool
	prepared     []preparedRegion
	xfPts        []preparedXFPoint
	xfActive     []bool
	activeXFs    []uint16
	xfGrids      []hitXFGrid
	gridsBuilt   bool
	mergeStreams []hitIndexStream
	nodeToIdx    map[uint64]int
	maxXFIdx     uint16
	topBuf       [1]Region
}

func NewIndex() *Index    { return &Index{nodeToIdx: make(map[uint64]int, 64)} }
func (x *Index) Len() int { return len(x.regions) }
func (x *Index) regionAt(i int) Region {
	c := x.regions[i]
	var fn func(localX, localY float32) bool
	if c.CustomHitID != 0 {
		fn = x.customHits[c.CustomHitID-1]
	}
	return Region{c.NodeID, c.Gen, c.XFIdx, c.ClipIdx, c.Bounds, c.HitSlop, c.Radii, c.Cursor, c.Flags, c.ZOrder, c.Order, c.ScrollChX, c.ScrollChY, c.HasHandler, fn}
}
func (x *Index) Reset() {
	if x != nil {
		clear(x.customHits)
		clear(x.nodeToIdx)
		x.topBuf[0] = Region{}
		x.regions, x.customHits, x.prepared, x.activeXFs, x.maxXFIdx, x.gridsBuilt = x.regions[:0], x.customHits[:0], x.prepared[:0], x.activeXFs[:0], 0, false
	}
}
func (x *Index) Regions() []Region {
	if x == nil || len(x.regions) == 0 {
		return nil
	}
	out := make([]Region, len(x.regions))
	for i := range x.regions {
		out[i] = x.regionAt(i)
	}
	return out
}
func (x *Index) Load(regions []Region) {
	if x.Reset(); x == nil || len(regions) == 0 {
		return
	}
	var seq uint32
	for _, r := range regions {
		if r.Order == 0 {
			seq++
			r.Order = seq
		}
		var cid uint32
		if r.CustomHit != nil {
			x.customHits = append(x.customHits, r.CustomHit)
			cid = uint32(len(x.customHits))
		}
		x.regions = append(x.regions, hitRegionCore{r.NodeID, r.Gen, r.Order, cid, r.ScrollChX, r.ScrollChY, r.ClipIdx, r.ZOrder, r.XFIdx, r.Flags, r.Bounds, r.HitSlop, r.Radii, r.Cursor, r.HasHandler})
	}
	slices.SortStableFunc(x.regions, func(a, b hitRegionCore) int {
		return cmp.Or(cmp.Compare(regionZTier(a), regionZTier(b)), cmp.Compare(a.ZOrder, b.ZOrder), cmp.Compare(a.Order, b.Order))
	})
	if x.nodeToIdx == nil {
		x.nodeToIdx = make(map[uint64]int, max(len(regions), 64))
	}
	x.prepareRegions()
}

func regionZTier(r hitRegionCore) int {
	if r.ZOrder < 0 {
		return -1
	}
	if r.Flags&FlagExplicitZ != 0 && r.ZOrder > 0 {
		return 1
	}
	return 0
}
func (x *Index) Lookup(nodeID uint64, gen uint32) (Region, bool) {
	if x != nil && nodeID != 0 {
		if i, ok := x.nodeToIdx[nodeID]; ok && i < len(x.regions) && x.regions[i].NodeID == nodeID && x.regions[i].Gen == gen {
			return x.regionAt(i), true
		}
	}
	return Region{}, false
}

// LookupNode returns the current hit Region for nodeID regardless of generation.
func (x *Index) LookupNode(nodeID uint64) (Region, bool) {
	if x != nil && nodeID != 0 {
		if i, ok := x.nodeToIdx[nodeID]; ok && i < len(x.regions) && x.regions[i].NodeID == nodeID {
			return x.regionAt(i), true
		}
	}
	return Region{}, false
}

// ForEachNodeGeo iterates over all keyed regions without heap allocations.
func (x *Index) ForEachNodeGeo(fn func(nodeID uint64, gen uint32, xfIdx uint16, bounds geom.RectF)) {
	if x == nil || fn == nil {
		return
	}
	for i := range x.regions {
		r := &x.regions[i]
		if r.NodeID != 0 {
			fn(r.NodeID, r.Gen, r.XFIdx, r.Bounds)
		}
	}
}

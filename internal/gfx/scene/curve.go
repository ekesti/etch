package scene

import (
	"cmp"
	"math"
	"slices"
	"structs"

	"ekesti.dev/etch/internal/capwarn"
)

// Curve mode constants packed into Primitive.AtlasKind when Primitive.Kind == PrimCurve.
const (
	CurveFillNonZero uint8 = 0
	CurveFillEvenOdd uint8 = 1
	CurveStroke      uint8 = 2
)

const curveMaxBands = 16

// CurveSegGPU is one GPU-resident quadratic Bezier curve segment (32 bytes, pointer-free).
type CurveSegGPU struct {
	_   structs.HostLayout
	P0  [2]float32
	P1  [2]float32
	P2  [2]float32
	Pad [2]float32
}

// CurveBandGPU indexes a contiguous run of CurveIndices within a spatial band (8 bytes, pointer-free).
type CurveBandGPU struct {
	_     structs.HostLayout
	Start uint32
	Count uint32
}

// CurveShapeGPU describes an interned vector outline's bounding box and H/V band tables (32 bytes, pointer-free).
type CurveShapeGPU struct {
	_          structs.HostLayout
	BBox       [4]float32 // minX, minY, maxX, maxY in shape-local DIPs
	HBandStart uint32
	VBandStart uint32
	SegStart   uint32
	Counts     uint32 // bits 0..7: HBandCount, bits 8..15: VBandCount, bits 16..31: SegCount
}

// HBandCount returns the number of horizontal spatial bands in the shape.
func (s CurveShapeGPU) HBandCount() uint32 { return s.Counts & 0xff }

// VBandCount returns the number of vertical spatial bands in the shape.
func (s CurveShapeGPU) VBandCount() uint32 { return (s.Counts >> 8) & 0xff }

// SegCount returns the number of quadratic segments in the shape.
func (s CurveShapeGPU) SegCount() uint32 { return (s.Counts >> 16) & 0xffff }

type curveKey struct {
	h1 uint64
	h2 uint64
}

// CurveBuilder accumulates quadratic Bezier segments for a single vector shape.
type CurveBuilder struct {
	segs       []CurveSegGPU
	curX, curY float32
	startX     float32
	startY     float32
	hasSubpath bool
	autoClose  bool
}

// Reset clears b for building a new shape (preserving slice capacity).
func (b *CurveBuilder) Reset(autoClose bool) {
	b.segs = b.segs[:0]
	b.curX, b.curY = 0, 0
	b.startX, b.startY = 0, 0
	b.hasSubpath = false
	b.autoClose = autoClose
}

// MoveTo begins a new subpath at (x, y), auto-closing any prior subpath when autoClose is enabled.
func (b *CurveBuilder) MoveTo(x, y float32) {
	if b.autoClose && b.hasSubpath {
		b.Close()
	}
	b.curX, b.curY = x, y
	b.startX, b.startY = x, y
	b.hasSubpath = true
}

// LineTo appends a linear segment represented as a midpoint quadratic Bezier.
func (b *CurveBuilder) LineTo(x, y float32) {
	if !b.hasSubpath {
		b.MoveTo(x, y)
		return
	}
	if x == b.curX && y == b.curY {
		return
	}
	b.segs = append(b.segs, CurveSegGPU{
		P0: [2]float32{b.curX, b.curY},
		P1: [2]float32{(b.curX + x) * 0.5, (b.curY + y) * 0.5},
		P2: [2]float32{x, y},
	})
	b.curX, b.curY = x, y
}

// QuadTo appends a quadratic Bezier curve with control point (cx, cy) to (x, y).
func (b *CurveBuilder) QuadTo(cx, cy, x, y float32) {
	if !b.hasSubpath {
		b.MoveTo(cx, cy)
	}
	if cx == b.curX && cy == b.curY && x == b.curX && y == b.curY {
		return
	}
	b.segs = append(b.segs, CurveSegGPU{
		P0: [2]float32{b.curX, b.curY},
		P1: [2]float32{cx, cy},
		P2: [2]float32{x, y},
	})
	b.curX, b.curY = x, y
}

// CubicTo converts a cubic Bezier into 2 or 4 C1-continuous quadratic Beziers and appends them.
func (b *CurveBuilder) CubicTo(c0x, c0y, c1x, c1y, x, y float32) {
	if !b.hasSubpath {
		b.MoveTo(c0x, c0y)
	}
	x0, y0 := b.curX, b.curY
	if c0x == x0 && c0y == y0 && c1x == x0 && c1y == y0 && x == x0 && y == y0 {
		return
	}
	// Third-derivative norm governs quadratic approximation error; split once at t=0.5 when large.
	dx := float64(x - 3*c1x + 3*c0x - x0)
	dy := float64(y - 3*c1y + 3*c0y - y0)
	if math.Abs(dx) > 1.5 || math.Abs(dy) > 1.5 {
		mx01 := (x0 + c0x) * 0.5
		my01 := (y0 + c0y) * 0.5
		mx12 := (c0x + c1x) * 0.5
		my12 := (c0y + c1y) * 0.5
		mx23 := (c1x + x) * 0.5
		my23 := (c1y + y) * 0.5
		m012x := (mx01 + mx12) * 0.5
		m012y := (my01 + my12) * 0.5
		m123x := (mx12 + mx23) * 0.5
		m123y := (my12 + my23) * 0.5
		mx := (m012x + m123x) * 0.5
		my := (m012y + m123y) * 0.5
		b.appendCubicPair(x0, y0, mx01, my01, m012x, m012y, mx, my)
		b.appendCubicPair(mx, my, m123x, m123y, mx23, my23, x, y)
	} else {
		b.appendCubicPair(x0, y0, c0x, c0y, c1x, c1y, x, y)
	}
	b.curX, b.curY = x, y
}

func (b *CurveBuilder) appendCubicPair(x0, y0, c0x, c0y, c1x, c1y, x3, y3 float32) {
	qlx := x0 + 0.75*(c0x-x0)
	qly := y0 + 0.75*(c0y-y0)
	qrx := x3 + 0.75*(c1x-x3)
	qry := y3 + 0.75*(c1y-y3)
	mx := (qlx + qrx) * 0.5
	my := (qly + qry) * 0.5
	b.segs = append(b.segs,
		CurveSegGPU{
			P0: [2]float32{x0, y0},
			P1: [2]float32{qlx, qly},
			P2: [2]float32{mx, my},
		},
		CurveSegGPU{
			P0: [2]float32{mx, my},
			P1: [2]float32{qrx, qry},
			P2: [2]float32{x3, y3},
		},
	)
}

// Close closes the current subpath back to its start point.
func (b *CurveBuilder) Close() {
	if b.hasSubpath {
		if b.curX != b.startX || b.curY != b.startY {
			b.LineTo(b.startX, b.startY)
		}
		b.hasSubpath = false
	}
}

func (b *CurveBuilder) finish() {
	if b.autoClose && b.hasSubpath {
		b.Close()
	}
}

// CurveTable stores deduplicated GPU-resident quadratic Bezier shapes and spatial band tables.
type CurveTable struct {
	shapes       []CurveShapeGPU
	shapeGeom    []curveKey
	segs         []CurveSegGPU
	bands        []CurveBandGPU
	indices      []uint32
	byCaller     map[uint64]uint16
	byGeom       map[curveKey]uint16
	builder      CurveBuilder
	segXRange    [][2]float32
	segYRange    [][2]float32
	mark         []bool
	remap        []uint16
	compactEpoch uint64
	version      uint64
	dirty        bool
}

// NewCurveTable creates an empty CurveTable initialized with the sentinel slot 0.
func NewCurveTable() *CurveTable {
	t := &CurveTable{
		shapes:    make([]CurveShapeGPU, 1, 64),
		shapeGeom: make([]curveKey, 1, 64),
		segs:      make([]CurveSegGPU, 0, 512),
		bands:     make([]CurveBandGPU, 0, 512),
		indices:   make([]uint32, 0, 1024),
		byCaller:  make(map[uint64]uint16, 64),
		byGeom:    make(map[curveKey]uint16, 64),
	}
	return t
}

// Clear removes all interned curve shapes, retaining backing storage capacity.
func (t *CurveTable) Clear() {
	if t == nil {
		return
	}
	if len(t.shapes) > 1 || len(t.segs) > 0 {
		t.shapes = t.shapes[:1]
		t.shapes[0] = CurveShapeGPU{}
		t.shapeGeom = t.shapeGeom[:1]
		t.shapeGeom[0] = curveKey{}
		t.segs = t.segs[:0]
		t.bands = t.bands[:0]
		t.indices = t.indices[:0]
		clear(t.byCaller)
		clear(t.byGeom)
		t.compactEpoch++
		t.version++
		t.dirty = true
	}
}

// CompactEpoch returns a counter incremented whenever existing shape IDs are compacted or cleared.
func (t *CurveTable) CompactEpoch() uint64 {
	if t == nil {
		return 0
	}
	return t.compactEpoch
}

// NeedsCompactCheck reports whether t has grown dirty past the lightweight compaction threshold.
func (t *CurveTable) NeedsCompactCheck() bool {
	return t != nil && t.dirty && (len(t.shapes) > 128 || len(t.segs) > 2048 || len(t.indices) > 8192)
}

// CompactMarked marks live curve IDs via markLive and compacts dead entries when worthwhile.
// When compaction occurs it returns the old->new shape ID remap slice and true.
func (t *CurveTable) CompactMarked(markLive func([]bool)) ([]uint16, bool) {
	if t == nil || len(t.shapes) <= 1 || markLive == nil {
		return nil, false
	}
	nShapes := len(t.shapes)
	if cap(t.mark) < nShapes {
		t.mark = make([]bool, nShapes)
	} else {
		t.mark = t.mark[:nShapes]
		clear(t.mark)
	}
	markLive(t.mark)
	return t.Compact(t.mark)
}

// Compact reclaims unreferenced curves (mark[id] == false for id >= 1) in place and returns
// the old->new shape ID remap table if compaction was performed.
func (t *CurveTable) Compact(mark []bool) ([]uint16, bool) {
	if t == nil || len(t.shapes) <= 1 {
		return nil, false
	}
	nShapes := len(t.shapes)
	liveShapes := 0
	liveSegs := 0
	for id := 1; id < nShapes; id++ {
		if id < len(mark) && mark[id] {
			liveShapes++
			liveSegs += int(t.shapes[id].SegCount())
		}
	}
	totalShapes := nShapes - 1
	if liveShapes == totalShapes {
		return nil, false
	}
	if liveShapes*2 >= totalShapes && liveSegs*2 >= len(t.segs) && nShapes < 32768 {
		return nil, false
	}

	if cap(t.remap) < nShapes {
		t.remap = make([]uint16, nShapes)
	} else {
		t.remap = t.remap[:nShapes]
		clear(t.remap)
	}

	if liveShapes == 0 {
		t.Clear()
		return t.remap, true
	}

	writeShape := 1
	writeSeg := 0
	writeBand := 0
	writeIdx := 0

	for oldID := 1; oldID < nShapes; oldID++ {
		if oldID >= len(mark) || !mark[oldID] {
			continue
		}
		sh := t.shapes[oldID]
		segCount := int(sh.SegCount())
		oldSegStart := int(sh.SegStart)
		newSegStart := writeSeg
		if segCount > 0 {
			copy(t.segs[newSegStart:newSegStart+segCount], t.segs[oldSegStart:oldSegStart+segCount])
			writeSeg += segCount
		}

		hCount := int(sh.HBandCount())
		vCount := int(sh.VBandCount())
		newHBandStart := uint32(writeBand)
		copyBandRange := func(bandStart, count int) {
			for b := 0; b < count; b++ {
				band := t.bands[bandStart+b]
				oldIdxStart := int(band.Start)
				newIdxStart := uint32(writeIdx)
				for k := 0; k < int(band.Count); k++ {
					t.indices[writeIdx] = uint32(int(t.indices[oldIdxStart+k]) - oldSegStart + newSegStart)
					writeIdx++
				}
				t.bands[writeBand] = CurveBandGPU{
					Start: newIdxStart,
					Count: band.Count,
				}
				writeBand++
			}
		}
		copyBandRange(int(sh.HBandStart), hCount)
		newVBandStart := uint32(writeBand)
		copyBandRange(int(sh.VBandStart), vCount)

		t.shapes[writeShape] = CurveShapeGPU{
			BBox:       sh.BBox,
			HBandStart: newHBandStart,
			VBandStart: newVBandStart,
			SegStart:   uint32(newSegStart),
			Counts:     sh.Counts,
		}
		t.shapeGeom[writeShape] = t.shapeGeom[oldID]
		t.remap[oldID] = uint16(writeShape)
		writeShape++
	}

	t.shapes = t.shapes[:writeShape]
	t.shapeGeom = t.shapeGeom[:writeShape]
	t.segs = t.segs[:writeSeg]
	t.bands = t.bands[:writeBand]
	t.indices = t.indices[:writeIdx]

	clear(t.byGeom)
	for id := 1; id < len(t.shapeGeom); id++ {
		t.byGeom[t.shapeGeom[id]] = uint16(id)
	}
	for k, oldID := range t.byCaller {
		if int(oldID) < len(t.remap) {
			if newID := t.remap[oldID]; newID != 0 {
				t.byCaller[k] = newID
				continue
			}
		}
		delete(t.byCaller, k)
	}

	t.compactEpoch++
	t.version++
	t.dirty = true
	return t.remap, true
}

// Version returns the monotonic mutation version of the CurveTable.
func (t *CurveTable) Version() uint64 {
	if t == nil {
		return 0
	}
	return t.version
}

// DrainDirty returns whether CurveTable slices changed since the previous DrainDirty call.
func (t *CurveTable) DrainDirty() bool {
	if t == nil || !t.dirty {
		return false
	}
	t.dirty = false
	return true
}

// HasCurves reports whether any vector curve shapes are currently interned.
func (t *CurveTable) HasCurves() bool {
	return t != nil && len(t.shapes) > 1
}

// Shapes returns the backing GPU shape table (index 0 is a reserved empty sentinel).
func (t *CurveTable) Shapes() []CurveShapeGPU {
	if t == nil || len(t.shapes) <= 1 {
		return nil
	}
	return t.shapes
}

// Segs returns all GPU quadratic Bezier segments.
func (t *CurveTable) Segs() []CurveSegGPU {
	if t == nil || len(t.shapes) <= 1 {
		return nil
	}
	return t.segs
}

// Bands returns all H/V spatial band descriptors.
func (t *CurveTable) Bands() []CurveBandGPU {
	if t == nil || len(t.shapes) <= 1 {
		return nil
	}
	return t.bands
}

// Indices returns the band-indexed segment index list.
func (t *CurveTable) Indices() []uint32 {
	if t == nil || len(t.shapes) <= 1 {
		return nil
	}
	return t.indices
}

// Lookup checks whether callerKey and autoClose have already been interned into t
// without invoking any closure or CurveBuilder rebuild.
func (t *CurveTable) Lookup(callerKey uint64, autoClose bool) (uint16, [4]float32, bool) {
	if t == nil || callerKey == 0 {
		return 0, [4]float32{}, false
	}
	varck := callerKey
	if autoClose {
		varck ^= 0x9e3779b97f4a7c15
	}
	if id, ok := t.byCaller[varck]; ok && int(id) < len(t.shapes) {
		return id, t.shapes[id].BBox, true
	}
	return 0, [4]float32{}, false
}

// Intern returns a stable shapeID and tight local BBox [minX, minY, maxX, maxY]
// for the geometry produced by build. When callerKey != 0 and autoClose matches,
// repeated lookups hit in O(1) without rebuilding segments.
func (t *CurveTable) Intern(callerKey uint64, autoClose bool, build func(*CurveBuilder)) (uint16, [4]float32, bool) {
	if t == nil || build == nil {
		return 0, [4]float32{}, false
	}
	varck := callerKey
	if autoClose && callerKey != 0 {
		varck ^= 0x9e3779b97f4a7c15
	}
	if callerKey != 0 {
		if id, ok := t.byCaller[varck]; ok && int(id) < len(t.shapes) {
			return id, t.shapes[id].BBox, true
		}
	}

	t.builder.Reset(autoClose)
	build(&t.builder)
	t.builder.finish()
	segs := t.builder.segs
	if len(segs) == 0 {
		return 0, [4]float32{}, false
	}

	gKey := hashCurveSegs(segs)
	if id, ok := t.byGeom[gKey]; ok && int(id) < len(t.shapes) {
		if callerKey != 0 {
			t.byCaller[varck] = id
		}
		return id, t.shapes[id].BBox, true
	}

	if len(t.shapes) >= math.MaxUint16 {
		capwarn.Hit(capwarn.CurveShapes)
		return 0, [4]float32{}, false
	}
	if len(segs) > math.MaxUint16 {
		capwarn.Hit(capwarn.CurveSegs)
		return 0, [4]float32{}, false
	}

	nSegs := len(segs)
	if cap(t.segXRange) < nSegs {
		t.segXRange = make([][2]float32, nSegs)
		t.segYRange = make([][2]float32, nSegs)
	} else {
		t.segXRange = t.segXRange[:nSegs]
		t.segYRange = t.segYRange[:nSegs]
	}

	minX, minY := float32(math.Inf(1)), float32(math.Inf(1))
	maxX, maxY := float32(math.Inf(-1)), float32(math.Inf(-1))
	for i := range segs {
		s := segs[i]
		x0, x1 := quadAxisBounds(s.P0[0], s.P1[0], s.P2[0])
		y0, y1 := quadAxisBounds(s.P0[1], s.P1[1], s.P2[1])
		t.segXRange[i] = [2]float32{x0, x1}
		t.segYRange[i] = [2]float32{y0, y1}
		if x0 < minX {
			minX = x0
		}
		if x1 > maxX {
			maxX = x1
		}
		if y0 < minY {
			minY = y0
		}
		if y1 > maxY {
			maxY = y1
		}
	}

	segStart := uint32(len(t.segs))
	t.segs = append(t.segs, segs...)

	nBands := min(max(nSegs/2, 4), curveMaxBands)
	hBands, vBands := nBands, nBands
	if maxY <= minY {
		hBands = 1
	}
	if maxX <= minX {
		vBands = 1
	}

	hBandStart := uint32(len(t.bands))
	spanY := maxY - minY
	invH := float32(0)
	if spanY > 1e-6 {
		invH = float32(hBands) / spanY
	}
	for b := range hBands {
		bStart := uint32(len(t.indices))
		bMin := minY
		bMax := maxY
		if invH > 0 {
			step := spanY / float32(hBands)
			bMin = minY + float32(b)*step
			bMax = minY + float32(b+1)*step
			if b == hBands-1 {
				bMax = maxY
			}
		}
		pad := max((bMax-bMin)*SlugBandBBoxEps, SlugBandBBoxEps)
		bMin -= pad
		bMax += pad
		for i := range segs {
			s := segs[i]
			if s.P0[1] == s.P1[1] && s.P1[1] == s.P2[1] {
				continue
			}
			r := t.segYRange[i]
			if r[1] >= bMin && r[0] <= bMax {
				t.indices = append(t.indices, segStart+uint32(i))
			}
		}
		// Lengyel descending control-X max sort enables fragment early-break once max(p0.x,p1.x,p2.x) < q.x - pad.
		bandIdx := t.indices[bStart:]
		if len(bandIdx) > 1 {
			slices.SortFunc(bandIdx, func(a, c uint32) int {
				sa := t.segs[a]
				sc := t.segs[c]
				maxA := max(sa.P0[0], max(sa.P1[0], sa.P2[0]))
				maxC := max(sc.P0[0], max(sc.P1[0], sc.P2[0]))
				return cmp.Compare(maxC, maxA)
			})
		}
		t.bands = append(t.bands, CurveBandGPU{
			Start: bStart,
			Count: uint32(len(t.indices)) - bStart,
		})
	}

	vBandStart := uint32(len(t.bands))
	spanX := maxX - minX
	invW := float32(0)
	if spanX > 1e-6 {
		invW = float32(vBands) / spanX
	}
	for b := range vBands {
		bStart := uint32(len(t.indices))
		bMin := minX
		bMax := maxX
		if invW > 0 {
			step := spanX / float32(vBands)
			bMin = minX + float32(b)*step
			bMax = minX + float32(b+1)*step
			if b == vBands-1 {
				bMax = maxX
			}
		}
		pad := max((bMax-bMin)*SlugBandBBoxEps, SlugBandBBoxEps)
		bMin -= pad
		bMax += pad
		for i := range segs {
			s := segs[i]
			if s.P0[0] == s.P1[0] && s.P1[0] == s.P2[0] {
				continue
			}
			r := t.segXRange[i]
			if r[1] >= bMin && r[0] <= bMax {
				t.indices = append(t.indices, segStart+uint32(i))
			}
		}
		// Descending control-Y max sort enables fragment early-break once max(p0.y,p1.y,p2.y) < q.y - pad.
		bandIdx := t.indices[bStart:]
		if len(bandIdx) > 1 {
			slices.SortFunc(bandIdx, func(a, c uint32) int {
				sa := t.segs[a]
				sc := t.segs[c]
				maxA := max(sa.P0[1], max(sa.P1[1], sa.P2[1]))
				maxC := max(sc.P0[1], max(sc.P1[1], sc.P2[1]))
				return cmp.Compare(maxC, maxA)
			})
		}
		t.bands = append(t.bands, CurveBandGPU{
			Start: bStart,
			Count: uint32(len(t.indices)) - bStart,
		})
	}

	shapeID := uint16(len(t.shapes))
	bbox := [4]float32{minX, minY, maxX, maxY}
	counts := uint32(hBands) | (uint32(vBands) << 8) | (uint32(nSegs) << 16)
	t.shapes = append(t.shapes, CurveShapeGPU{
		BBox:       bbox,
		HBandStart: hBandStart,
		VBandStart: vBandStart,
		SegStart:   segStart,
		Counts:     counts,
	})
	t.shapeGeom = append(t.shapeGeom, gKey)
	t.byGeom[gKey] = shapeID
	if callerKey != 0 {
		t.byCaller[varck] = shapeID
	}
	t.version++
	t.dirty = true
	return shapeID, bbox, true
}

func quadAxisBounds(p0, p1, p2 float32) (lo, hi float32) {
	lo = min(p0, p2)
	hi = max(p0, p2)
	denom := p0 - 2*p1 + p2
	if denom > 1e-6 || denom < -1e-6 {
		t := (p0 - p1) / denom
		if t > 0 && t < 1 {
			u := 1 - t
			v := u*u*p0 + 2*u*t*p1 + t*t*p2
			if v < lo {
				lo = v
			}
			if v > hi {
				hi = v
			}
		}
	}
	return lo, hi
}

func hashCurveSegs(segs []CurveSegGPU) curveKey {
	const (
		offset1 = uint64(14695981039346656037)
		prime1  = uint64(1099511628211)
		offset2 = uint64(0xcbf29ce484222325) ^ 0x9e3779b97f4a7c15
		prime2  = uint64(0x100000001b3)
	)
	h1 := offset1 ^ uint64(len(segs))
	h2 := offset2 ^ (uint64(len(segs)) << 17)
	for i := range segs {
		s := segs[i]
		words := [6]uint32{
			math.Float32bits(s.P0[0]), math.Float32bits(s.P0[1]),
			math.Float32bits(s.P1[0]), math.Float32bits(s.P1[1]),
			math.Float32bits(s.P2[0]), math.Float32bits(s.P2[1]),
		}
		for _, w := range words {
			h1 ^= uint64(w)
			h1 *= prime1
			h2 = (h2 * prime2) ^ (uint64(w) + 0x517cc1b727220a95)
		}
	}
	return curveKey{h1: h1, h2: h2}
}

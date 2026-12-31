package scene

import (
	"cmp"
	"math"
	"slices"
	"structs"

	"ekesti.dev/etch/internal/capwarn"
)

// BrushKind selects the fill evaluation mode in BrushGPU.
type BrushKind uint32

const (
	BrushSolid BrushKind = iota
	BrushLinearGradient
	BrushRadialGradient
	BrushConicGradient
	BrushStripes
)

// Brush spread, color-interpolation, and multi-stop flags packed in BrushGPU.Flags.
// Bits 8..23 store StopOffset (uint16) and bits 24..31 store StopCount (uint8) when
// BrushFlagMultiStop is set.
const (
	BrushFlagSpreadMask uint32 = 0x3
	BrushSpreadClamp    uint32 = 0
	BrushSpreadRepeat   uint32 = 1
	BrushSpreadReflect  uint32 = 2

	BrushFlagInterpOKLab  uint32 = 1 << 2
	BrushFlagInterpLinear uint32 = 1 << 3
	BrushFlagMultiStop    uint32 = 1 << 4
)

// PackMultiStopBrushFlags packs spread/interp mode bits along with a GradientStops
// range [offset, offset+count) into BrushGPU.Flags.
func PackMultiStopBrushFlags(spreadAndInterp uint32, stopOffset uint16, stopCount uint8) uint32 {
	return (spreadAndInterp & 0x0F) | BrushFlagMultiStop | (uint32(stopOffset) << 8) | (uint32(stopCount) << 24)
}

// GradientStopGPU is a 32-byte pointer-free GPU stop record stored in FramePlan.GradientStops.
type GradientStopGPU struct {
	_      structs.HostLayout
	Color  [4]float32 // premultiplied RGBA (16 B)
	Offset float32    // normalized stop position in [0, 1] (4 B)
	Pad    [3]float32 // 16-byte alignment padding (12 B)
}

// BrushID indexes a retained BrushTable entry (0 means unset / invalid).
type BrushID uint16

// BrushGPU is a 64-byte pointer-free GPU fill descriptor stored in FramePlan.Brushes.
type BrushGPU struct {
	_      structs.HostLayout
	Kind   BrushKind  // solid, linear, radial, conic, or stripes (4 B)
	Flags  uint32     // spread/interp/multi-stop bits + packed stop range (4 B)
	P0     [2]float32 // start point (linear/stripes) or center (radial/conic) in layer DIPs (8 B)
	P1     [2]float32 // end point (linear/stripes), (innerR,outerR) radial, or (startRad,sweepRad) conic (8 B)
	Color0 [4]float32 // premultiplied start RGBA (16 B)
	Color1 [4]float32 // premultiplied end RGBA (16 B)
	Stops  [2]float32 // normalized stop offsets [t0, t1] or stripe duty cycle (8 B)
}

type stopSpan struct {
	offset uint32
	count  uint16
	cap    uint16
}

type stopCompactRef struct {
	id     BrushID
	offset uint32
	count  uint16
}

// BrushTable holds flat GPU-uploadable gradient/fill descriptors and multi-stop
// ramps indexed by BrushID. BrushID 0 is reserved as an unset sentinel slot.
type BrushTable struct {
	entries     []BrushGPU
	stopSpans   []stopSpan
	stops       []GradientStopGPU
	compactRefs []stopCompactRef
	stopsDirty  bool
	deadStops   int
	alive       []bool
	free        []BrushID
	dirtyBits   []uint64
	dirtyIDs    []BrushID
	dirtyFlags  []bool
	rangesBuf   []ParamRange
	version     uint64
}

// NewBrushTable creates a BrushTable with reserved sentinel slot 0.
func NewBrushTable() *BrushTable {
	return &BrushTable{
		entries:    make([]BrushGPU, 1, 16),
		stopSpans:  make([]stopSpan, 1, 16),
		alive:      make([]bool, 1, 16),
		dirtyFlags: make([]bool, 1, 16),
		dirtyBits:  make([]uint64, 1, 4),
	}
}

// Alloc allocates a new BrushID initialized to b.
func (t *BrushTable) Alloc(b BrushGPU) (BrushID, bool) {
	var id BrushID
	if n := len(t.free); n > 0 {
		id = t.free[n-1]
		t.free = t.free[:n-1]
	} else {
		if len(t.entries) >= int(^BrushID(0)) {
			capwarn.Hit(capwarn.Brushes)
			return 0, false
		}
		id = BrushID(len(t.entries))
		t.entries = append(t.entries, BrushGPU{})
		t.stopSpans = append(t.stopSpans, stopSpan{})
		t.alive = append(t.alive, false)
		t.dirtyFlags = append(t.dirtyFlags, false)
		if word := int(id) >> 6; word >= len(t.dirtyBits) {
			t.dirtyBits = append(t.dirtyBits, 0)
		}
	}
	t.alive[id] = true
	t.entries[id] = b
	t.stopSpans[id] = stopSpan{}
	t.markDirty(id)
	return id, true
}

// AllocMultiStop allocates a BrushID using an explicit multi-stop ramp.
// When len(stops) <= 2, it folds into inline Color0/Color1/Stops unless > 2 stops are provided.
func (t *BrushTable) AllocMultiStop(b BrushGPU, stops []GradientStopGPU) (BrushID, bool) {
	id, ok := t.Alloc(b)
	if !ok {
		return 0, false
	}
	if !t.SetMultiStop(id, b, stops) {
		t.Free(id)
		return 0, false
	}
	return id, true
}

// SetMultiStop replaces id with descriptor b and multi-stop ramp stops, reusing
// existing stop-slab capacity in place when possible.
func (t *BrushTable) SetMultiStop(id BrushID, b BrushGPU, stops []GradientStopGPU) bool {
	if id == 0 || int(id) >= len(t.alive) || !t.alive[id] {
		return false
	}
	n := len(stops)
	if n > 255 {
		n = 255
		stops = stops[:255]
	}
	if n == 0 {
		t.releaseStopSpan(id)
		b.Flags &^= BrushFlagMultiStop
		return t.Set(id, b)
	}
	if n == 1 {
		t.releaseStopSpan(id)
		b.Flags &^= BrushFlagMultiStop
		b.Color0 = stops[0].Color
		b.Color1 = stops[0].Color
		return t.Set(id, b)
	}
	b.Color0 = stops[0].Color
	b.Color1 = stops[n-1].Color
	curSpan := t.stopSpans[id]
	if curSpan.count == uint16(n) && int(curSpan.offset)+n <= len(t.stops) {
		sorted := true
		for i := 1; i < n; i++ {
			if stops[i].Offset < stops[i-1].Offset {
				sorted = false
				break
			}
		}
		if sorted {
			cand := b
			cand.Flags = PackMultiStopBrushFlags(cand.Flags, uint16(curSpan.offset), uint8(n))
			if t.entries[id] == cand && slices.Equal(t.stops[curSpan.offset:curSpan.offset+uint32(n)], stops[:n]) {
				return true
			}
		}
	}
	var off uint32
	if n <= int(curSpan.cap) {
		off = curSpan.offset
		t.stopSpans[id].count = uint16(n)
	} else {
		if len(t.stops)+n > 65535 {
			liveOther := 0
			for j := BrushID(1); int(j) < len(t.entries); j++ {
				if j != id && t.alive[j] {
					liveOther += int(t.stopSpans[j].count)
				}
			}
			if liveOther+n > 65535 {
				capwarn.Hit(capwarn.GradStops)
				return false
			}
		}
		t.deadStops += int(curSpan.cap)
		t.stopSpans[id] = stopSpan{}
		if len(t.stops)+n > 65535 || (t.deadStops > len(t.stops)/2 && len(t.stops) > 64) {
			t.compactStops()
		}
		if len(t.stops)+n > 65535 {
			capwarn.Hit(capwarn.GradStops)
			return false
		}
		off = uint32(len(t.stops))
		t.stops = append(t.stops, stops...)
		t.stopSpans[id] = stopSpan{offset: off, count: uint16(n), cap: uint16(n)}
	}
	dst := t.stops[off : off+uint32(n)]
	copy(dst, stops)
	sortStopsIfNeeded(dst)
	b.Color0 = dst[0].Color
	b.Color1 = dst[n-1].Color
	b.Flags = PackMultiStopBrushFlags(b.Flags, uint16(off), uint8(n))
	t.entries[id] = b
	t.stopsDirty = true
	t.markDirty(id)
	return true
}

func sortStopsIfNeeded(dst []GradientStopGPU) {
	sorted := true
	for i := 1; i < len(dst); i++ {
		if dst[i].Offset < dst[i-1].Offset {
			sorted = false
			break
		}
	}
	if !sorted {
		slices.SortStableFunc(dst, func(a, b GradientStopGPU) int {
			return cmp.Compare(a.Offset, b.Offset)
		})
	}
}

func (t *BrushTable) releaseStopSpan(id BrushID) {
	sp := t.stopSpans[id]
	if sp.cap > 0 {
		t.deadStops += int(sp.cap)
		t.stopSpans[id] = stopSpan{}
	}
}

func (t *BrushTable) compactStops() {
	refs := t.compactRefs[:0]
	for id := BrushID(1); int(id) < len(t.entries); id++ {
		if !t.alive[id] {
			continue
		}
		sp := t.stopSpans[id]
		if sp.count == 0 {
			continue
		}
		refs = append(refs, stopCompactRef{id: id, offset: sp.offset, count: sp.count})
	}
	slices.SortFunc(refs, func(a, b stopCompactRef) int {
		return cmp.Compare(a.offset, b.offset)
	})
	w := 0
	for _, r := range refs {
		if int(r.offset) != w {
			copy(t.stops[w:w+int(r.count)], t.stops[r.offset:r.offset+uint32(r.count)])
			t.entries[r.id].Flags = PackMultiStopBrushFlags(t.entries[r.id].Flags, uint16(w), uint8(r.count))
			t.markDirty(r.id)
		}
		t.stopSpans[r.id] = stopSpan{offset: uint32(w), count: r.count, cap: r.count}
		w += int(r.count)
	}
	t.compactRefs = refs[:0]
	t.stops = t.stops[:w]
	t.deadStops = 0
	t.stopsDirty = true
}

// AllocMultiStopLinear allocates a linear multi-stop gradient brush.
func (t *BrushTable) AllocMultiStopLinear(x0, y0, x1, y1 float32, flags uint32, stops []GradientStopGPU) (BrushID, bool) {
	return t.AllocMultiStop(BrushGPU{Kind: BrushLinearGradient, Flags: flags, P0: [2]float32{x0, y0}, P1: [2]float32{x1, y1}, Stops: [2]float32{0, 1}}, stops)
}

// AllocMultiStopRadial allocates a radial multi-stop gradient brush.
func (t *BrushTable) AllocMultiStopRadial(cx, cy, innerR, outerR float32, flags uint32, stops []GradientStopGPU) (BrushID, bool) {
	return t.AllocMultiStop(BrushGPU{Kind: BrushRadialGradient, Flags: flags, P0: [2]float32{cx, cy}, P1: [2]float32{innerR, outerR}, Stops: [2]float32{0, 1}}, stops)
}

// AllocConicGradient allocates an angular conic gradient brush centered at (cx, cy).
func (t *BrushTable) AllocConicGradient(cx, cy, startAngleRad, sweepAngleRad float32, flags uint32, stops []GradientStopGPU) (BrushID, bool) {
	return t.AllocMultiStop(BrushGPU{Kind: BrushConicGradient, Flags: flags, P0: [2]float32{cx, cy}, P1: [2]float32{startAngleRad, sweepAngleRad}, Stops: [2]float32{0, 1}}, stops)
}

// AllocStripes allocates a repeating stripe brush driven by period vector (x0,y0)->(x1,y1).
func (t *BrushTable) AllocStripes(x0, y0, x1, y1, duty float32, flags uint32, c0, c1 [4]float32) (BrushID, bool) {
	if flags&BrushFlagSpreadMask == 0 {
		flags |= BrushSpreadRepeat
	}
	return t.Alloc(BrushGPU{
		Kind:   BrushStripes,
		Flags:  flags,
		P0:     [2]float32{x0, y0},
		P1:     [2]float32{x1, y1},
		Color0: c0,
		Color1: c1,
		Stops:  [2]float32{duty, 1},
	})
}

// Free releases id back to the pool and marks the zeroed slot dirty.
func (t *BrushTable) Free(id BrushID) bool {
	if id == 0 || int(id) >= len(t.alive) || !t.alive[id] {
		return false
	}
	t.releaseStopSpan(id)
	t.alive[id] = false
	t.entries[id] = BrushGPU{}
	t.free = append(t.free, id)
	t.markDirty(id)
	return true
}

// Set replaces the BrushGPU descriptor for id, marking dirty only if changed.
func (t *BrushTable) Set(id BrushID, b BrushGPU) bool {
	if id == 0 || int(id) >= len(t.alive) || !t.alive[id] {
		return false
	}
	if b.Flags&BrushFlagMultiStop == 0 && t.stopSpans[id].cap > 0 {
		t.releaseStopSpan(id)
	}
	if t.entries[id] == b {
		return true
	}
	t.entries[id] = b
	t.markDirty(id)
	return true
}

// Stops returns the flat multi-stop ramp table for GPU upload.
func (t *BrushTable) Stops() []GradientStopGPU { return t.stops }

// DrainStopsDirty reports whether GradientStops changed since the last compile and clears the flag.
func (t *BrushTable) DrainStopsDirty() bool {
	d := t.stopsDirty
	t.stopsDirty = false
	return d
}

// Get reads the BrushGPU entry for id.
func (t *BrushTable) Get(id BrushID) (BrushGPU, bool) {
	if id == 0 || int(id) >= len(t.alive) || !t.alive[id] {
		return BrushGPU{}, false
	}
	return t.entries[id], true
}

// Entries returns the flat slice of entries for GPU upload.
func (t *BrushTable) Entries() []BrushGPU { return t.entries }

// Version increments on any mutation.
func (t *BrushTable) Version() uint64 { return t.version }

// HasDirty reports whether any BrushID changed since the last DrainDirtyRanges.
func (t *BrushTable) HasDirty() bool { return len(t.dirtyIDs) > 0 }

// IsDirty reports exact dirtiness of id since the last DrainDirtyRanges.
func (t *BrushTable) IsDirty(id BrushID) bool {
	w := int(id) >> 6
	if w >= len(t.dirtyBits) {
		return false
	}
	return (t.dirtyBits[w] & (uint64(1) << (uint(id) & 63))) != 0
}

func (t *BrushTable) markDirty(id BrushID) {
	t.version++
	w := int(id) >> 6
	t.dirtyBits[w] |= uint64(1) << (uint(id) & 63)
	if !t.dirtyFlags[id] {
		t.dirtyFlags[id] = true
		t.dirtyIDs = append(t.dirtyIDs, id)
	}
}

// DrainDirtyRanges coalesces dirty brush indices into sorted contiguous spans
// into reusable storage (0 allocs in steady state) and clears dirty state.
func (t *BrushTable) DrainDirtyRanges() []ParamRange {
	if len(t.dirtyIDs) == 0 {
		return nil
	}
	slices.Sort(t.dirtyIDs)
	out := t.rangesBuf[:0]
	start := t.dirtyIDs[0]
	count := uint32(1)
	t.dirtyFlags[start] = false
	for _, id := range t.dirtyIDs[1:] {
		t.dirtyFlags[id] = false
		if uint32(id) == uint32(start)+count {
			count++
			continue
		}
		out = append(out, ParamRange{Start: uint32(start), Count: count})
		start = id
		count = 1
	}
	out = append(out, ParamRange{Start: uint32(start), Count: count})
	t.rangesBuf = out
	t.dirtyIDs = t.dirtyIDs[:0]
	clear(t.dirtyBits)
	return out
}

func extendedSRGBToLinear(c float32) float64 {
	v := float64(c)
	av := math.Abs(v)
	var lin float64
	if av <= 0.04045 {
		lin = av / 12.92
	} else {
		lin = math.Pow((av+0.055)/1.055, 2.4)
	}
	return math.Copysign(lin, v)
}

func linearToExtendedSRGB(lin float64) float32 {
	al := math.Abs(lin)
	var s float64
	if al <= 0.0031308 {
		s = 12.92 * al
	} else {
		s = 1.055*math.Pow(al, 1.0/2.4) - 0.055
	}
	return float32(math.Copysign(s, lin))
}

// SRGBToOklab converts straight extended-sRGB [r, g, b] and alpha a into
// Oklab [L, a_lab, b_lab, alpha] (unpremultiplied Lab with straight alpha)
// for FlagGradOklab gradient stops and perceptual interpolation.
func SRGBToOklab(r, g, b, a float32) [4]float32 {
	lr, lg, lb := extendedSRGBToLinear(r), extendedSRGBToLinear(g), extendedSRGBToLinear(b)
	l := math.Cbrt(0.4122214708*lr + 0.5363325363*lg + 0.0514459929*lb)
	m := math.Cbrt(0.2119034982*lr + 0.6806995451*lg + 0.1073969566*lb)
	s := math.Cbrt(0.0883024619*lr + 0.2817188376*lg + 0.6299787005*lb)
	L := 0.2104542553*l + 0.7936177850*m - 0.0040720468*s
	A := 1.9779984951*l - 2.4285922050*m + 0.4505937099*s
	B := 0.0259040371*l + 0.7827717662*m - 0.8086757660*s
	return [4]float32{float32(L), float32(A), float32(B), a}
}

// OklabPremulLerp interpolates two premultiplied extended-sRGB colors a, b in perceptual Oklab space
// without [0, 1] gamut clamping so wide-gamut colors (e.g. Display-P3) pass through cleanly.
func OklabPremulLerp(a, b [4]float32, t float32) [4]float32 {
	if t <= 0 {
		return a
	}
	if t >= 1 {
		return b
	}
	unpremul := func(p [4]float32) (float32, float32, float32, float32) {
		if p[3] <= 1e-6 {
			return 0, 0, 0, 0
		}
		inv := 1 / p[3]
		return p[0] * inv, p[1] * inv, p[2] * inv, p[3]
	}
	ra, ga, ba, aa := unpremul(a)
	rb, gb, bb, ab := unpremul(b)
	if aa <= 1e-6 {
		ra, ga, ba = rb, gb, bb
	} else if ab <= 1e-6 {
		rb, gb, bb = ra, ga, ba
	}
	oa := SRGBToOklab(ra, ga, ba, aa)
	ob := SRGBToOklab(rb, gb, bb, ab)
	L := float64(oa[0] + (ob[0]-oa[0])*t)
	A := float64(oa[1] + (ob[1]-oa[1])*t)
	B := float64(oa[2] + (ob[2]-oa[2])*t)
	alpha := aa + (ab-aa)*t
	if alpha <= 1e-6 {
		return [4]float32{}
	}
	l_ := L + 0.3963377774*A + 0.2158037573*B
	m_ := L - 0.1055613458*A - 0.0638541728*B
	s_ := L - 0.0894841775*A - 1.2914855480*B
	l := l_ * l_ * l_
	m := m_ * m_ * m_
	s := s_ * s_ * s_
	lr := +4.0767416621*l - 3.3077115913*m + 0.2309699292*s
	lg := -1.2684380046*l + 2.6097574011*m - 0.3413193965*s
	lb := -0.0041960863*l - 0.7034186147*m + 1.7076147010*s
	return [4]float32{linearToExtendedSRGB(lr) * alpha, linearToExtendedSRGB(lg) * alpha, linearToExtendedSRGB(lb) * alpha, alpha}
}

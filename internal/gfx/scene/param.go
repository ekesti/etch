package scene

import (
	"slices"
	"structs"
)

// ParamEntry is a 32-byte GPU-mirrored dynamic theme/animation parameter slot.
// Color holds premultiplied RGBA; Scalars holds arbitrary anim/thickness/alpha weights.
type ParamEntry struct {
	_       structs.HostLayout
	Color   [4]float32
	Scalars [4]float32
}

// ParamRange identifies a contiguous upload span inside ParamTable.
type ParamRange struct {
	Start, Count uint32
}

// ParamTable holds flat GPU-uploadable parameters indexed by ParamID.
// ParamID 0 is reserved as an unset/sentinel slot so primitives with ParamID==0
// never trigger false invalidations.
type ParamTable struct {
	entries    []ParamEntry
	alive      []bool
	free       []ParamID
	dirtyFlags []bool
	dirtyBits  []uint64
	dirtyIDs   []ParamID
	rangesBuf  []ParamRange
	version    uint64

	internMap  map[[4]float32]ParamID
	internRefs []uint32
	internKey  [][4]float32
	interned   []bool
}

// NewParamTable creates a ParamTable with reserved sentinel slot 0.
func NewParamTable() *ParamTable {
	return &ParamTable{
		entries:    make([]ParamEntry, 1, 32),
		alive:      make([]bool, 1, 32),
		dirtyFlags: make([]bool, 1, 32),
		dirtyBits:  make([]uint64, 1, 4),
	}
}

// Alloc allocates a new ParamID initialized to entry.
func (p *ParamTable) Alloc(entry ParamEntry) (ParamID, bool) {
	var id ParamID
	if n := len(p.free); n > 0 {
		id = p.free[n-1]
		p.free = p.free[:n-1]
	} else {
		if len(p.entries) >= int(^ParamID(0)) {
			return 0, false
		}
		id = ParamID(len(p.entries))
		p.entries = append(p.entries, ParamEntry{})
		p.alive = append(p.alive, false)
		p.dirtyFlags = append(p.dirtyFlags, false)
		if word := int(id) >> 6; word >= len(p.dirtyBits) {
			p.dirtyBits = append(p.dirtyBits, 0)
		}
	}
	p.alive[id] = true
	p.entries[id] = entry
	p.markDirty(id)
	return id, true
}

// Free releases id back to the pool and marks the zeroed slot dirty.
func (p *ParamTable) Free(id ParamID) bool {
	if id == 0 || int(id) >= len(p.alive) || !p.alive[id] {
		return false
	}
	if int(id) < len(p.interned) && p.interned[id] {
		delete(p.internMap, p.internKey[id])
		p.interned[id] = false
		p.internRefs[id] = 0
		p.internKey[id] = [4]float32{}
	}
	p.alive[id] = false
	p.entries[id] = ParamEntry{}
	p.free = append(p.free, id)
	p.markDirty(id)
	return true
}

// InternColor returns a shared refcounted ParamID holding premul (Alloc'd once per distinct RGBA),
// avoiding duplicate ParamTable slots across identical static border/accent strokes.
func (p *ParamTable) InternColor(premul [4]float32) (ParamID, bool) {
	if p == nil {
		return 0, false
	}
	if p.internMap != nil {
		if id, ok := p.internMap[premul]; ok && int(id) < len(p.alive) && p.alive[id] {
			p.internRefs[id]++
			return id, true
		}
	} else {
		p.internMap = make(map[[4]float32]ParamID, 16)
	}
	id, ok := p.Alloc(ParamEntry{Color: premul})
	if !ok {
		return 0, false
	}
	if int(id) >= len(p.interned) {
		n := max(int(id)+1, len(p.interned)*2, len(p.entries), 16)
		growRefs := make([]uint32, n)
		copy(growRefs, p.internRefs)
		p.internRefs = growRefs
		growKeys := make([][4]float32, n)
		copy(growKeys, p.internKey)
		p.internKey = growKeys
		growFlags := make([]bool, n)
		copy(growFlags, p.interned)
		p.interned = growFlags
	}
	p.internMap[premul] = id
	p.internRefs[id] = 1
	p.internKey[id] = premul
	p.interned[id] = true
	return id, true
}

// ReleaseColor decrements the intern refcount for id and frees it when the last reference drops.
func (p *ParamTable) ReleaseColor(id ParamID) bool {
	if p == nil || id == 0 || int(id) >= len(p.alive) || !p.alive[id] {
		return false
	}
	if int(id) >= len(p.interned) || !p.interned[id] {
		return p.Free(id)
	}
	if p.internRefs[id] > 1 {
		p.internRefs[id]--
		return true
	}
	return p.Free(id)
}

// Set replaces both Color and Scalars for id, marking dirty only if changed.
func (p *ParamTable) Set(id ParamID, entry ParamEntry) bool {
	if id == 0 || int(id) >= len(p.alive) || !p.alive[id] {
		return false
	}
	if p.entries[id] == entry {
		return true
	}
	p.entries[id] = entry
	p.markDirty(id)
	return true
}

// SetColor updates only the Color field of id.
func (p *ParamTable) SetColor(id ParamID, rgba [4]float32) bool {
	if id == 0 || int(id) >= len(p.alive) || !p.alive[id] {
		return false
	}
	if p.entries[id].Color == rgba {
		return true
	}
	p.entries[id].Color = rgba
	p.markDirty(id)
	return true
}

// SetScalars updates only the Scalars field of id.
func (p *ParamTable) SetScalars(id ParamID, scalars [4]float32) bool {
	if id == 0 || int(id) >= len(p.alive) || !p.alive[id] {
		return false
	}
	if p.entries[id].Scalars == scalars {
		return true
	}
	p.entries[id].Scalars = scalars
	p.markDirty(id)
	return true
}

// Get reads the ParamEntry for id.
func (p *ParamTable) Get(id ParamID) (ParamEntry, bool) {
	if id == 0 || int(id) >= len(p.alive) || !p.alive[id] {
		return ParamEntry{}, false
	}
	return p.entries[id], true
}

// Entries returns the flat slice of entries for direct GPU buffer upload.
func (p *ParamTable) Entries() []ParamEntry { return p.entries }

// IsDirty reports exact dirtiness of id since the last DrainDirtyRanges.
func (p *ParamTable) IsDirty(id ParamID) bool {
	w := int(id) >> 6
	if w >= len(p.dirtyBits) {
		return false
	}
	return (p.dirtyBits[w] & (uint64(1) << (uint(id) & 63))) != 0
}

// Version increments on any mutation.
func (p *ParamTable) Version() uint64 { return p.version }

func (p *ParamTable) markDirty(id ParamID) {
	p.version++
	bw := int(id) >> 6
	p.dirtyBits[bw] |= uint64(1) << (uint(id) & 63)
	if !p.dirtyFlags[id] {
		p.dirtyFlags[id] = true
		p.dirtyIDs = append(p.dirtyIDs, id)
	}
}

// DrainDirtyRanges coalesces dirty parameter indices into sorted contiguous
// ParamRange spans into internal scratch (0 allocs in steady state) and clears dirty state.
func (p *ParamTable) DrainDirtyRanges() []ParamRange {
	if len(p.dirtyIDs) == 0 {
		return nil
	}
	slices.Sort(p.dirtyIDs)
	out := p.rangesBuf[:0]
	cur := ParamRange{Start: uint32(p.dirtyIDs[0]), Count: 1}
	p.dirtyFlags[p.dirtyIDs[0]] = false
	for _, id := range p.dirtyIDs[1:] {
		p.dirtyFlags[id] = false
		idx := uint32(id)
		if idx == cur.Start+cur.Count {
			cur.Count++
		} else {
			out = append(out, cur)
			cur = ParamRange{Start: idx, Count: 1}
		}
	}
	out = append(out, cur)
	p.rangesBuf = out
	p.dirtyIDs = p.dirtyIDs[:0]
	clear(p.dirtyBits)
	return out
}

// LiveCount returns the number of currently allocated ParamTable slots in O(1).
func (p *ParamTable) LiveCount() int {
	if p == nil {
		return 0
	}
	return max(len(p.entries)-1-len(p.free), 0)
}

// ClearDirty resets dirty flags without returning ranges.
func (p *ParamTable) ClearDirty() {
	for _, id := range p.dirtyIDs {
		p.dirtyFlags[id] = false
	}
	p.dirtyIDs = p.dirtyIDs[:0]
	clear(p.dirtyBits)
}

package gpu

import (
	"fmt"
	"math"
	"sort"
	"sync"
	"sync/atomic"
)

// inFlightRetireFrames bounds the GPU in-flight frame depth before an old
// external texture generation's OnRelease hook is invoked.
const inFlightRetireFrames = 3

// ChromaSize420 returns the chroma plane size of a 4:2:0 image of w x h luma samples.
func ChromaSize420(w, h int) (cw, ch int) { return (w + 1) / 2, (h + 1) / 2 }

// CPUPlaneLayout is the validated geometry of an ExternalTextureDesc's CPU planes.
type CPUPlaneLayout struct {
	YStride      int // bytes per luma (or RGBA) row
	ChromaW      int // chroma samples per row (YCbCr formats)
	ChromaH      int // chroma rows (YCbCr formats)
	ChromaStride int // bytes per chroma row (NV12: interleaved CbCr; I420: per plane)
}

// CPUPlanes resolves default strides and validates that the CPU fallback buffers
// of d are large enough for its Format and size. ok is false when any required
// plane is missing or short.
func CPUPlanes(d *ExternalTextureDesc) (l CPUPlaneLayout, ok bool) {
	if d == nil || d.Width <= 0 || d.Height <= 0 {
		return l, false
	}
	need := func(buf []byte, stride, rowBytes, rows int) bool {
		if stride <= 0 || rowBytes <= 0 || rows <= 0 || stride < rowBytes {
			return false
		}
		if uint64(len(buf)) < uint64(rowBytes) {
			return false
		}
		if rows == 1 {
			return true
		}
		return uint64(rows-1) <= (uint64(len(buf))-uint64(rowBytes))/uint64(stride)
	}
	switch d.Format {
	case TexFormatNV12, TexFormatI420:
		l.YStride = max(d.CPUStride, d.Width)
		l.ChromaW, l.ChromaH = ChromaSize420(d.Width, d.Height)
		rowBytes := l.ChromaW
		if d.Format == TexFormatNV12 {
			if l.ChromaW > math.MaxInt/2 {
				return l, false
			}
			rowBytes = 2 * l.ChromaW
		}
		l.ChromaStride = max(d.CPUChromaStride, rowBytes)
		ok = need(d.CPUPixels, l.YStride, d.Width, d.Height) && need(d.CPUChroma, l.ChromaStride, rowBytes, l.ChromaH)
		if d.Format == TexFormatI420 {
			ok = ok && need(d.CPUChromaV, l.ChromaStride, rowBytes, l.ChromaH)
		}
		return l, ok
	default:
		if d.Width > math.MaxInt/4 {
			return l, false
		}
		rowBytes := 4 * d.Width
		l.YStride = max(d.CPUStride, rowBytes)
		return l, need(d.CPUPixels, l.YStride, rowBytes, d.Height)
	}
}

// DMABufPlane describes one validated plane of an ExternalHandleDMABuf descriptor.
type DMABufPlane struct {
	FD     int32
	Width  int
	Height int
	Offset uint32
	Stride uint32
	BPP    int // bytes per pixel/sample element for this plane (RGBA/BGRA=4, Y/U/V=1, NV12 UV=2)
}

// DMABufPlaneLayout is the validated plane geometry of an ExternalHandleDMABuf descriptor.
type DMABufPlaneLayout struct {
	Count  int
	Planes [3]DMABufPlane
}

// DMABufPlanes resolves per-plane FDs, dimensions, offsets, and strides for an
// ExternalHandleDMABuf descriptor and validates PlaneCount, FDs, and Strides.
// Existing single-plane callers that omit PlaneCount and Strides without an
// explicit DRM modifier remain valid.
func DMABufPlanes(d *ExternalTextureDesc) (DMABufPlaneLayout, error) {
	var l DMABufPlaneLayout
	if d == nil || d.Width <= 0 || d.Height <= 0 {
		return l, fmt.Errorf("invalid dimensions")
	}
	var dims [3][3]int // [plane]{w, h, bpp}
	switch d.Format {
	case TexFormatRGBA8Premul, TexFormatBGRA8Premul:
		l.Count = 1
		dims[0] = [3]int{d.Width, d.Height, 4}
	case TexFormatNV12:
		l.Count = 2
		cw, ch := ChromaSize420(d.Width, d.Height)
		dims[0] = [3]int{d.Width, d.Height, 1}
		dims[1] = [3]int{cw, ch, 2}
	case TexFormatI420:
		l.Count = 3
		cw, ch := ChromaSize420(d.Width, d.Height)
		dims[0] = [3]int{d.Width, d.Height, 1}
		dims[1] = [3]int{cw, ch, 1}
		dims[2] = [3]int{cw, ch, 1}
	default:
		return l, fmt.Errorf("unsupported DMA-BUF format %s", d.Format)
	}
	if d.PlaneCount != 0 && d.PlaneCount != l.Count {
		return DMABufPlaneLayout{}, fmt.Errorf("plane count %d does not match %s (%d planes)", d.PlaneCount, d.Format, l.Count)
	}
	explicitMod := d.HasDRMModifier || d.DRMModifier != 0
	for i := range l.Count {
		fd := d.FD
		if d.HasPlaneFDs {
			fd = d.PlaneFDs[i]
		}
		if fd < 0 {
			return DMABufPlaneLayout{}, fmt.Errorf("plane %d has invalid DMA-BUF fd %d", i, fd)
		}
		pw, ph, bpp := dims[i][0], dims[i][1], dims[i][2]
		if uint64(pw) > math.MaxUint32/uint64(bpp) {
			return DMABufPlaneLayout{}, fmt.Errorf("plane %d row bytes overflow for width %d", i, pw)
		}
		minStride := uint32(pw * bpp)
		stride := d.Strides[i]
		if stride == 0 {
			if explicitMod || l.Count > 1 {
				return DMABufPlaneLayout{}, fmt.Errorf("plane %d missing stride (minimum %d)", i, minStride)
			}
		} else if stride < minStride {
			return DMABufPlaneLayout{}, fmt.Errorf("plane %d stride %d < minimum row bytes %d", i, stride, minStride)
		}
		l.Planes[i] = DMABufPlane{
			FD:     fd,
			Width:  pw,
			Height: ph,
			Offset: d.Offsets[i],
			Stride: stride,
			BPP:    bpp,
		}
	}
	return l, nil
}

// TextureEntry is a thread-safe snapshot of a live TextureRegistry slot.
type TextureEntry struct {
	ID     uint16
	Gen    uint32
	HasCur bool
	Desc   ExternalTextureDesc
}

type regWatch struct {
	id uint64
	fn func()
}

type timelineState struct {
	completedFence uint64
	activeMaxFence uint64
}

type timelineWait struct {
	tid     uint64
	fence   uint64
	pending bool
}

type regSlot struct {
	id              uint16
	gen             uint32
	hasCur          bool
	retireFence     uint64
	boundSinceFence atomic.Bool
	waits           []timelineWait
	desc            ExternalTextureDesc
	watchers        []regWatch
}

type retiredTexEntry struct {
	id          uint16
	onRelease   func()
	retireFrame uint64
	retireFence uint64
	fenceGated  bool
	waits       []timelineWait
}

// TextureRegistry manages external GPU and exported pass/surface textures by
// compact uint16 IDs with generational handles, watch listeners, and a 3-frame
// retire ring for safe zero-copy producer buffer recycling.
type TextureRegistry struct {
	mu             sync.RWMutex
	frame          atomic.Uint64
	completedFence atomic.Uint64
	activeMaxFence uint64
	writeEpoch     atomic.Uint64
	evictEpoch     atomic.Uint64
	nextID         uint16
	nextWatch      uint64
	nextTimeline   uint64
	timelines      map[uint64]*timelineState
	slots          map[uint16]*regSlot
	retired        []retiredTexEntry
	closed         bool
}

// NewTextureRegistry allocates an empty TextureRegistry.
func NewTextureRegistry() *TextureRegistry {
	return &TextureRegistry{
		nextID:    1,
		timelines: make(map[uint64]*timelineState, 4),
		slots:     make(map[uint16]*regSlot, 16),
	}
}

// RegisterTimeline allocates an independent monotonic GPU fence timeline ID (>= 1)
// for a renderer sharing this TextureRegistry. Timeline 0 is reserved for legacy
// untagged RetireOnFence/CompleteFence callers.
func (r *TextureRegistry) RegisterTimeline() uint64 {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	r.nextTimeline++
	if r.nextTimeline == 0 {
		r.nextTimeline = 1
	}
	tid := r.nextTimeline
	if r.timelines == nil {
		r.timelines = make(map[uint64]*timelineState, 4)
	}
	r.timelines[tid] = &timelineState{}
	r.mu.Unlock()
	return tid
}

// UnregisterTimeline detaches a renderer's timeline after the renderer has drained
// all in-flight GPU work on that timeline, releasing any retired textures whose
// remaining waits are now satisfied.
func (r *TextureRegistry) UnregisterTimeline(tid uint64) {
	if r == nil || tid == 0 {
		return
	}
	r.mu.Lock()
	delete(r.timelines, tid)
	for _, sl := range r.slots {
		sl.waits = removeTimelineWait(sl.waits, tid)
	}
	for i := range r.retired {
		r.retired[i].waits = removeTimelineWait(r.retired[i].waits, tid)
	}
	ready := r.drainReadyLocked(r.frame.Load())
	r.mu.Unlock()
	for _, fn := range ready {
		fn()
	}
}

func removeTimelineWait(ws []timelineWait, tid uint64) []timelineWait {
	if len(ws) == 0 {
		return ws
	}
	out := ws[:0]
	for _, w := range ws {
		if w.tid != tid {
			out = append(out, w)
		}
	}
	return out
}

func upsertTimelineWait(ws []timelineWait, tid, fence uint64, pending bool, clearPending bool) []timelineWait {
	for i := range ws {
		if ws[i].tid == tid {
			if fence > ws[i].fence {
				ws[i].fence = fence
			}
			if pending {
				ws[i].pending = true
			} else if clearPending {
				ws[i].pending = false
			}
			return ws
		}
	}
	return append(ws, timelineWait{tid: tid, fence: fence, pending: pending})
}

func (r *TextureRegistry) allocIDLocked() (uint16, bool) {
	if len(r.slots) >= 65535 {
		return 0, false
	}
	id := r.nextID
	for range 65535 {
		if id == 0 {
			id = 1
		}
		if _, exists := r.slots[id]; !exists {
			next := id + 1
			if next == 0 {
				next = 1
			}
			r.nextID = next
			return id, true
		}
		id++
	}
	return 0, false
}

// Alloc reserves a fresh ExternalTexture slot ID without attaching a frame yet.
func (r *TextureRegistry) Alloc() TextureHandle {
	if r == nil {
		return TextureHandle{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return TextureHandle{}
	}
	id, ok := r.allocIDLocked()
	if !ok {
		return TextureHandle{}
	}
	r.slots[id] = &regSlot{id: id, gen: 1}
	return MakeTextureHandle(id, 1)
}

func releaseDesc(desc ExternalTextureDesc) {
	if desc.OnRelease != nil {
		desc.OnRelease()
	}
}

// Register allocates a new ExternalTexture slot and populates its initial descriptor.
func (r *TextureRegistry) Register(desc ExternalTextureDesc) (TextureHandle, bool) {
	if r == nil {
		return TextureHandle{}, false
	}
	r.mu.Lock()
	id, ok := uint16(0), false
	if !r.closed {
		id, ok = r.allocIDLocked()
	}
	if !ok {
		r.mu.Unlock()
		releaseDesc(desc)
		return TextureHandle{}, false
	}
	r.slots[id] = &regSlot{id: id, gen: 1, hasCur: true, desc: desc}
	r.writeEpoch.Add(1)
	r.mu.Unlock()
	return MakeTextureHandle(id, 1), true
}

// Update atomically swaps the backing descriptor on slot h, queueing any prior
// generation's OnRelease hook in the 3-frame retire ring, bumping Generation,
// and notifying watchers outside locks.
func (r *TextureRegistry) Update(h TextureHandle, desc ExternalTextureDesc) (TextureHandle, bool) {
	id, gen := TextureHandleParts(h)
	if r == nil || id == 0 {
		releaseDesc(desc)
		return TextureHandle{}, false
	}
	r.mu.Lock()
	sl := r.slots[id]
	if r.closed || sl == nil || sl.gen != gen {
		r.mu.Unlock()
		releaseDesc(desc)
		return TextureHandle{}, false
	}
	r.retireSlotLocked(sl)
	sl.retireFence = 0
	if sl.gen++; sl.gen == 0 {
		sl.gen = 1
	}
	sl.desc, sl.hasCur = desc, true
	out := MakeTextureHandle(sl.id, sl.gen)
	r.writeEpoch.Add(1)
	cbs := r.snapshotWatchersLocked(sl)
	r.mu.Unlock()
	for _, fn := range cbs {
		fn()
	}
	return out, true
}

// Get returns a snapshot of the texture registered at id and marks a pending
// legacy-timeline bind so concurrent updates do not release before RetireOnFence.
func (r *TextureRegistry) Get(id uint16) (TextureEntry, bool) {
	if r == nil || id == 0 {
		return TextureEntry{}, false
	}
	r.mu.RLock()
	sl := r.slots[id]
	if sl == nil {
		r.mu.RUnlock()
		return TextureEntry{}, false
	}
	if sl.hasCur {
		sl.boundSinceFence.Store(true)
	}
	entry := TextureEntry{ID: sl.id, Gen: sl.gen, HasCur: sl.hasCur, Desc: sl.desc}
	r.mu.RUnlock()
	return entry, true
}

// GetOnTimeline returns a snapshot of the texture registered at id and records an
// in-flight bind on renderer timeline tid so concurrent Update/Delete calls wait for
// tid's submission even if Update races between GetOnTimeline and RetireOnTimeline.
// When tid == 0 it falls back to legacy Get.
func (r *TextureRegistry) GetOnTimeline(tid uint64, id uint16) (TextureEntry, bool) {
	if tid == 0 {
		return r.Get(id)
	}
	if r == nil || id == 0 {
		return TextureEntry{}, false
	}
	r.mu.Lock()
	sl := r.slots[id]
	if sl == nil {
		r.mu.Unlock()
		return TextureEntry{}, false
	}
	if sl.hasCur && r.timelines[tid] != nil {
		sl.waits = upsertTimelineWait(sl.waits, tid, 0, true, false)
	}
	entry := TextureEntry{ID: sl.id, Gen: sl.gen, HasCur: sl.hasCur, Desc: sl.desc}
	r.mu.Unlock()
	return entry, true
}

// Peek returns a read-only snapshot of the texture registered at id without
// latching any GPU fence or timeline pending-bind state (safe for synchronous
// CPU/software consumers and cache eviction sweeps).
func (r *TextureRegistry) Peek(id uint16) (TextureEntry, bool) {
	if r == nil || id == 0 {
		return TextureEntry{}, false
	}
	r.mu.RLock()
	sl := r.slots[id]
	if sl == nil {
		r.mu.RUnlock()
		return TextureEntry{}, false
	}
	entry := TextureEntry{ID: sl.id, Gen: sl.gen, HasCur: sl.hasCur, Desc: sl.desc}
	r.mu.RUnlock()
	return entry, true
}

// Has reports whether slot id is currently registered without mutating bind state.
func (r *TextureRegistry) Has(id uint16) bool {
	if r == nil || id == 0 {
		return false
	}
	r.mu.RLock()
	_, ok := r.slots[id]
	r.mu.RUnlock()
	return ok
}

// Delete retires and removes texture slot id from the registry.
func (r *TextureRegistry) Delete(id uint16) bool { return r.deleteSlot(id, 0, false) }

// DeleteHandle deletes h only if h is non-zero and matches the slot's current generation.
func (r *TextureRegistry) DeleteHandle(h TextureHandle) bool {
	id, gen := TextureHandleParts(h)
	return r.deleteSlot(id, gen, true)
}

func (r *TextureRegistry) deleteSlot(id uint16, gen uint32, checkGen bool) bool {
	if r == nil || id == 0 {
		return false
	}
	r.mu.Lock()
	sl := r.slots[id]
	if sl == nil || (checkGen && sl.gen != gen) {
		r.mu.Unlock()
		return false
	}
	r.retireSlotLocked(sl)
	delete(r.slots, id)
	r.evictEpoch.Add(1)
	cbs := r.snapshotWatchersLocked(sl)
	r.mu.Unlock()
	for _, fn := range cbs {
		fn()
	}
	return true
}

func (r *TextureRegistry) retireSlotLocked(sl *regSlot) {
	if !sl.hasCur || sl.desc.OnRelease == nil {
		sl.boundSinceFence.Store(false)
		sl.waits = sl.waits[:0]
		return
	}
	rf := sl.retireFence
	pendingBind := sl.boundSinceFence.Swap(false)
	if rf > 0 || r.activeMaxFence > 0 {
		rf = max(rf, r.activeMaxFence)
		if pendingBind {
			if base := max(rf, r.completedFence.Load()); base < math.MaxUint64-1 {
				rf = base + 1
			}
		}
	}
	var waits []timelineWait
	if len(sl.waits) > 0 {
		waits = make([]timelineWait, 0, len(sl.waits))
		for _, w := range sl.waits {
			tl := r.timelines[w.tid]
			if tl == nil {
				continue
			}
			wf := w.fence
			if w.pending {
				base := max(wf, max(tl.activeMaxFence, tl.completedFence))
				if base < math.MaxUint64-1 {
					wf = base + 1
				}
			}
			if wf > 0 {
				waits = append(waits, timelineWait{tid: w.tid, fence: wf})
			}
		}
		sl.waits = sl.waits[:0]
	}
	r.retired = append(r.retired, retiredTexEntry{
		id:          sl.id,
		onRelease:   sl.desc.OnRelease,
		retireFrame: r.frame.Load() + inFlightRetireFrames,
		retireFence: rf,
		fenceGated:  rf > 0 || len(waits) > 0,
		waits:       waits,
	})
}

// RetireOnTimeline binds a per-renderer GPU submission fence on timeline tid to
// pending retired entries for id and id's active slot so OnRelease waits until
// CompleteTimeline(tid, ...) reaches fence (or tid unregisters after GPU drain).
func (r *TextureRegistry) RetireOnTimeline(tid uint64, id uint16, fence uint64) {
	if tid == 0 {
		r.RetireOnFence(id, fence)
		return
	}
	if r == nil || id == 0 || fence == 0 || fence == math.MaxUint64 {
		return
	}
	r.mu.Lock()
	tl := r.timelines[tid]
	if tl == nil {
		r.mu.Unlock()
		return
	}
	tl.activeMaxFence = max(tl.activeMaxFence, fence)
	if sl := r.slots[id]; sl != nil {
		sl.waits = upsertTimelineWait(sl.waits, tid, fence, false, true)
	}
	for i := range r.retired {
		if r.retired[i].id == id {
			r.retired[i].waits = upsertTimelineWait(r.retired[i].waits, tid, fence, false, true)
			r.retired[i].fenceGated = true
		}
	}
	r.mu.Unlock()
}

// CompleteTimeline advances completedFence on renderer timeline tid and invokes
// any retired OnRelease hooks whose fence/timeline waits are all satisfied.
func (r *TextureRegistry) CompleteTimeline(tid uint64, completedFence uint64) {
	if tid == 0 {
		r.CompleteFence(completedFence)
		return
	}
	if r == nil || completedFence == math.MaxUint64 {
		return
	}
	r.mu.Lock()
	if tl := r.timelines[tid]; tl != nil && completedFence > tl.completedFence {
		tl.completedFence = completedFence
	}
	ready := r.drainReadyLocked(r.frame.Load())
	r.mu.Unlock()
	for _, fn := range ready {
		fn()
	}
}

// RetireOnFence binds a legacy timeline-0 GPU submission fence to pending retired
// entries for id and id's active slot so OnRelease waits until CompleteFence reaches fence.
func (r *TextureRegistry) RetireOnFence(id uint16, fence uint64) {
	if r == nil || id == 0 || fence == 0 || fence == math.MaxUint64 {
		return
	}
	r.mu.Lock()
	r.activeMaxFence = max(r.activeMaxFence, fence)
	if sl := r.slots[id]; sl != nil {
		sl.retireFence = max(sl.retireFence, fence)
		sl.boundSinceFence.Store(false)
	}
	for i := range r.retired {
		if r.retired[i].id == id {
			r.retired[i].retireFence = max(r.retired[i].retireFence, fence)
			r.retired[i].fenceGated = true
		}
	}
	r.mu.Unlock()
}

// CompleteFence advances the legacy timeline-0 completed GPU fence and invokes ready OnRelease hooks.
// Guarded against math.MaxUint64 poisoning on a shared TextureRegistry.
func (r *TextureRegistry) CompleteFence(completedFence uint64) {
	r.advanceAndDrain(false, completedFence)
}

// AdvanceFrame advances the GPU frame counter and invokes ready OnRelease hooks.
func (r *TextureRegistry) AdvanceFrame() uint64 { return r.advanceAndDrain(true, 0) }

func (r *TextureRegistry) isRetiredReadyLocked(e *retiredTexEntry, curFrame, legacyCF uint64) bool {
	if !e.fenceGated {
		return e.retireFrame <= curFrame
	}
	if e.retireFence > 0 && e.retireFence > legacyCF {
		return false
	}
	for _, w := range e.waits {
		if tl := r.timelines[w.tid]; tl != nil && w.fence > tl.completedFence {
			return false
		}
	}
	return true
}

func (r *TextureRegistry) drainReadyLocked(curFrame uint64) []func() {
	if len(r.retired) == 0 {
		return nil
	}
	cf, kept := r.completedFence.Load(), r.retired[:0]
	var ready []func()
	for i := range r.retired {
		e := &r.retired[i]
		if r.isRetiredReadyLocked(e, curFrame, cf) {
			if e.onRelease != nil {
				ready = append(ready, e.onRelease)
			}
		} else {
			kept = append(kept, *e)
		}
	}
	clear(r.retired[len(kept):])
	r.retired = kept
	return ready
}

func (r *TextureRegistry) advanceAndDrain(incFrame bool, completedFence uint64) uint64 {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	f := r.frame.Load()
	if incFrame {
		f = r.frame.Add(1)
	} else if completedFence == math.MaxUint64 {
		// Never latch math.MaxUint64 into completedFence; if no live slots remain
		// on the registry, safely advance legacy timeline 0 up to activeMaxFence only.
		if len(r.slots) == 0 && r.activeMaxFence > r.completedFence.Load() && r.activeMaxFence < math.MaxUint64 {
			r.completedFence.Store(r.activeMaxFence)
		}
	} else if completedFence > r.completedFence.Load() {
		r.completedFence.Store(completedFence)
	}
	ready := r.drainReadyLocked(f)
	r.mu.Unlock()
	for _, fn := range ready {
		fn()
	}
	return f
}

// FlushRetired immediately invokes all pending OnRelease hooks in the retire ring.
func (r *TextureRegistry) FlushRetired() {
	if r == nil {
		return
	}
	r.mu.Lock()
	var ready []func()
	if len(r.retired) > 0 {
		ready = make([]func(), 0, len(r.retired))
		for i := range r.retired {
			if r.retired[i].onRelease != nil {
				ready = append(ready, r.retired[i].onRelease)
			}
		}
		clear(r.retired)
		r.retired = r.retired[:0]
	}
	r.mu.Unlock()
	for _, fn := range ready {
		fn()
	}
}

// Close deletes all active texture slots and immediately invokes all pending OnRelease callbacks.
func (r *TextureRegistry) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.closed = true
	var ready []func()
	for id, sl := range r.slots {
		if sl.hasCur && sl.desc.OnRelease != nil {
			ready = append(ready, sl.desc.OnRelease)
		}
		delete(r.slots, id)
	}
	for i := range r.retired {
		if r.retired[i].onRelease != nil {
			ready = append(ready, r.retired[i].onRelease)
		}
	}
	clear(r.retired)
	r.retired = nil
	r.evictEpoch.Add(1)
	r.mu.Unlock()
	for _, fn := range ready {
		fn()
	}
}

// Len returns the number of currently registered slots.
func (r *TextureRegistry) Len() int {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	n := len(r.slots)
	r.mu.RUnlock()
	return n
}

// Frame returns the current retired frame counter.
func (r *TextureRegistry) Frame() uint64 {
	if r == nil {
		return 0
	}
	return r.frame.Load()
}
func (r *TextureRegistry) WriteEpoch() uint64 {
	if r == nil {
		return 0
	}
	return r.writeEpoch.Load()
}
func (r *TextureRegistry) EvictEpoch() uint64 {
	if r == nil {
		return 0
	}
	return r.evictEpoch.Load()
}

// ForEach iterates currently registered slots under a read lock without mutating
// generations or triggering callbacks. Returning false stops iteration early.
func (r *TextureRegistry) ForEach(fn func(TextureEntry) bool) {
	if r == nil || fn == nil {
		return
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, sl := range r.slots {
		if !fn(TextureEntry{ID: sl.id, Gen: sl.gen, HasCur: sl.hasCur, Desc: sl.desc}) {
			return
		}
	}
}

// PutSnapshot inserts or updates exact slot id for cross-process / replay mirroring.
func (r *TextureRegistry) PutSnapshot(id uint16, desc ExternalTextureDesc) bool {
	if r == nil || id == 0 {
		releaseDesc(desc)
		return false
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		releaseDesc(desc)
		return false
	}
	sl := r.slots[id]
	if sl == nil {
		sl = &regSlot{id: id, gen: 1}
		r.slots[id] = sl
	} else {
		r.retireSlotLocked(sl)
		sl.retireFence = 0
		if sl.gen++; sl.gen == 0 {
			sl.gen = 1
		}
	}
	sl.desc, sl.hasCur = desc, true
	if id >= r.nextID {
		if r.nextID = id + 1; r.nextID == 0 {
			r.nextID = 1
		}
	}
	r.writeEpoch.Add(1)
	cbs := r.snapshotWatchersLocked(sl)
	r.mu.Unlock()
	for _, fn := range cbs {
		fn()
	}
	return true
}

func cloneBytes(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	return append([]byte(nil), b...)
}

// CloneCPU returns an independent CPU-safe TextureRegistry snapshot containing copies
// of registered slots' descriptors/buffers so off-main software fallback never races.
func (r *TextureRegistry) CloneCPU() *TextureRegistry {
	if r == nil {
		return nil
	}
	out := NewTextureRegistry()
	r.mu.RLock()
	defer r.mu.RUnlock()
	out.nextID = r.nextID
	for id, sl := range r.slots {
		if !sl.hasCur {
			continue
		}
		d := sl.desc
		d.OnRelease = nil
		d.CPUPixels, d.CPUChroma, d.CPUChromaV = cloneBytes(d.CPUPixels), cloneBytes(d.CPUChroma), cloneBytes(d.CPUChromaV)
		out.slots[id] = &regSlot{id: sl.id, gen: sl.gen, hasCur: true, desc: d}
	}
	return out
}

// Watch subscribes fn to Update and Delete events on texture slot id,
// returning an idempotent unwatch closure.
func (r *TextureRegistry) Watch(id uint16, fn func()) func() {
	if r == nil || id == 0 || fn == nil {
		return func() {}
	}
	r.mu.Lock()
	sl := r.slots[id]
	if sl == nil || r.closed {
		r.mu.Unlock()
		return func() {}
	}
	r.nextWatch++
	wid := r.nextWatch
	sl.watchers = append(sl.watchers, regWatch{id: wid, fn: fn})
	r.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			r.mu.Lock()
			if s := r.slots[id]; s != nil {
				for i := range s.watchers {
					if s.watchers[i].id == wid {
						last := len(s.watchers) - 1
						s.watchers[i], s.watchers[last] = s.watchers[last], regWatch{}
						s.watchers = s.watchers[:last]
						break
					}
				}
			}
			r.mu.Unlock()
		})
	}
}

func (r *TextureRegistry) snapshotWatchersLocked(sl *regSlot) []func() {
	if sl == nil || len(sl.watchers) == 0 {
		return nil
	}
	out := make([]func(), 0, len(sl.watchers))
	for _, w := range sl.watchers {
		if w.fn != nil {
			out = append(out, w.fn)
		}
	}
	return out
}

// TextureInfo is a lightweight, DevTools-friendly metadata summary of one registered external texture.
type TextureInfo struct {
	ID           uint16 `json:"id"`
	Gen          uint32 `json:"gen"`
	HasCur       bool   `json:"has_cur"`
	Kind         string `json:"kind"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	Format       string `json:"format"`
	ColorSpace   string `json:"color_space,omitempty"`
	Range        string `json:"range,omitempty"`
	BackendHint  string `json:"backend_hint,omitempty"`
	WatcherCount int    `json:"watcher_count,omitzero"`
	HasSyncFence bool   `json:"has_sync_fence,omitzero"`
	KeyedMutex   bool   `json:"keyed_mutex,omitzero"`
}

// TextureRegistrySnapshot captures DevTools metadata for all live external textures
// without copying pixel buffers.
type TextureRegistrySnapshot struct {
	Frame          uint64        `json:"frame"`
	CompletedFence uint64        `json:"completed_fence,omitzero"`
	WriteEpoch     uint64        `json:"write_epoch"`
	EvictEpoch     uint64        `json:"evict_epoch"`
	RetiredPending int           `json:"retired_pending"`
	TotalWatchers  int           `json:"total_watchers"`
	Entries        []TextureInfo `json:"entries,omitempty"`
}

// Snapshot returns a deterministic metadata snapshot of all registered textures.
func (r *TextureRegistry) Snapshot() TextureRegistrySnapshot {
	if r == nil {
		return TextureRegistrySnapshot{}
	}
	r.mu.RLock()
	entries := make([]TextureInfo, 0, len(r.slots))
	totalWatchers := 0
	for _, sl := range r.slots {
		wc := len(sl.watchers)
		totalWatchers += wc
		info := TextureInfo{
			ID: sl.id, Gen: sl.gen, HasCur: sl.hasCur, Kind: sl.desc.Kind.String(),
			Width: sl.desc.Width, Height: sl.desc.Height, Format: sl.desc.Format.String(),
			WatcherCount: wc, HasSyncFence: sl.desc.SyncFence != 0, KeyedMutex: sl.desc.HasKeyedMutex,
		}
		if sl.desc.Format.IsYCbCr() {
			info.ColorSpace, info.Range = sl.desc.ColorSpace.String(), sl.desc.Range.String()
		}
		if sl.desc.BackendHint != 0 || sl.desc.Kind == ExternalHandleSoftwareBuffer {
			info.BackendHint = sl.desc.BackendHint.String()
		}
		entries = append(entries, info)
	}
	retiredPending := len(r.retired)
	r.mu.RUnlock()
	sort.Slice(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
	return TextureRegistrySnapshot{
		Frame: r.frame.Load(), CompletedFence: r.completedFence.Load(),
		WriteEpoch: r.writeEpoch.Load(), EvictEpoch: r.evictEpoch.Load(),
		RetiredPending: retiredPending, TotalWatchers: totalWatchers, Entries: entries,
	}
}

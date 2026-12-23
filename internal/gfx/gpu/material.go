package gpu

import (
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
)

// MaterialEntry is a thread-safe snapshot of a live MaterialRegistry slot.
type MaterialEntry struct {
	RegistryID uint64
	ID         uint16
	Gen        uint32
	Desc       MaterialDesc
}

// MaterialInfo is a lightweight, DevTools-friendly metadata summary of a Material.
type MaterialInfo struct {
	ID              uint16   `json:"id"`
	Gen             uint32   `json:"gen"`
	Name            string   `json:"name"`
	EntryPoint      string   `json:"entry_point"`
	BlendMode       string   `json:"blend_mode"`
	ExpectsTextures int      `json:"expects_textures,omitzero"`
	ReadsBackdrop   bool     `json:"reads_backdrop,omitzero"`
	Backends        []string `json:"backends,omitempty"`
}

// MaterialRegistrySnapshot captures DevTools metadata for all live Materials.
type MaterialRegistrySnapshot struct {
	Frame          uint64         `json:"frame"`
	WriteEpoch     uint64         `json:"write_epoch"`
	EvictEpoch     uint64         `json:"evict_epoch"`
	RetiredPending int            `json:"retired_pending"`
	Entries        []MaterialInfo `json:"entries,omitempty"`
}

type matSlot struct {
	id   uint16
	gen  uint32
	desc MaterialDesc
}

type retiredMatEntry struct {
	onRelease   func()
	retireFrame uint64
}

var nextMaterialRegistryID atomic.Uint64

// MaterialRegistry manages portable custom shader Materials by compact uint16
// IDs with generational handles and a 3-frame retire ring matching TextureRegistry.
type MaterialRegistry struct {
	mu         sync.RWMutex
	registryID uint64
	frame      atomic.Uint64
	writeEpoch atomic.Uint64
	evictEpoch atomic.Uint64
	nextID     uint16
	slots      map[uint16]*matSlot
	retired    []retiredMatEntry
	closeHooks map[uintptr]func(uint64)
	closed     bool
}

// NewMaterialRegistry allocates an empty MaterialRegistry.
func NewMaterialRegistry() *MaterialRegistry {
	return &MaterialRegistry{
		registryID: nextMaterialRegistryID.Add(1),
		nextID:     1,
		slots:      make(map[uint16]*matSlot, 16),
	}
}

func (r *MaterialRegistry) allocIDLocked() (uint16, bool) {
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

func cloneMaterialDesc(desc MaterialDesc) MaterialDesc {
	if len(desc.MTLLib) > 0 {
		b := make([]byte, len(desc.MTLLib))
		copy(b, desc.MTLLib)
		desc.MTLLib = b
	}
	if len(desc.SPIRV) > 0 {
		b := make([]byte, len(desc.SPIRV))
		copy(b, desc.SPIRV)
		desc.SPIRV = b
	}
	if len(desc.DXIL) > 0 {
		b := make([]byte, len(desc.DXIL))
		copy(b, desc.DXIL)
		desc.DXIL = b
	}
	if desc.EntryPoint == "" {
		desc.EntryPoint = "etch_main"
	}
	return desc
}

// Register allocates a new Material slot and attaches desc.
func (r *MaterialRegistry) Register(desc MaterialDesc) (MaterialHandle, bool) {
	if r == nil {
		if desc.OnRelease != nil {
			desc.OnRelease()
		}
		return MaterialHandle{}, false
	}
	desc = cloneMaterialDesc(desc)
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		if desc.OnRelease != nil {
			desc.OnRelease()
		}
		return MaterialHandle{}, false
	}
	id, ok := r.allocIDLocked()
	if !ok {
		r.mu.Unlock()
		if desc.OnRelease != nil {
			desc.OnRelease()
		}
		return MaterialHandle{}, false
	}
	r.slots[id] = &matSlot{
		id:   id,
		gen:  1,
		desc: desc,
	}
	r.writeEpoch.Add(1)
	r.mu.Unlock()
	return MakeMaterialHandle(id, 1), true
}

// Update swaps the MaterialDesc on slot h, bumping its generation so backends
// recompile pipelines and retiring any previous generation's OnRelease hook
// after the 3-frame GPU retire window.
func (r *MaterialRegistry) Update(h MaterialHandle, desc MaterialDesc) (MaterialHandle, bool) {
	id, gen := MaterialHandleParts(h)
	if r == nil || id == 0 {
		if desc.OnRelease != nil {
			desc.OnRelease()
		}
		return MaterialHandle{}, false
	}
	desc = cloneMaterialDesc(desc)
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		if desc.OnRelease != nil {
			desc.OnRelease()
		}
		return MaterialHandle{}, false
	}
	sl := r.slots[id]
	if sl == nil || sl.gen != gen {
		r.mu.Unlock()
		if desc.OnRelease != nil {
			desc.OnRelease()
		}
		return MaterialHandle{}, false
	}
	if sl.desc.OnRelease != nil {
		r.retired = append(r.retired, retiredMatEntry{
			onRelease:   sl.desc.OnRelease,
			retireFrame: r.frame.Load() + inFlightRetireFrames,
		})
	}
	sl.gen++
	if sl.gen == 0 {
		sl.gen = 1
	}
	sl.desc = desc
	out := MakeMaterialHandle(sl.id, sl.gen)
	r.writeEpoch.Add(1)
	r.mu.Unlock()
	return out, true
}

// Get returns a snapshot of the Material registered at id.
func (r *MaterialRegistry) Get(id uint16) (MaterialEntry, bool) {
	if r == nil || id == 0 {
		return MaterialEntry{}, false
	}
	r.mu.RLock()
	sl := r.slots[id]
	if sl == nil {
		r.mu.RUnlock()
		return MaterialEntry{}, false
	}
	entry := MaterialEntry{
		RegistryID: r.registryID,
		ID:         sl.id,
		Gen:        sl.gen,
		Desc:       sl.desc,
	}
	r.mu.RUnlock()
	return entry, true
}

// Delete removes Material slot id and queues its OnRelease hook in the retire ring.
func (r *MaterialRegistry) Delete(id uint16) bool {
	if r == nil || id == 0 {
		return false
	}
	r.mu.Lock()
	sl := r.slots[id]
	if sl == nil {
		r.mu.Unlock()
		return false
	}
	if sl.desc.OnRelease != nil {
		r.retired = append(r.retired, retiredMatEntry{
			onRelease:   sl.desc.OnRelease,
			retireFrame: r.frame.Load() + inFlightRetireFrames,
		})
	}
	delete(r.slots, id)
	r.evictEpoch.Add(1)
	r.mu.Unlock()
	return true
}

// DeleteHandle deletes h only if h is non-zero and matches the slot's current generation.
func (r *MaterialRegistry) DeleteHandle(h MaterialHandle) bool {
	id, gen := MaterialHandleParts(h)
	if r == nil || id == 0 {
		return false
	}
	r.mu.Lock()
	sl := r.slots[id]
	if sl == nil || sl.gen != gen {
		r.mu.Unlock()
		return false
	}
	if sl.desc.OnRelease != nil {
		r.retired = append(r.retired, retiredMatEntry{
			onRelease:   sl.desc.OnRelease,
			retireFrame: r.frame.Load() + inFlightRetireFrames,
		})
	}
	delete(r.slots, id)
	r.evictEpoch.Add(1)
	r.mu.Unlock()
	return true
}

// AdvanceFrame advances the GPU frame counter and invokes retired OnRelease hooks.
func (r *MaterialRegistry) AdvanceFrame() uint64 {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	f := r.frame.Add(1)
	var ready []func()
	if len(r.retired) > 0 {
		kept := r.retired[:0]
		for i := range r.retired {
			if r.retired[i].retireFrame <= f {
				if r.retired[i].onRelease != nil {
					ready = append(ready, r.retired[i].onRelease)
				}
			} else {
				kept = append(kept, r.retired[i])
			}
		}
		clear(r.retired[len(kept):])
		r.retired = kept
	}
	r.mu.Unlock()

	for _, fn := range ready {
		fn()
	}
	return f
}

// FlushRetired immediately invokes all pending OnRelease hooks in the retire ring.
func (r *MaterialRegistry) FlushRetired() {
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

// RegisterCloseHook registers fn to be invoked with this registry's RegistryID
// when Close() is called (or immediately outside the registry lock if already
// closed). Backends key hooks by their device pointer to release cached custom
// PSOs without creating strong reference cycles.
func (r *MaterialRegistry) RegisterCloseHook(key uintptr, fn func(uint64)) {
	if r == nil || fn == nil {
		return
	}
	r.mu.Lock()
	if r.closed {
		id := r.registryID
		r.mu.Unlock()
		fn(id)
		return
	}
	if r.closeHooks == nil {
		r.closeHooks = make(map[uintptr]func(uint64), 4)
	}
	r.closeHooks[key] = fn
	r.mu.Unlock()
}

// UnregisterCloseHook removes the close hook registered under key.
func (r *MaterialRegistry) UnregisterCloseHook(key uintptr) {
	if r == nil {
		return
	}
	r.mu.Lock()
	delete(r.closeHooks, key)
	r.mu.Unlock()
}

// Close deletes all active Material slots and invokes all pending OnRelease hooks.
func (r *MaterialRegistry) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.closed = true
	regID := r.registryID
	var ready []func()
	for id, sl := range r.slots {
		if sl.desc.OnRelease != nil {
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
	var hooks []func(uint64)
	if len(r.closeHooks) > 0 {
		hooks = make([]func(uint64), 0, len(r.closeHooks))
		for _, fn := range r.closeHooks {
			if fn != nil {
				hooks = append(hooks, fn)
			}
		}
		r.closeHooks = nil
	}
	r.evictEpoch.Add(1)
	r.mu.Unlock()

	for _, fn := range ready {
		fn()
	}
	for _, fn := range hooks {
		fn(regID)
	}
}

// Len returns the number of currently registered material slots.
func (r *MaterialRegistry) Len() int {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	n := len(r.slots)
	r.mu.RUnlock()
	return n
}

// RegistryID returns this registry's unique monotonic identifier.
func (r *MaterialRegistry) RegistryID() uint64 {
	if r == nil {
		return 0
	}
	return r.registryID
}

// Has reports whether slot id is currently registered (and if gen != 0,
// matches generation gen).
func (r *MaterialRegistry) Has(id uint16, gen uint32) bool {
	if r == nil || id == 0 {
		return false
	}
	r.mu.RLock()
	sl := r.slots[id]
	ok := sl != nil && (gen == 0 || sl.gen == gen)
	r.mu.RUnlock()
	return ok
}

// WriteEpoch returns the monotonically increasing write mutation counter.
func (r *MaterialRegistry) WriteEpoch() uint64 {
	if r == nil {
		return 0
	}
	return r.writeEpoch.Load()
}

// EvictEpoch returns the monotonically increasing slot deletion counter.
func (r *MaterialRegistry) EvictEpoch() uint64 {
	if r == nil {
		return 0
	}
	return r.evictEpoch.Load()
}

// Snapshot returns a deterministic metadata snapshot of all registered materials
// for DevTools inspection without blocking or copying heavy shader blobs.
func (r *MaterialRegistry) Snapshot() MaterialRegistrySnapshot {
	if r == nil {
		return MaterialRegistrySnapshot{}
	}
	r.mu.RLock()
	entries := make([]MaterialInfo, 0, len(r.slots))
	for _, sl := range r.slots {
		var backends []string
		if sl.desc.MSLSource != "" || len(sl.desc.MTLLib) > 0 {
			backends = append(backends, "metal")
		}
		if len(sl.desc.SPIRV) > 0 {
			backends = append(backends, "vulkan")
		}
		if sl.desc.HLSLSource != "" || len(sl.desc.DXIL) > 0 {
			backends = append(backends, "d3d12")
		}
		if sl.desc.SoftwareFrag != nil {
			backends = append(backends, "software")
		}
		name := sl.desc.Name
		if name == "" {
			name = fmt.Sprintf("material#%d", sl.id)
		}
		ep := sl.desc.EntryPoint
		if ep == "" {
			ep = "etch_main"
		}
		entries = append(entries, MaterialInfo{
			ID:              sl.id,
			Gen:             sl.gen,
			Name:            name,
			EntryPoint:      ep,
			BlendMode:       sl.desc.BlendMode.String(),
			ExpectsTextures: sl.desc.ExpectsTextures,
			ReadsBackdrop:   sl.desc.ReadsBackdrop,
			Backends:        backends,
		})
	}
	retiredPending := len(r.retired)
	r.mu.RUnlock()

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].ID < entries[j].ID
	})
	return MaterialRegistrySnapshot{
		Frame:          r.frame.Load(),
		WriteEpoch:     r.writeEpoch.Load(),
		EvictEpoch:     r.evictEpoch.Load(),
		RetiredPending: retiredPending,
		Entries:        entries,
	}
}

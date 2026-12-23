//go:build darwin

package metal

import (
	"os"
	"runtime"
	"sync/atomic"
	"unsafe"

	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/driver"
)

var (
	// Test-only fault-injection hooks for simulating Metal devices (such as
	// Apple Paravirtual GPU on macOS VMs) where MTLResidencySet creation fails
	// at runtime even though the selector exists.
	forceDisableResidencySet      atomic.Bool
	forceFailRendererResidencySet atomic.Bool
)

type residencySet struct {
	dev                *Device
	set                id
	tracked            map[id]struct{}
	dirty              bool
	attached, resident bool
}

func newMTLResidencySet(mtlDev id, initialCap uintptr) id {
	if forceDisableResidencySet.Load() || os.Getenv("ETCH_METAL_NO_RESIDENCY_SET") == "1" {
		return 0
	}
	if mtlDev == 0 || clsMTLResidencySetDescriptor == 0 ||
		msg1(mtlDev, selRespondsToSelector, uintptr(selNewResidencySetWithDescError))&0xff == 0 {
		return 0
	}
	runtime.LockOSThread()
	pool := poolPush()
	defer func() { poolPop(pool); runtime.UnlockOSThread() }()
	desc := msg0(msg0(id(clsMTLResidencySetDescriptor), selAlloc), selInit)
	if desc == 0 {
		return 0
	}
	defer releaseObj(desc)
	msg1(desc, selSetInitialCapacity, initialCap)
	var errObj id
	return msg2(mtlDev, selNewResidencySetWithDescError, uintptr(desc), uintptr(unsafe.Pointer(&errObj)))
}

func probeResidencySet(mtlDev, queue id) bool {
	if queue == 0 || msg1(queue, selRespondsToSelector, uintptr(selAddResidencySet))&0xff == 0 {
		return false
	}
	set := newMTLResidencySet(mtlDev, 1)
	if set == 0 {
		return false
	}
	releaseObj(set)
	return true
}

func newResidencySet(dev *Device) *residencySet {
	rs := &residencySet{dev: dev}
	if dev == nil || !dev.hasResidencySet || forceFailRendererResidencySet.Load() {
		return rs
	}
	if rs.set = newMTLResidencySet(dev.mtlDev, 64); rs.set != 0 {
		rs.tracked = make(map[id]struct{}, 64)
		msg1(dev.queue, selAddResidencySet, uintptr(rs.set))
		rs.attached = true
	}
	return rs
}
func (rs *residencySet) active() bool {
	return rs != nil && rs.set != 0
}
func (rs *residencySet) add(alloc id) {
	if rs != nil && rs.set != 0 && alloc != 0 {
		if _, ok := rs.tracked[alloc]; !ok {
			rs.tracked[alloc], rs.dirty = struct{}{}, true
			msg1(rs.set, selAddAllocation, uintptr(alloc))
		}
	}
}
func (rs *residencySet) remove(alloc id) {
	if alloc != 0 && rs != nil && rs.set != 0 {
		if _, ok := rs.tracked[alloc]; ok {
			delete(rs.tracked, alloc)
			msg1(rs.set, selRemoveAllocation, uintptr(alloc))
			rs.dirty = true
		}
	}
}
func (rs *residencySet) releaseTex(tex id) {
	rs.remove(tex)
	if tex != 0 {
		releaseObj(tex)
	}
}
func (rs *residencySet) detach() {
	if rs == nil || rs.set == 0 {
		return
	}
	if rs.resident {
		msg0(rs.set, selEndResidency)
		rs.resident = false
	}
	if rs.attached {
		if rs.dev != nil && rs.dev.queue != 0 {
			msg1(rs.dev.queue, selRemoveResidencySet, uintptr(rs.set))
		}
		rs.attached = false
	}
}
func (rs *residencySet) ensureAttached() {
	if rs == nil || rs.set == 0 {
		return
	}
	// Commit pending removals/additions BEFORE attaching or requesting residency
	// so Metal never sees a removed volatile allocation in an active residency set.
	if rs.dirty {
		msg0(rs.set, selCommit)
		rs.dirty = false
	}
	if !rs.attached && rs.dev != nil && rs.dev.queue != 0 {
		msg1(rs.dev.queue, selAddResidencySet, uintptr(rs.set))
		rs.attached = true
	}
	if !rs.resident {
		msg0(rs.set, selRequestResidency)
		rs.resident = true
	}
}
func (rs *residencySet) commit() {
	if rs == nil || rs.set == 0 {
		return
	}
	if rs.dirty {
		msg0(rs.set, selCommit)
		rs.dirty = false
	}
	if rs.attached && !rs.resident {
		msg0(rs.set, selRequestResidency)
		rs.resident = true
	}
}
func (rs *residencySet) destroy() {
	if rs != nil && rs.set != 0 {
		rs.detach()
		msg0(rs.set, selRemoveAllAllocations)
		releaseObj(rs.set)
		rs.set = 0
		rs.dirty = false
		clear(rs.tracked)
	}
}
func (rs *residencySet) useRenderResource(re, res id, usage uint64) {
	if res != 0 && rs != nil && rs.set != 0 {
		rs.add(res)
	} else if res != 0 {
		msg3(re, selUseResourceUsageStages, uintptr(res), uintptr(usage), uintptr(mtlRenderStageVertex|mtlRenderStageFragment))
	}
}
func setVolatile(res id, vol *bool, want bool) bool {
	if res == 0 || *vol == want {
		return false
	}
	*vol = want
	st := [2]uint64{mtlPurgeableStateNonVolatile, mtlPurgeableStateVolatile}[bool2Int(want)]
	return uint64(msg1(res, selSetPurgeableState, uintptr(st))) == mtlPurgeableStateEmpty
}
func bool2Int(b bool) int {
	if b {
		return 1
	}
	return 0
}
func reclaimVolatileAtlases(store *stagedUploadStore, atlasSync *gpu.AtlasSync) (needResync bool) {
	if store == nil {
		return false
	}
	store.hasVolatileAtlas = false
	for k := range store.atlasPages {
		purged := false
		for p := range store.atlasPages[k] {
			if ap := &store.atlasPages[k][p]; ap.tex != 0 && ap.volatile {
				if setVolatile(ap.tex, &ap.volatile, false) {
					store.retireObj(ap.tex)
					*ap, purged, needResync = gpuAtlasPage{}, true, true
				} else {
					store.resSet.add(ap.tex)
				}
			}
		}
		if purged && atlasSync != nil {
			atlasSync.ResetKind(scene.AtlasKind(k))
		}
	}
	return needResync
}

func applyResidency(tier driver.ResidencyTier, curFrame uint64, store *stagedUploadStore, atlasSync *gpu.AtlasSync) (purgeableBytes uint64, needResync bool) {
	if store == nil {
		return 0, false
	}
	runtime.LockOSThread()
	pool := poolPush()
	defer func() { poolPop(pool); runtime.UnlockOSThread() }()
	active, hidden := tier == driver.ResidencyActive, tier >= driver.ResidencyHidden
	for i := range maxInFlight {
		if (active && setVolatile(store.stageBuf[i].buf, &store.stageBuf[i].volatile, false)) || hidden || (tier == driver.ResidencyTier1A && store.stageBuf[i].capBytes > maxIdleStagingBytes) {
			store.stageBuf[i].destroy(store.resSet)
		}
	}
	if hidden {
		store.hasVolatileAtlas = true
		for k := range store.atlasPages {
			for p := range store.atlasPages[k] {
				if ap := &store.atlasPages[k][p]; ap.tex != 0 {
					setVolatile(ap.tex, &ap.volatile, true)
					store.resSet.remove(ap.tex)
					purgeableBytes += ap.byteSz
				}
			}
		}
	} else {
		// Un-volatilize atlas textures on ANY visible tier (Active, Tier1A, Tier1B),
		// not only Active — unoccluding transitions Hidden -> Tier1A without Active.
		if reclaimVolatileAtlases(store, atlasSync) {
			needResync = true
		}
	}
	for k, img := range store.images {
		if active {
			if img.volatile {
				if setVolatile(img.tex, &img.volatile, false) {
					store.retireObj(img.tex)
					delete(store.images, k)
					continue
				}
				store.resSet.add(img.tex)
				store.images[k] = img
			}
			continue
		}
		if img.tex != 0 && (hidden || (tier == driver.ResidencyTier1B && curFrame >= img.lastUsed && curFrame-img.lastUsed >= 60)) {
			purgeableBytes += img.byteSize
			if tier == driver.ResidencyLowMemory {
				msg1(img.tex, selSetPurgeableState, uintptr(mtlPurgeableStateEmpty))
				store.resSet.releaseTex(img.tex)
				delete(store.images, k)
				continue
			}
			if !img.volatile {
				setVolatile(img.tex, &img.volatile, true)
				store.resSet.remove(img.tex)
				store.images[k] = img
			}
		}
	}
	return purgeableBytes, needResync
}

//go:build darwin

package metal

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"
	"weak"

	"ekesti.dev/etch/internal/gfx/gpu"
)

var (
	sharedMu     sync.Mutex
	sharedDevice *Device
	prewarmOnce  sync.Once
)

type (
	corePSOKind uint8
	tbdrPSOKind uint8
	tbdrTier    struct {
		pso [tbdrPSOCount][5]atomic.Uintptr
	}
	corePSOs struct {
		colorFmt                     uint64
		unifiedNoDepth, clearNoDepth id
		lazy                         [corePSOCount]atomic.Uintptr
		tiers                        [3]tbdrTier
	}
	customPSOKey struct {
		regID              uint64
		matID              uint16
		matGen             uint32
		colorFmt           uint64
		blendMode          gpu.MaterialBlendMode
		numAtts, activeAtt int
		useDepth           bool
	}
	customPSOEntry struct{ lib, fn, pso id }
	// Device owns the shared Metal 3.0/3.2 GPU device, queue, shader library, samplers, and PSOs.
	Device struct {
		mtlDev, queue, library, samplerLinear, samplerNearest               id
		dssDisabled, dssPassAWriteLess, dssPassBTestLE                      id
		psoCull, psoCullSpans, psoCullScatter, psoROIBlur                   atomic.Uintptr
		fnCustomVS                                                          id
		libMode                                                             librarySourceMode
		psoMu, customPSOMu                                    sync.Mutex
		psoSets                                               map[uint64]*corePSOs
		funcs                                                 map[string]id
		customPSOs                                            map[customPSOKey]customPSOEntry
		matRegs                                               map[uint64]weak.Pointer[gpu.MaterialRegistry]
		psoRetirer                                            gpu.PSORetirer[customPSOEntry]
		prewarmOnce                                           sync.Once
		prewarmWG                                             sync.WaitGroup
		prewarmStop, closed                                   atomic.Bool
		hasUnifiedMemory, supportsFramebufferFetch, hasResidencySet bool
	}
)

const (
	corePSOEarlyZ1 corePSOKind = iota
	corePSOUnified1
	corePSOClear1
	corePSOBlitBGRA8
	corePSOBlitFmt
	corePSOBlitLinearBGRA8
	corePSOBlitLinearFmt
	corePSOScratchPop
	corePSOScratchPopNoDepth
	corePSOScratchPopNoFBF
	corePSOScratchPopNoFBFNoDepth
	corePSOBackdrop1
	corePSOBackdropNoDepth
	corePSOCount
)

func PrewarmSharedDevice() {
	prewarmOnce.Do(func() {
		go func() {
			if dev, err := SharedDevice(); err == nil {
				dev.startPrewarm(mtlPixelFormatBGRA8Unorm)
			}
		}()
	})
}
func SharedDevice() (*Device, error) {
	sharedMu.Lock()
	defer sharedMu.Unlock()
	if sharedDevice != nil && !sharedDevice.closed.Load() {
		return sharedDevice, nil
	}
	dev, err := NewDevice()
	if err == nil {
		sharedDevice = dev
		dev.startPrewarm(mtlPixelFormatBGRA8Unorm)
	}
	return dev, err
}
func (d *Device) startPrewarm(colorFmt uint64) {
	if d == nil {
		return
	}
	d.prewarmOnce.Do(func() {
		d.psoMu.Lock()
		if d.closed.Load() {
			d.psoMu.Unlock()
			return
		}
		d.prewarmWG.Add(1)
		d.psoMu.Unlock()
		go func() {
			defer d.prewarmWG.Done()
			d.prewarmPSOs(colorFmt)
		}()
	})
}
func (d *Device) waitPrewarm() {
	if d != nil {
		d.prewarmWG.Wait()
	}
}
func (d *Device) prewarmPSOs(colorFmt uint64) {
	if d == nil || d.prewarmStop.Load() || d.closed.Load() {
		return
	}
	psos, err := d.ensurePSOSet(colorFmt, 0)
	if err != nil || psos == nil {
		return
	}
	for _, fn := range [2]func() error{
		func() error { _, _, _, e := d.ensureCullPSOs(); return e },
		func() error { _, e := d.ensureROIBlurPSO(); return e },
	} {
		if d.prewarmStop.Load() || d.closed.Load() {
			return
		}
		_ = fn()
	}
	for kind := range corePSOCount {
		if d.prewarmStop.Load() || d.closed.Load() {
			return
		}
		_ = d.corePSO(psos, kind)
	}
	for tier := range tbdrSpec {
		numAtts := tbdrSpec[tier].numAtts
		for _, kind := range [tbdrPSOCount]tbdrPSOKind{tbdrPSOUnified, tbdrPSOEarlyZ, tbdrPSOPush, tbdrPSOPop, tbdrPSOScratchPop, tbdrPSOBackdrop} {
			for att := range numAtts {
				if d.prewarmStop.Load() || d.closed.Load() {
					return
				}
				_ = d.tbdrPSO(psos, tier, kind, att)
			}
		}
	}
}
func (d *Device) MTLDevice() uintptr {
	if d == nil {
		return 0
	}
	return uintptr(d.mtlDev)
}
func (d *Device) MTLCommandQueue() uintptr {
	if d == nil {
		return 0
	}
	return uintptr(d.queue)
}
func NewDevice() (*Device, error) {
	runtime.LockOSThread()
	pool := poolPush()
	defer func() { poolPop(pool); runtime.UnlockOSThread() }()
	if mtlDev, queue := id(fnMTLCreateSystemDefaultDevice()), id(0); mtlDev == 0 {
		return nil, fmt.Errorf("metal: failed to create MTLDevice/MTLCommandQueue")
	} else if queue = msg0(mtlDev, selNewCommandQueue); queue == 0 {
		releaseObj(mtlDev)
		return nil, fmt.Errorf("metal: failed to create MTLDevice/MTLCommandQueue")
	} else if lib, mode, err := loadShaderLibrary(mtlDev); err != nil {
		releaseObj(queue)
		releaseObj(mtlDev)
		return nil, err
	} else {
		d := &Device{
			mtlDev: mtlDev, queue: queue, library: lib, libMode: mode,
			psoSets: make(map[uint64]*corePSOs, 2), funcs: make(map[string]id, 24), customPSOs: make(map[customPSOKey]customPSOEntry, 8),
			matRegs:                  make(map[uint64]weak.Pointer[gpu.MaterialRegistry], 4),
			hasUnifiedMemory:         msg0(mtlDev, selHasUnifiedMemory)&0xff != 0,
			supportsFramebufferFetch: msg1(mtlDev, selSupportsFamily, uintptr(mtlGPUFamilyApple1))&0xff != 0,
			hasResidencySet:          clsMTLResidencySetDescriptor != 0 && msg1(mtlDev, selRespondsToSelector, uintptr(selNewResidencySetWithDescError))&0xff != 0,
		}
		mkSamp := func(f uint64) id {
			desc := msg0(msg0(id(clsMTLSamplerDescriptor), selAlloc), selInit)
			defer releaseObj(desc)
			for _, kv := range [4][2]uintptr{{uintptr(selSetMinFilter), uintptr(f)}, {uintptr(selSetMagFilter), uintptr(f)}, {uintptr(selSetSAddressMode), uintptr(mtlSamplerAddressModeClampToEdge)}, {uintptr(selSetTAddressMode), uintptr(mtlSamplerAddressModeClampToEdge)}} {
				msg1(desc, sel(kv[0]), kv[1])
			}
			return msg1(mtlDev, selNewSamplerStateWithDesc, uintptr(desc))
		}
		mkDSS := func(cmp uint64, w uintptr) id {
			desc := msg0(msg0(id(clsMTLDepthStencilDescriptor), selAlloc), selInit)
			defer releaseObj(desc)
			msg1(desc, selSetDepthCompareFunction, uintptr(cmp))
			msg1(desc, selSetDepthWriteEnabled, w)
			return msg1(mtlDev, selNewDepthStencilStateWithDesc, uintptr(desc))
		}
		d.samplerLinear, d.samplerNearest = mkSamp(mtlSamplerMinMagFilterLinear), mkSamp(mtlSamplerMinMagFilterNearest)
		d.dssDisabled, d.dssPassAWriteLess, d.dssPassBTestLE = mkDSS(mtlCompareFunctionAlways, 0), mkDSS(mtlCompareFunctionLess, 1), mkDSS(mtlCompareFunctionLess, 0)
		updateCachedLinearAlign(mtlDev)
		return d, nil
	}
}
func (d *Device) ensureComputePSO(slot *atomic.Uintptr, name string) (id, error) {
	if p := id(slot.Load()); p != 0 {
		return p, nil
	}
	d.psoMu.Lock()
	defer d.psoMu.Unlock()
	if d.closed.Load() {
		return 0, fmt.Errorf("metal: device closed")
	}
	if p := id(slot.Load()); p != 0 {
		return p, nil
	}
	runtime.LockOSThread()
	pool := poolPush()
	defer func() { poolPop(pool); runtime.UnlockOSThread() }()
	fn, err := d.funcByName(name)
	if err != nil {
		return 0, err
	}
	var errObj id
	p := msg2(d.mtlDev, selNewComputePipelineStateWithFunctionErr, uintptr(fn), uintptr(unsafe.Pointer(&errObj)))
	if p == 0 {
		return 0, fmt.Errorf("metal: compute PSO %q: %s", name, nsErrorMessage(errObj))
	}
	slot.Store(uintptr(p))
	return p, nil
}
func (d *Device) ensureCullPSOs() (cull, spans, scatter id, err error) {
	if cull, spans, scatter = id(d.psoCull.Load()), id(d.psoCullSpans.Load()), id(d.psoCullScatter.Load()); cull != 0 && spans != 0 && scatter != 0 {
		return cull, spans, scatter, nil
	}
	if cull, err = d.ensureComputePSO(&d.psoCull, "cs_cull"); err != nil {
		return 0, 0, 0, err
	}
	if spans, err = d.ensureComputePSO(&d.psoCullSpans, "cs_cull_spans"); err != nil {
		return 0, 0, 0, err
	}
	if scatter, err = d.ensureComputePSO(&d.psoCullScatter, "cs_cull_scatter"); err != nil {
		return 0, 0, 0, err
	}
	return cull, spans, scatter, nil
}
func (d *Device) ensureROIBlurPSO() (id, error) {
	return d.ensureComputePSO(&d.psoROIBlur, "cs_roi_blur_fused")
}
func (d *Device) funcByName(name string) (id, error) {
	if d == nil || d.closed.Load() {
		return 0, fmt.Errorf("metal: device closed")
	}
	if fn := d.funcs[name]; fn != 0 {
		return fn, nil
	}
	fn := msg1(d.library, selNewFunctionWithName, uintptr(nsString(name)))
	if fn == 0 {
		return 0, fmt.Errorf("metal: missing shader function %q", name)
	}
	d.funcs[name] = fn
	return fn, nil
}
func (d *Device) buildPSO(vs, fs id, colorFmt uint64, numAtts, activeAtt int, blend bool, dstFactor uint64, useDepth bool, label string) (id, error) {
	desc := msg0(msg0(id(clsMTLRenderPipelineDescriptor), selAlloc), selInit)
	defer releaseObj(desc)
	msg1(desc, selSetVertexFunction, uintptr(vs))
	msg1(desc, selSetFragmentFunction, uintptr(fs))
	if useDepth {
		msg1(desc, selSetDepthAttachmentPixelFormat, uintptr(mtlPixelFormatDepth32Float))
	}
	for c, caArr := 0, msg0(desc, selColorAttachments); c < numAtts; c++ {
		ca := msg1(caArr, selObjectAtIndexedSubscript, uintptr(c))
		msg1(ca, selSetPixelFormat, uintptr(colorFmt))
		if c != activeAtt {
			msg1(ca, selSetWriteMask, uintptr(mtlColorWriteMaskNone))
			continue
		}
		msg1(ca, selSetWriteMask, uintptr(mtlColorWriteMaskAll))
		if !blend {
			msg1(ca, selSetBlendingEnabled, 0)
			continue
		}
		for _, kv := range [7][2]uintptr{{uintptr(selSetBlendingEnabled), 1}, {uintptr(selSetRgbBlendOperation), uintptr(mtlBlendOperationAdd)}, {uintptr(selSetAlphaBlendOperation), uintptr(mtlBlendOperationAdd)}, {uintptr(selSetSourceRGBBlendFactor), uintptr(mtlBlendFactorOne)}, {uintptr(selSetDestinationRGBBlendFactor), uintptr(dstFactor)}, {uintptr(selSetSourceAlphaBlendFactor), uintptr(mtlBlendFactorOne)}, {uintptr(selSetDestinationAlphaBlendFactor), uintptr(dstFactor)}} {
			msg1(ca, sel(kv[0]), kv[1])
		}
	}
	var errObj id
	if pso := msg2(d.mtlDev, selNewRenderPipelineStateWithDescError, uintptr(desc), uintptr(unsafe.Pointer(&errObj))); pso != 0 {
		return pso, nil
	}
	return 0, fmt.Errorf("metal: PSO (%s): %s", label, nsErrorMessage(errObj))
}
func (d *Device) namedPSODst(vsName, fsName string, colorFmt uint64, numAtts, activeAtt int, blend bool, dstFactor uint64, useDepth bool) (id, error) {
	vs, err := d.funcByName(vsName)
	if err == nil {
		var fs id
		if fs, err = d.funcByName(fsName); err == nil {
			return d.buildPSO(vs, fs, colorFmt, numAtts, activeAtt, blend, dstFactor, useDepth, vsName+"/"+fsName)
		}
	}
	return 0, err
}
func (d *Device) namedPSO(vsName, fsName string, colorFmt uint64, numAtts, activeAtt int, blend, useDepth bool) (id, error) {
	return d.namedPSODst(vsName, fsName, colorFmt, numAtts, activeAtt, blend, mtlBlendFactorOneMinusSourceAlpha, useDepth)
}

const (
	tbdrPSOEarlyZ tbdrPSOKind = iota
	tbdrPSOUnified
	tbdrPSOPush
	tbdrPSOPop
	tbdrPSOScratchPop
	tbdrPSOBackdrop
	tbdrPSOCount
)

var tbdrSpec = [3]struct {
	numAtts      int
	ezSfx, opSfx string
}{{2, "_tbdr2", "2"}, {3, "_tbdr3", "3"}, {5, "_tbdr", ""}}

func (d *Device) ensurePSOSet(colorFmt uint64, _ int) (*corePSOs, error) {
	d.psoMu.Lock()
	defer d.psoMu.Unlock()
	if d.closed.Load() {
		return nil, fmt.Errorf("metal: device closed")
	}
	if s := d.psoSets[colorFmt]; s != nil {
		return s, nil
	}
	runtime.LockOSThread()
	pool := poolPush()
	defer func() { poolPop(pool); runtime.UnlockOSThread() }()
	s := &corePSOs{colorFmt: colorFmt}
	var err error
	if s.unifiedNoDepth, err = d.namedPSO("vs_unified", "fs_unified", colorFmt, 1, 0, true, false); err != nil {
		releasePSOSet(s)
		return nil, err
	}
	if s.clearNoDepth, err = d.namedPSO("vs_clear", "fs_clear", colorFmt, 1, 0, false, false); err != nil {
		releasePSOSet(s)
		return nil, err
	}
	d.psoSets[colorFmt] = s
	return s, nil
}
func (d *Device) corePSO(s *corePSOs, kind corePSOKind) id {
	if d == nil || s == nil || kind >= corePSOCount {
		return 0
	}
	if kind == corePSOBlitFmt && s.colorFmt == mtlPixelFormatBGRA8Unorm {
		kind = corePSOBlitBGRA8
	} else if kind == corePSOBlitLinearFmt && s.colorFmt == mtlPixelFormatBGRA8Unorm {
		kind = corePSOBlitLinearBGRA8
	}
	slot := &s.lazy[kind]
	if p := id(slot.Load()); p != 0 {
		return p
	}
	d.psoMu.Lock()
	defer d.psoMu.Unlock()
	if d.closed.Load() {
		return 0
	}
	if p := id(slot.Load()); p != 0 {
		return p
	}
	runtime.LockOSThread()
	pool := poolPush()
	defer func() { poolPop(pool); runtime.UnlockOSThread() }()
	var vs, fs string
	pf := s.colorFmt
	var blend, depth bool
	dstF := mtlBlendFactorOneMinusSourceAlpha
	switch kind {
	case corePSOEarlyZ1:
		vs, fs, depth = "vs_earlyz", "fs_earlyz", true
	case corePSOUnified1:
		vs, fs, blend, depth = "vs_unified", "fs_unified", true, true
	case corePSOClear1:
		vs, fs, depth = "vs_clear", "fs_clear", true
	case corePSOBlitBGRA8:
		vs, fs, pf = "vs_layer_op", "fs_blit", mtlPixelFormatBGRA8Unorm
	case corePSOBlitFmt:
		vs, fs = "vs_layer_op", "fs_blit"
	case corePSOBlitLinearBGRA8:
		vs, fs, pf = "vs_layer_op", "fs_blit_linear", mtlPixelFormatBGRA8Unorm
	case corePSOBlitLinearFmt:
		vs, fs = "vs_layer_op", "fs_blit_linear"
	case corePSOScratchPop:
		vs, fs, depth = "vs_layer_op", "fs_layer_pop_scratch", true
	case corePSOScratchPopNoDepth:
		vs, fs = "vs_layer_op", "fs_layer_pop_scratch"
	case corePSOScratchPopNoFBF:
		vs, fs, depth = "vs_layer_op", "fs_layer_pop_scratch_nofbf", true
	case corePSOScratchPopNoFBFNoDepth:
		vs, fs = "vs_layer_op", "fs_layer_pop_scratch_nofbf"
	case corePSOBackdrop1, corePSOBackdropNoDepth:
		vs, depth = "vs_unified", kind == corePSOBackdrop1
		if d.supportsFramebufferFetch {
			fs = "fs_backdrop_fbf"
		} else {
			fs, blend, dstF = "fs_backdrop_dualsrc", true, mtlBlendFactorOneMinusSource1Alpha
		}
	default:
		return 0
	}
	p, err := d.namedPSODst(vs, fs, pf, 1, 0, blend, dstF, depth)
	if err != nil {
		return 0
	}
	slot.Store(uintptr(p))
	return p
}
func (d *Device) tbdrPSO(s *corePSOs, tier int, kind tbdrPSOKind, activeAtt int) id {
	if s == nil || tier < 0 || tier >= len(s.tiers) || activeAtt < 0 || activeAtt >= tbdrSpec[tier].numAtts {
		return 0
	}
	slot := &s.tiers[tier].pso[kind][activeAtt]
	if p := id(slot.Load()); p != 0 {
		return p
	}
	d.psoMu.Lock()
	defer d.psoMu.Unlock()
	if d.closed.Load() {
		return 0
	}
	if p := id(slot.Load()); p != 0 {
		return p
	}
	runtime.LockOSThread()
	pool := poolPush()
	defer func() { poolPop(pool); runtime.UnlockOSThread() }()
	sp := tbdrSpec[tier]
	var vs, fs string
	var blend bool
	switch kind {
	case tbdrPSOEarlyZ:
		vs, fs = "vs_earlyz", "fs_earlyz"+sp.ezSfx
	case tbdrPSOUnified:
		vs, fs, blend = "vs_unified", "fs_unified"+sp.ezSfx, true
	case tbdrPSOPush:
		vs, fs = "vs_layer_op", "fs_layer_push"+sp.opSfx
	case tbdrPSOPop:
		vs, fs = "vs_layer_op", "fs_layer_pop"+sp.opSfx
	case tbdrPSOScratchPop:
		vs, fs = "vs_layer_op", "fs_layer_pop_scratch"+sp.ezSfx
	case tbdrPSOBackdrop:
		vs, fs = "vs_unified", "fs_backdrop"+sp.ezSfx
	}
	p, err := d.namedPSO(vs, fs, s.colorFmt, sp.numAtts, activeAtt, blend, true)
	if err != nil {
		return 0
	}
	slot.Store(uintptr(p))
	return p
}
func releasePSOSet(s *corePSOs) {
	if s == nil {
		return
	}
	for _, p := range [2]id{s.unifiedNoDepth, s.clearNoDepth} {
		releaseObj(p)
	}
	for i := range s.lazy {
		if p := id(s.lazy[i].Swap(0)); p != 0 {
			releaseObj(p)
		}
	}
	for t := range s.tiers {
		for k := range tbdrPSOCount {
			for i := range 5 {
				if p := id(s.tiers[t].pso[k][i].Swap(0)); p != 0 {
					releaseObj(p)
				}
			}
		}
	}
}
func (d *Device) Close() {
	if d == nil {
		return
	}
	d.prewarmStop.Store(true)
	d.psoMu.Lock()
	if d.closed.Load() {
		d.psoMu.Unlock()
		return
	}
	d.closed.Store(true)
	d.psoMu.Unlock()
	d.prewarmWG.Wait()
	d.customPSOMu.Lock()
	var regs []*gpu.MaterialRegistry
	for _, wp := range d.matRegs {
		if reg := wp.Value(); reg != nil {
			regs = append(regs, reg)
		}
	}
	clear(d.matRegs)
	d.psoRetirer.Drain(true, releaseCustomPSO)
	for _, e := range d.customPSOs {
		e.release()
	}
	clear(d.customPSOs)
	d.customPSOMu.Unlock()
	for _, reg := range regs {
		reg.UnregisterCloseHook(uintptr(unsafe.Pointer(d)))
	}
	d.psoMu.Lock()
	for _, s := range d.psoSets {
		releasePSOSet(s)
	}
	clear(d.psoSets)
	d.psoMu.Unlock()
	for _, f := range d.funcs {
		releaseObj(f)
	}
	clear(d.funcs)
	d.fnCustomVS = 0
	for _, ap := range [4]*atomic.Uintptr{&d.psoCull, &d.psoCullSpans, &d.psoCullScatter, &d.psoROIBlur} {
		if p := id(ap.Swap(0)); p != 0 {
			releaseObj(p)
		}
	}
	for _, p := range [8]*id{&d.dssDisabled, &d.dssPassAWriteLess, &d.dssPassBTestLE, &d.samplerLinear, &d.samplerNearest, &d.library, &d.queue, &d.mtlDev} {
		releaseObj(*p)
		*p = 0
	}
}

var customPSOReleases atomic.Uint64

func releaseCustomPSO(e customPSOEntry) {
	if e.pso != 0 || e.fn != 0 || e.lib != 0 {
		e.release()
		customPSOReleases.Add(1)
	}
}
func (d *Device) trackMaterialRegistry(reg *gpu.MaterialRegistry) {
	if d == nil || reg == nil {
		return
	}
	regID := reg.RegistryID()
	d.customPSOMu.Lock()
	if d.closed.Load() {
		d.customPSOMu.Unlock()
		return
	}
	if wp, ok := d.matRegs[regID]; ok && wp.Value() == reg {
		d.customPSOMu.Unlock()
		return
	}
	d.matRegs[regID] = weak.Make(reg)
	d.customPSOMu.Unlock()
	reg.RegisterCloseHook(uintptr(unsafe.Pointer(d)), d.evictRegistryCustomPSOs)
	if d.closed.Load() {
		reg.UnregisterCloseHook(uintptr(unsafe.Pointer(d)))
	}
}

func (d *Device) sweepEvictedCustomPSOs(reg *gpu.MaterialRegistry) {
	if d == nil || reg == nil {
		return
	}
	regID := reg.RegistryID()
	d.customPSOMu.Lock()
	defer d.customPSOMu.Unlock()
	if d.closed.Load() {
		return
	}
	for k, e := range d.customPSOs {
		if k.regID == regID && !reg.Has(k.matID, k.matGen) {
			delete(d.customPSOs, k)
			d.psoRetirer.Retire(e, releaseCustomPSO)
		}
	}
}

func (d *Device) evictRegistryCustomPSOs(regID uint64) {
	if d == nil || regID == 0 {
		return
	}
	d.customPSOMu.Lock()
	defer d.customPSOMu.Unlock()
	if d.closed.Load() {
		return
	}
	delete(d.matRegs, regID)
	for k, e := range d.customPSOs {
		if k.regID == regID {
			delete(d.customPSOs, k)
			d.psoRetirer.Retire(e, releaseCustomPSO)
		}
	}
}

func (d *Device) customPipeline(entry gpu.MaterialEntry, colorFmt uint64, numAtts, activeAtt int, useDepth bool) (id, error) {
	if d == nil || d.closed.Load() || entry.ID == 0 {
		return 0, fmt.Errorf("metal: invalid custom pipeline device/material")
	}
	if numAtts <= 0 {
		numAtts = 1
	}
	key := customPSOKey{entry.RegistryID, entry.ID, entry.Gen, colorFmt, entry.Desc.BlendMode, numAtts, activeAtt, useDepth}
	d.customPSOMu.Lock()
	defer d.customPSOMu.Unlock()
	if d.closed.Load() {
		return 0, fmt.Errorf("metal: device closed")
	}
	d.psoRetirer.Drain(false, releaseCustomPSO)
	if cached, ok := d.customPSOs[key]; ok && cached.pso != 0 {
		return cached.pso, nil
	}
	for k, old := range d.customPSOs {
		if k.regID == entry.RegistryID && k.matID == entry.ID && k.matGen != entry.Gen {
			d.psoRetirer.Retire(old, releaseCustomPSO)
			delete(d.customPSOs, k)
		}
	}
	vs := d.fnCustomVS
	var err error
	if vs == 0 {
		d.psoMu.Lock()
		vs, err = d.funcByName("vs_custom")
		d.psoMu.Unlock()
		if err != nil {
			return 0, err
		}
		d.fnCustomVS = vs
	}
	runtime.LockOSThread()
	pool := poolPush()
	defer func() { poolPop(pool); runtime.UnlockOSThread() }()
	ep := entry.Desc.EntryPoint
	if ep == "" || ep == "etch_main" {
		ep = "_etch_custom_fs"
	}
	var lib, fn id
	if len(entry.Desc.MTLLib) > 0 {
		if lib, err = compileLibraryFromData(d.mtlDev, entry.Desc.MTLLib); err != nil {
			return 0, err
		}
	} else if entry.Desc.MSLSource != "" {
		if lib, err = compileLibraryFromSource(d.mtlDev, entry.Desc.MSLSource); err != nil {
			return 0, err
		}
	} else {
		return 0, nil
	}
	if fn = msg1(lib, selNewFunctionWithName, uintptr(nsString(ep))); fn == 0 && ep != "_etch_custom_fs" {
		fn = msg1(lib, selNewFunctionWithName, uintptr(nsString("_etch_custom_fs")))
	}
	if fn == 0 {
		releaseObj(lib)
		return 0, fmt.Errorf("metal: custom library missing entry %q", ep)
	}
	dstF := mtlBlendFactorOneMinusSourceAlpha
	if entry.Desc.BlendMode == gpu.MaterialBlendAdd {
		dstF = mtlBlendFactorOne
	}
	// MaterialBlendOpaque emits premultiplied (rgb*cov, cov) from _etch_custom_fs
	// so enabling standard Premul blending preserves exact opaque replacement at cov==1
	// while smoothly anti-aliasing rounded/clipped edges (SW-05 #4).
	pso, err := d.buildPSO(vs, fn, colorFmt, numAtts, activeAtt, true, dstF, useDepth, entry.Desc.Name)
	if err != nil {
		releaseObj(fn)
		releaseObj(lib)
		return 0, err
	}
	d.customPSOs[key] = customPSOEntry{lib, fn, pso}
	return pso, nil
}
func (e customPSOEntry) release() {
	releaseObj(e.pso)
	releaseObj(e.fn)
	releaseObj(e.lib)
}

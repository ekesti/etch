package software

import (
	"image"
	"math"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
)

type renderTarget struct {
	buf                   []byte
	depth                 []float32
	width, height, stride int
	originX, originY      int
	roi                   geom.RectF
	lastUsed              uint64
	active                bool
}

func (t *renderTarget) rect() image.Rectangle {
	return image.Rect(t.originX, t.originY, t.originX+t.width, t.originY+t.height)
}

func (t *renderTarget) rowAt(py int) []byte {
	off := (py - t.originY) * t.stride
	return t.buf[off : off+t.stride]
}

func (t *renderTarget) depthIndex(px, py int) int {
	return (py-t.originY)*t.width + (px - t.originX)
}

func (t *renderTarget) ensure(w, h, ox, oy int, roi geom.RectF, needDepth bool) {
	t.width, t.height, t.stride, t.originX, t.originY, t.roi, t.active = w, h, w*4, ox, oy, roi, true
	pixLen := t.stride * h
	if pixLen <= 0 {
		t.buf, t.depth = t.buf[:0], t.depth[:0]
		return
	}
	t.buf = growBytes(t.buf, pixLen)
	if needDepth {
		if dLen := w * h; cap(t.depth) < dLen {
			t.depth = make([]float32, dLen)
		} else {
			t.depth = t.depth[:dLen]
		}
	}
}

func growBytes(b []byte, n int) []byte {
	if cap(b) >= n {
		return b[:n]
	}
	return make([]byte, n)
}

func (t *renderTarget) clear(clearCol [4]float32, clearDepth bool) {
	if len(t.buf) > 0 {
		if clearCol == [4]float32{} {
			clear(t.buf)
		} else {
			r, g, b, a := toUint8(clearCol[0]), toUint8(clearCol[1]), toUint8(clearCol[2]), toUint8(clearCol[3])
			for i := 0; i < len(t.buf); i += 4 {
				t.buf[i+0], t.buf[i+1], t.buf[i+2], t.buf[i+3] = r, g, b, a
			}
		}
	}
	if clearDepth {
		for i := range t.depth {
			t.depth[i] = 1.0
		}
	}
}

func (t *renderTarget) clearRects(clearCol [4]float32, clearDepth bool, rects []image.Rectangle) {
	var cr, cg, cb, ca uint8
	hasCol := clearCol != [4]float32{}
	if hasCol {
		cr, cg, cb, ca = toUint8(clearCol[0]), toUint8(clearCol[1]), toUint8(clearCol[2]), toUint8(clearCol[3])
	}
	tRect := t.rect()
	for _, rc := range rects {
		rc = rc.Intersect(tRect)
		if rc.Empty() {
			continue
		}
		x0, x1 := (rc.Min.X-t.originX)*4, (rc.Max.X-t.originX)*4
		for py := rc.Min.Y; py < rc.Max.Y; py++ {
			row := t.rowAt(py)[x0:x1]
			if !hasCol {
				clear(row)
			} else {
				for i := 0; i < len(row); i += 4 {
					row[i+0], row[i+1], row[i+2], row[i+3] = cr, cg, cb, ca
				}
			}
			if clearDepth {
				dOff := (py-t.originY)*t.width + (rc.Min.X - t.originX)
				dRow := t.depth[dOff : dOff+rc.Dx()]
				for i := range dRow {
					dRow[i] = 1.0
				}
			}
		}
	}
}

type cachedLayerRT struct {
	rt               renderTarget
	logicalW         int
	logicalH         int
	subOffX, subOffY float32
	gen              uint64
	scale            float32
	lastUsed         uint64
}

type progBlurLUT struct {
	weights  []float32
	offsets  []int
	rads     []int
	lastUsed uint64
}

// Renderer is the deterministic CPU Reference Oracle implementing gpu.Renderer,
// gpu.ReadbackRenderer, gpu.OffscreenTargetExporter, and gpu.ExportPassReader.
type Renderer struct {
	width, height  int
	scale          float32
	lastScale      float32
	lastClearColor [4]float32
	hasRendered    bool
	partialDirty   bool
	dirtyEmpty     bool
	frameSeq       uint64

	buf, customBack    []byte
	depthBuf           []float32
	mainTarget         renderTarget
	targets            []renderTarget
	cacheTargetHit     []bool
	layerStack         []int32
	roiTargets         []int32
	exportRTs          map[uint16]*renderTarget
	cacheRTs           map[uint64]*cachedLayerRT
	activeDirtyBuf     []geom.RectF
	dirtyPxRects       []image.Rectangle
	blurTmp            []float32
	blurKernel         []float32
	blurLUT            progBlurLUT
	blurTmpLastUsed    uint64
	blurKernelLastUsed uint64
	customBackLastUsed uint64
	customSamplers     [gpu.MaxCustomTextures]texSampler
	customSampleFns    [gpu.MaxCustomTextures]func(u, v float32) [4]float32
	compiler           gpu.RDGCompiler
	fallbackPlan       gpu.RDGPlan
}

var (
	_ gpu.Renderer                = (*Renderer)(nil)
	_ gpu.ReadbackRenderer        = (*Renderer)(nil)
	_ gpu.OffscreenTargetExporter = (*Renderer)(nil)
	_ gpu.ExportPassReader        = (*Renderer)(nil)
)

// NewRenderer creates an offscreen CPU Reference Oracle sized to width x height physical pixels.
func NewRenderer(width, height int, scale float32) *Renderer {
	r := &Renderer{
		exportRTs: make(map[uint16]*renderTarget, 4),
		cacheRTs:  make(map[uint64]*cachedLayerRT, 8),
	}
	r.initCustomSampleFns()
	_ = r.Resize(width, height, scale)
	return r
}

func (r *Renderer) initCustomSampleFns() {
	if r.customSampleFns[0] != nil {
		return
	}
	for i := range r.customSampleFns {
		idx := i
		r.customSampleFns[i] = func(u, v float32) [4]float32 {
			return r.customSamplers[idx].sampleNormalized(u, v)
		}
	}
}

// Caps returns the software Reference Oracle's capabilities.
func (r *Renderer) Caps() gpu.Caps {
	return gpu.Caps{
		Backend: gpu.BackendSoftware, UnifiedMemory: true, PartialDamage: true,
		BackdropBlur: true, ExternalTexture: true, ExternalYCbCr: true,
		SubtreeExport: true, CustomShaders: true, SupportsComputeROIBlur: true,
		MaxMemorylessDepth: gpu.DefaultMaxMemorylessDepth, IMRScratchBudgetBytes: gpu.DefaultIMRScratchBudgetBytes,
		MaxTextureSize: 8192, MaxInFlight: 1,
	}
}

// Resize resizes the internal RGBA8 framebuffer and float32 depth buffer when dimensions change.
func (r *Renderer) Resize(width, height int, scale float32) error {
	width, height = max(width, 0), max(height, 0)
	if scale <= 0 {
		scale = 1
	}
	scaleChanged := scale != r.scale
	r.scale = scale
	if width == r.width && height == r.height && !scaleChanged {
		return nil
	}
	r.width, r.height, r.hasRendered = width, height, false
	pixLen, depLen := width*height*4, width*height
	if pixLen == 0 {
		r.buf, r.depthBuf, r.mainTarget = nil, nil, renderTarget{}
		return nil
	}
	r.buf = growBytes(r.buf, pixLen)
	clear(r.buf)
	if cap(r.depthBuf) >= depLen {
		r.depthBuf = r.depthBuf[:depLen]
	} else {
		r.depthBuf = make([]float32, depLen)
	}
	r.mainTarget = renderTarget{
		buf: r.buf, depth: r.depthBuf, width: width, height: height, stride: width * 4,
		roi: geom.RectF{W: float64(width) / float64(scale), H: float64(height) / float64(scale)}, active: true,
	}
	return nil
}

// BufferAge reports 0 before first render or after resize, and 1 once rendered.
func (r *Renderer) BufferAge() uint32 {
	if r.hasRendered {
		return 1
	}
	return 0
}

// ResetSession implements gpu.SessionResetter for live-host reload transitions.
func (r *Renderer) ResetSession() {
	if r == nil {
		return
	}
	r.hasRendered = false
	clear(r.exportRTs)
	clear(r.cacheRTs)
}

// Present completes the frame (no-op for offscreen Reference Oracle).
func (r *Renderer) Present() error { return nil }

// SetResidency releases transient scratch allocations under hidden or low-memory pressure.
func (r *Renderer) SetResidency(tier gpu.ResidencyTier) {
	if tier == gpu.ResidencyHidden || tier == gpu.ResidencyLowMemory {
		r.blurTmp, r.blurKernel, r.customBack, r.targets, r.cacheTargetHit, r.activeDirtyBuf, r.dirtyPxRects = nil, nil, nil, nil, nil, nil, nil
		r.blurLUT = progBlurLUT{}
		r.customSamplers = [gpu.MaxCustomTextures]texSampler{}
		clear(r.cacheRTs)
	}
}

func (r *Renderer) trimIdleScratch() {
	const maxIdleFrames = 120
	if r.frameSeq <= maxIdleFrames || r.frameSeq&31 != 0 {
		return
	}
	if r.blurTmp != nil && r.frameSeq > r.blurTmpLastUsed && r.frameSeq-r.blurTmpLastUsed >= maxIdleFrames {
		r.blurTmp = nil
	}
	if r.blurKernel != nil && r.frameSeq > r.blurKernelLastUsed && r.frameSeq-r.blurKernelLastUsed >= maxIdleFrames {
		r.blurKernel = nil
	}
	if r.customBack != nil && r.frameSeq > r.customBackLastUsed && r.frameSeq-r.customBackLastUsed >= maxIdleFrames {
		r.customBack = nil
	}
	if r.blurLUT.weights != nil && r.frameSeq > r.blurLUT.lastUsed && r.frameSeq-r.blurLUT.lastUsed >= maxIdleFrames {
		r.blurLUT = progBlurLUT{}
	}
	if cap(r.targets) > 0 {
		full := r.targets[:cap(r.targets)]
		anyRetained := false
		for i := range full {
			if full[i].buf != nil || full[i].depth != nil {
				if r.frameSeq > full[i].lastUsed && r.frameSeq-full[i].lastUsed >= maxIdleFrames {
					full[i].buf, full[i].depth = nil, nil
				} else {
					anyRetained = true
				}
			}
		}
		if !anyRetained && len(r.targets) == 0 {
			r.targets = nil
		}
	}
}

// Destroy releases all internal framebuffers and export targets.
func (r *Renderer) Destroy() {
	r.buf, r.depthBuf, r.mainTarget, r.layerStack, r.roiTargets = nil, nil, renderTarget{}, nil, nil
	clear(r.exportRTs)
	clear(r.cacheRTs)
	r.SetResidency(gpu.ResidencyLowMemory)
	r.width, r.height, r.hasRendered = 0, 0, false
}

// Pixels returns a direct view of the internal canonical premultiplied RGBA8 framebuffer.
func (r *Renderer) Pixels() []byte { return r.buf }

// Readback copies the canonical premultiplied RGBA8 framebuffer into dst.
func (r *Renderer) Readback(dst []byte) (stride, width, height int, ok bool) {
	return copyTargetReadback(&r.mainTarget, dst)
}

// ExportOffscreenTexture exposes the rendered main target as a SoftwareBuffer ExternalTextureDesc.
func (r *Renderer) ExportOffscreenTexture() (gpu.ExternalTextureDesc, bool) {
	return exportTargetDesc(&r.mainTarget)
}

// ExportPassTexture exposes a persistent exported RDGPassExport target by exportID.
func (r *Renderer) ExportPassTexture(exportID uint16) (gpu.ExternalTextureDesc, bool) {
	if r == nil || exportID == 0 {
		return gpu.ExternalTextureDesc{}, false
	}
	return exportTargetDesc(r.exportRTs[exportID])
}

// ReadbackExportPass copies a persistent exported RDGPassExport target into dst as premultiplied RGBA8.
func (r *Renderer) ReadbackExportPass(exportID uint16, dst []byte) (stride, width, height int, ok bool) {
	if r == nil || exportID == 0 {
		return 0, 0, 0, false
	}
	return copyTargetReadback(r.exportRTs[exportID], dst)
}

func copyTargetReadback(rt *renderTarget, dst []byte) (stride, width, height int, ok bool) {
	if rt == nil || !rt.active || rt.width <= 0 || rt.height <= 0 || len(rt.buf) < rt.stride*rt.height {
		return 0, 0, 0, false
	}
	need := rt.stride * rt.height
	if len(dst) < need {
		return rt.stride, rt.width, rt.height, false
	}
	copy(dst[:need], rt.buf[:need])
	return rt.stride, rt.width, rt.height, true
}

func exportTargetDesc(rt *renderTarget) (gpu.ExternalTextureDesc, bool) {
	if rt == nil || !rt.active || rt.width <= 0 || rt.height <= 0 || len(rt.buf) < rt.stride*rt.height {
		return gpu.ExternalTextureDesc{}, false
	}
	return gpu.ExternalTextureDesc{
		Kind: gpu.ExternalHandleSoftwareBuffer, Width: rt.width, Height: rt.height,
		Format: gpu.TexFormatRGBA8Premul, BackendHint: gpu.BackendSoftware,
		CPUPixels: rt.buf, CPUStride: rt.stride,
	}, true
}

func (r *Renderer) buildActiveDirty(sc *scene.GPUScene, scale float32, clearCol [4]float32) gpu.DirtyStatus {
	if !r.hasRendered || sc == nil || sc.FullPoolDirty || len(sc.DirtyRects) == 0 || scale != r.lastScale || clearCol != r.lastClearColor {
		r.activeDirtyBuf = r.activeDirtyBuf[:0]
		r.dirtyPxRects = r.dirtyPxRects[:0]
		return gpu.DirtyFull
	}
	var status gpu.DirtyStatus
	r.activeDirtyBuf, r.dirtyPxRects, status = gpu.ResolveActiveDirtyRects(sc, float32(r.width)/scale, float32(r.height)/scale, scale, r.width, r.height, r.activeDirtyBuf, r.dirtyPxRects)
	return status
}

func (r *Renderer) intersectsDirty(tgt *renderTarget, bounds image.Rectangle) bool {
	if bounds.Empty() {
		return false
	}
	if !r.partialDirty || tgt != &r.mainTarget {
		return true
	}
	for _, dr := range r.dirtyPxRects {
		if bounds.Overlaps(dr) {
			return true
		}
	}
	return false
}

func (r *Renderer) forEachClippedRect(tgt *renderTarget, bounds image.Rectangle, fn func(sub image.Rectangle)) {
	if bounds.Empty() {
		return
	}
	if !r.partialDirty || tgt != &r.mainTarget {
		fn(bounds)
		return
	}
	for _, dr := range r.dirtyPxRects {
		if sub := bounds.Intersect(dr); !sub.Empty() {
			fn(sub)
		}
	}
}

func (r *Renderer) rasterizeItemPixels(
	sc *scene.GPUScene, tgt *renderTarget, xf scene.TransformGPU, clipIdx int32,
	zB, scale float32, bounds image.Rectangle,
	fn func(px, py int, dst []byte, lx, ly, clipCov float32) bool,
) {
	if !r.intersectsDirty(tgt, bounds) {
		return
	}
	invScale, ox := 1.0/scale, tgt.originX
	r.forEachClippedRect(tgt, bounds, func(sub image.Rectangle) {
		for py := sub.Min.Y; py < sub.Max.Y; py++ {
			row := tgt.rowAt(py)
			for px := sub.Min.X; px < sub.Max.X; px++ {
				lx, ly, clipCov, ok := evalPixelClipAndLocal(sc, tgt, xf, clipIdx, zB, px, py, invScale, scale)
				if !ok {
					continue
				}
				// SW-01: Pass B only depth-tests against Pass A (zA < zB) and never writes depth,
				// matching all GPU backends so overlapping glyphs in a KindGlyphRun are never discarded.
				_ = fn(px, py, row[(px-ox)*4:], lx, ly, clipCov)
			}
		}
	})
}

// Render executes sc according to plan (compiling an RDGPlan automatically if plan is nil).
func (r *Renderer) Render(sc *scene.GPUScene, plan *gpu.RDGPlan, res gpu.Resources) (gpu.FrameStats, error) {
	var stats gpu.FrameStats
	if r.width <= 0 || r.height <= 0 {
		return stats, gpu.ErrFrameSkipped
	}
	r.frameSeq++
	t0 := time.Now()
	scale := r.scale
	if sc != nil && sc.Scale > 0 {
		scale = sc.Scale
	}
	if scale <= 0 {
		scale = 1
	}
	r.mainTarget = renderTarget{
		buf: r.buf, depth: r.depthBuf, width: r.width, height: r.height, stride: r.width * 4,
		roi: geom.RectF{W: float64(r.width) / float64(scale), H: float64(r.height) / float64(scale)}, active: true,
	}
	var clearCol [4]float32
	if sc != nil {
		clearCol = sc.ClearColor
	}
	dirtyStatus := r.buildActiveDirty(sc, scale, clearCol)
	r.partialDirty = dirtyStatus != gpu.DirtyFull
	r.dirtyEmpty = dirtyStatus == gpu.DirtyEmpty
	switch dirtyStatus {
	case gpu.DirtyFull:
		r.mainTarget.clear(clearCol, true)
	case gpu.DirtyPartial:
		r.mainTarget.clearRects(clearCol, true, r.dirtyPxRects)
	case gpu.DirtyEmpty:
		// Preserved main target has zero damaged pixels; only ExportOnly passes run.
	}
	if sc == nil {
		r.hasRendered, r.lastScale, r.lastClearColor = true, scale, clearCol
		r.partialDirty, r.dirtyEmpty = false, false
		r.advanceResources(res)
		stats.FullDamage, stats.DamageRects = true, 1
		stats.EncodeNS = time.Since(t0).Nanoseconds()
		stats.CPUEncodeUS = float64(stats.EncodeNS) / 1000.0
		return stats, nil
	}
	if plan == nil {
		r.compiler.Compile(sc, r.Caps(), scene.CullCPU, r.mainTarget.roi, &r.fallbackPlan)
		plan = &r.fallbackPlan
	}
	stats.CacheLayerRejects = plan.CacheLayerRejects
	r.executePlan(sc, plan, res, scale, &stats)
	r.trimIdleScratch()
	r.advanceResources(res)
	r.hasRendered, r.lastScale, r.lastClearColor = true, scale, clearCol
	switch dirtyStatus {
	case gpu.DirtyPartial:
		stats.FullDamage, stats.DamageRects = false, uint32(len(r.dirtyPxRects))
	case gpu.DirtyEmpty:
		stats.FullDamage, stats.DamageRects = false, 0
	default:
		stats.FullDamage, stats.DamageRects = true, 1
	}
	r.partialDirty, r.dirtyEmpty = false, false
	stats.EncodeNS = time.Since(t0).Nanoseconds()
	stats.CPUEncodeUS = float64(stats.EncodeNS) / 1000.0
	return stats, nil
}

func (r *Renderer) advanceResources(res gpu.Resources) {
	if res.Textures != nil {
		res.Textures.CompleteFence(r.frameSeq)
		res.Textures.AdvanceFrame()
	}
	if res.Materials != nil {
		res.Materials.AdvanceFrame()
	}
}

func resolveROIPixelOrigin(roi geom.RectF, scale float32) (int, int) {
	return int(math.Floor(roi.X * float64(scale))), int(math.Floor(roi.Y * float64(scale)))
}

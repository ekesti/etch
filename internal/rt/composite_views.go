package rt

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
	"ekesti.dev/etch/internal/os/input"
)

const defaultNativeViewSnapshotTimeout = 2 * time.Second

// NativeViewSnapshotTarget pairs a placed embedded view's geometry with its
// resolved snapshot callback so snapshots can be taken off-lock and off-main.
type NativeViewSnapshotTarget struct {
	Placement   driver.ViewPlacement
	Snapshotter input.NativeViewSnapshotter
}

// NativeViewSnapshotLayer pairs a placed embedded view's geometry with a
// captured image ready for alpha compositing under Etch's RGBA pixels.
type NativeViewSnapshotLayer struct {
	Placement driver.ViewPlacement
	Image     image.Image
}

// ResolveNativeViewSnapshotter resolves a snapshot callback for ev via either
// host.EmbeddedViewSnapshotter (*etch.NativeView) or input.SnapshotEmbeddedView.
func ResolveNativeViewSnapshotter(ev input.EmbeddedView) input.NativeViewSnapshotter {
	if ev == nil {
		return nil
	}
	if sev, ok := ev.(input.SnapshotEmbeddedView); ok {
		if fn := sev.Snapshotter(); fn != nil {
			return fn
		}
	}
	if host.EmbeddedViewSnapshotter != nil {
		return host.EmbeddedViewSnapshotter(ev)
	}
	return nil
}

// CaptureNativeViewSnapshots invokes each target's Snapshotter concurrently
// outside locks with a bounded timeout. When called on the OS main thread, it
// pumps the native event loop via host.AwaitOK so AppKit/Win32 completion
// callbacks (such as WKWebView/WebView2 snapshots) execute without deadlocking.
func CaptureNativeViewSnapshots(ctx context.Context, targets []NativeViewSnapshotTarget) []NativeViewSnapshotLayer {
	if len(targets) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	snapCtx, cancel := context.WithTimeout(ctx, defaultNativeViewSnapshotTimeout)
	defer cancel()

	var (
		resMu   sync.Mutex
		results = make([]NativeViewSnapshotLayer, len(targets))
		wg      sync.WaitGroup
	)
	for i, tgt := range targets {
		if tgt.Snapshotter == nil || tgt.Placement.Opacity <= 0 ||
			tgt.Placement.Frame.W <= 0 || tgt.Placement.Frame.H <= 0 ||
			tgt.Placement.Clip.W <= 0 || tgt.Placement.Clip.H <= 0 {
			continue
		}
		wg.Add(1)
		go func(idx int, t NativeViewSnapshotTarget) {
			defer wg.Done()
			img, err := t.Snapshotter(snapCtx)
			if err != nil || img == nil || img.Bounds().Empty() {
				return
			}
			resMu.Lock()
			results[idx] = NativeViewSnapshotLayer{
				Placement: t.Placement,
				Image:     img,
			}
			resMu.Unlock()
		}(i, tgt)
	}

	allDone := make(chan struct{})
	go func() {
		wg.Wait()
		close(allDone)
	}()

	if host.IsMainThread != nil && host.IsMainThread() {
		waitCh := make(chan struct{}, 1)
		go func() {
			select {
			case <-allDone:
			case <-snapCtx.Done():
			}
			host.Deliver(waitCh, struct{}{})
		}()
		_, _ = host.AwaitOK(waitCh)
	} else {
		select {
		case <-allDone:
		case <-snapCtx.Done():
		}
	}

	resMu.Lock()
	var out []NativeViewSnapshotLayer
	for _, r := range results {
		if r.Image != nil && !r.Image.Bounds().Empty() {
			out = append(out, r)
		}
	}
	resMu.Unlock()
	if len(out) == 0 {
		return nil
	}
	return out
}

// CompositeNativeViewSnapshots alpha-composites captured NativeView snapshots
// UNDER Etch's premultiplied RGBA8 framebuffer (Porter-Duff DstOver:
// out = etch + (1 - etch.A) * snap), scaling bilinearly to each view's physical
// Frame rect and clipping to Clip, anti-aliased inner Radii, and Opacity.
//
// Layers are ordered back-to-front (matching PlaceViews); compositing in reverse
// with DstOver preserves exact back-to-front z-order under Etch's punched holes,
// borders, translucent surfaces, and floating overlays.
func CompositeNativeViewSnapshots(dst []byte, dstStride, dstW, dstH int, scale float32, layers []NativeViewSnapshotLayer) {
	if len(layers) == 0 || dstW <= 0 || dstH <= 0 {
		return
	}
	if dstStride < dstW*4 {
		dstStride = dstW * 4
	}
	if len(dst) < (dstH-1)*dstStride+dstW*4 {
		return
	}
	sc := float64(max(scale, 1))

	for i := len(layers) - 1; i >= 0; i-- {
		layer := layers[i]
		if layer.Image == nil {
			continue
		}
		p := layer.Placement
		if p.Opacity <= 0 || p.Frame.W <= 0 || p.Frame.H <= 0 || p.Clip.W <= 0 || p.Clip.H <= 0 {
			continue
		}
		srcPix, srcStride, srcW, srcH := imageToPremulRGBA(layer.Image)
		if len(srcPix) == 0 || srcW <= 0 || srcH <= 0 {
			continue
		}

		op := min(max(p.Opacity, 0), 1)
		fx0 := p.Frame.X * sc
		fy0 := p.Frame.Y * sc
		fw := p.Frame.W * sc
		fh := p.Frame.H * sc
		if fw <= 0 || fh <= 0 {
			continue
		}

		// Intersect Clip with Frame in DIPs, then clamp to destination physical pixels.
		vis := intersectRectF(p.Clip, p.Frame)
		if vis.W <= 0 || vis.H <= 0 {
			continue
		}
		px0 := max(int(math.Floor(vis.X*sc)), 0)
		py0 := max(int(math.Floor(vis.Y*sc)), 0)
		px1 := min(int(math.Ceil((vis.X+vis.W)*sc)), dstW)
		py1 := min(int(math.Ceil((vis.Y+vis.H)*sc)), dstH)
		if px0 >= px1 || py0 >= py1 {
			continue
		}

		rounded := p.Rounded()
		viewW, viewH := p.Size()
		sx, sy := p.Scale()
		clampedRadii := clampCornerRadii64(p.Radii, viewW, viewH)
		aaScale := min(sx, sy) * sc
		if aaScale <= 0 {
			aaScale = sc
		}

		invFW := float64(srcW) / fw
		invFH := float64(srcH) / fh
		maxSrcX := float64(srcW - 1)
		maxSrcY := float64(srcH - 1)
		opFull := op >= 0.9999

		for py := py0; py < py1; py++ {
			dipY := (float64(py) + 0.5) / sc
			if dipY < vis.Y || dipY > vis.Y+vis.H {
				continue
			}
			v := (float64(py)+0.5-fy0)*invFH - 0.5
			if v < 0 {
				v = 0
			} else if v > maxSrcY {
				v = maxSrcY
			}
			y0 := int(v)
			y1 := min(y0+1, srcH-1)
			wy := uint32((v-float64(y0))*256.0 + 0.5)
			iy := 256 - wy
			row0 := srcPix[y0*srcStride:]
			row1 := srcPix[y1*srcStride:]
			dstRow := dst[py*dstStride:]

			var viewY float64
			if rounded {
				viewY = (dipY - p.Frame.Y) / sy
			}

			for px := px0; px < px1; px++ {
				off := px * 4
				da := dstRow[off+3]
				if da == 255 {
					continue
				}
				dipX := (float64(px) + 0.5) / sc
				if dipX < vis.X || dipX > vis.X+vis.W {
					continue
				}

				alphaMul := op
				if rounded {
					viewX := (dipX - p.Frame.X) / sx
					dist := roundedRectSDF64(viewW, viewH, clampedRadii, viewX, viewY)
					cov := 0.5 - dist*aaScale
					if cov <= 0 {
						continue
					}
					if cov < 1 {
						alphaMul *= cov
					}
				}

				u := (float64(px)+0.5-fx0)*invFW - 0.5
				if u < 0 {
					u = 0
				} else if u > maxSrcX {
					u = maxSrcX
				}
				x0 := int(u)
				x1 := min(x0+1, srcW-1)
				wx := uint32((u-float64(x0))*256.0 + 0.5)
				ix := 256 - wx

				w00 := ix * iy
				w10 := wx * iy
				w01 := ix * wy
				w11 := wx * wy
				o0 := x0 * 4
				o1 := x1 * 4

				sr := (uint32(row0[o0+0])*w00 + uint32(row0[o1+0])*w10 + uint32(row1[o0+0])*w01 + uint32(row1[o1+0])*w11 + 32768) >> 16
				sg := (uint32(row0[o0+1])*w00 + uint32(row0[o1+1])*w10 + uint32(row1[o0+1])*w01 + uint32(row1[o1+1])*w11 + 32768) >> 16
				sb := (uint32(row0[o0+2])*w00 + uint32(row0[o1+2])*w10 + uint32(row1[o0+2])*w01 + uint32(row1[o1+2])*w11 + 32768) >> 16
				sa := (uint32(row0[o0+3])*w00 + uint32(row0[o1+3])*w10 + uint32(row1[o0+3])*w01 + uint32(row1[o1+3])*w11 + 32768) >> 16

				if !opFull || rounded {
					if alphaMul < 0.9999 {
						am := uint32(alphaMul*255.0 + 0.5)
						if am == 0 {
							continue
						}
						if am < 255 {
							sr = (sr*am + 127) / 255
							sg = (sg*am + 127) / 255
							sb = (sb*am + 127) / 255
							sa = (sa*am + 127) / 255
						}
					}
				}
				if sa == 0 && sr == 0 && sg == 0 && sb == 0 {
					continue
				}
				if da == 0 {
					dstRow[off+0] = uint8(min(sr, 255))
					dstRow[off+1] = uint8(min(sg, 255))
					dstRow[off+2] = uint8(min(sb, 255))
					dstRow[off+3] = uint8(min(sa, 255))
					continue
				}
				invA := 255 - uint32(da)
				dstRow[off+0] = uint8(min(uint32(dstRow[off+0])+(sr*invA+127)/255, 255))
				dstRow[off+1] = uint8(min(uint32(dstRow[off+1])+(sg*invA+127)/255, 255))
				dstRow[off+2] = uint8(min(uint32(dstRow[off+2])+(sb*invA+127)/255, 255))
				dstRow[off+3] = uint8(min(uint32(dstRow[off+3])+(sa*invA+127)/255, 255))
			}
		}
	}
}

func imageToPremulRGBA(img image.Image) (pix []byte, stride, w, h int) {
	b := img.Bounds()
	w, h = b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil, 0, 0, 0
	}
	switch src := img.(type) {
	case *image.RGBA:
		start := src.PixOffset(b.Min.X, b.Min.Y)
		end := start + (h-1)*src.Stride + w*4
		if start >= 0 && end <= len(src.Pix) && src.Stride >= w*4 {
			return src.Pix[start:], src.Stride, w, h
		}
	case *image.NRGBA:
		out := make([]byte, w*h*4)
		for y := range h {
			sRow := src.Pix[src.PixOffset(b.Min.X, b.Min.Y+y):]
			dRow := out[y*w*4:]
			for x := range w {
				o := x * 4
				a := uint32(sRow[o+3])
				switch a {
				case 255:
					dRow[o+0] = sRow[o+0]
					dRow[o+1] = sRow[o+1]
					dRow[o+2] = sRow[o+2]
					dRow[o+3] = 255
				case 0:
					// already zeroed
				default:
					dRow[o+0] = uint8((uint32(sRow[o+0])*a + 127) / 255)
					dRow[o+1] = uint8((uint32(sRow[o+1])*a + 127) / 255)
					dRow[o+2] = uint8((uint32(sRow[o+2])*a + 127) / 255)
					dRow[o+3] = uint8(a)
				}
			}
		}
		return out, w * 4, w, h
	}
	out := make([]byte, w*h*4)
	for y := range h {
		dRow := out[y*w*4:]
		for x := range w {
			r, g, bl, a := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			o := x * 4
			dRow[o+0] = uint8(r >> 8)
			dRow[o+1] = uint8(g >> 8)
			dRow[o+2] = uint8(bl >> 8)
			dRow[o+3] = uint8(a >> 8)
		}
	}
	return out, w * 4, w, h
}

func clampCornerRadii64(r [4]float64, w, h float64) [4]float64 {
	if w <= 0 || h <= 0 {
		return [4]float64{}
	}
	for i := range 4 {
		if r[i] < 0 || math.IsNaN(r[i]) || math.IsInf(r[i], 0) {
			r[i] = 0
		}
	}
	scale := 1.0
	if s := r[0] + r[1]; s > w && s > 0 {
		scale = min(scale, w/s)
	}
	if s := r[3] + r[2]; s > w && s > 0 {
		scale = min(scale, w/s)
	}
	if s := r[0] + r[3]; s > h && s > 0 {
		scale = min(scale, h/s)
	}
	if s := r[1] + r[2]; s > h && s > 0 {
		scale = min(scale, h/s)
	}
	if scale < 1 {
		for i := range 4 {
			r[i] *= scale
		}
	}
	return r
}

// roundedRectSDF64 computes the signed distance in DIPs from (x, y) to the
// boundary of a rounded rectangle [0, w] x [0, h] with clockwise radii [TL,TR,BR,BL].
// Negative inside, positive outside.
func roundedRectSDF64(w, h float64, r [4]float64, x, y float64) float64 {
	hx, hy := w*0.5, h*0.5
	px, py := x-hx, y-hy
	var cr float64
	if px < 0 {
		if py < 0 {
			cr = r[0]
		} else {
			cr = r[3]
		}
	} else {
		if py < 0 {
			cr = r[1]
		} else {
			cr = r[2]
		}
	}
	qx := math.Abs(px) - hx + cr
	qy := math.Abs(py) - hy + cr
	outside := math.Hypot(max(qx, 0), max(qy, 0))
	inside := min(max(qx, qy), 0)
	return outside + inside - cr
}

// CloneResourcesForOffscreen returns an independent snapshot of res suitable
// for offscreen rendering on a worker goroutine without racing the live UI/GPU
// thread. Callers must Close() the returned Textures registry when non-nil.
func CloneResourcesForOffscreen(res gpu.Resources) gpu.Resources {
	if res.AtlasLocker != nil {
		res.AtlasLocker.Lock()
	}
	maskAtlas := res.MaskAtlas.CloneSnapshots()
	shapeAtlas := res.ShapeAtlas.CloneSnapshots()
	colorAtlas := res.ColorAtlas.CloneSnapshots()
	if res.AtlasLocker != nil {
		res.AtlasLocker.Unlock()
	}
	return gpu.Resources{
		MaskAtlas:  maskAtlas,
		ShapeAtlas: shapeAtlas,
		ColorAtlas: colorAtlas,
		Images:     res.Images.Clone(),
		Textures:   res.Textures.CloneCPU(),
		Materials:  res.Materials,
	}
}

// DeepCopyScene copies src into dst, duplicating all slice pools so dst can be
// rendered or inspected safely off the main thread.
func DeepCopyScene(dst, src *scene.GPUScene) {
	if dst == nil {
		return
	}
	if src == nil {
		dst.Reset()
		return
	}
	dst.SnapGen = src.SnapGen
	dst.StoreVersion = src.StoreVersion
	dst.CurveVersion = src.CurveVersion
	dst.CurveCompactEpoch = src.CurveCompactEpoch
	dst.MetricVersion = src.MetricVersion
	dst.BrushVersion = src.BrushVersion
	dst.LayoutWidth = src.LayoutWidth
	dst.LayoutHeight = src.LayoutHeight
	dst.Scale = src.Scale
	dst.ClearColor = src.ClearColor
	dst.SceneFlags = src.SceneFlags
	dst.FullPoolDirty = src.FullPoolDirty
	dst.DirtyTracked = src.DirtyTracked
	dst.PoolEpoch = src.PoolEpoch

	dst.Items = append(dst.Items[:0], src.Items...)
	dst.Bounds = append(dst.Bounds[:0], src.Bounds...)
	dst.Params = append(dst.Params[:0], src.Params...)
	dst.Transforms = append(dst.Transforms[:0], src.Transforms...)
	dst.Clips = append(dst.Clips[:0], src.Clips...)
	dst.Glyphs = append(dst.Glyphs[:0], src.Glyphs...)
	dst.GlyphMetrics = append(dst.GlyphMetrics[:0], src.GlyphMetrics...)
	dst.CurveShapes = append(dst.CurveShapes[:0], src.CurveShapes...)
	dst.CurveBands = append(dst.CurveBands[:0], src.CurveBands...)
	dst.CurveIndices = append(dst.CurveIndices[:0], src.CurveIndices...)
	dst.CurveSegs = append(dst.CurveSegs[:0], src.CurveSegs...)
	dst.Brushes = append(dst.Brushes[:0], src.Brushes...)
	dst.GradStops = append(dst.GradStops[:0], src.GradStops...)
	dst.CustomBindings = append(dst.CustomBindings[:0], src.CustomBindings...)
	dst.Patches = append(dst.Patches[:0], src.Patches...)
	dst.DirtyItemRanges = append(dst.DirtyItemRanges[:0], src.DirtyItemRanges...)
	dst.DirtyGlyphRanges = append(dst.DirtyGlyphRanges[:0], src.DirtyGlyphRanges...)
	dst.DirtyParamRanges = append(dst.DirtyParamRanges[:0], src.DirtyParamRanges...)
	dst.DirtyTransformRanges = append(dst.DirtyTransformRanges[:0], src.DirtyTransformRanges...)
	dst.DirtyClipRanges = append(dst.DirtyClipRanges[:0], src.DirtyClipRanges...)
	dst.Spans = append(dst.Spans[:0], src.Spans...)
	dst.LayerOps = append(dst.LayerOps[:0], src.LayerOps...)
	dst.DirtyRects = append(dst.DirtyRects[:0], src.DirtyRects...)
	dst.CompositorLayers = append(dst.CompositorLayers[:0], src.CompositorLayers...)
	dst.OverlayLayers = append(dst.OverlayLayers[:0], src.OverlayLayers...)
	dst.Anchors = append(dst.Anchors[:0], src.Anchors...)
}

// GPUBackendName returns the canonical lowercase backend label for k.
func GPUBackendName(k gpu.BackendKind) string {
	switch k {
	case gpu.BackendMetal:
		return "metal"
	case gpu.BackendVulkan:
		return "vulkan"
	case gpu.BackendD3D12:
		return "d3d12"
	case gpu.BackendSoftware:
		return "software"
	default:
		return "unknown"
	}
}

// RenderSceneOffscreen renders a cloned GPUScene offscreen using reqBackend
// (falling back cleanly to the software reference oracle) and returns premultiplied
// RGBA8 pixels. Shared by Window.Capture, non-live `ctl screenshot`, and --live
// `devhost/host` screenshots.
func RenderSceneOffscreen(reqBackend string, sc *scene.GPUScene, res gpu.Resources, scaleOverride float32) (rgba []byte, stride, fullW, fullH int, scale float32, backend string, err error) {
	if sc == nil || sc.LayoutWidth <= 0 || sc.LayoutHeight <= 0 {
		return nil, 0, 0, 0, 1, "", errors.New("screenshot: empty viewport")
	}
	scale = sc.Scale
	if scaleOverride > 0 {
		scale = scaleOverride
	}
	if scale <= 0 {
		scale = 1
	}
	sc.Scale = scale
	pw := physPixels(sc.LayoutWidth, scale)
	ph := physPixels(sc.LayoutHeight, scale)
	vp := geom.RectF{W: float64(sc.LayoutWidth), H: float64(sc.LayoutHeight)}
	sc.DirtyRects = sc.DirtyRects[:0]
	sc.FullPoolDirty = true

	// Reclaim transient offscreen framebuffer memory after readback completes.
	defer func() {
		runtime.GC()
		debug.FreeOSMemory()
	}()

	want := strings.ToLower(strings.TrimSpace(reqBackend))
	switch want {
	case "metal", "vulkan", "vk", "d3d12", "gpu", "auto":
		if r, rerr := NewOffscreenRenderer(want, pw, ph, scale); rerr == nil && r != nil {
			defer r.Destroy()
			var plan gpu.RDGPlan
			var rdg gpu.RDGCompiler
			rdg.Compile(sc, r.Caps(), scene.CullCPU, vp, &plan)
			if _, rerr := r.Render(sc, &plan, res); rerr == nil {
				_ = r.Present()
				if rr, ok := r.(gpu.ReadbackRenderer); ok {
					buf := make([]byte, pw*ph*4)
					if st, rw, rh, readOK := rr.Readback(buf); readOK && rw > 0 && rh > 0 {
						return buf, st, rw, rh, scale, GPUBackendName(r.Caps().Backend), nil
					}
				}
			}
		}
	}

	sr, serr := NewOffscreenRenderer("software", pw, ph, scale)
	if serr != nil || sr == nil {
		return nil, 0, 0, 0, scale, "", fmt.Errorf("screenshot: software renderer unavailable: %w", serr)
	}
	defer sr.Destroy()
	var plan gpu.RDGPlan
	var rdg gpu.RDGCompiler
	rdg.Compile(sc, sr.Caps(), scene.CullCPU, vp, &plan)
	if _, serr := sr.Render(sc, &plan, res); serr != nil {
		return nil, 0, 0, 0, scale, "", serr
	}
	rr, ok := sr.(gpu.ReadbackRenderer)
	if !ok {
		return nil, 0, 0, 0, scale, "", errors.New("screenshot: software readback unsupported")
	}
	buf := make([]byte, pw*ph*4)
	st, rw, rh, readOK := rr.Readback(buf)
	if !readOK || rw <= 0 || rh <= 0 {
		return nil, 0, 0, 0, scale, "", errors.New("screenshot: software readback failed")
	}
	return buf, st, rw, rh, scale, "software", nil
}

// CaptureRGBA captures the Surface's current visual output as premultiplied RGBA8,
// falling back to offscreen software rendering when the live GPU swapchain has no
// direct readback, and alpha-compositing any placed NativeView snapshots UNDER
// Etch's punched-hole UI pixels. Safe to call from any goroutine (including the
// main thread).
func (s *Surface) CaptureRGBA(ctx context.Context, reqBackend string, scaleOverride float32) (rgba []byte, stride, fullW, fullH int, scale float32, backend string, seq uint64, err error) {
	if s == nil {
		return nil, 0, 0, 0, 1, "", 0, errors.New("screenshot: nil surface")
	}

	type surfaceSnap struct {
		hasDirect bool
		rgba      []byte
		stride    int
		w, h      int
		scale     float32
		backend   string
		seq       uint64
		hasScene  bool
		scene     scene.GPUScene
		res       gpu.Resources
		views     []NativeViewSnapshotTarget
	}

	collectOnUI := func() (any, error) {
		var out surfaceSnap
		if s.width <= 0 || s.height <= 0 {
			return out, errors.New("screenshot: empty viewport")
		}
		sc := max(s.scale, 1)
		out.scale = sc
		out.seq = s.FramesRendered
		out.views = s.snapshotNativeViewTargets()

		want := strings.ToLower(strings.TrimSpace(reqBackend))
		canDirect := scaleOverride <= 0 || math.Abs(float64(scaleOverride-sc)) <= 1e-4

		if canDirect {
			s.rendererMu.Lock()
			r := s.renderer
			if r != nil && s.FramesRendered > 0 {
				if _, ok := r.(gpu.ReadbackRenderer); ok {
					rk := GPUBackendName(r.Caps().Backend)
					backendMatch := want == "" || want == "auto" ||
						((want == "software" || want == "sw") && rk == "software") ||
						(want == "gpu" && rk != "software") ||
						(want == "vk" && rk == "vulkan") ||
						want == rk
					if backendMatch {
						pw, ph := physPixels(s.width, sc), physPixels(s.height, sc)
						var pix []byte
						rw, rh, buf := gpu.ReadbackPixels(r, pw, ph, &pix)
						if len(buf) > 0 && rw > 0 && rh > 0 {
							out.hasDirect = true
							out.rgba = buf
							out.stride = rw * 4
							out.w = rw
							out.h = rh
							out.backend = rk
						}
					}
				}
			}
			s.rendererMu.Unlock()
		}

		if !out.hasDirect {
			DeepCopyScene(&out.scene, &s.workScene)
			if out.scene.LayoutWidth <= 0 {
				out.scene.LayoutWidth = s.width
			}
			if out.scene.LayoutHeight <= 0 {
				out.scene.LayoutHeight = s.height
			}
			if out.scene.Scale <= 0 {
				out.scene.Scale = sc
			}
			out.res = CloneResourcesForOffscreen(s.ResolvedResources())
			out.hasScene = true
		}
		return out, nil
	}

	var snapAny any
	if host.IsMainThread != nil && host.IsMainThread() {
		snapAny, err = collectOnUI()
	} else {
		snapAny, err = s.runOnSurfaceCtl(collectOnUI)
	}
	if err != nil {
		return nil, 0, 0, 0, 1, "", 0, err
	}
	snap := snapAny.(surfaceSnap)
	if snap.res.Textures != nil {
		defer snap.res.Textures.Close()
	}

	if snap.hasDirect {
		rgba, stride, fullW, fullH, scale, backend, seq = snap.rgba, snap.stride, snap.w, snap.h, snap.scale, snap.backend, snap.seq
	} else if snap.hasScene {
		rgba, stride, fullW, fullH, scale, backend, err = RenderSceneOffscreen(reqBackend, &snap.scene, snap.res, scaleOverride)
		if err != nil {
			return nil, 0, 0, 0, 1, "", 0, err
		}
		seq = snap.seq
	} else {
		return nil, 0, 0, 0, 1, "", 0, errors.New("screenshot: no frame available")
	}

	if len(snap.views) > 0 {
		layers := CaptureNativeViewSnapshots(ctx, snap.views)
		if len(layers) > 0 {
			CompositeNativeViewSnapshots(rgba, stride, fullW, fullH, scale, layers)
		}
	}
	return rgba, stride, fullW, fullH, scale, backend, seq, nil
}

// captureContent implements content.Conn.Capture for etch.Window.Capture().
func (s *Surface) captureContent() (width, height int, rgba []byte) {
	pix, stride, w, h, _, _, _, err := s.CaptureRGBA(context.Background(), "", 0)
	if err != nil || w <= 0 || h <= 0 || len(pix) == 0 {
		return 0, 0, nil
	}
	rowBytes := w * 4
	if stride == rowBytes && len(pix) >= rowBytes*h {
		return w, h, pix[:rowBytes*h]
	}
	tight := make([]byte, rowBytes*h)
	for y := range h {
		copy(tight[y*rowBytes:(y+1)*rowBytes], pix[y*stride:y*stride+rowBytes])
	}
	return w, h, tight
}

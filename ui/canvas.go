package ui

import (
	"math"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/gpu"
	"ekesti.dev/etch/gfx/svg"
	"ekesti.dev/etch/gfx/text"
	igpu "ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gfx/svgbridge"
	"ekesti.dev/etch/internal/gfx/textbridge"
	"ekesti.dev/etch/internal/rt"
)

// TextColorSpan overrides the text foreground color for rune offsets [Start, End).
type TextColorSpan struct {
	Start int
	End   int
	Color Color
}

type canvasLayerFrame struct {
	opIdx      int32
	baseXF     uint16
	itemStart  int
	extraLocal geom.RectF
	isMask     bool
	noop       bool
}

// Canvas is the retained scene-graph drawing context passed to Handle.Draw and Handle.DrawOver callbacks.
type Canvas struct {
	v        *Root
	enc      *rt.Encoder
	now      time.Duration
	curOp    float32
	opStk    []float32
	layerStk []canvasLayerFrame
}

func (v *Root) prepareCanvas() *Canvas {
	if v.drawCanvas == nil {
		v.drawCanvas = &Canvas{v: v, curOp: 1}
	}
	c := v.drawCanvas
	c.v = v
	c.enc = v.enc
	c.now = v.Now()
	c.curOp = 1
	c.opStk = c.opStk[:0]
	c.layerStk = c.layerStk[:0]
	return c
}

func (c *Canvas) Now() time.Duration {
	if c == nil {
		return 0
	}
	if c.now != 0 {
		return c.now
	}
	if c.v != nil {
		return c.v.Now()
	}
	return 0
}
func (c *Canvas) Scale() float32 {
	if c != nil && c.enc != nil && c.enc.Scale() > 0 {
		return c.enc.Scale()
	}
	if c != nil && c.v != nil && c.v.surf != nil && c.v.surf.Scale() > 0 {
		return c.v.surf.Scale()
	}
	return 1
}
func (c *Canvas) curveTable() *scene.CurveTable {
	if c == nil || c.v == nil {
		return nil
	}
	if c.v.svgCurveTbl == nil {
		c.v.svgCurveTbl = scene.NewCurveTable()
	}
	return c.v.svgCurveTbl
}
func (c *Canvas) PushTranslate(dx, dy float32) {
	c.PushTransform(geom.Translate(dx, dy))
}
func (c *Canvas) PushScale(sx, sy float32) { c.PushTransform(geom.Scale(sx, sy)) }
func (c *Canvas) PushRotate(rad float32)   { c.PushTransform(geom.Rotate(rad)) }
func (c *Canvas) PushTransform(m geom.Transform2D) {
	if c != nil && c.enc != nil {
		c.enc.PushLocalTransform2D(m, false)
	}
}
func (c *Canvas) PopTransform() {
	if c != nil && c.enc != nil {
		c.enc.PopTransform()
	}
}
func (c *Canvas) PushClip(r geom.RectF) { c.PushRoundedClip(r, [4]float32{}) }
func (c *Canvas) PushRoundedClip(r geom.RectF, radii [4]float32) {
	if c == nil || c.enc == nil {
		return
	}
	var fl uint32
	if radii != ([4]float32{}) && radii[0] == radii[1] && radii[1] == radii[2] && radii[2] == radii[3] {
		fl = uint32(scene.ClipFlagUniform)
	}
	c.enc.PushClipRect([4]float32{float32(r.X), float32(r.Y), float32(r.W), float32(r.H)}, radii, fl)
}
func (c *Canvas) PopClip() {
	if c != nil && c.enc != nil {
		c.enc.PopClip()
	}
}
func (c *Canvas) PushOpacity(opacity float32) {
	if c != nil {
		c.opStk = append(c.opStk, c.curOp)
		c.curOp *= clamp01(opacity)
	}
}
func (c *Canvas) PopOpacity() {
	if c != nil {
		if n := len(c.opStk); n > 0 {
			c.curOp, c.opStk = c.opStk[n-1], c.opStk[:n-1]
		}
	}
}

func rectUnionF(a, b geom.RectF) geom.RectF {
	if a.W <= 0 || a.H <= 0 {
		return b
	}
	if b.W <= 0 || b.H <= 0 {
		return a
	}
	x0 := min(a.X, b.X)
	y0 := min(a.Y, b.Y)
	x1 := max(a.X+a.W, b.X+b.W)
	y1 := max(a.Y+a.H, b.Y+b.H)
	return geom.RectF{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

func mapRectBetweenXFs(enc *rt.Encoder, srcXF, dstXF uint16, r geom.RectF) (geom.RectF, bool) {
	if r.W <= 0 || r.H <= 0 {
		return geom.RectF{}, false
	}
	if srcXF == dstXF {
		return r, true
	}
	sr := r
	if srcXF != 0 {
		xf, ok := enc.TransformAt(srcXF)
		if !ok {
			return geom.RectF{}, false
		}
		var okP bool
		sr, okP = scene.ProjectRectH(xf, r)
		if !okP {
			return geom.RectF{}, false
		}
	}
	if dstXF == 0 {
		return sr, true
	}
	baseXF, ok := enc.TransformAt(dstXF)
	if !ok {
		return geom.RectF{}, false
	}
	corners := [4][2]float32{
		{float32(sr.X), float32(sr.Y)},
		{float32(sr.X + sr.W), float32(sr.Y)},
		{float32(sr.X), float32(sr.Y + sr.H)},
		{float32(sr.X + sr.W), float32(sr.Y + sr.H)},
	}
	var minX, minY, maxX, maxY float32
	for i, pt := range corners {
		lx, ly, okU := scene.UnprojectPoint(baseXF, pt[0], pt[1])
		if !okU {
			return geom.RectF{}, false
		}
		if i == 0 {
			minX, minY, maxX, maxY = lx, ly, lx, ly
		} else {
			minX, minY = min(minX, lx), min(minY, ly)
			maxX, maxY = max(maxX, lx), max(maxY, ly)
		}
	}
	return geom.RectF{X: float64(minX), Y: float64(minY), W: float64(maxX - minX), H: float64(maxY - minY)}, true
}

func quadBezierAxisBounds(p0, p1, p2 float32) (lo, hi float32) {
	lo, hi = min(p0, p2), max(p0, p2)
	denom := p0 - 2*p1 + p2
	if denom > 1e-6 || denom < -1e-6 {
		if t := (p0 - p1) / denom; t > 0 && t < 1 {
			u := 1 - t
			v := u*u*p0 + 2*u*t*p1 + t*t*p2
			lo = min(lo, v)
			hi = max(hi, v)
		}
	}
	return lo, hi
}

func quadBezierLocalBounds(p0, p1, p2 [2]float32, halfW float32) [4]float32 {
	minX, maxX := quadBezierAxisBounds(p0[0], p1[0], p2[0])
	minY, maxY := quadBezierAxisBounds(p0[1], p1[1], p2[1])
	pad := max(halfW, 0) + 1.5
	return [4]float32{minX - pad, minY - pad, maxX + pad, maxY + pad}
}

func itemLocalBoundsForLayer(it *scene.Item) geom.RectF {
	if it == nil {
		return geom.RectF{}
	}
	kind, _, _ := scene.UnpackItemKind(it.Kind)
	if kind == scene.KindGlyphRun {
		// KindGlyphRun packs [ax, ay, float32(glyphStart), float32(chunkLen)] in Geom
		// rather than a width/height rect; text bounds are recorded via recordLayerExtra.
		return geom.RectF{}
	}
	if kind == scene.KindBezier {
		b := quadBezierLocalBounds(
			[2]float32{it.Geom[0], it.Geom[1]},
			[2]float32{it.Geom[2], it.Geom[3]},
			[2]float32{it.Param[0], it.Param[1]},
			it.Param[2],
		)
		return geom.RectF{X: float64(b[0]), Y: float64(b[1]), W: float64(b[2] - b[0]), H: float64(b[3] - b[1])}
	}
	r := geom.RectF{X: float64(it.Geom[0]), Y: float64(it.Geom[1]), W: float64(it.Geom[2]), H: float64(it.Geom[3])}
	if kind == scene.KindShadow {
		pad := math.Ceil(float64(max(it.Param[1], 0) + max(it.Param[0], 0)*2.5))
		r.X -= pad
		r.Y -= pad
		r.W += pad * 2
		r.H += pad * 2
	}
	return r
}

func (c *Canvas) recordLayerExtra(srcXF uint16, local geom.RectF) {
	if c == nil || c.enc == nil || len(c.layerStk) == 0 || local.W <= 0 || local.H <= 0 {
		return
	}
	top := &c.layerStk[len(c.layerStk)-1]
	if mapped, ok := mapRectBetweenXFs(c.enc, srcXF, top.baseXF, local); ok {
		top.extraLocal = rectUnionF(top.extraLocal, mapped)
	}
}

// PushLayer pushes an isolated compositing layer with the given opacity and blend mode.
func (c *Canvas) PushLayer(opacity float32, blend BlendMode) {
	if c != nil && c.enc != nil {
		baseXF := c.enc.CurrentTransform()
		itemStart := c.enc.ItemCount()
		c.enc.PushLayer(scene.LayerOp{
			Kind:    scene.LayerOpPush,
			Opacity: clamp01(opacity),
			Blend:   scene.BlendMode(blend),
		})
		c.layerStk = append(c.layerStk, canvasLayerFrame{
			opIdx:     c.enc.LastLayerOpIdx(),
			baseXF:    baseXF,
			itemStart: itemStart,
		})
	}
}

func (c *Canvas) finishLayerFrame(fr canvasLayerFrame) {
	if fr.noop {
		return
	}
	if fr.opIdx >= 0 && fr.baseXF != 0 {
		lb := fr.extraLocal
		for slot, end := fr.itemStart, c.enc.ItemCount(); slot < end; slot++ {
			it := c.enc.ItemAt(uint32(slot))
			if it == nil {
				continue
			}
			itXF, _ := scene.UnpackXFFlags(it.XFFlags)
			if mapped, ok := mapRectBetweenXFs(c.enc, itXF, fr.baseXF, itemLocalBoundsForLayer(it)); ok {
				lb = rectUnionF(lb, mapped)
			}
		}
		if lb.W > 0 && lb.H > 0 {
			c.enc.AddLayerGeo(uint32(fr.opIdx), fr.baseXF, lb)
			c.recordLayerExtra(fr.baseXF, lb)
		}
	}
	c.enc.PopLayer()
}

// PushMask begins a mask pass for the enclosing PushLayer using mode
// (MaskAlpha, MaskLuminance, or MaskInvertedAlpha). Shapes drawn before PopMask
// populate the mask target; subsequent draws before PopLayer are composited
// through that mask.
//
// PushMask must be paired with PopMask inside an active PushLayer/PopLayer
// pair. Calling PushMask outside PushLayer, nested inside another PushMask, or
// with MaskNone pushes a balanced no-op sentinel so PopMask remains safe.
func (c *Canvas) PushMask(mode MaskMode) {
	if c == nil || c.enc == nil {
		return
	}
	validMode := mode == MaskAlpha || mode == MaskLuminance || mode == MaskInvertedAlpha
	hasParentLayer := len(c.layerStk) > 0 && !c.layerStk[len(c.layerStk)-1].isMask && !c.layerStk[len(c.layerStk)-1].noop
	if !validMode || !hasParentLayer {
		c.layerStk = append(c.layerStk, canvasLayerFrame{isMask: true, noop: true})
		return
	}
	baseXF := c.enc.CurrentTransform()
	itemStart := c.enc.ItemCount()
	c.enc.PushLayer(scene.LayerOp{
		Kind:    scene.LayerOpMaskBegin,
		Mask:    scene.MaskMode(mode),
		Opacity: 1,
	})
	c.layerStk = append(c.layerStk, canvasLayerFrame{
		opIdx:     c.enc.LastLayerOpIdx(),
		baseXF:    baseXF,
		itemStart: itemStart,
		isMask:    true,
	})
}

// PopMask ends the mask pass started by PushMask and attaches the rendered mask
// to the enclosing PushLayer. Calling PopMask without a matching PushMask is a
// safe no-op and never pops an enclosing PushLayer.
func (c *Canvas) PopMask() {
	if c == nil || c.enc == nil {
		return
	}
	n := len(c.layerStk)
	if n == 0 || !c.layerStk[n-1].isMask {
		return
	}
	fr := c.layerStk[n-1]
	c.layerStk = c.layerStk[:n-1]
	c.finishLayerFrame(fr)
}

// PopLayer pops the most recent compositing layer pushed by PushLayer.
// Any unclosed PushMask frames inside the layer are closed safely first.
func (c *Canvas) PopLayer() {
	if c == nil || c.enc == nil {
		return
	}
	for len(c.layerStk) > 0 && c.layerStk[len(c.layerStk)-1].isMask {
		n := len(c.layerStk)
		fr := c.layerStk[n-1]
		c.layerStk = c.layerStk[:n-1]
		c.finishLayerFrame(fr)
	}
	if n := len(c.layerStk); n > 0 {
		fr := c.layerStk[n-1]
		c.layerStk = c.layerStk[:n-1]
		c.finishLayerFrame(fr)
	}
}

// PunchHole clears dst (clipped to rounded corners radii) to transparent RGBA(0,0,0,0)
// through the current compositing target, e.g. to reveal OS vibrancy or an embedded view.
func (c *Canvas) PunchHole(dst geom.RectF, radii [4]float32) {
	if c == nil || c.enc == nil || dst.W <= 0 || dst.H <= 0 {
		return
	}
	curXF := c.enc.CurrentTransform()
	pushProjectedClippedLayer(c.enc, scene.LayerOp{Kind: scene.LayerOpPush, Blend: scene.BlendDstIn, Opacity: 1}, dst)
	if radii != ([4]float32{}) {
		pushProjectedClippedLayer(c.enc, scene.LayerOp{Kind: scene.LayerOpMaskBegin, Mask: scene.MaskInvertedAlpha, Opacity: 1}, dst)
		c.enc.FillRect(dst, radii, [4]float32{1, 1, 1, 1}, 0, scene.KindRect, scene.BucketUnified)
		c.enc.PopLayer()
		c.enc.FillRect(dst, [4]float32{}, [4]float32{1, 1, 1, 1}, 0, scene.KindRect, scene.BucketUnified)
	}
	c.enc.PopLayer()
	c.recordLayerExtra(curXF, dst)
}

// DrawShader renders a custom shader (either an AOT-compiled gpu.ShaderAsset
// or a registered gpu.MaterialHandle) into dst with optional ShaderOpts.
func (c *Canvas) DrawShader(dst geom.RectF, shader gpu.ShaderSource, opts ...ShaderOpts) {
	if c == nil || c.enc == nil || c.v == nil || shader == nil || !shader.Valid() || dst.W <= 0 || dst.H <= 0 || c.curOp <= 0 {
		return
	}
	var o ShaderOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	mat := c.v.resolveShaderSource(shader)
	if !mat.Valid() {
		return
	}
	hasDynTint := o.Tint.exprHandle() != 0
	tint := [4]float32{c.curOp, c.curOp, c.curOp, c.curOp}
	if !o.Tint.IsZero() || hasDynTint {
		tint = c.premulColor(o.Tint)
	}
	radii := o.Radii
	if o.Radius > 0 {
		radii = [4]float32{o.Radius, o.Radius, o.Radius, o.Radius}
	}
	it := c.v.emitShaderItem(c.enc, dst, mat, tint, hasDynTint, radii, 0, max(o.BackdropBlur, 0), [4]gpu.TextureHandle{o.Tex0, o.Tex1, o.Tex2, o.Tex3}, o.FilterNearest, o.Uniforms, o.UniformChannels)
	if hasDynTint && it.Gen != 0 {
		if ch, fromC, toC, mixOklab, okCh := c.v.resolveColorChannelSpace(o.Tint, &c.v.ctx); okCh {
			if c.curOp < 1 {
				fromC = scalePremulRGBA(fromC, c.curOp)
				toC = scalePremulRGBA(toC, c.curOp)
			}
			c.enc.BindChannel(rt.ChannelBind{TargetKind: rt.TargetParamColor, Channel: ch, ItemSlot: it.Slot, FromColor: fromC, ToColor: toC, MixOklab: mixOklab, Bounds: dst})
		}
	}
}
func (c *Canvas) premulColor(col Color) [4]float32 {
	p := col.Premul()
	if c.curOp < 1 {
		p[0], p[1], p[2], p[3] = p[0]*c.curOp, p[1]*c.curOp, p[2]*c.curOp, p[3]*c.curOp
	}
	return p
}
func (c *Canvas) FillRect(r geom.RectF, col Color) { c.FillRoundedRect(r, [4]float32{}, col) }
func (c *Canvas) FillRoundedRect(r geom.RectF, radii [4]float32, col Color) {
	if c == nil || c.enc == nil || r.W <= 0 || r.H <= 0 || c.curOp <= 0 {
		return
	}
	if p := c.premulColor(col); p[3] > 0 {
		c.enc.FillRect(r, radii, p, 0, scene.KindRect, scene.BucketUnified)
	}
}
func (c *Canvas) FillCircle(cx, cy, radius float32, col Color) {
	if radius <= 0 {
		return
	}
	r := geom.RectF{X: float64(cx - radius), Y: float64(cy - radius), W: float64(radius * 2), H: float64(radius * 2)}
	c.FillRoundedRect(r, [4]float32{radius, radius, radius, radius}, col)
}
func (c *Canvas) FillBrush(r geom.RectF, radii [4]float32, br Brush) {
	if c != nil && c.v != nil && c.enc != nil && r.W > 0 && r.H > 0 && br.Active() && c.curOp > 0 {
		c.v.emitBrushRectOpacity(r, radii, br, c.curOp, 0)
	}
}
func (c *Canvas) Border(r geom.RectF, radii [4]float32, width float32, col Color) {
	if c == nil || c.enc == nil || r.W <= 0 || r.H <= 0 || width <= 0 || c.curOp <= 0 {
		return
	}
	if p := c.premulColor(col); p[3] > 0 {
		c.enc.FillRectBorder(r, radii, [4]float32{}, width, p, 0, scene.KindRect, scene.BucketUnified)
	}
}

func (c *Canvas) Shadow(r geom.RectF, radii [4]float32, sh Shadow) {
	if c == nil || c.enc == nil || r.W <= 0 || r.H <= 0 || !sh.active() || c.curOp <= 0 {
		return
	}
	col := c.premulColor(sh.Color)
	if col[3] <= 0 {
		return
	}
	extra0, rFl := rt.PackRadii4(radii)
	pad := float32(math.Ceil(float64(max(sh.Spread, 0) + max(sh.Blur, 0)*2.5)))
	sx, sy := float32(r.X)+sh.OffsetX, float32(r.Y)+sh.OffsetY
	fl := rFl
	if sh.Inset {
		fl |= scene.FlagInsetShadow
	}
	c.enc.EmitItem(scene.KindShadow, 0, 0, scene.PackXFFlags(c.enc.CurrentTransform(), fl),
		[4]float32{sx, sy, float32(r.W), float32(r.H)}, col, [4]float32{sh.Blur, sh.Spread, extra0, 0}, extra0,
		[4]float32{sx - pad, sy - pad, sx + float32(r.W) + pad, sy + float32(r.H) + pad}, scene.BucketUnified)
}
func (c *Canvas) emitQuadBezierPremul(p0, p1, p2 [2]float32, width float32, premul [4]float32) {
	halfW := width * 0.5
	bounds := quadBezierLocalBounds(p0, p1, p2, halfW)
	c.enc.EmitItem(
		scene.KindBezier,
		0,
		0,
		scene.PackXFFlags(c.enc.CurrentTransform(), 0),
		[4]float32{p0[0], p0[1], p1[0], p1[1]},
		premul,
		[4]float32{p2[0], p2[1], halfW, 0},
		0,
		bounds,
		scene.BucketUnified,
	)
}

// Line draws a line segment from p0 to p1 with stroke width in DIPs.
// Axis-aligned segments emit a crisp rectangle; diagonal segments emit an
// analytic round-capped KindBezier item without pushing a transform.
func (c *Canvas) Line(p0, p1 [2]float32, width float32, col Color) {
	if c == nil || c.enc == nil || width <= 0 || c.curOp <= 0 {
		return
	}
	p := c.premulColor(col)
	dx, dy := p1[0]-p0[0], p1[1]-p0[1]
	if p[3] <= 0 || (dx == 0 && dy == 0) {
		return
	}
	halfW := float64(width) * 0.5
	if dy == 0 {
		x0, x1 := min(float64(p0[0]), float64(p1[0])), max(float64(p0[0]), float64(p1[0]))
		c.enc.FillRect(geom.RectF{X: x0, Y: float64(p0[1]) - halfW, W: x1 - x0, H: float64(width)}, [4]float32{}, p, 0, scene.KindRect, scene.BucketUnified)
		return
	}
	if dx == 0 {
		y0, y1 := min(float64(p0[1]), float64(p1[1])), max(float64(p0[1]), float64(p1[1]))
		c.enc.FillRect(geom.RectF{X: float64(p0[0]) - halfW, Y: y0, W: float64(width), H: y1 - y0}, [4]float32{}, p, 0, scene.KindRect, scene.BucketUnified)
		return
	}
	mid := [2]float32{(p0[0] + p1[0]) * 0.5, (p0[1] + p1[1]) * 0.5}
	c.emitQuadBezierPremul(p0, mid, p1, width, p)
}

// Capsule draws an analytic round-capped line segment from p0 to p1 with stroke
// width in DIPs (cap radius width/2) using a single KindBezier GPU primitive and
// zero transform pushes. When p0 == p1, Capsule renders a filled circle of diameter width.
func (c *Canvas) Capsule(p0, p1 [2]float32, width float32, col Color) {
	if c == nil || c.enc == nil || width <= 0 || c.curOp <= 0 {
		return
	}
	p := c.premulColor(col)
	if p[3] <= 0 {
		return
	}
	mid := [2]float32{(p0[0] + p1[0]) * 0.5, (p0[1] + p1[1]) * 0.5}
	c.emitQuadBezierPremul(p0, mid, p1, width, p)
}

// QuadBezier draws an analytic round-capped quadratic Bezier stroke from p0 to p2
// with control point p1 and stroke width in DIPs (cap radius width/2).
func (c *Canvas) QuadBezier(p0, p1, p2 [2]float32, width float32, col Color) {
	if c == nil || c.enc == nil || width <= 0 || c.curOp <= 0 {
		return
	}
	p := c.premulColor(col)
	if p[3] <= 0 {
		return
	}
	c.emitQuadBezierPremul(p0, p1, p2, width, p)
}

// Polyline strokes a connected sequence of line segments using analytic round-capped
// KindBezier capsules (one GPU item per non-degenerate segment, zero transform pushes).
// For translucent polylines without alpha overlap at joints, wrap in PushLayer/PopLayer
// or use StrokePath.
func (c *Canvas) Polyline(pts [][2]float32, width float32, col Color) {
	if c == nil || c.enc == nil || width <= 0 || c.curOp <= 0 || len(pts) < 2 {
		return
	}
	p := c.premulColor(col)
	if p[3] <= 0 {
		return
	}
	for i := 0; i < len(pts)-1; i++ {
		p0, p1 := pts[i], pts[i+1]
		if p0 == p1 {
			continue
		}
		mid := [2]float32{(p0[0] + p1[0]) * 0.5, (p0[1] + p1[1]) * 0.5}
		c.emitQuadBezierPremul(p0, mid, p1, width, p)
	}
}
func (c *Canvas) FillPath(p svg.Path, rule svg.FillRule, col Color) {
	if c != nil && c.curOp > 0 {
		if colPrem := c.premulColor(col); colPrem[3] > 0 {
			c.emitCurveSolid(p, rule, colPrem)
		}
	}
}
func (c *Canvas) FillPathBrush(p svg.Path, rule svg.FillRule, br Brush) {
	if c != nil && br.Active() && c.curOp > 0 {
		c.emitCurveBrush(p, rule, br)
	}
}
func (c *Canvas) StrokePath(p svg.Path, st svg.StrokeStyle, col Color) {
	if c == nil || c.curOp <= 0 || p.Empty() {
		return
	}
	if colPrem := c.premulColor(col); colPrem[3] > 0 {
		if exp := p.ExpandStroke(st); !exp.Empty() {
			c.emitCurveSolid(exp, svg.FillNonZero, colPrem)
		}
	}
}
func (c *Canvas) internCurve(p svg.Path, rule svg.FillRule) (uint16, [4]float32, scene.ItemFlags, bool) {
	if c == nil || c.v == nil || c.enc == nil || p.Empty() {
		return 0, [4]float32{}, 0, false
	}
	shapeID, bbox, ok := c.curveTable().Intern(p.Hash(), true, func(b *scene.CurveBuilder) { svgbridge.PathBuildCurve(p, b) })
	if !ok || shapeID == 0 {
		return 0, [4]float32{}, 0, false
	}
	var fl scene.ItemFlags
	if rule == svg.FillEvenOdd {
		fl = scene.FlagCurveEvenOdd
	}
	return shapeID, bbox, fl, true
}
func (c *Canvas) emitCurveSolid(p svg.Path, rule svg.FillRule, premulCol [4]float32) {
	if shapeID, bbox, fl, ok := c.internCurve(p, rule); ok {
		g4 := [4]float32{bbox[0], bbox[1], bbox[2] - bbox[0], bbox[3] - bbox[1]}
		_ = c.enc.EmitItem(scene.KindCurve, 0, 1, scene.PackXFFlags(c.enc.CurrentTransform(), fl), g4, premulCol, [4]float32{math.Float32frombits(uint32(shapeID))}, 0, bbox, scene.BucketUnified)
		c.v.svgEmitCount++
	}
}
func (c *Canvas) emitCurveBrush(p svg.Path, rule svg.FillRule, br Brush) {
	if shapeID, bbox, fl, ok := c.internCurve(p, rule); ok && c.enc != nil {
		g4 := [4]float32{bbox[0], bbox[1], bbox[2] - bbox[0], bbox[3] - bbox[1]}
		bounds := geom.RectF{X: float64(g4[0]), Y: float64(g4[1]), W: float64(g4[2]), H: float64(g4[3])}
		pushProjectedLayer(c.enc, scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 1}, bounds)
		pushProjectedLayer(c.enc, scene.LayerOp{Kind: scene.LayerOpMaskBegin, Mask: scene.MaskAlpha, Opacity: 1}, bounds)
		_ = c.enc.EmitItem(scene.KindCurve, 0, 1, scene.PackXFFlags(c.enc.CurrentTransform(), fl), g4, [4]float32{1, 1, 1, 1}, [4]float32{math.Float32frombits(uint32(shapeID))}, 0, bbox, scene.BucketUnified)
		c.v.svgEmitCount++
		c.enc.PopLayer()
		c.v.emitBrushRectOpacity(bounds, [4]float32{}, br, c.curOp, 0)
		c.enc.PopLayer()
	}
}
func (c *Canvas) DrawSVG(doc *svg.Doc, dst geom.RectF, opts ...svg.DrawOptions) {
	if c == nil || c.v == nil || c.enc == nil || doc == nil || dst.W <= 0 || dst.H <= 0 || c.curOp <= 0 {
		return
	}
	var o svg.DrawOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	if o.TextShaper == nil && c.v.textSys != nil {
		o.TextShaper = svg.NewTextSystemShaper(c.v.textSys)
	}
	c.enc.SetCurveTable(c.curveTable())
	c.v.svgEmitCount += rt.EmitSVG(c.enc, doc, dst, c.curOp, o, func(x, y float32, layout *text.Layout, col [4]float32) {
		beforeItems := c.enc.ItemCount()
		c.v.emitShapedTextLayout(layout, x, y, col, false, geom.RectF{}, false)
		if len(c.layerStk) > 0 && c.enc.ItemCount() > beforeItems && layout != nil && layout.Width > 0 && layout.Height > 0 {
			c.recordLayerExtra(c.enc.CurrentTransform(), geom.RectF{X: float64(x), Y: float64(y), W: float64(layout.Width), H: float64(layout.Height)})
		}
	})
}
func (c *Canvas) DrawText(x, y float32, layout *text.Layout, col Color) {
	if c != nil && c.v != nil && c.enc != nil && layout != nil && c.curOp > 0 {
		if p := c.premulColor(col); p[3] > 0 {
			x, y = c.v.snapTextOrigin(x, y)
			beforeItems := c.enc.ItemCount()
			c.v.emitShapedTextLayout(layout, x, y, p, false, geom.RectF{}, false)
			if len(c.layerStk) > 0 && c.enc.ItemCount() > beforeItems && layout.Width > 0 && layout.Height > 0 {
				c.recordLayerExtra(c.enc.CurrentTransform(), geom.RectF{X: float64(x), Y: float64(y), W: float64(layout.Width), H: float64(layout.Height)})
			}
		}
	}
}

// DrawTextColored renders a shaped text.Layout with per-rune foreground color spans.
func (c *Canvas) DrawTextColored(x, y float32, layout *text.Layout, defaultCol Color, spans []TextColorSpan) {
	if len(spans) == 0 {
		c.DrawText(x, y, layout, defaultCol)
		return
	}
	if c == nil || c.v == nil || c.enc == nil || c.v.textSys == nil || layout == nil || len(layout.Lines) == 0 || c.curOp <= 0 {
		return
	}
	beforeItems := c.enc.ItemCount()
	_, rasterScale, vectorMode := c.v.resolveGlyphRenderMode(layout.Params.Style.Size, false)
	if !vectorMode {
		x, y = c.v.snapTextOrigin(x, y)
	}
	subpixel := c.v.canUseSubpixelText(vectorMode)
	buf := c.v.glyphInputScratch[:0]
	c.v.glyphCurveCmds = c.v.glyphCurveCmds[:0]
	hasRun := false
	var runCol [4]float32
	var runShade uint8

	disjointSorted := spans[0].Start < spans[0].End
	for i := 1; disjointSorted && i < len(spans); i++ {
		if spans[i].Start < spans[i-1].End || spans[i].Start >= spans[i].End {
			disjointSorted = false
		}
	}

	flushRun := func() {
		if len(buf) > 0 {
			c.enc.EmitGlyphRun(buf, x, y, runCol, 0, scene.BucketUnified)
			buf = buf[:0]
		}
		c.v.flushGlyphCurveCmdsAt(x, y, runCol)
	}

	textbridge.Lock(c.v.textSys)
	for li := range layout.Lines {
		line := &layout.Lines[li]
		for gi := range line.Glyphs {
			g := line.Glyphs[gi]
			if g.Object || g.Font == nil {
				continue
			}
			cl := line.GlyphCluster(g)
			var gc Color
			if disjointSorted {
				gc = colorForRuneClusterBinary(cl, defaultCol, spans)
			} else {
				gc = colorForRuneCluster(cl, defaultCol, spans)
			}
			prem := c.premulColor(gc)
			if prem[3] <= 0 {
				continue
			}
			if !hasRun {
				runCol, runShade, hasRun = prem, textShadeForColor(prem), true
			} else if prem != runCol {
				if len(buf) > 0 || len(c.v.glyphCurveCmds) > 0 {
					textbridge.Unlock(c.v.textSys)
					flushRun()
					textbridge.Lock(c.v.textSys)
				}
				runCol, runShade = prem, textShadeForColor(prem)
			}
			if vectorMode {
				if segs := c.v.cachedGlyphPath(g.Font, g.ID); len(segs) > 0 {
					c.v.appendGlyphOutlineCmds(segs, g.X, line.GlyphY(g))
					continue
				}
			}
			buf = c.v.appendGlyphLocked(buf, line, g, 0, rasterScale, runShade, subpixel, uint32(li))
		}
	}
	textbridge.Unlock(c.v.textSys)
	if len(buf) > 0 || len(c.v.glyphCurveCmds) > 0 {
		flushRun()
	}
	c.v.glyphInputScratch = buf
	if len(c.layerStk) > 0 && c.enc.ItemCount() > beforeItems && layout.Width > 0 && layout.Height > 0 {
		c.recordLayerExtra(c.enc.CurrentTransform(), geom.RectF{X: float64(x), Y: float64(y), W: float64(layout.Width), H: float64(layout.Height)})
	}
}

func colorForRuneClusterBinary(cluster int, defaultCol Color, spans []TextColorSpan) Color {
	lo, hi := 0, len(spans)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if spans[mid].End <= cluster {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo < len(spans) && cluster >= spans[lo].Start && cluster < spans[lo].End {
		return spans[lo].Color
	}
	return defaultCol
}

func colorForRuneCluster(cluster int, defaultCol Color, spans []TextColorSpan) Color {
	for i := len(spans) - 1; i >= 0; i-- {
		if cluster >= spans[i].Start && cluster < spans[i].End {
			return spans[i].Color
		}
	}
	return defaultCol
}

func (c *Canvas) drawImageItem(dst geom.RectF, id uint16, uv geom.RectF, tint Color, radius float32, flags scene.ItemFlags) {
	if c == nil || c.enc == nil || id == 0 || dst.W <= 0 || dst.H <= 0 || c.curOp <= 0 {
		return
	}
	if uv.W <= 0 || uv.H <= 0 {
		uv = geom.RectF{W: 1, H: 1}
	}
	if tint.IsZero() {
		tint = RGBA(1, 1, 1, 1)
	}
	if col := c.premulColor(tint); col[3] > 0 {
		c.enc.EmitItem(scene.KindImage, scene.ParamID(id), 0, scene.PackXFFlags(c.enc.CurrentTransform(), flags),
			[4]float32{float32(dst.X), float32(dst.Y), float32(dst.W), float32(dst.H)}, col,
			[4]float32{float32(uv.X), float32(uv.Y), float32(uv.W), float32(uv.H)}, radius,
			[4]float32{float32(dst.X), float32(dst.Y), float32(dst.X + dst.W), float32(dst.Y + dst.H)}, scene.BucketUnified)
	}
}
func (c *Canvas) DrawImage(dst geom.RectF, img gpu.ImageHandle, uv geom.RectF, tint Color, radius float32) {
	c.drawImageItem(dst, igpu.ImageID(img), uv, tint, radius, 0)
}
func (c *Canvas) DrawTexture(dst geom.RectF, tex gpu.TextureHandle, uv geom.RectF, tint Color, radius float32, filterNearest bool) {
	if !tex.Valid() {
		return
	}
	flags := scene.FlagExternalTex
	if filterNearest {
		flags |= scene.FlagFilterNearest
	}
	c.drawImageItem(dst, igpu.TextureID(tex), uv, tint, radius, flags)
}

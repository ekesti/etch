package ui

import (
	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/svg"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/sys/input"
)

type SVGOpts struct {
	Width, Height      float32
	CurrentColor, Tint Color
	StrokeWidth        float32
	Dark               bool
	Fit                svg.FitMode
	Alt, TestID        string
}

type svgNodeState struct {
	doc      *svg.Doc
	opts     SVGOpts
	drawText func(x, y float32, layout *text.Layout, col [4]float32)
}

func SVG(c *Ctx, doc *svg.Doc, opts ...SVGOpts) Node {
	var o SVGOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	var natW, natH float32
	if doc != nil {
		natW, natH = doc.Size()
	}
	w, h := o.Width, o.Height
	if w > 0 && h <= 0 {
		h = w
		if natW > 0 && natH > 0 {
			h = w * natH / natW
		}
	} else if h > 0 && w <= 0 {
		w = h
		if natW > 0 && natH > 0 {
			w = h * natW / natH
		}
	} else if w <= 0 && h <= 0 {
		w, h = natW, natH
	}
	handle := Box(c).Size(Px(max(w, 0)), Px(max(h, 0)))
	if o.Alt != "" {
		handle = handle.Access(Access{Role: input.RoleImage, Label: o.Alt, TestID: o.TestID})
	} else if o.TestID != "" {
		handle = handle.TestID(o.TestID)
	}
	if handle.id != 0 && c != nil && c.v != nil {
		if o.Tint.IsZero() && o.CurrentColor.IsZero() {
			if fg, ok := c.effectiveEnvFg(true); ok {
				handle = handle.Fg(fg)
			}
		}
		if doc != nil {
			v := c.v
			if existing := v.svgs[handle.id]; existing != nil {
				v.hdr(handle.id).SparseMask |= sparseSVG
				if existing.doc != doc || existing.opts != o {
					existing.doc = doc
					existing.opts = o
					v.markNodeDirty(handle.id, nodeDirtySubtreeEmit)
				}
			} else {
				setNodeSparse(v, handle.id, sparseSVG, &v.svgs, &svgNodeState{doc: doc, opts: o})
				v.markNodeDirty(handle.id, nodeDirtySubtreeEmit)
			}
		}
	}
	return handle
}

func resolveSVGBaseColor(sv *svgNodeState, vis *visualFacet) [4]float32 {
	if !sv.opts.Tint.IsZero() {
		return sv.opts.Tint.Premul()
	}
	if !sv.opts.CurrentColor.IsZero() {
		return sv.opts.CurrentColor.Premul()
	}
	if vis != nil && vis.HasFg {
		return vis.FgRGBA
	}
	return [4]float32{0, 0, 0, 1}
}

func (v *Root) emitSVGText(x, y float32, layout *text.Layout, col [4]float32) {
	v.emitShapedTextLayout(layout, x, y, col, false, geom.RectF{}, false)
}

func (v *Root) emitSVGNode(rect geom.RectF, sv *svgNodeState, vis *visualFacet, dynamicColor bool) (scene.ParamID, uint16) {
	if sv == nil || sv.doc == nil || v.enc == nil || rect.W <= 0 || rect.H <= 0 {
		return 0, 0
	}
	hasTint := !sv.opts.Tint.IsZero()
	var curCol [4]float32
	var hasCur bool
	if !sv.opts.CurrentColor.IsZero() {
		curCol = sv.opts.CurrentColor.Premul()
		hasCur = true
	} else if !hasTint && vis != nil && vis.HasFg {
		curCol = vis.FgRGBA
		hasCur = true
	}
	opts := svg.DrawOptions{
		CurrentColor:    curCol,
		HasCurrentColor: hasCur,
		OverrideColor:   sv.opts.Tint.Premul(),
		HasOverride:     hasTint,
		StrokeWidth:     sv.opts.StrokeWidth,
		Dark:            sv.opts.Dark,
		Fit:             sv.opts.Fit,
	}
	var drawText func(x, y float32, layout *text.Layout, col [4]float32)
	if v.textSys != nil {
		opts.TextShaper = svg.NewTextSystemShaper(v.textSys)
		if sv.drawText == nil {
			sv.drawText = v.emitSVGText
		}
		drawText = sv.drawText
	}
	v.enc.SetCurveTable(v.ensureCurveTable())
	emitted, paramStart, paramCount := rt.EmitSVGParams(v.enc, sv.doc, rect, 1, opts, drawText, dynamicColor)
	v.svgEmitCount += emitted
	return paramStart, paramCount
}

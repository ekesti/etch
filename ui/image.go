package ui

import (
	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/gpu"
	igpu "ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/sys/input"
)

type ImageFit uint8

const (
	ImageFitContain ImageFit = iota
	ImageFitCover
	ImageFitFill
	ImageFitNone
	ImageFitScaleDown
)

type ImageOpts struct {
	Fit                   ImageFit
	Tint                  Color
	Radius, Width, Height float32
	Alt                   string
}

type TextureOpts struct {
	Fit                   ImageFit
	Tint                  Color
	Radius, Width, Height float32
	FilterNearest         bool
	Alt                   string
}

type imageNodeState struct {
	img                  gpu.ImageHandle
	tex                  gpu.TextureHandle
	fit                  ImageFit
	tint                 Color
	srcW, srcH           float64
	filterNearest, isTex bool
}

func sizeBox(c *Ctx, w, h float32) Node {
	b := Box(c)
	if w > 0 {
		b = b.W(Px(w))
	}
	if h > 0 {
		b = b.H(Px(h))
	}
	return b
}

func buildMediaNode(c *Ctx, w, hSize, radius float32, alt string, st imageNodeState) Node {
	h := sizeBox(c, w, hSize)
	if radius > 0 {
		h = h.Radius(radius).Clip(ClipRounded)
	}
	if alt != "" {
		h = h.Access(Access{Role: input.RoleImage, Label: alt})
	}
	if h.id != 0 && c != nil && c.v != nil {
		v := c.v
		if existing := v.images[h.id]; existing != nil {
			v.hdr(h.id).SparseMask |= sparseImage
			if *existing != st {
				*existing = st
				v.markNodeDirty(h.id, nodeDirtySubtreeEmit)
			}
		} else {
			cp := st
			setNodeSparse(v, h.id, sparseImage, &v.images, &cp)
			v.markNodeDirty(h.id, nodeDirtySubtreeEmit)
		}
	}
	return h
}

func mediaIntrinsicSize(v *Root, isTex bool, imgID, texID uint16, fbW, fbH float32) (float64, float64) {
	w, h := float64(fbW), float64(fbH)
	if v != nil && v.surf != nil {
		res := v.surf.ResolvedResources()
		if isTex && texID != 0 && res.Textures != nil {
			if ent, ok := res.Textures.Get(texID); ok {
				return float64(ent.Desc.Width), float64(ent.Desc.Height)
			}
		} else if !isTex && imgID != 0 && res.Images != nil {
			if ent, ok := res.Images.Get(imgID, res.Images.Frame()); ok {
				return float64(ent.Width), float64(ent.Height)
			}
		}
	}
	return w, h
}

func Image(c *Ctx, img gpu.ImageHandle, opts ...ImageOpts) Node {
	var o ImageOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	var v *Root
	if c != nil {
		v = c.v
	}
	srcW, srcH := mediaIntrinsicSize(v, false, igpu.ImageID(img), 0, o.Width, o.Height)
	return buildMediaNode(c, o.Width, o.Height, o.Radius, o.Alt, imageNodeState{img: img, fit: o.Fit, tint: o.Tint, srcW: srcW, srcH: srcH})
}

func Texture(c *Ctx, tex gpu.TextureHandle, opts ...TextureOpts) Node {
	var o TextureOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	var v *Root
	if c != nil {
		v = c.v
	}
	srcW, srcH := mediaIntrinsicSize(v, true, 0, igpu.TextureID(tex), o.Width, o.Height)
	return buildMediaNode(c, o.Width, o.Height, o.Radius, o.Alt, imageNodeState{tex: tex, fit: o.Fit, tint: o.Tint, srcW: srcW, srcH: srcH, filterNearest: o.FilterNearest, isTex: true})
}

func (v *Root) emitImageNode(id NodeID, rect geom.RectF, im *imageNodeState) {
	if im == nil || rect.W <= 0 || rect.H <= 0 || (im.isTex && !im.tex.Valid()) || (!im.isTex && !im.img.Valid()) {
		return
	}
	imgID, texID := igpu.ImageID(im.img), igpu.TextureID(im.tex)
	itemID, flags, tint := imgID, scene.ItemFlags(0), [4]float32{1, 1, 1, 1}
	if im.isTex {
		itemID, flags = texID, scene.FlagExternalTex
	}
	if im.filterNearest {
		flags |= scene.FlagFilterNearest
	}
	hasDynTint := im.tint.exprHandle() != 0
	if im.tint != (Color{}) || hasDynTint {
		tint = im.tint.Premul()
	}
	var extra0 float32
	if id != 0 && v.hdr(id).ClipMode != ClipRounded {
		if r := v.vis(id).Radii; r != ([4]float32{}) {
			var rFl scene.ItemFlags
			extra0, rFl = rt.PackRadii4(r)
			flags |= rFl | v.cornerStyleFlagsFor(v.hdr(id).CornerStyle, r, false)
		}
	}
	srcW, srcH := im.srcW, im.srcH
	if srcW <= 0 || srcH <= 0 {
		srcW, srcH = mediaIntrinsicSize(v, im.isTex, imgID, texID, float32(srcW), float32(srcH))
	}
	dst, uv := computeImageFitRects(rect, srcW, srcH, im.fit)
	it := v.enc.EmitItem(scene.KindImage, scene.ParamID(itemID), 0, scene.PackXFFlags(v.enc.CurrentTransform(), flags),
		[4]float32{float32(dst.X), float32(dst.Y), float32(dst.W), float32(dst.H)}, tint,
		[4]float32{float32(uv.X), float32(uv.Y), float32(uv.W), float32(uv.H)}, extra0,
		[4]float32{float32(dst.X), float32(dst.Y), float32(dst.X + dst.W), float32(dst.Y + dst.H)}, scene.BucketUnified)
	if hasDynTint && it.Gen != 0 {
		if ch, fromC, toC, mixOklab, okCh := v.resolveColorChannelSpace(im.tint, &v.ctx); okCh {
			v.enc.BindChannel(rt.ChannelBind{TargetKind: rt.TargetParamColor, Channel: ch, ItemSlot: it.Slot, FromColor: fromC, ToColor: toC, MixOklab: mixOklab, Bounds: dst})
		}
	}
}

func computeImageFitRects(b geom.RectF, srcW, srcH float64, fit ImageFit) (dst, uv geom.RectF) {
	uv = geom.RectF{W: 1, H: 1}
	if b.W <= 0 || b.H <= 0 || srcW <= 0 || srcH <= 0 || fit == ImageFitFill {
		return b, uv
	}
	if fit == ImageFitScaleDown {
		fit = ImageFitContain
		if srcW <= b.W && srcH <= b.H {
			fit = ImageFitNone
		}
	}
	switch fit {
	case ImageFitContain:
		sc := min(b.W/srcW, b.H/srcH)
		w, h := srcW*sc, srcH*sc
		return geom.RectF{X: b.X + (b.W-w)*0.5, Y: b.Y + (b.H-h)*0.5, W: w, H: h}, uv
	case ImageFitCover:
		sc := max(b.W/srcW, b.H/srcH)
		vw, vh := b.W/(srcW*sc), b.H/(srcH*sc)
		return b, geom.RectF{X: (1 - vw) * 0.5, Y: (1 - vh) * 0.5, W: vw, H: vh}
	case ImageFitNone:
		w, h := min(srcW, b.W), min(srcH, b.H)
		if srcW > b.W {
			uv.X, uv.W = (1-b.W/srcW)*0.5, b.W/srcW
		}
		if srcH > b.H {
			uv.Y, uv.H = (1-b.H/srcH)*0.5, b.H/srcH
		}
		return geom.RectF{X: b.X + (b.W-w)*0.5, Y: b.Y + (b.H-h)*0.5, W: w, H: h}, uv
	}
	return b, uv
}

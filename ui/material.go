package ui

import (
	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/gpu"
	igpu "ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/rt"
)

// MaterialKind selects the surface material backing a node.
type MaterialKind uint8

const (
	MaterialKindNone MaterialKind = iota
	MaterialKindNativeGlass
	MaterialKindFrosted
	MaterialKindShader
)

// GlassClarity selects the visual clarity of native Liquid Glass
// (MaterialKindNativeGlass).
type GlassClarity uint8

const (
	// GlassClarityRegular is the standard frosted Liquid Glass style: legible
	// over arbitrary content such as toolbars, panels, and launchers.
	GlassClarityRegular GlassClarity = iota
	// GlassClarityClear is the clearer, lightly frosted Liquid Glass style:
	// suited for overlays over photos, video, or high-contrast content.
	GlassClarityClear
)

const (
	materialFlagClear         uint8 = 1 << 0
	materialFlagInteractive   uint8 = 1 << 1
	materialFlagFilterNearest uint8 = 1 << 2

	defaultGlassRegularBlur float32 = 20
	defaultGlassRegularSat  float32 = 1.25
	defaultGlassClearBlur   float32 = 8
	defaultGlassClearSat    float32 = 1.10
)

// Material is a pointer-free, interface-free surface material value (0 heap allocs).
type Material struct {
	Kind            MaterialKind
	flags           uint8
	assetSlot       uint16
	Tint            Color
	BlurRadius      float32
	Saturation      float32
	BackdropBlur    float32
	Shader          gpu.MaterialHandle
	Tex             [4]gpu.TextureHandle
	Uniforms        [3][4]float32
	UniformChannels [3][4]Channel
}

func MaterialNativeGlass(tint ...Color) Material {
	var t Color
	if len(tint) > 0 {
		t = tint[0]
	}
	return Material{
		Kind:       MaterialKindNativeGlass,
		Tint:       t,
		BlurRadius: defaultGlassRegularBlur,
		Saturation: defaultGlassRegularSat,
	}
}

// Clarity returns the Liquid Glass clarity configured on m (GlassClarityRegular by default).
func (m Material) Clarity() GlassClarity {
	if m.flags&materialFlagClear != 0 {
		return GlassClarityClear
	}
	return GlassClarityRegular
}

// WithClarity returns a copy of m with its Liquid Glass clarity set to c.
// When BlurRadius or Saturation are still at the previous clarity's default on
// a MaterialKindNativeGlass value, they adjust to the defaults for c.
func (m Material) WithClarity(c GlassClarity) Material {
	if c == GlassClarityClear {
		m.flags |= materialFlagClear
		if m.Kind == MaterialKindNativeGlass {
			if m.BlurRadius == defaultGlassRegularBlur {
				m.BlurRadius = defaultGlassClearBlur
			}
			if m.Saturation == defaultGlassRegularSat {
				m.Saturation = defaultGlassClearSat
			}
		}
	} else {
		m.flags &^= materialFlagClear
		if m.Kind == MaterialKindNativeGlass {
			if m.BlurRadius == defaultGlassClearBlur {
				m.BlurRadius = defaultGlassRegularBlur
			}
			if m.Saturation == defaultGlassClearSat {
				m.Saturation = defaultGlassRegularSat
			}
		}
	}
	return m
}

// Interactive reports whether m requests interactive Liquid Glass visual
// response (macOS 26+ NSGlassEffectView effectIsInteractive).
func (m Material) Interactive() bool {
	return m.flags&materialFlagInteractive != 0
}

// WithInteractive returns a copy of m with interactive Liquid Glass feedback
// enabled or disabled.
func (m Material) WithInteractive(v bool) Material {
	if v {
		m.flags |= materialFlagInteractive
	} else {
		m.flags &^= materialFlagInteractive
	}
	return m
}

// WithTint returns a copy of m with its Tint set to c.
func (m Material) WithTint(c Color) Material {
	m.Tint = c
	return m
}

// WithUniforms returns a copy of m with static shader uniforms set to u.
func (m Material) WithUniforms(u [3][4]float32) Material {
	m.Uniforms = u
	return m
}

// WithUniformChannels returns a copy of m with L1 shader uniform channels set to ch.
func (m Material) WithUniformChannels(ch [3][4]Channel) Material {
	m.UniformChannels = ch
	return m
}

// WithTextures returns a copy of m with shader textures Tex0..Tex3 set.
func (m Material) WithTextures(t0, t1, t2, t3 gpu.TextureHandle) Material {
	m.Tex = [4]gpu.TextureHandle{t0, t1, t2, t3}
	return m
}

// WithBackdropBlur returns a copy of m with shader backdrop capture blur set to radius.
func (m Material) WithBackdropBlur(radius float32) Material {
	m.BackdropBlur = max(radius, 0)
	return m
}

// FilterNearest reports whether shader texture sampling uses nearest-neighbor filtering.
func (m Material) FilterNearest() bool {
	return m.flags&materialFlagFilterNearest != 0
}

// WithFilterNearest returns a copy of m with nearest-neighbor texture sampling enabled or disabled.
func (m Material) WithFilterNearest(nearest bool) Material {
	if nearest {
		m.flags |= materialFlagFilterNearest
	} else {
		m.flags &^= materialFlagFilterNearest
	}
	return m
}

func MaterialFrosted(blur float32, tint Color) Material {
	return Material{Kind: MaterialKindFrosted, Tint: tint, BlurRadius: max(blur, 0)}
}

// MaterialShader constructs a zero-allocation shader Material supporting static
// Uniforms, L1 UniformChannels, Tex0..Tex3, BackdropBlur, FilterNearest, Tint,
// and the host node's Radius/Corners/CornerStyle.
func MaterialShader(shader gpu.ShaderSource, opts ...ShaderOpts) Material {
	var o ShaderOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	var flags uint8
	if o.FilterNearest {
		flags |= materialFlagFilterNearest
	}
	m := Material{
		Kind:            MaterialKindShader,
		flags:           flags,
		Tint:            o.Tint,
		BackdropBlur:    max(o.BackdropBlur, 0),
		Tex:             [4]gpu.TextureHandle{o.Tex0, o.Tex1, o.Tex2, o.Tex3},
		Uniforms:        o.Uniforms,
		UniformChannels: o.UniformChannels,
	}
	if shader == nil || !shader.Valid() {
		return m
	}
	switch s := shader.(type) {
	case gpu.MaterialHandle:
		m.Shader = s
	case gpu.ShaderAsset:
		m.assetSlot = internShaderAssetSlot(s)
	}
	return m
}

func (h Node) Material(m Material) Node {
	if !h.ok() {
		return h
	}
	v := h.c.v
	if m.Kind == MaterialKindNone {
		if v.hdr(h.id).SparseMask&sparseMaterial != 0 {
			delSparse(v.materials, h.id)
			v.hdr(h.id).SparseMask &^= sparseMaterial
			v.markVisualFacetDirty(h.id)
		}
		return h
	}
	if m.Kind == MaterialKindShader && !m.Shader.Valid() && m.assetSlot != 0 {
		if asset, ok := lookupShaderAssetSlot(m.assetSlot); ok {
			m.Shader = v.UseShader(asset)
		}
	}
	prev, had := v.materials[h.id]
	setNodeSparse(v, h.id, sparseMaterial, &v.materials, m)
	if !v.inScopeBuild || v.hdr(h.id).Flags&nodeFlagReusedBuild == 0 || !had || prev != m {
		v.markNodeDirty(h.id, nodeDirtySubtreeEmit)
	}
	return h
}

func (v *Root) resolveMaterialEffects(id NodeID, hdr *nodeHeader) (mat Material, hasMat bool, extraBlur float32, cf [4]float32, hasCF bool, tint [4]float32, hasTint bool) {
	if hdr.SparseMask&sparseMaterial == 0 {
		return
	}
	m, ok := v.materials[id]
	if !ok || m.Kind == MaterialKindNone {
		return
	}
	mat, hasMat = m, true
	switch m.Kind {
	case MaterialKindFrosted:
		extraBlur = max(m.BlurRadius, 0)
		if m.Saturation > 0 && m.Saturation != 1 {
			cf, hasCF = [4]float32{m.Saturation, 1 - m.Saturation, 0, 1}, true
		}
		if !m.Tint.IsZero() {
			tint, hasTint = m.Tint.Premul(), true
		}
	case MaterialKindNativeGlass:
		if v.surf != nil && v.surf.Env().ShowsMaterial {
			if !m.Tint.IsZero() {
				tint, hasTint = m.Tint.Premul(), true
			}
			return
		}
		clearGlass := m.Clarity() == GlassClarityClear
		defBlur, defSat := defaultGlassRegularBlur, defaultGlassRegularSat
		if clearGlass {
			defBlur, defSat = defaultGlassClearBlur, defaultGlassClearSat
		}
		if extraBlur = max(m.BlurRadius, 0); extraBlur <= 0 {
			extraBlur = defBlur
		}
		sat := m.Saturation
		if sat <= 0 {
			sat = defSat
		}
		if sat != 1 {
			cf, hasCF = [4]float32{sat, 1 - sat, 0, 1}, true
		}
		if !m.Tint.IsZero() {
			tint, hasTint = m.Tint.Premul(), true
		} else if v.surf != nil && v.surf.Env().Dark {
			if clearGlass {
				tint, hasTint = RGBA(0.12, 0.14, 0.18, 0.22).Premul(), true
			} else {
				tint, hasTint = RGBA(0.12, 0.14, 0.18, 0.55).Premul(), true
			}
		} else {
			if clearGlass {
				tint, hasTint = RGBA(0.96, 0.97, 0.99, 0.25).Premul(), true
			} else {
				tint, hasTint = RGBA(0.96, 0.97, 0.99, 0.65).Premul(), true
			}
		}
	}
	return
}

func (v *Root) emitMaterialGlassLayer(id NodeID, vis *visualFacet, rect geom.RectF, m Material, zOrder int32, opacity float32, hasClip bool, clip geom.RectF) (uint32, bool) {
	if m.Kind != MaterialKindNativeGlass || rect.W <= 0 || rect.H <= 0 {
		return 0, false
	}
	matID := scene.CompositorMaterialGlassRegular
	if m.Clarity() == GlassClarityClear {
		matID = scene.CompositorMaterialGlassClear
	}
	var flags scene.CompositorLayerFlags
	if m.Interactive() {
		flags |= scene.CompositorFlagGlassInteractive
	}
	radius := max(max(vis.Radii[0], vis.Radii[1]), max(vis.Radii[2], vis.Radii[3]))
	if radius > 0 {
		flags |= scene.CompositorFlagRounded
	}
	var clipRect geom.RectF
	if hasClip {
		flags |= scene.CompositorFlagClipped
		clipRect = clip
	}
	idx := v.enc.AddCompositorLayer(scene.CompositorLayer{
		ID:         uint32(id),
		Kind:       scene.CompositorVibrancy,
		Flags:      flags,
		ZOrder:     zOrder,
		Opacity:    opacity,
		ClipRadius: radius,
		Material:   matID,
		Rect:       rect,
		Clip:       clipRect,
	})
	return idx, true
}

func (v *Root) emitShaderItem(
	enc *rt.Encoder,
	rect geom.RectF,
	shader gpu.MaterialHandle,
	tint [4]float32,
	allowZeroTint bool,
	radii [4]float32,
	cornerFlags scene.ItemFlags,
	backdropBlur float32,
	tex [4]gpu.TextureHandle,
	filterNearest bool,
	uniforms [3][4]float32,
	uniformChannels [3][4]Channel,
) rt.ItemHandle {
	if enc == nil || !shader.Valid() || rect.W <= 0 || rect.H <= 0 || (!allowZeroTint && tint[3] <= 0) {
		return rt.ItemHandle{}
	}
	var resolved [12]rt.ChannelID
	var bank *rt.ChannelBank
	if v != nil && v.surf != nil {
		bank = v.surf.ChannelBank()
	}
	for r := range 3 {
		for k := range 4 {
			ch := uniformChannels[r][k]
			if ch == (Channel{}) {
				continue
			}
			if v != nil && v.surf != nil {
				if id, liveVal, ok := v.resolveLiveChannel(ch, &v.ctx); ok && id.Valid() {
					resolved[r*4+k] = id
					uniforms[r][k] = liveVal
					continue
				}
			}
			uniforms[r][k] = ch.val
		}
	}
	_ = bank
	pid := enc.AllocParam(scene.ParamEntry{Color: uniforms[1], Scalars: uniforms[2]})
	matID := igpu.MaterialID(shader)
	t0, t1, t2, t3 := igpu.TextureID(tex[0]), igpu.TextureID(tex[1]), igpu.TextureID(tex[2]), igpu.TextureID(tex[3])
	var bindID uint16
	if t0 != 0 || t1 != 0 || t2 != 0 || t3 != 0 || backdropBlur > 0 {
		var cbFlags uint32
		if backdropBlur > 0 {
			cbFlags |= scene.CustomBindBackdrop
		}
		bindID = enc.AllocCustomBinding(scene.CustomTexBinding{
			Tex:          [4]uint16{t0, t1, t2, t3},
			MatID:        matID,
			BackdropBlur: backdropBlur,
			Flags:        cbFlags,
		})
	}
	extra0, flags := rt.PackRadii4(radii)
	flags |= cornerFlags
	if filterNearest {
		flags |= scene.FlagFilterNearest
	}
	parXF := enc.CurrentTransform()
	itemH := enc.EmitItem(scene.KindCustom, pid, 0, scene.PackXFFlags(parXF, flags),
		[4]float32{float32(rect.X), float32(rect.Y), float32(rect.W), float32(rect.H)}, tint, uniforms[0], extra0,
		[4]float32{float32(rect.X), float32(rect.Y), float32(rect.X + rect.W), float32(rect.Y + rect.H)},
		scene.PackCustomRef(matID, bindID))
	if itemH.Gen != 0 {
		for slot := range 12 {
			chID := resolved[slot]
			if !chID.Valid() {
				continue
			}
			cb := rt.ChannelBind{
				TargetKind:  rt.TargetShaderUniform,
				Channel:     chID,
				UniformSlot: uint8(slot),
				ParentXF:    parXF,
				Bounds:      rect,
			}
			if slot < 4 {
				cb.ItemSlot = itemH.Slot
			} else if pid != 0 {
				cb.TargetSlot = uint32(pid)
			} else {
				continue
			}
			enc.BindChannel(cb)
		}
	}
	return itemH
}

func (v *Root) emitMaterialShader(id NodeID, hdr *nodeHeader, vis *visualFacet, rect geom.RectF, m Material, devOn bool) {
	if m.Kind != MaterialKindShader || rect.W <= 0 || rect.H <= 0 {
		return
	}
	shader := m.Shader
	if !shader.Valid() && m.assetSlot != 0 {
		if asset, ok := lookupShaderAssetSlot(m.assetSlot); ok {
			shader = v.UseShader(asset)
		}
	}
	if !shader.Valid() {
		return
	}
	hasDynTint := m.Tint.exprHandle() != 0
	tint := [4]float32{1, 1, 1, 1}
	if !m.Tint.IsZero() || hasDynTint {
		tint = m.Tint.Premul()
	}
	cornerFlags := v.cornerStyleFlagsFor(hdr.CornerStyle, vis.Radii, false)
	it := v.emitShaderItem(v.enc, rect, shader, tint, hasDynTint, vis.Radii, cornerFlags, m.BackdropBlur, m.Tex, m.FilterNearest(), m.Uniforms, m.UniformChannels)
	if it.Gen != 0 {
		if hasDynTint {
			if ch, fromC, toC, mixOklab, okCh := v.resolveColorChannelSpace(m.Tint, &v.ctx); okCh {
				v.enc.BindChannel(rt.ChannelBind{TargetKind: rt.TargetParamColor, Channel: ch, ItemSlot: it.Slot, FromColor: fromC, ToColor: toC, MixOklab: mixOklab, Bounds: rect})
			}
		}
		if devOn {
			v.enc.TagDevItem(it.Slot, uint64(id))
		}
	}
}

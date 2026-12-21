package ui

import (
	"unsafe"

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
	materialFlagClear       uint8 = 1 << 0
	materialFlagInteractive uint8 = 1 << 1

	defaultGlassRegularBlur float32 = 20
	defaultGlassRegularSat  float32 = 1.25
	defaultGlassClearBlur   float32 = 8
	defaultGlassClearSat    float32 = 1.10
)

// Material is a pointer-free, interface-free surface material value (88 B aligned, 0 allocs).
type Material struct {
	Kind       MaterialKind
	flags      uint8
	assetSlot  uint16
	Tint       Color
	BlurRadius float32
	Saturation float32
	Shader     gpu.MaterialHandle
	Uniforms   [3][4]float32
}

var _ = [1]struct{}{}[unsafe.Sizeof(Material{})-88]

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
func MaterialFrosted(blur float32, tint Color) Material {
	return Material{Kind: MaterialKindFrosted, Tint: tint, BlurRadius: max(blur, 0)}
}
func MaterialShader(shader gpu.ShaderSource, uniforms ...[3][4]float32) Material {
	var u [3][4]float32
	if len(uniforms) > 0 {
		u = uniforms[0]
	}
	m := Material{Kind: MaterialKindShader, Uniforms: u}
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
	setNodeSparse(v, h.id, sparseMaterial, &v.materials, m)
	v.markVisualFacetDirty(h.id)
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

func (v *Root) emitMaterialGlassLayer(id NodeID, vis *visualFacet, rect geom.RectF, m Material, zOrder int32, opacity float32, hasClip bool, clip geom.RectF) {
	if m.Kind != MaterialKindNativeGlass || rect.W <= 0 || rect.H <= 0 {
		return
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
	v.enc.AddCompositorLayer(scene.CompositorLayer{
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
	tint := [4]float32{1, 1, 1, 1}
	if !m.Tint.IsZero() {
		if tint = m.Tint.Premul(); tint[3] <= 0 {
			return
		}
	}
	matID := igpu.MaterialID(shader)
	pid := v.enc.AllocParam(scene.ParamEntry{Color: m.Uniforms[1], Scalars: m.Uniforms[2]})
	var bindID uint16
	if m.BlurRadius > 0 {
		bindID = v.enc.AllocCustomBinding(scene.CustomTexBinding{MatID: matID, BackdropBlur: m.BlurRadius, Flags: scene.CustomBindBackdrop})
	}
	extra0, flags := rt.PackRadii4(vis.Radii)
	it := v.enc.EmitItem(scene.KindCustom, pid, 0, scene.PackXFFlags(v.enc.CurrentTransform(), flags|v.cornerStyleFlagsFor(hdr.CornerStyle, vis.Radii, false)),
		[4]float32{float32(rect.X), float32(rect.Y), float32(rect.W), float32(rect.H)}, tint, m.Uniforms[0], extra0,
		[4]float32{float32(rect.X), float32(rect.Y), float32(rect.X + rect.W), float32(rect.Y + rect.H)}, scene.PackCustomRef(matID, bindID))
	if devOn && it.Gen != 0 {
		v.enc.TagDevItem(it.Slot, uint64(id))
	}
}

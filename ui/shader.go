package ui

import (
	"ekesti.dev/etch/gfx/gpu"
	"ekesti.dev/etch/sys/input"
)

type ShaderOpts struct {
	Width, Height, Radius, BackdropBlur float32
	Radii                               [4]float32
	Tint                                Color
	Uniforms                            [3][4]float32
	UniformChannels                     [3][4]Channel
	Tex0, Tex1, Tex2, Tex3              gpu.TextureHandle
	FilterNearest                       bool
	Alt                                 string
}

// Shader creates a box backed by MaterialShader with zero per-build closure
// allocations. Chaining Node.Radius, Node.Corners, or Node.CornerStyle works
// identically to Box(c).Material(MaterialShader(...)).
func Shader(c *Ctx, shader gpu.ShaderSource, opts ...ShaderOpts) Node {
	var o ShaderOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	h := sizeBox(c, o.Width, o.Height)
	if o.Radius > 0 {
		h = h.Radius(o.Radius)
	} else if o.Radii != ([4]float32{}) {
		h = h.Corners(o.Radii[0], o.Radii[1], o.Radii[2], o.Radii[3])
	}
	if o.Alt != "" {
		h = h.Access(Access{Role: input.RoleImage, Label: o.Alt})
	}
	if shader != nil && shader.Valid() {
		h = h.Material(MaterialShader(shader, o))
	}
	return h
}

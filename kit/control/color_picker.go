package control

import (
	"fmt"
	"math"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// ColorPickerOpts configures a headless HSV/Alpha ColorPicker.
type ColorPickerOpts struct {
	ShowAlpha bool
	Disabled  bool
	Label     string
	TestID    string
	OnChange  func(ui.Color)
}

// ColorPickerParts exposes the pre-wired Root, lazy slot builders, and HSVA
// state for a ColorPicker. SVPlane, HueBar, and AlphaBar create their nodes
// where they are called (idempotent within a build), so the caller owns
// nesting and child order. AlphaBar returns a zero Handle unless
// ColorPickerOpts.ShowAlpha is set.
type ColorPickerParts struct {
	Root     ui.Node
	SVPlane  func() ui.Node
	HueBar   func() ui.Node
	AlphaBar func() ui.Node
	Color    ui.Color
	Hex      string
	Hue      float32
	Sat      float32
	Val      float32
	Alpha    float32
}

type colorPickerMem struct {
	svRef    ui.Ref
	hueRef   ui.Ref
	alphaRef ui.Ref

	h, s, v, a float32
	lastExt    ui.Color
	rev        ui.State[uint64]
	colorState *ui.State[ui.Color]
	opts       ColorPickerOpts
}

// ColorPicker binds an interactive HSV/Alpha color picker to color inside an
// isolated ui.Scope and returns the root ui.Handle. SVPlane, HueBar, and
// optional AlphaBar are pre-wired with immediate-response ui.Handle.OnPan
// (Slop: -1) and ui.Canvas.FillBrush gradients, while keeping Hue/Sat stable
// when Value or Alpha reaches 0. With a nil render, all enabled slots are
// built in order.
func ColorPicker(
	c *ui.Ctx,
	color *ui.State[ui.Color],
	render func(c *ui.Ctx, parts ColorPickerParts),
	opts ...ColorPickerOpts,
) ui.Node {
	var o ColorPickerOpts
	if len(opts) > 0 {
		o = opts[0]
	}

	var root ui.Node
	ui.Scope(c, func(c *ui.Ctx) {
		var ext ui.Color
		hasExt := color != nil
		if hasExt {
			ext = color.Get(c)
		} else {
			ext = ui.RGBA(1, 0, 0, 1)
		}

		mem := ui.Use(c, func(m *colorPickerMem) {
			h, s, v := RGBToHSV(ext)
			_, _, _, ea := ext.RGBA()
			m.h = h
			m.s = s
			m.v = v
			m.a = clamp01f32(ea)
			m.lastExt = ext
		})
		_ = mem.rev.Get(c)
		mem.colorState = color
		mem.opts = o

		if hasExt && !sameColorRGBA(ext, mem.lastExt) {
			nh, ns, nv := RGBToHSV(ext)
			_, _, _, ea := ext.RGBA()
			na := clamp01f32(ea)
			if na > 0 {
				if nv > 0 {
					if ns > 0 {
						mem.h = nh
					}
					mem.s = ns
				}
				mem.v = nv
			}
			mem.a = na
			mem.lastExt = ext
		}

		curH, curS, curV, curA := mem.h, mem.s, mem.v, mem.a
		curColor := HSVToRGB(curH, curS, curV, curA)
		curHex := FormatHexRGBA(curColor)

		commitHSVA := func(nh, ns, nv, na float32) {
			if mem.opts.Disabled {
				return
			}
			nh = clampHueDeg(nh)
			ns = clamp01f32(ns)
			nv = clamp01f32(nv)
			na = clamp01f32(na)
			if nh == mem.h && ns == mem.s && nv == mem.v && na == mem.a {
				return
			}
			mem.h, mem.s, mem.v, mem.a = nh, ns, nv, na
			nextColor := HSVToRGB(nh, ns, nv, na)
			mem.lastExt = nextColor
			mem.rev.Set(mem.rev.Peek() + 1)
			if mem.colorState != nil {
				mem.colorState.Set(nextColor)
			}
			if mem.opts.OnChange != nil {
				mem.opts.OnChange(nextColor)
			}
		}

		applySVPoint := func(wx, wy float32) {
			b, ok := mem.svRef.Bounds()
			if !ok || b.W <= 0 || b.H <= 0 {
				return
			}
			u, v := planeCoordsFromPoint(b, wx, wy)
			commitHSVA(mem.h, u, 1-v, mem.a)
		}

		applyHuePoint := func(wx float32) {
			b, ok := mem.hueRef.Bounds()
			if !ok || b.W <= 0 || b.H <= 0 {
				return
			}
			u := barFractionFromPoint(b, wx)
			commitHSVA(u*360, mem.s, mem.v, mem.a)
		}

		applyAlphaPoint := func(wx float32) {
			b, ok := mem.alphaRef.Bounds()
			if !ok || b.W <= 0 || b.H <= 0 {
				return
			}
			u := barFractionFromPoint(b, wx)
			commitHSVA(mem.h, mem.s, mem.v, u)
		}

		var rootStates input.AccessStates
		if o.Disabled {
			rootStates |= input.AccessDisabled
		}
		rootLabel := o.Label
		if rootLabel == "" {
			rootLabel = "Color picker"
		}

		parts := ColorPickerParts{
			Root:  ui.Col(c),
			Color: curColor,
			Hex:   curHex,
			Hue:   curH,
			Sat:   curS,
			Val:   curV,
			Alpha: curA,
		}

		svAccessStates := sliderAccessStates(o.Disabled, false)
		buildSV := func() ui.Node {
			return ui.Box(c).
				Ref(&mem.svRef).
				Focusable().
				Disabled(o.Disabled).
				Access(ui.Access{
					Role:   input.RoleGroup,
					Label:  rootLabel + " saturation and brightness",
					Value:  curHex,
					States: svAccessStates,
				}).
				OnPan(ui.PanOpts{
					Slop:       -1,
					Disabled:   o.Disabled,
					Cursor:     input.CursorCrosshair,
					DragCursor: input.CursorCrosshair,
					OnPan: func(ev *ui.PanEvent) {
						if ev != nil && ev.Phase != ui.PanCancel {
							applySVPoint(ev.WindowX, ev.WindowY)
						}
					},
					OnClick: func(ev *ui.InputEvent) {
						if ev != nil {
							applySVPoint(ev.WindowX, ev.WindowY)
						}
					},
				}).
				OnKeyDown(func(ev *ui.InputEvent) {
					if mem.opts.Disabled || ev == nil || ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) != 0 {
						return
					}
					step := float32(0.05)
					if ev.Mods&input.ModShift != 0 {
						step = 0.01
					}
					switch ev.Key {
					case input.KeyLeft:
						commitHSVA(mem.h, mem.s-step, mem.v, mem.a)
						ev.StopPropagation()
					case input.KeyRight:
						commitHSVA(mem.h, mem.s+step, mem.v, mem.a)
						ev.StopPropagation()
					case input.KeyUp:
						commitHSVA(mem.h, mem.s, mem.v+step, mem.a)
						ev.StopPropagation()
					case input.KeyDown:
						commitHSVA(mem.h, mem.s, mem.v-step, mem.a)
						ev.StopPropagation()
					}
				}).
				Draw(func(cv *ui.Canvas, bounds geom.RectF) {
					drawSVPlane(cv, bounds, curH, curS, curV)
				})
		}
		buildHue := func() ui.Node {
			return ui.Box(c).
				Ref(&mem.hueRef).
				Focusable().
				Disabled(o.Disabled).
				Access(ui.Access{
					Role:    input.RoleSlider,
					Label:   rootLabel + " hue",
					Value:   fmt.Sprintf("%.0f deg", curH),
					States:  sliderAccessStates(o.Disabled, false) | input.AccessHorizontal,
					Actions: sliderAccessActions(o.Disabled),
					Min:     0,
					Max:     360,
					Now:     float64(curH),
					Step:    1,
					OnAction: func(kind input.AccessActionKind, ev input.AccessActionEvent) bool {
						return handleBarAccessAction(kind, ev, o.Disabled, 0, 360, 5, mem.h, func(next float32) {
							commitHSVA(next, mem.s, mem.v, mem.a)
						})
					},
				}).
				OnPan(ui.PanOpts{
					Slop:       -1,
					Disabled:   o.Disabled,
					Cursor:     input.CursorPointer,
					DragCursor: input.CursorPointer,
					OnPan: func(ev *ui.PanEvent) {
						if ev != nil && ev.Phase != ui.PanCancel {
							applyHuePoint(ev.WindowX)
						}
					},
					OnClick: func(ev *ui.InputEvent) {
						if ev != nil {
							applyHuePoint(ev.WindowX)
						}
					},
				}).
				OnKeyDown(func(ev *ui.InputEvent) {
					if mem.opts.Disabled || ev == nil || ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) != 0 {
						return
					}
					step := float32(5)
					if ev.Mods&input.ModShift != 0 {
						step = 1
					}
					switch ev.Key {
					case input.KeyLeft, input.KeyDown:
						commitHSVA(mem.h-step, mem.s, mem.v, mem.a)
						ev.StopPropagation()
					case input.KeyRight, input.KeyUp:
						commitHSVA(mem.h+step, mem.s, mem.v, mem.a)
						ev.StopPropagation()
					case input.KeyHome:
						commitHSVA(0, mem.s, mem.v, mem.a)
						ev.StopPropagation()
					case input.KeyEnd:
						commitHSVA(360, mem.s, mem.v, mem.a)
						ev.StopPropagation()
					}
				}).
				Draw(func(cv *ui.Canvas, bounds geom.RectF) {
					drawHueBar(cv, bounds, curH)
				})
		}
		buildAlpha := func() ui.Node {
			return ui.Box(c).
				Ref(&mem.alphaRef).
				Focusable().
				Disabled(o.Disabled).
				Access(ui.Access{
					Role:    input.RoleSlider,
					Label:   rootLabel + " alpha",
					Value:   fmt.Sprintf("%.0f%%", curA*100),
					States:  sliderAccessStates(o.Disabled, false) | input.AccessHorizontal,
					Actions: sliderAccessActions(o.Disabled),
					Min:     0,
					Max:     100,
					Now:     float64(curA * 100),
					Step:    1,
					OnAction: func(kind input.AccessActionKind, ev input.AccessActionEvent) bool {
						return handleBarAccessAction(kind, ev, o.Disabled, 0, 100, 5, mem.a*100, func(next float32) {
							commitHSVA(mem.h, mem.s, mem.v, next/100)
						})
					},
				}).
				OnPan(ui.PanOpts{
					Slop:       -1,
					Disabled:   o.Disabled,
					Cursor:     input.CursorPointer,
					DragCursor: input.CursorPointer,
					OnPan: func(ev *ui.PanEvent) {
						if ev != nil && ev.Phase != ui.PanCancel {
							applyAlphaPoint(ev.WindowX)
						}
					},
					OnClick: func(ev *ui.InputEvent) {
						if ev != nil {
							applyAlphaPoint(ev.WindowX)
						}
					},
				}).
				OnKeyDown(func(ev *ui.InputEvent) {
					if mem.opts.Disabled || ev == nil || ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) != 0 {
						return
					}
					step := float32(0.05)
					if ev.Mods&input.ModShift != 0 {
						step = 0.01
					}
					switch ev.Key {
					case input.KeyLeft, input.KeyDown:
						commitHSVA(mem.h, mem.s, mem.v, mem.a-step)
						ev.StopPropagation()
					case input.KeyRight, input.KeyUp:
						commitHSVA(mem.h, mem.s, mem.v, mem.a+step)
						ev.StopPropagation()
					case input.KeyHome:
						commitHSVA(mem.h, mem.s, mem.v, 0)
						ev.StopPropagation()
					case input.KeyEnd:
						commitHSVA(mem.h, mem.s, mem.v, 1)
						ev.StopPropagation()
					}
				}).
				Draw(func(cv *ui.Canvas, bounds geom.RectF) {
					drawAlphaBar(cv, bounds, curH, curS, curV, curA)
				})

		}

		if o.Disabled {
			parts.Root = parts.Root.Disabled(true)
		}
		parts.Root.
			Access(ui.Access{
				Role:   input.RoleGroup,
				Label:  rootLabel,
				Value:  curHex,
				TestID: o.TestID,
				States: rootStates,
			}).
			// The caller's render callback runs inside Root's body, so slot builders
			// create their nodes where the caller invokes them and a caller's
			// parts.Root.Body(...) composes instead of replacing them.
			Body(func() {
				var sv, hue, alpha ui.Node
				var svBuilt, hueBuilt, alphaBuilt, sealed bool
				parts.SVPlane = func() ui.Node {
					if svBuilt || sealed {
						return sv
					}
					svBuilt = true
					sv = buildSV()
					return sv
				}
				parts.HueBar = func() ui.Node {
					if hueBuilt || sealed {
						return hue
					}
					hueBuilt = true
					hue = buildHue()
					return hue
				}
				parts.AlphaBar = func() ui.Node {
					if alphaBuilt || sealed || !o.ShowAlpha {
						return alpha
					}
					alphaBuilt = true
					alpha = buildAlpha()
					return alpha
				}
				if render != nil {
					render(c, parts)
				} else {
					parts.SVPlane()
					parts.HueBar()
					parts.AlphaBar()
				}
				sealed = true
			})
		root = parts.Root
	})
	return root
}

func colorToStraightRGBA(c ui.Color) (r, g, b, a float32) {
	sr, sg, sb, sa := c.RGBA()
	a = clamp01f32(sa)
	if a <= 0 {
		return 0, 0, 0, 0
	}
	return clamp01f32(sr), clamp01f32(sg), clamp01f32(sb), a
}

// RGBToHSV converts a ui.Color (premultiplied RGBA) into HSV where h is in
// [0, 360), s is in [0, 1], and v is in [0, 1].
func RGBToHSV(c ui.Color) (h, s, v float32) {
	r, g, b, _ := colorToStraightRGBA(c)
	maxC := max(r, max(g, b))
	minC := min(r, min(g, b))
	delta := maxC - minC
	v = maxC
	if maxC > 0 {
		s = delta / maxC
	}
	if delta <= 0 {
		return 0, s, v
	}
	switch maxC {
	case r:
		h = 60 * ((g - b) / delta)
		if g < b {
			h += 360
		}
	case g:
		h = 60 * (((b - r) / delta) + 2)
	default:
		h = 60 * (((r - g) / delta) + 4)
	}
	if h >= 360 {
		h -= 360
	}
	if h < 0 {
		h += 360
	}
	return h, s, v
}

// HSVToRGB converts HSVA (h in degrees, s/v/a clamped to [0, 1]) into a
// premultiplied ui.Color.
func HSVToRGB(h, s, v, a float32) ui.Color {
	s = clamp01f32(s)
	v = clamp01f32(v)
	a = clamp01f32(a)
	if math.IsNaN(float64(h)) || math.IsInf(float64(h), 0) {
		h = 0
	}
	h = float32(math.Mod(float64(h), 360))
	if h < 0 {
		h += 360
	}
	c := v * s
	sector := h / 60
	x := c * (1 - float32(math.Abs(math.Mod(float64(sector), 2)-1)))
	m := v - c
	var r1, g1, b1 float32
	switch {
	case sector < 1:
		r1, g1, b1 = c, x, 0
	case sector < 2:
		r1, g1, b1 = x, c, 0
	case sector < 3:
		r1, g1, b1 = 0, c, x
	case sector < 4:
		r1, g1, b1 = 0, x, c
	case sector < 5:
		r1, g1, b1 = x, 0, c
	default:
		r1, g1, b1 = c, 0, x
	}
	return ui.RGBA(r1+m, g1+m, b1+m, a)
}

// FormatHexRGBA formats c as an uppercase #RRGGBBAA string using straight-alpha 8-bit channels.
func FormatHexRGBA(c ui.Color) string {
	sr, sg, sb, sa := colorToStraightRGBA(c)
	r := uint8(math.Round(float64(sr * 255)))
	g := uint8(math.Round(float64(sg * 255)))
	b := uint8(math.Round(float64(sb * 255)))
	a := uint8(math.Round(float64(sa * 255)))
	return fmt.Sprintf("#%02X%02X%02X%02X", r, g, b, a)
}

func drawSVPlane(cv *ui.Canvas, bounds geom.RectF, hue, sat, val float32) {
	if cv == nil || bounds.W <= 0 || bounds.H <= 0 {
		return
	}
	// Render SV plane via 3 GPU-native primitives (pure-hue base + horizontal white + vertical black gradient).
	cv.FillRect(bounds, HSVToRGB(hue, 1, 1, 1))
	cv.FillBrush(bounds, [4]float32{}, ui.LinearGradientPoints(0, 0, 1, 0,
		ui.ColorStop(0, ui.RGBA(1, 1, 1, 1)),
		ui.ColorStop(1, ui.RGBA(1, 1, 1, 0)),
	))
	cv.FillBrush(bounds, [4]float32{}, ui.LinearGradientPoints(0, 0, 0, 1,
		ui.ColorStop(0, ui.RGBA(0, 0, 0, 0)),
		ui.ColorStop(1, ui.RGBA(0, 0, 0, 1)),
	))

	cv.PushClip(bounds)
	cx := float32(bounds.X) + clamp01f32(sat)*float32(bounds.W)
	cy := float32(bounds.Y) + (1-clamp01f32(val))*float32(bounds.H)
	cv.FillCircle(cx, cy, 7, ui.RGBA(0, 0, 0, 0.72))
	cv.FillCircle(cx, cy, 5.5, ui.RGBA(1, 1, 1, 1))
	cv.FillCircle(cx, cy, 3.5, HSVToRGB(hue, sat, val, 1))
	cv.PopClip()
}

func drawHueBar(cv *ui.Canvas, bounds geom.RectF, hue float32) {
	if cv == nil || bounds.W <= 0 || bounds.H <= 0 {
		return
	}
	// Single 7-stop horizontal rainbow gradient primitive.
	cv.FillBrush(bounds, [4]float32{}, ui.LinearGradientPoints(0, 0, 1, 0,
		ui.ColorStop(0.0/6.0, ui.RGBA(1, 0, 0, 1)),
		ui.ColorStop(1.0/6.0, ui.RGBA(1, 1, 0, 1)),
		ui.ColorStop(2.0/6.0, ui.RGBA(0, 1, 0, 1)),
		ui.ColorStop(3.0/6.0, ui.RGBA(0, 1, 1, 1)),
		ui.ColorStop(4.0/6.0, ui.RGBA(0, 0, 1, 1)),
		ui.ColorStop(5.0/6.0, ui.RGBA(1, 0, 1, 1)),
		ui.ColorStop(6.0/6.0, ui.RGBA(1, 0, 0, 1)),
	))

	cv.PushClip(bounds)
	cx := float32(bounds.X) + (clampHueDeg(hue)/360)*float32(bounds.W)
	cy := float32(bounds.Y) + float32(bounds.H)*0.5
	r := min(float32(bounds.H)*0.45, 7)
	if r < 3 {
		r = 3
	}
	cv.FillCircle(cx, cy, r+1.5, ui.RGBA(0, 0, 0, 0.72))
	cv.FillCircle(cx, cy, r, ui.RGBA(1, 1, 1, 1))
	cv.FillCircle(cx, cy, max(r-2, 1.5), HSVToRGB(hue, 1, 1, 1))
	cv.PopClip()
}

func drawAlphaBar(cv *ui.Canvas, bounds geom.RectF, hue, sat, val, alpha float32) {
	if cv == nil || bounds.W <= 0 || bounds.H <= 0 {
		return
	}
	cv.PushClip(bounds)
	cell := max(float32(bounds.H)*0.5, 4)
	cols := int(math.Ceil(bounds.W / float64(cell)))
	rows := int(math.Ceil(bounds.H / float64(cell)))
	light := ui.Hex(0xD4D4D8)
	dark := ui.Hex(0x8A8A94)
	for r := range rows {
		for c := range cols {
			col := light
			if (r+c)&1 != 0 {
				col = dark
			}
			cv.FillRect(geom.RectF{
				X: bounds.X + float64(c)*float64(cell),
				Y: bounds.Y + float64(r)*float64(cell),
				W: float64(cell),
				H: float64(cell),
			}, col)
		}
	}

	base := HSVToRGB(hue, sat, val, 1)
	cv.FillBrush(bounds, [4]float32{}, ui.LinearGradientPoints(0, 0, 1, 0,
		ui.ColorStop(0, base.WithAlpha(0)),
		ui.ColorStop(1, base.WithAlpha(1)),
	))

	cx := float32(bounds.X) + clamp01f32(alpha)*float32(bounds.W)
	cy := float32(bounds.Y) + float32(bounds.H)*0.5
	r := min(float32(bounds.H)*0.45, 7)
	if r < 3 {
		r = 3
	}
	cv.FillCircle(cx, cy, r+1.5, ui.RGBA(0, 0, 0, 0.72))
	cv.FillCircle(cx, cy, r, ui.RGBA(1, 1, 1, 1))
	cv.FillCircle(cx, cy, max(r-2, 1.5), base.WithAlpha(clamp01f32(alpha)))
	cv.PopClip()
}

func sliderAccessStates(disabled, readOnly bool) input.AccessStates {
	var states input.AccessStates
	if disabled {
		states |= input.AccessDisabled
	} else {
		states |= input.AccessFocusable
	}
	if readOnly {
		states |= input.AccessReadOnly
	}
	return states
}

func sliderAccessActions(disabled bool) input.AccessActions {
	if disabled {
		return 0
	}
	return input.ActionIncrement | input.ActionDecrement | input.ActionSetValue
}

func handleBarAccessAction(
	kind input.AccessActionKind,
	ev input.AccessActionEvent,
	disabled bool,
	minVal, maxVal, step, cur float32,
	set func(float32),
) bool {
	if disabled {
		return false
	}
	switch kind {
	case input.AccessIncrement:
		set(clampRangef32(cur+step, minVal, maxVal))
		return true
	case input.AccessDecrement:
		set(clampRangef32(cur-step, minVal, maxVal))
		return true
	case input.AccessSetValue:
		if ev.Text == "" {
			return false
		}
		var parsed float64
		if _, err := fmt.Sscanf(ev.Text, "%f", &parsed); err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
			return false
		}
		set(clampRangef32(float32(parsed), minVal, maxVal))
		return true
	}
	return false
}

func planeCoordsFromPoint(bounds geom.RectF, wx, wy float32) (u, v float32) {
	if bounds.W > 0 {
		u = clamp01f32((wx - float32(bounds.X)) / float32(bounds.W))
	}
	if bounds.H > 0 {
		v = clamp01f32((wy - float32(bounds.Y)) / float32(bounds.H))
	}
	return u, v
}

func barFractionFromPoint(bounds geom.RectF, wx float32) float32 {
	if bounds.W <= 0 {
		return 0
	}
	return clamp01f32((wx - float32(bounds.X)) / float32(bounds.W))
}

func sameColorRGBA(a, b ui.Color) bool {
	return a.Premul() == b.Premul()
}

func clamp01f32(v float32) float32 {
	if math.IsNaN(float64(v)) || v <= 0 {
		return 0
	}
	if v >= 1 {
		return 1
	}
	return v
}

func clampHueDeg(h float32) float32 {
	if math.IsNaN(float64(h)) || h <= 0 {
		return 0
	}
	if h >= 360 {
		return 360
	}
	return h
}

func clampRangef32(v, lo, hi float32) float32 {
	if math.IsNaN(float64(v)) || v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

package main

import (
	"fmt"
	"math"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/gpu"
	"ekesti.dev/etch/kit/control"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

//go:generate go tool etch shaders --no-cache .

var shaderModes = []string{"Aurora Waves", "Ripple Field", "Chromatic Grid"}

func clamp01f(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func fractf(v float32) float32 {
	return v - float32(math.Floor(float64(v)))
}

func smoothstepf(edge0, edge1, x float32) float32 {
	if edge1 == edge0 {
		return 0
	}
	t := clamp01f((x - edge0) / (edge1 - edge0))
	return t * t * (3 - 2*t)
}

func paletteColor(t float32) [3]float32 {
	const twoPi = 6.28318
	return [3]float32{
		0.5 + 0.5*float32(math.Cos(float64(twoPi*(t+0.00)))),
		0.5 + 0.5*float32(math.Cos(float64(twoPi*(t+0.33)))),
		0.5 + 0.5*float32(math.Cos(float64(twoPi*(t+0.67)))),
	}
}

// auroraSoftwareFrag mirrors aurora.etch.wgsl for deterministic CPU software rendering.
func auroraSoftwareFrag(in gpu.CustomFragInput) [4]float32 {
	uvX, uvY := in.UV[0], in.UV[1]
	timeVal, speed, hue, intensity := in.U0[0], in.U0[1], in.U0[2], in.U0[3]
	px, py, aspect, mode := in.U1[0], in.U1[1], in.U1[2], in.U1[3]
	if aspect < 0.1 {
		aspect = 0.1
	}
	t := timeVal * speed
	dpx := (uvX - px) * aspect
	dpy := uvY - py
	dist := float32(math.Hypot(float64(dpx), float64(dpy)))

	r, g, b := float32(0.03), float32(0.05), float32(0.11)
	if mode < 0.5 {
		w1 := float32(math.Sin(float64(uvX*6.5+t*1.4) + math.Sin(float64(uvY*4.0-t*0.8))))
		w2 := float32(math.Cos(float64(uvY*5.0 - t*1.1 + uvX*3.0)))
		band := 0.5 + 0.5*float32(math.Sin(float64((uvY+w1*0.14+w2*0.08)*10.0-t)))
		glow := float32(math.Exp(float64(-dist*2.4))) * 0.85
		col := paletteColor(hue + uvX*0.28 + band*0.22 + t*0.06)
		k := (0.35 + 0.65*band + glow) * intensity * 0.62
		r += col[0] * k
		g += col[1] * k
		b += col[2] * k
	} else if mode < 1.5 {
		r1 := float32(math.Sin(float64(dist*28.0 - t*4.2)))
		centerD := float32(math.Hypot(float64((uvX-0.5)*aspect), float64(uvY-0.5)))
		r2 := float32(math.Sin(float64(centerD*20.0 + t*2.6)))
		ring := 0.5 + 0.25*(r1+r2)
		env := float32(math.Exp(float64(-dist * 1.35)))
		col := paletteColor(hue + dist*0.6 - t*0.08)
		k := ring * (0.45 + 0.85*env) * intensity * 0.72
		r += col[0] * k
		g += col[1] * k
		b += col[2] * k
	} else {
		gx := float32(math.Abs(float64(fractf(uvX*12.0*aspect+t*0.18) - 0.5)))
		gy := float32(math.Abs(float64(fractf(uvY*12.0-t*0.12) - 0.5)))
		line := smoothstepf(0.08, 0.015, min(gx, gy))
		lens := float32(math.Exp(float64(-dist * 3.2)))
		col := paletteColor(hue + uvX*0.35 + uvY*0.2 + t*0.05)
		k := (0.28*line + 0.85*lens + 0.12*(1.0-uvY)) * intensity
		r += col[0] * k
		g += col[1] * k
		b += col[2] * k
	}
	r, g, b = clamp01f(r), clamp01f(g), clamp01f(b)
	a := in.Color[3]
	return [4]float32{r * a, g * a, b * a, a}
}

var auroraShader = Aurora.WithSoftware(auroraSoftwareFrag)

// Model holds interactive state for the Shader Studio example.
type Model struct {
	Playing   *ui.State[bool]
	Time      *ui.State[float32]
	Speed     *ui.State[float64]
	Hue       *ui.State[float64]
	Intensity *ui.State[float64]
	Mode      *ui.State[int]
	PointerX  *ui.State[float32]
	PointerY  *ui.State[float32]
	Scroll    *ui.ScrollState
}

// NewModel initializes deterministic Shader Studio state.
func NewModel() *Model {
	return &Model{
		Playing:   ui.NewState(true),
		Time:      ui.NewState(float32(1.2)),
		Speed:     ui.NewState(1.0),
		Hue:       ui.NewState(0.55),
		Intensity: ui.NewState(1.0),
		Mode:      ui.NewState(0),
		PointerX:  ui.NewState(float32(0.5)),
		PointerY:  ui.NewState(float32(0.45)),
		Scroll:    &ui.ScrollState{},
	}
}

type palette struct {
	bg, card, surface, border, fg, muted, accent, track ui.Color
}

func themePalette(dark bool) palette {
	if dark {
		return palette{
			bg:      ui.Hex(0x090D1A),
			card:    ui.Hex(0x11182B),
			surface: ui.Hex(0x19233D),
			border:  ui.Hex(0x283558),
			fg:      ui.Hex(0xF1F5F9),
			muted:   ui.Hex(0x94A3B8),
			accent:  ui.Hex(0x818CF8),
			track:   ui.Hex(0x222E4D),
		}
	}
	return palette{
		bg:      ui.Hex(0xF4F6FB),
		card:    ui.Hex(0xFFFFFF),
		surface: ui.Hex(0xEEF2FF),
		border:  ui.Hex(0xDCE2F0),
		fg:      ui.Hex(0x0F172A),
		muted:   ui.Hex(0x64748B),
		accent:  ui.Hex(0x4F46E5),
		track:   ui.Hex(0xE2E8F0),
	}
}

func studioButton(c *ui.Ctx, p palette, testID, label string, active bool, onClick func()) ui.Node {
	bg, fg, br := p.surface, p.fg, p.border
	if active {
		bg, fg, br = p.accent, ui.Hex(0xFFFFFF), p.accent
	}
	return control.Button(c, onClick, control.ButtonOpts{
		Label:  label,
		TestID: testID,
	}).
		H(ui.Px(30)).
		PadXY(12, 0).
		Center().
		Radius(8).
		Bg(bg).
		Border(ui.Stroke(1, br)).
		Cursor(input.CursorPointer).
		Body(func() {
			ui.Text(c, label).FontSize(12).Weight(600).Fg(fg).NoWrap()
		})
}

func uniformSlider(c *ui.Ctx, p palette, testID, label string, val *ui.State[float64], minV, maxV, step float64, fmtStr string) {
	cur := val.Get(c)
	ui.Col(c).W(ui.Fill).Gap(6).Body(func() {
		ui.Row(c).W(ui.Fill).Justify(ui.AlignSpaceBetween).Cross(ui.AlignCenter).Body(func() {
			ui.Text(c, label).FontSize(12).Weight(600).Fg(p.fg)
			ui.Text(c, fmt.Sprintf(fmtStr, cur)).FontSize(12).Weight(600).Fg(p.accent).TestID(testID + "-val")
		})
		control.Slider(c, val, func(c *ui.Ctx, sp control.SliderParts) {
			frac := sp.Fraction
			sp.Root.W(ui.Fill).H(ui.Px(24)).Cross(ui.AlignCenter).Cursor(input.CursorPointer).Body(func() {
				sp.Track().W(ui.Fill).H(ui.Px(8)).Radius(4).Bg(p.track).Body(func() {
					ui.Row(c).Fill().Cross(ui.AlignCenter).Body(func() {
						ui.Box(c).W(ui.Pct(frac)).H(ui.Px(8)).Radius(4).Bg(p.accent)
						sp.Thumb().
							Size(ui.Px(16), ui.Px(16)).
							Radius(8).
							TranslateX(-8).
							Bg(ui.Hex(0xFFFFFF)).
							Border(ui.Stroke(2, p.accent))
					})
				})
			})
		}, control.SliderOpts{
			Min:    minV,
			Max:    maxV,
			Step:   step,
			Label:  label,
			TestID: testID,
		})
	})
}

// Root builds the Shader Studio interactive UI.
func Root(c *ui.Ctx, m *Model) {
	if m == nil {
		m = ui.Use[Model](c, func(dst *Model) { *dst = *NewModel() })
	}
	p := themePalette(c.Env().Dark)
	playing := m.Playing.Get(c)
	tVal := m.Time.Get(c)
	speed := m.Speed.Get(c)
	hue := m.Hue.Get(c)
	intensity := m.Intensity.Get(c)
	mode := m.Mode.Get(c)
	px := m.PointerX.Get(c)
	py := m.PointerY.Get(c)

	type animClock struct {
		running   bool
		startedAt time.Duration
		baseTime  float32
	}
	clk := ui.Use[animClock](c)
	if playing {
		now := c.Now()
		if !clk.running || clk.baseTime != tVal {
			clk.running = true
			clk.startedAt = now
			clk.baseTime = tVal
		}
		tVal += float32((now - clk.startedAt).Seconds())
		c.WakeAfter(33 * time.Millisecond)
	} else if clk.running {
		clk.running = false
	}

	hueCh := ui.Spring(c, float32(hue), ui.SpringSnappy())
	intensityCh := ui.Spring(c, float32(intensity), ui.SpringSnappy())

	params := AuroraParams{
		Time:      tVal,
		Speed:     float32(speed),
		Hue:       float32(hue),
		Intensity: float32(intensity),
		Pointer:   [2]float32{px, py},
		Aspect:    2.2,
		Mode:      float32(mode),
	}
	uniformChannels := [3][4]ui.Channel{
		0: {2: hueCh, 3: intensityCh},
	}

	ui.Col(c).Fill().Bg(p.bg).Scroll(ui.ScrollOpts{State: m.Scroll}).Body(func() {
		ui.Col(c).W(ui.Fill).PadAll(20).Gap(16).Body(func() {
			// Header
			ui.Row(c).W(ui.Fill).Justify(ui.AlignSpaceBetween).Cross(ui.AlignCenter).Gap(12).Body(func() {
				ui.Col(c).Gap(2).Body(func() {
					ui.Text(c, "Shader Studio (AOT WGSL)").FontSize(22).Weight(700).Fg(p.fg)
					ui.Text(c, "aurora.etch.wgsl compiled to Metal, Vulkan SPIR-V, and D3D12 HLSL with software fallback.").
						FontSize(13).Fg(p.muted)
				})
				ui.Row(c).Gap(8).Body(func() {
					playLbl := "Pause"
					if !playing {
						playLbl = "Play"
					}
					studioButton(c, p, "toggle-play", playLbl, playing, func() {
						if m.Playing.Peek() && clk.running {
							m.Time.Set(clk.baseTime + float32((c.Now() - clk.startedAt).Seconds()))
							clk.running = false
						}
						m.Playing.Set(!m.Playing.Peek())
					})
					studioButton(c, p, "reset-time", "Reset", false, func() {
						clk.running = false
						m.Time.Set(0)
						m.PointerX.Set(0.5)
						m.PointerY.Set(0.45)
					})
				})
			})

			// Interactive Shader Stage
			var stageW, stageH float32 = 760, 290
			updatePtr := func(ev *ui.InputEvent) {
				nx := clamp01f(ev.LocalX / max(stageW, 1))
				ny := clamp01f(ev.LocalY / max(stageH, 1))
				m.PointerX.Set(nx)
				m.PointerY.Set(ny)
			}
			ui.ZStack(c).W(ui.Fill).H(ui.Px(290)).Radius(16).Clip(ui.ClipRounded).
				Border(ui.Stroke(1, p.border)).
				Cursor(input.CursorCrosshair).
				TestID("shader-stage").
				OnLayout(func(bounds, _ geom.RectF) {
					stageW = max(float32(bounds.W), 1)
					stageH = max(float32(bounds.H), 1)
				}).
				Input(ui.Input{
					OnPointerDown: updatePtr,
					OnPointerMove: func(ev *ui.InputEvent) {
						updatePtr(ev)
					},
				}).
				Body(func() {
					stageParams := params
					stageParams.Aspect = stageW / max(stageH, 1)
					ui.Shader(c, auroraShader, ui.ShaderOpts{
						Uniforms:        stageParams.Uniforms(),
						UniformChannels: uniformChannels,
						Alt:             "Interactive aurora WGSL shader stage",
					}).Radius(16).Fill()
					ui.Row(c).W(ui.Fill).PadAll(12).Justify(ui.AlignSpaceBetween).Cross(ui.AlignStart).Body(func() {
						ui.Row(c).PadXY(10, 6).Radius(8).Bg(ui.HexA(0x090D1A99)).Body(func() {
							ui.Text(c, fmt.Sprintf("%s  •  t=%.2fs  •  ptr=(%.2f, %.2f)",
								shaderModes[mode%len(shaderModes)], tVal, px, py)).
								FontSize(11).Weight(600).Fg(ui.Hex(0xF8FAFC)).TestID("shader-telemetry")
						})
					})
				})

			// Uniform Controls Card
			ui.Col(c).W(ui.Fill).Bg(p.card).Radius(14).PadAll(18).Gap(14).Border(ui.Stroke(1, p.border)).Body(func() {
				ui.Row(c).W(ui.Fill).Justify(ui.AlignSpaceBetween).Cross(ui.AlignCenter).Gap(8).Body(func() {
					ui.Text(c, "Uniform Controls").FontSize(15).Weight(700).Fg(p.fg)
					ui.Row(c).Gap(6).Body(func() {
						for i, name := range shaderModes {
							i := i
							studioButton(c, p, fmt.Sprintf("mode-%d", i), name, mode == i, func() {
								m.Mode.Set(i)
							})
						}
					})
				})

				ui.Row(c).W(ui.Fill).Gap(18).Body(func() {
					ui.Box(c).W(ui.Flex(1)).Body(func() {
						uniformSlider(c, p, "speed-slider", "Speed", m.Speed, 0.2, 3.0, 0.1, "%.1fx")
					})
					ui.Box(c).W(ui.Flex(1)).Body(func() {
						uniformSlider(c, p, "hue-slider", "Hue Shift", m.Hue, 0.0, 1.0, 0.01, "%.2f")
					})
					ui.Box(c).W(ui.Flex(1)).Body(func() {
						uniformSlider(c, p, "intensity-slider", "Intensity", m.Intensity, 0.2, 1.8, 0.05, "%.2f")
					})
				})

				// Secondary mode thumbnail previews drawn via Canvas.DrawShader
				ui.Row(c).W(ui.Fill).Gap(10).Body(func() {
					for i, name := range shaderModes {
						i := i
						thumbParams := params
						thumbParams.Mode = float32(i)
						thumbParams.Aspect = 2.4
						borderCol := p.border
						if mode == i {
							borderCol = p.accent
						}
						ui.Box(c).W(ui.Flex(1)).H(ui.Px(54)).Radius(10).Clip(ui.ClipRounded).
							Border(ui.Stroke(2, borderCol)).
							Cursor(input.CursorPointer).
							OnClick(func(*ui.InputEvent) { m.Mode.Set(i) }).
							Draw(func(cv *ui.Canvas, rect geom.RectF) {
								cv.DrawShader(rect, auroraShader, ui.ShaderOpts{
									Radius:   10,
									Uniforms: thumbParams.Uniforms(),
								})
							}).
							Body(func() {
								ui.Box(c).Fill().Center().Body(func() {
									ui.Text(c, name).FontSize(11).Weight(700).Fg(ui.Hex(0xFFFFFF))
								})
							})
					}
				})
			})
		})
	})
}

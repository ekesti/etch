package main

import (
	"fmt"
	"math"
	"time"

	"ekesti.dev/etch/kit/control"
	"ekesti.dev/etch/motion"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// Preset identifies a built-in motion spring preset.
type Preset string

const (
	PresetSnappy   Preset = "Snappy"
	PresetGentle   Preset = "Gentle"
	PresetBouncy   Preset = "Bouncy"
	PresetCritical Preset = "Critical"
	PresetCustom   Preset = "Custom"
)

var staggerItems = []string{
	"Physics solver",
	"Presence mount",
	"Opacity binding",
	"Transform track",
	"Reduced motion",
}

// Model holds interactive state for the motion & physics example.
type Model struct {
	Preset      *ui.State[Preset]
	Stiffness   *ui.State[float64]
	Damping     *ui.State[float64]
	TargetOn    *ui.State[bool]
	CardVisible *ui.State[bool]
	StaggerOn   *ui.State[bool]
	Scroll      *ui.ScrollState
}

// NewModel initializes deterministic motion-physics state.
func NewModel() *Model {
	snappy := motion.SpringSnappy()
	return &Model{
		Preset:      ui.NewState(PresetSnappy),
		Stiffness:   ui.NewState(snappy.Stiffness),
		Damping:     ui.NewState(snappy.Damping),
		TargetOn:    ui.NewState(false),
		CardVisible: ui.NewState(true),
		StaggerOn:   ui.NewState(true),
		Scroll:      &ui.ScrollState{},
	}
}

// ApplyPreset updates stiffness, damping, and active preset label.
func (m *Model) ApplyPreset(p Preset) {
	var spec motion.SpringSpec
	switch p {
	case PresetSnappy:
		spec = motion.SpringSnappy()
	case PresetGentle:
		spec = motion.SpringGentle()
	case PresetBouncy:
		spec = motion.SpringBouncy()
	case PresetCritical:
		spec = motion.SpringCritical()
	default:
		return
	}
	m.Preset.Set(p)
	m.Stiffness.Set(spec.Stiffness)
	m.Damping.Set(spec.Damping)
}

func (m *Model) activeSpringSpec(reduced bool) motion.SpringSpec {
	return motion.SpringSpec{
		Stiffness:    m.Stiffness.Peek(),
		Damping:      m.Damping.Peek(),
		Mass:         1,
		RetargetMode: motion.RetargetPreserveVelocity,
		SettleEps:    0.001,
		VelocityEps:  0.001,
		Instant:      reduced,
	}
}

type palette struct {
	bg, card, elevated, border, fg, muted, accent, accentSoft, track, good, warn ui.Color
}

func themePalette(dark bool) palette {
	if dark {
		return palette{
			bg:         ui.Hex(0x0B1020),
			card:       ui.Hex(0x131A2E),
			elevated:   ui.Hex(0x1C2540),
			border:     ui.Hex(0x283457),
			fg:         ui.Hex(0xF1F5F9),
			muted:      ui.Hex(0x94A3B8),
			accent:     ui.Hex(0x818CF8),
			accentSoft: ui.HexA(0x818CF82E),
			track:      ui.Hex(0x222D4A),
			good:       ui.Hex(0x34D399),
			warn:       ui.Hex(0xFBBF24),
		}
	}
	return palette{
		bg:         ui.Hex(0xF4F6FB),
		card:       ui.Hex(0xFFFFFF),
		elevated:   ui.Hex(0xEEF2FF),
		border:     ui.Hex(0xDCE2F0),
		fg:         ui.Hex(0x0F172A),
		muted:      ui.Hex(0x64748B),
		accent:     ui.Hex(0x4F46E5),
		accentSoft: ui.HexA(0x4F46E51E),
		track:      ui.Hex(0xE2E8F0),
		good:       ui.Hex(0x059669),
		warn:       ui.Hex(0xD97706),
	}
}

func actionButton(c *ui.Ctx, p palette, testID, label string, active bool, onClick func()) ui.Node {
	bg := p.elevated
	fg := p.fg
	border := p.border
	if active {
		bg = p.accent
		fg = ui.Hex(0xFFFFFF)
		border = p.accent
	}
	return control.Button(c, onClick, control.ButtonOpts{
		Label:  label,
		TestID: testID,
	}).
		H(ui.Px(32)).
		PadXY(12, 0).
		Center().
		Bg(bg).
		Radius(8).
		Border(ui.Stroke(1, border)).
		Cursor(input.CursorPointer).
		Body(func() {
			ui.Text(c, label).FontSize(12).Weight(600).Fg(fg).NoWrap()
		})
}

func tunerSlider(c *ui.Ctx, p palette, testID, label string, val *ui.State[float64], minV, maxV, step float64, onChange func(float64)) {
	cur := val.Get(c)
	ui.Col(c).W(ui.Fill).Gap(6).Body(func() {
		ui.Row(c).W(ui.Fill).Justify(ui.AlignSpaceBetween).Cross(ui.AlignCenter).Body(func() {
			ui.Text(c, label).FontSize(12).Weight(600).Fg(p.fg)
			ui.Textf(c, "%.0f", cur).FontSize(12).Weight(600).Fg(p.accent).TestID(testID + "-value")
		})
		control.Slider(c, val, func(c *ui.Ctx, sp control.SliderParts) {
			frac := sp.Fraction
			sp.Root.W(ui.Fill).H(ui.Px(26)).Cross(ui.AlignCenter).Cursor(input.CursorPointer).Body(func() {
				sp.Track().W(ui.Fill).H(ui.Px(8)).Radius(4).Bg(p.track).Body(func() {
					ui.Row(c).Fill().Cross(ui.AlignCenter).Body(func() {
						ui.Box(c).W(ui.Pct(frac)).H(ui.Px(8)).Radius(4).Bg(p.accent)
						sp.Thumb().
							Size(ui.Px(18), ui.Px(18)).
							Radius(9).
							TranslateX(-9).
							Bg(ui.Hex(0xFFFFFF)).
							Border(ui.Stroke(2, p.accent)).
							Shadow(ui.Shadow{OffsetY: 1, Blur: 4, Color: ui.HexA(0x00000033)})
					})
				})
			})
		}, control.SliderOpts{
			Min:      minV,
			Max:      maxV,
			Step:     step,
			Label:    label,
			TestID:   testID,
			OnChange: onChange,
		})
	})
}

func dampingLabel(stiffness, damping float64) string {
	crit := 2 * math.Sqrt(max(stiffness, 1))
	ratio := damping / crit
	switch {
	case ratio < 0.92:
		return fmt.Sprintf("Underdamped (zeta = %.2f)", ratio)
	case ratio <= 1.08:
		return fmt.Sprintf("Critically damped (zeta = %.2f)", ratio)
	default:
		return fmt.Sprintf("Overdamped (zeta = %.2f)", ratio)
	}
}

// Root builds the Motion & Physics interactive showcase UI.
func Root(c *ui.Ctx, m *Model) {
	if m == nil {
		m = ui.Use[Model](c, func(dst *Model) { *dst = *NewModel() })
	}
	env := c.Env()
	p := themePalette(env.Dark)
	reduced := env.Preferences.ReduceMotion

	preset := m.Preset.Get(c)
	stiffness := m.Stiffness.Get(c)
	damping := m.Damping.Get(c)
	targetOn := m.TargetOn.Get(c)
	cardVisible := m.CardVisible.Get(c)
	staggerOn := m.StaggerOn.Get(c)

	spec := motion.SpringSpec{
		Stiffness:    stiffness,
		Damping:      damping,
		Mass:         1,
		RetargetMode: motion.RetargetPreserveVelocity,
		SettleEps:    0.001,
		VelocityEps:  0.001,
		Instant:      reduced,
	}

	target := float32(0)
	if targetOn {
		target = 1
	}

	// Continuous L1 GPU-driven spring & easing curve channels.
	springProgress := ui.Spring(c, target, spec)
	dotX := springProgress.Mul(c, 228)
	cardShift := springProgress.Mul(c, 52)
	cardScale := ui.Lerp(c, 0.94, 1.06, springProgress)
	cardTilt := ui.Lerp(c, -0.06, 0.06, springProgress)
	cardAlpha := ui.Lerp(c, 0.65, 1.0, springProgress)

	easeStd := ui.Transition(c, target, motion.TransitionSpec{
		Duration: 420 * time.Millisecond,
		Bezier:   motion.EaseStandard(),
		Instant:  reduced,
	})
	easeIO := ui.Transition(c, target, motion.TransitionSpec{
		Duration: 420 * time.Millisecond,
		Bezier:   motion.EaseInOut(),
		Instant:  reduced,
	})
	easeOut := ui.Transition(c, target, motion.TransitionSpec{
		Duration: 420 * time.Millisecond,
		Bezier:   motion.EaseOutCubic(),
		Instant:  reduced,
	})

	ui.Col(c).Fill().Bg(p.bg).Scroll(ui.ScrollOpts{State: m.Scroll}).Body(func() {
		ui.Col(c).W(ui.Fill).PadAll(20).Gap(16).Body(func() {
			// Header
			ui.Row(c).W(ui.Fill).Justify(ui.AlignSpaceBetween).Cross(ui.AlignCenter).Gap(12).Body(func() {
				ui.Col(c).Gap(2).Body(func() {
					ui.Text(c, "Motion & Physics").FontSize(22).Weight(700).Fg(p.fg)
					ui.Text(c, "L1 springs, cubic-bezier curves, ui.Presence transitions, and continuous h.Bind() channels.").
						FontSize(13).Fg(p.muted)
				})
				statusCol := p.good
				statusLabel := "Motion: Full"
				if reduced {
					statusCol = p.warn
					statusLabel = "Motion: Reduced"
				}
				ui.Row(c).
					H(ui.Px(28)).
					PadXY(12, 0).
					Center().
					Radius(14).
					Bg(statusCol.WithAlpha(0.16)).
					Border(ui.Stroke(1, statusCol.WithAlpha(0.45))).
					TestID("reduced-motion-badge").
					Body(func() {
						ui.Text(c, statusLabel).FontSize(12).Weight(600).Fg(statusCol).NoWrap()
					})
			})

			// Interactive Spring Tuner card
			ui.Col(c).W(ui.Fill).Bg(p.card).Radius(14).PadAll(18).Gap(14).
				Border(ui.Stroke(1, p.border)).
				Body(func() {
					ui.Row(c).W(ui.Fill).Justify(ui.AlignSpaceBetween).Cross(ui.AlignCenter).Gap(8).Body(func() {
						ui.Col(c).Gap(2).Body(func() {
							ui.Text(c, "Interactive Spring Tuner").FontSize(15).Weight(700).Fg(p.fg)
							ui.Text(c, dampingLabel(stiffness, damping)).FontSize(12).Fg(p.muted).TestID("damping-regime")
						})
						actionButton(c, p, "trigger-target", func() string {
							if targetOn {
								return "Return to 0"
							}
							return "Spring to 1"
						}(), true, func() {
							m.TargetOn.Update(func(v bool) bool { return !v })
						})
					})

					// Presets
					ui.Wrap(c).Gap(8).Body(func() {
						for _, pr := range []Preset{PresetSnappy, PresetGentle, PresetBouncy, PresetCritical} {
							pr := pr
							actionButton(c, p, "preset-"+string(pr), string(pr), preset == pr, func() {
								m.ApplyPreset(pr)
							})
						}
					})

					// Sliders
					ui.Row(c).W(ui.Fill).Gap(16).Body(func() {
						ui.Box(c).W(ui.Flex(1)).Body(func() {
							tunerSlider(c, p, "stiffness-slider", "Stiffness (k)", m.Stiffness, 60, 800, 10, func(float64) {
								m.Preset.Set(PresetCustom)
							})
						})
						ui.Box(c).W(ui.Flex(1)).Body(func() {
							tunerSlider(c, p, "damping-slider", "Damping (c)", m.Damping, 4, 80, 1, func(float64) {
								m.Preset.Set(PresetCustom)
							})
						})
					})

					// Live preview: dot track + animated card
					ui.Row(c).W(ui.Fill).Gap(16).Cross(ui.AlignCenter).Body(func() {
						ui.Col(c).W(ui.Flex(1)).Gap(10).Body(func() {
							// Spring dot track
							trackRow(c, p, "Spring ("+string(preset)+")", dotX, p.accent)
							trackRow(c, p, "EaseStandard", easeStd.Mul(c, 228), ui.Hex(0x0EA5E9))
							trackRow(c, p, "EaseInOut", easeIO.Mul(c, 228), ui.Hex(0x10B981))
							trackRow(c, p, "EaseOutCubic", easeOut.Mul(c, 228), ui.Hex(0xF59E0B))
						})

						// Animated preview card using continuous Bind* transforms + opacity
						ui.Box(c).W(ui.Px(220)).H(ui.Px(120)).Center().Bg(p.elevated).Radius(12).
							Border(ui.Stroke(1, p.border)).
							Clip(ui.ClipRounded).
							Body(func() {
								ui.Col(c).
									Size(ui.Px(128), ui.Px(68)).
									Center().
									Gap(2).
									Radius(12).
									BgBrush(ui.LinearGradient(135,
										ui.ColorStop(0, ui.Hex(0x6366F1)),
										ui.ColorStop(1, ui.Hex(0xEC4899)),
									)).
									Border(ui.Stroke(2, ui.Mix(c, p.border, ui.Hex(0xF8FAFC), springProgress))).
									Shadow(ui.Shadow{OffsetY: 6, Blur: 16, Color: ui.HexA(0x4F46E544)}).
									TestID("preview-card").
									Bind().
									TranslateX(cardShift.Add(c, -26)).
									Scale(cardScale).
									Rotate(cardTilt).
									Opacity(cardAlpha).
									Body(func() {
										ui.Text(c, "Bind() Card").FontSize(13).Weight(700).Fg(ui.Hex(0xFFFFFF))
										targetStr := "target: 0"
										if targetOn {
											targetStr = "target: 1"
										}
										ui.Text(c, targetStr).FontSize(11).Fg(ui.HexA(0xFFFFFFDD))
									})
							})
					})
				})

			// Bottom split: Presence transition card + Stagger list
			ui.Row(c).W(ui.Fill).Gap(16).Cross(ui.AlignStart).Body(func() {
				// ui.Presence enter/exit card
				ui.Col(c).W(ui.Flex(1)).Bg(p.card).Radius(14).PadAll(18).Gap(12).
					Border(ui.Stroke(1, p.border)).
					Body(func() {
						ui.Row(c).W(ui.Fill).Justify(ui.AlignSpaceBetween).Cross(ui.AlignCenter).Body(func() {
							ui.Col(c).Gap(2).Body(func() {
								ui.Text(c, "ui.Presence Transition").FontSize(15).Weight(700).Fg(p.fg)
								ui.Text(c, "Mounts on enter and unmounts after exit settles.").FontSize(12).Fg(p.muted)
							})
							lbl := "Hide Panel"
							if !cardVisible {
								lbl = "Show Panel"
							}
							actionButton(c, p, "toggle-presence", lbl, cardVisible, func() {
								m.CardVisible.Update(func(v bool) bool { return !v })
							})
						})

						ui.Box(c).W(ui.Fill).H(ui.Px(132)).Center().Bg(p.elevated).Radius(10).
							Border(ui.Stroke(1, p.border)).
							Clip(ui.ClipRounded).
							Body(func() {
								pSpec := ui.PresenceSpec{
									Enter: spec,
									Exit:  motion.SpringSpec{Stiffness: 420, Damping: 36, Mass: 1, Instant: reduced},
									From:  ui.PresenceVisual{}.Opacity(0).TranslateY(24).Scale(0.88),
								}
								ui.Presence(c, cardVisible, pSpec, func(c *ui.Ctx, ps ui.PresenceState) {
									stateText := "Mounted"
									if ps.Entering {
										stateText = "Entering..."
									} else if ps.Exiting {
										stateText = "Exiting..."
									}
									ui.Col(c).
										W(ui.Px(240)).
										PadAll(14).
										Gap(4).
										Radius(10).
										Bg(p.card).
										Border(ui.Stroke(1, p.accent)).
										Shadow(ui.Shadow{OffsetY: 6, Blur: 18, Color: ui.HexA(0x00000022)}).
										TestID("presence-panel").
										Body(func() {
											ui.Text(c, stateText).FontSize(13).Weight(700).Fg(p.accent)
											ui.Text(c, "Opacity, Y-offset, and scale stay on L1 channels without rebuilding.").
												FontSize(12).Fg(p.muted)
										})
								})
							})
					})

				// Stagger list
				ui.Col(c).W(ui.Flex(1)).Bg(p.card).Radius(14).PadAll(18).Gap(12).
					Border(ui.Stroke(1, p.border)).
					Body(func() {
						ui.Row(c).W(ui.Fill).Justify(ui.AlignSpaceBetween).Cross(ui.AlignCenter).Body(func() {
							ui.Col(c).Gap(2).Body(func() {
								ui.Text(c, "Staggered List").FontSize(15).Weight(700).Fg(p.fg)
								ui.Text(c, "Delayed TransitionSpec per row.").FontSize(12).Fg(p.muted)
							})
							lbl := "Collapse"
							if !staggerOn {
								lbl = "Expand"
							}
							actionButton(c, p, "toggle-stagger", lbl, staggerOn, func() {
								m.StaggerOn.Update(func(v bool) bool { return !v })
							})
						})

						ui.Col(c).W(ui.Fill).Gap(6).Body(func() {
							targetVal := float32(0)
							if staggerOn {
								targetVal = 1
							}
							for i, name := range staggerItems {
								delay := time.Duration(i) * 55 * time.Millisecond
								if !staggerOn {
									delay = time.Duration(len(staggerItems)-1-i) * 35 * time.Millisecond
								}
								prog := ui.Transition(c, targetVal, motion.TransitionSpec{
									Duration: 260 * time.Millisecond,
									Delay:    delay,
									Bezier:   motion.EaseOutCubic(),
									Instant:  reduced,
								})
								tx := ui.Lerp(c, -18, 0, prog)
								op := ui.Lerp(c, 0.2, 1.0, prog)
								ui.Row(c).
									W(ui.Fill).
									H(ui.Px(30)).
									PadXY(12, 0).
									Cross(ui.AlignCenter).
									Justify(ui.AlignSpaceBetween).
									Radius(8).
									Bg(p.elevated).
									Border(ui.Stroke(1, p.border)).
									TestID(fmt.Sprintf("stagger-item-%d", i)).
									Bind().
									TranslateX(tx).
									Opacity(op).
									Body(func() {
										ui.Text(c, name).FontSize(12).Weight(600).Fg(p.fg)
										ui.Textf(c, "+%dms", i*55).FontSize(11).Fg(p.muted)
									})
							}
						})
					})
			})
		})
	})
}

func trackRow(c *ui.Ctx, p palette, label string, x ui.Channel, dotCol ui.Color) {
	ui.Row(c).W(ui.Fill).Cross(ui.AlignCenter).Gap(10).Body(func() {
		ui.Text(c, label).W(ui.Px(108)).FontSize(11).Weight(600).Fg(p.muted).NoWrap()
		ui.Box(c).W(ui.Px(252)).H(ui.Px(20)).Radius(10).Bg(p.track).PadXY(4, 0).Cross(ui.AlignCenter).Body(func() {
			ui.Box(c).Size(ui.Px(14), ui.Px(14)).Radius(7).Bg(dotCol).Bind().TranslateX(x)
		})
	})
}

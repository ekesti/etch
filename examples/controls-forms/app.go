package main

import (
	"fmt"
	"strings"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/kit/collection"
	"ekesti.dev/etch/kit/control"
	"ekesti.dev/etch/kit/edit"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

type Plan string

const (
	PlanFree Plan = "Free"
	PlanPro  Plan = "Pro"
	PlanTeam Plan = "Team"
)

var (
	allPlans   = []Plan{PlanFree, PlanPro, PlanTeam}
	allRoles   = []string{"Developer", "Designer", "Maintainer", "Reviewer"}
	allRegions = []string{
		"America/New_York",
		"America/Chicago",
		"America/Los_Angeles",
		"Europe/London",
		"Europe/Berlin",
		"Asia/Tokyo",
		"Asia/Singapore",
		"Australia/Sydney",
	}
	allChannels = []string{"Release notes", "Security alerts", "Weekly digest"}
)

type palette struct {
	bg, card, inputBg, border, text, muted, accent, danger, success, warning ui.Color
}

func currentPalette(dark bool) palette {
	if dark {
		return palette{
			bg:      ui.Hex(0x0F172A),
			card:    ui.Hex(0x1E293B),
			inputBg: ui.Hex(0x0B1220),
			border:  ui.Hex(0x334155),
			text:    ui.Hex(0xF8FAFC),
			muted:   ui.Hex(0x94A3B8),
			accent:  ui.Hex(0x6366F1),
			danger:  ui.Hex(0xEF4444),
			success: ui.Hex(0x22C55E),
			warning: ui.Hex(0xF59E0B),
		}
	}
	return palette{
		bg:      ui.Hex(0xF1F5F9),
		card:    ui.Hex(0xFFFFFF),
		inputBg: ui.Hex(0xF8FAFC),
		border:  ui.Hex(0xCBD5E1),
		text:    ui.Hex(0x0F172A),
		muted:   ui.Hex(0x64748B),
		accent:  ui.Hex(0x4F46E5),
		danger:  ui.Hex(0xDC2626),
		success: ui.Hex(0x16A34A),
		warning: ui.Hex(0xD97706),
	}
}

// Model holds all reactive form and widget state for the showcase.
type Model struct {
	DarkMode     *ui.State[bool]
	Username     *ui.State[string]
	Password     *ui.State[string]
	Bio          *ui.State[string]
	TeamSize     *ui.State[float64]
	Role         *ui.State[string]
	Region       *ui.State[string]
	RegionQuery  *ui.State[string]
	Terms        *ui.State[control.CheckState]
	EmailAlerts  *ui.State[bool]
	Pinned       *ui.State[bool]
	Plan         *ui.State[Plan]
	Channels     *focus.SelectionModel[string]
	Volume       *ui.State[float64]
	BudgetLow    *ui.State[float64]
	BudgetHigh   *ui.State[float64]
	AdvancedOpen *ui.State[bool]
	AccentColor  *ui.State[ui.Color]

	Submitted     *ui.State[bool]
	SubmitCount   *ui.State[int]
	StatusText    *ui.State[string]
	UsernameError *ui.State[string]
	PasswordError *ui.State[string]
	TermsError    *ui.State[string]
	RoleSelectRef *ui.Ref
	NameFocusRef  *ui.Ref
	SubmitBtnRef  *ui.Ref
	Scroll        *ui.ScrollState
}

// NewModel creates deterministic initial state for controls-forms.
func NewModel() *Model {
	return &Model{
		DarkMode:      ui.NewState(true),
		Username:      ui.NewState(""),
		Password:      ui.NewState(""),
		Bio:           ui.NewState("Building fast, native desktop interfaces with Etch."),
		TeamSize:      ui.NewState(4.0),
		Role:          ui.NewState("Developer"),
		Region:        ui.NewState("America/New_York"),
		RegionQuery:   ui.NewState("America/New_York"),
		Terms:         ui.NewState(control.CheckUnchecked),
		EmailAlerts:   ui.NewState(true),
		Pinned:        ui.NewState(false),
		Plan:          ui.NewState(PlanPro),
		Channels:      focus.NewSelectionModel(focus.SelectionMultiple, "Release notes"),
		Volume:        ui.NewState(65.0),
		BudgetLow:     ui.NewState(20.0),
		BudgetHigh:    ui.NewState(75.0),
		AdvancedOpen:  ui.NewState(false),
		AccentColor:   ui.NewState(ui.Hex(0x6366F1)),
		Submitted:     ui.NewState(false),
		SubmitCount:   ui.NewState(0),
		StatusText:    ui.NewState("Fill in required fields and press Submit."),
		UsernameError: ui.NewState(""),
		PasswordError: ui.NewState(""),
		TermsError:    ui.NewState(""),
		RoleSelectRef: &ui.Ref{},
		NameFocusRef:  &ui.Ref{},
		SubmitBtnRef:  &ui.Ref{},
		Scroll:        &ui.ScrollState{},
	}
}

// Validate runs validation checks and updates inline field error messages.
func (m *Model) Validate() bool {
	ok := true
	name := strings.TrimSpace(m.Username.Peek())
	if len(name) < 3 {
		m.UsernameError.Set("Username must be at least 3 characters.")
		ok = false
	} else {
		m.UsernameError.Set("")
	}

	pw := m.Password.Peek()
	if len(pw) < 6 {
		m.PasswordError.Set("Password must be at least 6 characters.")
		ok = false
	} else {
		m.PasswordError.Set("")
	}

	if m.Terms.Peek() != control.CheckChecked {
		m.TermsError.Set("You must accept the terms to continue.")
		ok = false
	} else {
		m.TermsError.Set("")
	}
	return ok
}

// Submit validates and records a submission.
func (m *Model) Submit() {
	if !m.Validate() {
		m.Submitted.Set(false)
		m.StatusText.Set("Fix the highlighted validation errors.")
		return
	}
	n := m.SubmitCount.Peek() + 1
	m.SubmitCount.Set(n)
	m.Submitted.Set(true)
	m.StatusText.Set(fmt.Sprintf("Saved profile for %s (%s, %s) — #%d",
		strings.TrimSpace(m.Username.Peek()), m.Role.Peek(), m.Plan.Peek(), n))
}

// Reset restores default values and clears validation errors.
func (m *Model) Reset() {
	m.Username.Set("")
	m.Password.Set("")
	m.Bio.Set("Building fast, native desktop interfaces with Etch.")
	m.TeamSize.Set(4.0)
	m.Role.Set("Developer")
	m.Region.Set("America/New_York")
	m.RegionQuery.Set("America/New_York")
	m.Terms.Set(control.CheckUnchecked)
	m.EmailAlerts.Set(true)
	m.Pinned.Set(false)
	m.Plan.Set(PlanPro)
	m.Channels.Clear()
	m.Channels.Select("Release notes")
	m.Volume.Set(65.0)
	m.BudgetLow.Set(20.0)
	m.BudgetHigh.Set(75.0)
	m.AdvancedOpen.Set(false)
	m.AccentColor.Set(ui.Hex(0x6366F1))
	m.Submitted.Set(false)
	m.UsernameError.Set("")
	m.PasswordError.Set("")
	m.TermsError.Set("")
	m.StatusText.Set("Form reset to defaults.")
}

func (m *Model) completionPercent(c *ui.Ctx) float64 {
	done := 0
	if len(strings.TrimSpace(m.Username.Get(c))) >= 3 {
		done++
	}
	if len(m.Password.Get(c)) >= 6 {
		done++
	}
	if m.Terms.Get(c) == control.CheckChecked {
		done++
	}
	if m.Role.Get(c) != "" {
		done++
	}
	return float64(done) * 25
}

func divider(c *ui.Ctx, col ui.Color) {
	ui.Box(c).W(ui.Fill).H(ui.Px(1)).Bg(col)
}

func badge(c *ui.Ctx, label string, bg, fg ui.Color, testID string) {
	ui.Row(c).TestID(testID).Bg(bg).Radius(999).PadXY(10, 4).Center().Body(func() {
		ui.Text(c, label).FontSize(11).Weight(600).Fg(fg)
	})
}

func focusRing(h ui.Node, focused bool, accent ui.Color) ui.Node {
	if focused {
		return h.Shadow(ui.Shadow{Color: accent, Spread: 2})
	}
	return h
}

func renderFieldShell(c *ui.Ctx, p control.FormFieldParts, pal palette, controlFn func()) {
	p.Root.Gap(4).Body(func() {
		p.Label().Gap(4).Cross(ui.AlignCenter).Body(func() {
			ui.Text(c, p.LabelText).FontSize(12).Weight(600).Fg(pal.text)
			if p.Required {
				ui.Text(c, "*").FontSize(12).Fg(pal.danger)
			}
		})
		controlFn()
		if p.HasDescription {
			p.Description().Body(func() {
				ui.Text(c, p.DescriptionText).FontSize(11).Fg(pal.muted)
			})
		}
		if p.HasError {
			p.Error().Body(func() {
				ui.Text(c, p.ErrorText).FontSize(11).Fg(pal.danger)
			})
		}
	})
}

// Root builds the Controls & Forms showcase UI.
func Root(c *ui.Ctx, m *Model) {
	if m == nil {
		m = ui.Use[Model](c, func(dst *Model) { *dst = *NewModel() })
	}

	// Keyboard submit/reset shortcuts (active even while editing form fields).
	ui.OnWindowShortcut(c, input.KeyEnter, input.ModPrimary, m.Submit, ui.ShortcutOpts{AllowInTextInput: true})
	ui.OnWindowShortcut(c, input.KeyR, input.ModPrimary, m.Reset, ui.ShortcutOpts{AllowInTextInput: true})

	dark := m.DarkMode.Get(c)
	pal := currentPalette(dark)
	userAccent := m.AccentColor.Get(c)
	if userAccent != (ui.Color{}) {
		pal.accent = userAccent
	}

	userErr := m.UsernameError.Get(c)
	pwErr := m.PasswordError.Get(c)
	termsErr := m.TermsError.Get(c)
	submitted := m.Submitted.Get(c)
	completion := m.completionPercent(c)

	ui.Col(c).Size(ui.Fill, ui.Fill).Bg(pal.bg).PadAll(18).Gap(12).Body(func() {
		// Header bar with title, status badge, and reset link.
		ui.Row(c).W(ui.Fill).Cross(ui.AlignCenter).Gap(12).Body(func() {
			ui.Col(c).W(ui.Flex(1)).Gap(2).Body(func() {
				ui.Text(c, "Controls & Forms Showcase").FontSize(20).Weight(700).Fg(pal.text)
				ui.Text(c, "kit/control, kit/edit, kit/collection, and kit/focus working together").FontSize(12).Fg(pal.muted)
			})
			switch {
			case userErr != "" || pwErr != "" || termsErr != "":
				badge(c, "Needs Attention", pal.danger, ui.Hex(0xFFFFFF), "status-badge")
			case submitted:
				badge(c, "Saved", pal.success, ui.Hex(0xFFFFFF), "status-badge")
			default:
				badge(c, fmt.Sprintf("%.0f%% Complete", completion), pal.accent, ui.Hex(0xFFFFFF), "status-badge")
			}
			control.Link(c, m.Reset, control.LinkOpts{Label: "Reset defaults", TestID: "reset-link"}).
				PadXY(8, 4).Radius(6).Body(func() {
				ui.Text(c, "Reset defaults").FontSize(12).Fg(pal.accent)
			})
		})

		divider(c, pal.border)

		// Scrollable two-column body.
		ui.Col(c).W(ui.Fill).H(ui.Flex(1)).Scroll(ui.ScrollOpts{State: m.Scroll}).Body(func() {
			ui.Row(c).W(ui.Fill).Gap(14).Body(func() {
				// Left column: edit & collection form fields.
				ui.Col(c).W(ui.Flex(1)).Bg(pal.card).Radius(10).Border(ui.Stroke(1, pal.border)).PadAll(14).Gap(12).Body(func() {
					ui.Text(c, "Account & Inputs").FontSize(14).Weight(700).Fg(pal.text)

					// Username (single-line TextInput + validation).
					control.FormField(c, func(c *ui.Ctx, p control.FormFieldParts) {
						renderFieldShell(c, p, pal, func() {
							focused := ui.UseState(c, false)
							borderCol := pal.border
							if p.Invalid {
								borderCol = pal.danger
							} else if focused.Get(c) {
								borderCol = pal.accent
							}
							in := edit.TextInput(c, m.Username, edit.TextInputOpts{
								Label:            "Username",
								Placeholder:      "e.g. alex_dev",
								TestID:           "input-username",
								Invalid:          p.Invalid,
								TextColor:        pal.text,
								PlaceholderColor: pal.muted,
								CaretColor:       pal.accent,
								OnFocus:          func(bool) { focused.Set(true) },
								OnBlur:           func() { focused.Set(false) },
								OnChange: func(s string) {
									if len(strings.TrimSpace(s)) >= 3 && m.UsernameError.Peek() != "" {
										m.UsernameError.Set("")
									}
								},
								OnSubmit: func(string) { m.Submit() },
							}).W(ui.Fill).H(ui.Px(34)).Bg(pal.inputBg).Radius(6).PadXY(10, 0).Border(ui.Stroke(1, borderCol))
							focusRing(p.BindControl(in), focused.Get(c), pal.accent)
						})
					}, control.FormFieldOpts{Label: "Username", Error: userErr, Required: true, NoLiveError: true})

					// Password input.
					control.FormField(c, func(c *ui.Ctx, p control.FormFieldParts) {
						renderFieldShell(c, p, pal, func() {
							focused := ui.UseState(c, false)
							borderCol := pal.border
							if p.Invalid {
								borderCol = pal.danger
							} else if focused.Get(c) {
								borderCol = pal.accent
							}
							in := edit.TextInput(c, m.Password, edit.TextInputOpts{
								Label:            "Password",
								Placeholder:      "Minimum 6 characters",
								Password:         true,
								TestID:           "input-password",
								Invalid:          p.Invalid,
								TextColor:        pal.text,
								PlaceholderColor: pal.muted,
								CaretColor:       pal.accent,
								OnFocus:          func(bool) { focused.Set(true) },
								OnBlur:           func() { focused.Set(false) },
								OnChange: func(s string) {
									if len(s) >= 6 && m.PasswordError.Peek() != "" {
										m.PasswordError.Set("")
									}
								},
								OnSubmit: func(string) { m.Submit() },
							}).W(ui.Fill).H(ui.Px(34)).Bg(pal.inputBg).Radius(6).PadXY(10, 0).Border(ui.Stroke(1, borderCol))
							focusRing(p.BindControl(in), focused.Get(c), pal.accent)
						})
					}, control.FormFieldOpts{Label: "Password", Error: pwErr, Required: true, NoLiveError: true})

					// NumberInput stepper.
					control.FormField(c, func(c *ui.Ctx, p control.FormFieldParts) {
						p.Root.Gap(4).Body(func() {
							p.Label().Body(func() {
								ui.Text(c, "Team Size").FontSize(12).Weight(600).Fg(pal.text)
							})
							edit.NumberInput(c, m.TeamSize, func(c *ui.Ctx, np edit.NumberInputParts) {
								np.Root.W(ui.Px(160)).H(ui.Px(34)).Bg(pal.inputBg).Radius(6).Border(ui.Stroke(1, pal.border)).Gap(4).Cross(ui.AlignCenter).PadXY(4, 0).Body(func() {
									np.DecrementBtn().Size(ui.Px(26), ui.Px(26)).Bg(pal.card).Radius(4).Center().Body(func() {
										ui.Text(c, "-").FontSize(14).Weight(700).Fg(pal.text)
									})
									p.BindControl(np.Input()).W(ui.Flex(1)).H(ui.Px(26))
									np.IncrementBtn().Size(ui.Px(26), ui.Px(26)).Bg(pal.card).Radius(4).Center().Body(func() {
										ui.Text(c, "+").FontSize(14).Weight(700).Fg(pal.text)
									})
								})
							}, edit.NumberInputOpts{
								Min:          1,
								Max:          50,
								Step:         1,
								Precision:    0,
								HasPrecision: true,
								TextColor:    pal.text,
								Label:        "Team Size",
								TestID:       "input-team-size",
							})
						})
					}, control.FormFieldOpts{Label: "Team Size"})

					// Select dropdown.
					control.FormField(c, func(c *ui.Ctx, p control.FormFieldParts) {
						p.Root.Gap(4).Body(func() {
							p.Label().Body(func() {
								ui.Text(c, "Role (Select)").FontSize(12).Weight(600).Fg(pal.text)
							})
							collection.Select(c, m.Role, allRoles, func(c *ui.Ctx, tp collection.SelectTriggerParts[string]) {
								lbl := tp.Label
								if lbl == "" {
									lbl = tp.Placeholder
								}
								borderCol := pal.border
								if tp.Open {
									borderCol = pal.accent
								}
								p.BindControl(tp.Handle).W(ui.Fill).H(ui.Px(34)).Bg(pal.inputBg).Radius(6).Border(ui.Stroke(1, borderCol)).PadXY(10, 0).Align(ui.AlignSpaceBetween, ui.AlignCenter).Body(func() {
									ui.Text(c, lbl).FontSize(13).Fg(pal.text)
									ui.Text(c, "▾").FontSize(12).Fg(pal.muted)
								})
							}, func(c *ui.Ctx, h ui.Node, item string, st collection.ListboxItemState) {
								bg := pal.card
								fg := pal.text
								if st.Selected {
									bg = pal.accent
									fg = ui.Hex(0xFFFFFF)
								} else if st.Focused {
									bg = pal.inputBg
								}
								h.W(ui.Fill).H(ui.Px(30)).Bg(bg).Radius(4).PadXY(10, 0).Cross(ui.AlignCenter).Body(func() {
									ui.Text(c, item).FontSize(12).Fg(fg)
								})
							}, collection.SelectOpts[string]{
								Label:       "Role",
								Placeholder: "Select a role",
								TestID:      "select-role",
								RenderPopup: func(c *ui.Ctx, pp collection.SelectPopupParts) {
									pp.List.W(ui.Px(260)).Bg(pal.card).Radius(8).Border(ui.Stroke(1, pal.border)).PadAll(4).Gap(2).
										Shadow(ui.Shadow{Color: ui.RGBA(0, 0, 0, 0.25), Blur: 12, OffsetY: 4}).Body(pp.Options)
								},
							})
						})
					}, control.FormFieldOpts{Label: "Role"})

					// Filterable Combobox.
					control.FormField(c, func(c *ui.Ctx, p control.FormFieldParts) {
						p.Root.Gap(4).Body(func() {
							p.Label().Body(func() {
								ui.Text(c, "Timezone (Combobox)").FontSize(12).Weight(600).Fg(pal.text)
							})
							collection.Combobox(c, m.Region, m.RegionQuery, allRegions, func(c *ui.Ctx, h ui.Node, item string, st collection.ComboboxItemState) {
								bg := pal.card
								fg := pal.text
								if st.Selected {
									bg = pal.accent
									fg = ui.Hex(0xFFFFFF)
								} else if st.Highlighted {
									bg = pal.inputBg
								}
								h.W(ui.Fill).H(ui.Px(28)).Bg(bg).Radius(4).PadXY(10, 0).Cross(ui.AlignCenter).Body(func() {
									ui.Text(c, item).FontSize(12).Fg(fg)
								})
							}, collection.ComboboxOpts[string]{
								Label:       "Timezone",
								Placeholder: "Filter timezones...",
								TestID:      "combobox-region",
								RenderInput: func(c *ui.Ctx, ip collection.ComboboxInputParts) {
									borderCol := pal.border
									if ip.Focused || ip.Open {
										borderCol = pal.accent
									}
									p.BindControl(ip.Handle).W(ui.Fill).H(ui.Px(34)).Bg(pal.inputBg).Radius(6).Border(ui.Stroke(1, borderCol)).PadXY(10, 0).Cross(ui.AlignCenter).Body(func() {
										txt := ip.DisplayText
										fg := pal.text
										if ip.Empty {
											txt = ip.Placeholder
											fg = pal.muted
										}
										ui.Text(c, txt).FontSize(12).Fg(fg).OnLayout(func(b, _ geom.RectF) {
											if ip.OnTextLayout != nil {
												ip.OnTextLayout(b)
											}
										})
									})
								},
								RenderPopup: func(c *ui.Ctx, pp collection.ComboboxPopupParts) {
									pp.List.W(ui.Px(260)).Bg(pal.card).Radius(8).Border(ui.Stroke(1, pal.border)).PadAll(4).Gap(2).
										Shadow(ui.Shadow{Color: ui.RGBA(0, 0, 0, 0.25), Blur: 12, OffsetY: 4}).Body(pp.Options)
								},
							})
						})
					}, control.FormFieldOpts{Label: "Timezone"})

					// Multiline TextArea.
					control.FormField(c, func(c *ui.Ctx, p control.FormFieldParts) {
						p.Root.Gap(4).Body(func() {
							p.Label().Body(func() {
								ui.Text(c, "Bio / Notes (TextArea)").FontSize(12).Weight(600).Fg(pal.text)
							})
							in := edit.TextArea(c, m.Bio, edit.TextAreaOpts{
								Label:            "Bio",
								Placeholder:      "Tell us about your project...",
								TestID:           "input-bio",
								TextColor:        pal.text,
								PlaceholderColor: pal.muted,
								CaretColor:       pal.accent,
								OnSubmit:         func(string) { m.Submit() },
							}).W(ui.Fill).H(ui.Px(84)).Bg(pal.inputBg).Radius(6).Border(ui.Stroke(1, pal.border)).PadAll(8)
							p.BindControl(in)
						})
					}, control.FormFieldOpts{Label: "Bio"})
				})

				// Right column: buttons, toggles, radios, sliders, meters, disclosure & color picker.
				ui.Col(c).W(ui.Flex(1)).Bg(pal.card).Radius(10).Border(ui.Stroke(1, pal.border)).PadAll(14).Gap(12).Body(func() {
					ui.Text(c, "Controls & Feedback").FontSize(14).Weight(700).Fg(pal.text)

					// Button variants + ToggleButton.
					ui.Row(c).Gap(8).Cross(ui.AlignCenter).Body(func() {
						control.Button(c, func() { m.Submit() }, control.ButtonOpts{Label: "Primary", TestID: "btn-variant-primary"}).
							Bg(pal.accent).Radius(6).PadXY(12, 7).Center().Body(func() {
							ui.Text(c, "Primary").FontSize(12).Weight(600).Fg(ui.Hex(0xFFFFFF))
						})
						control.Button(c, func() {}, control.ButtonOpts{Label: "Secondary", TestID: "btn-variant-secondary"}).
							Bg(pal.inputBg).Radius(6).Border(ui.Stroke(1, pal.border)).PadXY(12, 7).Center().Body(func() {
							ui.Text(c, "Secondary").FontSize(12).Fg(pal.text)
						})
						control.Button(c, func() { m.Reset() }, control.ButtonOpts{Label: "Destructive", TestID: "btn-variant-destructive"}).
							Bg(pal.danger).Radius(6).PadXY(12, 7).Center().Body(func() {
							ui.Text(c, "Clear").FontSize(12).Weight(600).Fg(ui.Hex(0xFFFFFF))
						})
						control.Button(c, func() {}, control.ButtonOpts{Label: "Disabled", Disabled: true}).
							Bg(pal.inputBg).Radius(6).PadXY(10, 7).Center().Opacity(0.5).Body(func() {
							ui.Text(c, "Disabled").FontSize(12).Fg(pal.muted)
						})
						control.ToggleButton(c, m.Pinned, func(c *ui.Ctx, h ui.Node, on bool) {
							bg := pal.inputBg
							fg := pal.text
							label := "Pin"
							if on {
								bg = pal.accent
								fg = ui.Hex(0xFFFFFF)
								label = "Pinned"
							}
							h.Bg(bg).Radius(6).Border(ui.Stroke(1, pal.border)).PadXY(10, 7).Center().Body(func() {
								ui.Text(c, label).FontSize(12).Fg(fg)
							})
						}, control.ToggleButtonOpts{Label: "Pin form", TestID: "btn-toggle-pin"})
					})

					divider(c, pal.border)

					// Switch & Toggle.
					ui.Row(c).Gap(20).Cross(ui.AlignCenter).Body(func() {
						control.Switch(c, m.EmailAlerts, func(c *ui.Ctx, h ui.Node, on bool) {
							track := pal.border
							if on {
								track = pal.accent
							}
							h.Gap(8).Cross(ui.AlignCenter).Body(func() {
								ui.Row(c).Size(ui.Px(38), ui.Px(22)).Bg(track).Radius(999).PadAll(2).
									Align(func() ui.Align {
										if on {
											return ui.AlignEnd
										}
										return ui.AlignStart
									}(), ui.AlignCenter).Body(func() {
									ui.Box(c).Size(ui.Px(18), ui.Px(18)).Bg(ui.Hex(0xFFFFFF)).Radius(999)
								})
								ui.Text(c, "Email alerts").FontSize(12).Fg(pal.text)
							})
						}, control.SwitchOpts{Label: "Email alerts", TestID: "switch-alerts"})

						control.Toggle(c, m.DarkMode, func(c *ui.Ctx, h ui.Node, on bool) {
							bg := pal.inputBg
							label := "Theme: Light"
							if on {
								bg = pal.accent
								label = "Theme: Dark"
							}
							fg := pal.text
							if on {
								fg = ui.Hex(0xFFFFFF)
							}
							h.Bg(bg).Radius(6).Border(ui.Stroke(1, pal.border)).PadXY(10, 6).Center().Body(func() {
								ui.Text(c, label).FontSize(12).Fg(fg)
							})
						}, control.ToggleOpts{Label: "Dark mode", TestID: "toggle-theme"})
					})

					// RadioGroup (Plan).
					ui.Col(c).Gap(6).Body(func() {
						ui.Text(c, "Plan Tier (RadioGroup)").FontSize(12).Weight(600).Fg(pal.text)
						control.RadioGroup(c, m.Plan, allPlans, func(c *ui.Ctx, h ui.Node, item Plan, st control.RadioItemState) {
							bg := pal.inputBg
							border := pal.border
							fg := pal.text
							if st.Selected {
								bg = pal.accent
								border = pal.accent
								fg = ui.Hex(0xFFFFFF)
							}
							h.Bg(bg).Border(ui.Stroke(1, border)).Radius(6).PadXY(14, 6).Center().Body(func() {
								ui.Text(c, string(item)).FontSize(12).Weight(600).Fg(fg)
							})
						}, control.RadioGroupOpts[Plan]{
							Label:       "Plan tier",
							Orientation: focus.Horizontal,
							TestID:      "radio-plan",
						}).Gap(8)
					})

					// CheckboxGroup using kit/focus SelectionModel + tri-state summary.
					ui.Col(c).Gap(6).Body(func() {
						agg := control.GroupCheckState(m.Channels, allChannels, nil)
						aggLabel := "none"
						if agg == control.CheckChecked {
							aggLabel = "all"
						} else if agg == control.CheckMixed {
							aggLabel = "partial"
						}
						ui.Text(c, fmt.Sprintf("Channels (%s selected)", aggLabel)).FontSize(12).Weight(600).Fg(pal.text)
						control.CheckboxGroup(c, m.Channels, allChannels, func(c *ui.Ctx, h ui.Node, item string, checked bool) {
							boxBg := pal.inputBg
							mark := ""
							if checked {
								boxBg = pal.accent
								mark = "✓"
							}
							h.Gap(6).Cross(ui.AlignCenter).Body(func() {
								ui.Row(c).Size(ui.Px(16), ui.Px(16)).Bg(boxBg).Border(ui.Stroke(1, pal.border)).Radius(4).Center().Body(func() {
									ui.Text(c, mark).FontSize(11).Weight(700).Fg(ui.Hex(0xFFFFFF))
								})
								ui.Text(c, item).FontSize(12).Fg(pal.text)
							})
						}, control.CheckboxGroupOpts[string]{
							Label:       "Notification channels",
							Orientation: focus.Horizontal,
							TestID:      "group-channels",
						}).Gap(12)
					})

					// Accept Terms Checkbox with FormField validation.
					control.FormField(c, func(c *ui.Ctx, p control.FormFieldParts) {
						p.Root.Gap(4).Body(func() {
							cb := control.Checkbox(c, m.Terms, func(c *ui.Ctx, h ui.Node, st control.CheckState) {
								boxBg := pal.inputBg
								mark := ""
								if st == control.CheckChecked {
									boxBg = pal.accent
									mark = "✓"
								} else if st == control.CheckMixed {
									boxBg = pal.warning
									mark = "−"
								}
								h.Gap(8).Cross(ui.AlignCenter).Body(func() {
									ui.Row(c).Size(ui.Px(18), ui.Px(18)).Bg(boxBg).Border(ui.Stroke(1, pal.border)).Radius(4).Center().Body(func() {
										ui.Text(c, mark).FontSize(12).Weight(700).Fg(ui.Hex(0xFFFFFF))
									})
									ui.Text(c, "I accept the terms and privacy policy").FontSize(12).Fg(pal.text)
								})
							}, control.CheckboxOpts{
								Label:   "Accept terms",
								TestID:  "checkbox-terms",
								Invalid: p.Invalid,
								OnChange: func(st control.CheckState) {
									if st == control.CheckChecked && m.TermsError.Peek() != "" {
										m.TermsError.Set("")
									}
								},
							})
							p.BindControl(cb)
							if p.HasError {
								p.Error().Body(func() {
									ui.Text(c, p.ErrorText).FontSize(11).Fg(pal.danger)
								})
							}
						})
					}, control.FormFieldOpts{Label: "Terms", Error: termsErr, Required: true, NoLiveError: true})

					divider(c, pal.border)

					// Slider & RangeSlider.
					vol := m.Volume.Get(c)
					ui.Col(c).Gap(6).Body(func() {
						ui.Text(c, fmt.Sprintf("Output Volume: %.0f%%", vol)).FontSize(12).Weight(600).Fg(pal.text)
						control.Slider(c, m.Volume, func(c *ui.Ctx, sp control.SliderParts) {
							sp.Root.Size(ui.Fill, ui.Px(24)).Cross(ui.AlignCenter).Body(func() {
								sp.Track().Size(ui.Fill, ui.Px(6)).Bg(pal.inputBg).Radius(999).Body(func() {
									sp.Thumb().Size(ui.Px(16), ui.Px(16)).Bg(pal.accent).Radius(999)
								})
							})
						}, control.SliderOpts{Min: 0, Max: 100, Label: "Output Volume", TestID: "slider-volume"})
					})

					bLow := m.BudgetLow.Get(c)
					bHigh := m.BudgetHigh.Get(c)
					ui.Col(c).Gap(6).Body(func() {
						ui.Text(c, fmt.Sprintf("Budget Range: $%.0fk – $%.0fk", bLow, bHigh)).FontSize(12).Weight(600).Fg(pal.text)
						control.RangeSlider(c, m.BudgetLow, m.BudgetHigh, func(c *ui.Ctx, rp control.RangeSliderParts) {
							rp.Root.Size(ui.Fill, ui.Px(24)).Cross(ui.AlignCenter).Body(func() {
								rp.Track().Size(ui.Fill, ui.Px(6)).Bg(pal.inputBg).Radius(999).Body(func() {
									rp.LowThumb().Size(ui.Px(16), ui.Px(16)).Bg(pal.accent).Radius(999)
									rp.HighThumb().Size(ui.Px(16), ui.Px(16)).Bg(pal.success).Radius(999)
								})
							})
						}, control.RangeSliderOpts{Min: 0, Max: 100, MinGap: 5, Label: "Budget Range", TestID: "range-budget"})
					})

					// Progress & Meter.
					ui.Row(c).W(ui.Fill).Gap(12).Body(func() {
						ui.Col(c).W(ui.Flex(1)).Gap(4).Body(func() {
							ui.Text(c, fmt.Sprintf("Form Progress: %.0f%%", completion)).FontSize(11).Fg(pal.muted)
							control.Progress(c, completion, control.ProgressOpts{
								Min: 0, Max: 100, Label: "Form completion", TestID: "progress-form",
							}).W(ui.Fill).H(ui.Px(8)).Bg(pal.inputBg).Radius(999).Clip(ui.ClipRounded).Body(func() {
								ui.Box(c).W(ui.Pct(float32(completion / 100))).H(ui.Fill).Bg(pal.accent)
							})
						})
						ui.Col(c).W(ui.Flex(1)).Gap(4).Body(func() {
							mOpts := control.MeterOpts{
								Min: 0, Max: 100, Low: 35, High: 75, Optimum: 85,
								HasLow: true, HasHigh: true, HasOptimum: true,
								Label: "Signal strength", TestID: "meter-volume",
							}
							status := control.ClassifyMeter(vol, mOpts)
							mCol := pal.success
							if status == control.MeterSuboptimum {
								mCol = pal.warning
							} else if status == control.MeterCritical {
								mCol = pal.danger
							}
							ui.Text(c, fmt.Sprintf("Signal Meter: %.0f%%", vol)).FontSize(11).Fg(pal.muted)
							control.Meter(c, vol, mOpts).W(ui.Fill).H(ui.Px(8)).Bg(pal.inputBg).Radius(999).Clip(ui.ClipRounded).Body(func() {
								ui.Box(c).W(ui.Pct(float32(vol / 100))).H(ui.Fill).Bg(mCol)
							})
						})
					})

					// Collapsible Disclosure with ColorPicker.
					control.Disclosure(c, m.AdvancedOpen, func(c *ui.Ctx, h ui.Node, open bool) {
						arrow := "▸"
						if open {
							arrow = "▾"
						}
						h.W(ui.Fill).Bg(pal.inputBg).Radius(6).Border(ui.Stroke(1, pal.border)).PadXY(10, 7).Cross(ui.AlignCenter).Gap(6).Body(func() {
							ui.Text(c, arrow).FontSize(12).Fg(pal.muted)
							ui.Text(c, fmt.Sprintf("Advanced: Accent Color (%s)", control.FormatHexRGBA(pal.accent))).FontSize(12).Weight(600).Fg(pal.text)
						})
					}, func(c *ui.Ctx, h ui.Node, st control.DisclosureState) {
						h.W(ui.Fill).PadAll(8).Bg(pal.inputBg).Radius(6).Body(func() {
							control.ColorPicker(c, m.AccentColor, func(c *ui.Ctx, cp control.ColorPickerParts) {
								cp.Root.Gap(8).Body(func() {
									cp.SVPlane().Size(ui.Fill, ui.Px(90)).Radius(6)
									cp.HueBar().Size(ui.Fill, ui.Px(14)).Radius(7)
									ui.Row(c).Gap(8).Cross(ui.AlignCenter).Body(func() {
										ui.Box(c).Size(ui.Px(20), ui.Px(20)).Bg(cp.Color).Radius(4).Border(ui.Stroke(1, pal.border))
										ui.Text(c, cp.Hex).FontSize(12).Fg(pal.text)
									})
								})
							}, control.ColorPickerOpts{Label: "Accent Color", TestID: "color-picker-accent"})
						})
						h.Bind().Opacity(st.Progress)
					}, control.DisclosureOpts{Label: "Advanced appearance", TestID: "disclosure-advanced"})
				})
			})
		})

		divider(c, pal.border)

		// Footer action bar.
		ui.Row(c).W(ui.Fill).Gap(10).Cross(ui.AlignCenter).Body(func() {
			statusCol := pal.muted
			if submitted {
				statusCol = pal.success
			} else if userErr != "" || pwErr != "" || termsErr != "" {
				statusCol = pal.danger
			}
			ui.Text(c, m.StatusText.Get(c)).FontSize(12).Fg(statusCol).W(ui.Flex(1)).TestID("status-text")
			ui.Text(c, "Mod+Enter submit  •  Mod+R reset").FontSize(11).Fg(pal.muted)
			control.Button(c, m.Reset, control.ButtonOpts{Label: "Reset Form", TestID: "btn-reset"}).
				Bg(pal.card).Border(ui.Stroke(1, pal.border)).Radius(6).PadXY(14, 8).Center().Body(func() {
				ui.Text(c, "Reset").FontSize(13).Weight(600).Fg(pal.text)
			})
			control.Button(c, m.Submit, control.ButtonOpts{Label: "Submit Form", TestID: "btn-submit"}).
				Ref(m.SubmitBtnRef).Bg(pal.accent).Radius(6).PadXY(16, 8).Center().Body(func() {
				ui.Text(c, "Submit").FontSize(13).Weight(600).Fg(ui.Hex(0xFFFFFF))
			})
		})
	})
}

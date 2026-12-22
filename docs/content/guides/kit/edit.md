+++
title = "Text Editing (kit/edit)"
nav_title = "Text Editing"
description = "UTF-16 IME TextBuffer, L1 sparse caret blink, large-doc auto-promotion, TextInput, TextArea, NumberInput, and validated form composition in kit/edit."
+++

# Text Editing (`kit/edit`)

Headless UTF-16 IME text and numeric editors (`ekesti.dev/etch/kit/edit`) :badge[L3]{variant="accent"} :badge[UTF-16 IME]{variant="tip"}. See [Headless Kit](/guides/kit) for composition patterns, [Text and Rich Text](/guides/core/text-and-rich-text) for shaping fundamentals, and the [`kit/edit` API Reference](/reference/kit/edit) for the full 60-method `TextBuffer` surface, option structs, and platform shortcut tables.

## How `TextBuffer` Works

`edit.TextBuffer` (`NewTextBuffer` / `UseTextBuffer`) implements `input.TextInputClient` and powers both `TextInput` and `TextArea`. You can let those widgets allocate an internal buffer automatically, or pass a shared external `*TextBuffer` via `opts.Buffer` (unset widget options never clobber caller-configured fields on an external buffer).

- **UTF-16 IME & undo coalescing:** OS IME ranges (`SetMarkedText`, `BoundsForRange`, `IndexForPoint`) use UTF-16 code units, while Go helpers (`RuneSelection`, `RuneToUTF16`, `UTF16ToRune`) bridge rune offsets cleanly. Contiguous single-character typing coalesces automatically; group multi-step programmatic edits with `BeginTransaction()` / `CommitHistory()`, and IME commits land as a single undo step.
- **L1 sparse caret blink (`530ms`):** Caret opacity runs on an L1 repeating `CurveStep` tween (`Duration: 2 * 530ms`, exposed as `CaretOpacity ui.Channel`) with sparse `NextWake` scheduling — **0 Elem churn, 0 scene-item churn, and 0 offscreen layers** between blinks. Blinking pauses solid during active selection, pointer drag, blur, or `ReduceMotion`, and resets solid for `530ms` on every edit.
- **Automatic large-document promotion:** Unmasked multiline `TextArea` buffers scale transparently without changing APIs: small documents shape via `ui.Text` + `*text.Layout`; at **`>= 4096` UTF-16 units** rendering promotes to incremental rope-backed `ui.TextSource`; at **`>= 16 KB`** with newlines hit-testing and line metrics promote to paragraph-cached `text.DocLayout`.

```lineform
@title "TextBuffer IME, L1 Sparse Caret Blink and Large-Doc Promotion"

col gap=1.3 align=center {
  row gap=2.4 align=center {
    in: box "Keys · Pointer · OS IME" fill=solid sub="UTF-16 TextInputClient" detail="Typing, selection drags, clipboard, and CJK/dead-key IME composition"
    buf: box "edit.TextBuffer" accent sub="Undo coalescing · Filter\nui.State[string] sync" detail="Single source of truth for text, UTF-16/rune selection, and marked ranges"
  }
  row gap=1.6 align=stretch {
    blink: group "L1 Sparse Caret Blink" badge="0 L2 CHURN" {
      col gap=1.0 align=stretch {
        tw: box "ui.Tween (CurveStep)" color=cyan sub="530ms on / 530ms off" detail="Sparse NextWake timer; pauses solid on select, drag, or ReduceMotion"
        op: box "CaretOpacity" fill=dots sub="Bind().Opacity()" detail="Patched in L1 GPU pool with zero Elem or scene-item churn"
      }
    }
    scale: group "Multiline Scaling Tiers" badge="AUTO-PROMOTE" {
      col gap=1.0 align=stretch {
        t1: box "< 4096 UTF-16" color=blue sub="ui.Text + text.Layout" detail="Fast single-layout path for ordinary fields and notes"
        t2: box ">= 4096 UTF-16" color=green sub="ui.TextSource (rope)" detail="Incremental rope rendering for unmasked multiline TextArea"
        t3: box ">= 16 KB (+ newlines)" color=magenta sub="text.DocLayout" detail="Paragraph-cached shaping, BoundsForRange, and LineBoxes"
      }
    }
  }
}

in#e -> buf#w "edits" style=signal
buf#s -> blink.tw#n "reset seq"
blink.tw#s -> blink.op#n
buf#s -> scale.t1#n "shape" style=signal
scale.t1#s -> scale.t2#n ">=4096"
scale.t2#s -> scale.t3#n ">=16KB"
```

## `TextInput`, `TextArea` and `NumberInput`

Both `TextInput` (root `ui.Row`, submits on :kbd[Enter]) and `TextArea` (root `ui.Box`, submits on :kbd[⌘]/:kbd[Ctrl]+:kbd[Enter]) allocate their root node first for `ui.Key` stability and isolate `value.Get(c)` inside an inner `ui.Scope` so steady typing never rebuilds parent scopes.

- **Choose `RenderText` over `Render` on `TextInput` whenever possible:** `RenderText` replaces **only** the text node (for example, `ui.RichText` search highlighting or `RoleComboBox` access overrides) while automatically preserving selection rectangles, IME underlines, `TranslateX(-ScrollX)`, `CaretOpacity`, and `OnTextLayout`. Reach for `Render` only when you need custom interior chrome — and always attach `st.OnTextLayout` to your text node's `.OnLayout`.
- **`NumberInput`** follows the lazy `*Parts` pattern (`Input()`, `IncrementBtn()`, `DecrementBtn()`, `ScrubHandle()`) with `RoleStepper` accessibility, optional mouse-wheel stepping (`AllowWheel`), horizontal drag scrubbing (`AllowScrub`, `ScrubSensitivity` default `4` DIPs/step, :kbd[Shift] for `LargeStep`, :kbd[Alt] for `0.1*Step`), and blur clamping (disable via `NoClampOnBlur`).

```lineform
@title "TextInput RenderText vs Render Layering and NumberInput Flow"

row gap=1.8 align=stretch {
  ti: group "TextInput Customization" badge="PREFER RenderText" {
    col gap=1.1 align=stretch {
      rt: box "RenderText Hook" color=green sub="Swaps text leaf only\n(RichText / ComboBox)" detail="Keeps selection rects, IME underlines, ScrollX, CaretOpacity, OnTextLayout"
      rd: box "Full Render Hook" color=yellow sub="Caller owns inner tree\nMust wire OnTextLayout" detail="Full custom layout; caller binds CaretOpacity and selection rects manually"
      chrome: box "Built-in Editing Chrome" fill=dots sub="Selection · IME · Blink" detail="Maintained automatically by TextInput unless full Render overrides it"
    }
  }
  ni: group "NumberInput (*Parts)" badge="LAZY SLOTS" {
    col gap=1.1 align=stretch {
      scrub: box "ScrubHandle() / Wheel" color=cyan sub="OnPan · Shift/Alt step" detail="Horizontal drag scrub (4 DIPs/step) and focused wheel stepping"
      step: box "Input() · +/- Btns" color=blue sub="RoleStepper · Up/Down" detail="Editable text field plus accessible increment and decrement buttons"
      clamp: box "Parse → Clamp → Format" accent sub="HasMin/Max/Precision" detail="Commits on Enter or blur (unless NoClampOnBlur) into State[float64]"
    }
  }
}

ti.rt#s -> ti.chrome#n "keeps" style=signal
ti.rd#s --> ti.chrome#n "replaces"
ni.scrub#s -> ni.step#n "delta"
ni.step#s -> ni.clamp#n "commit" style=signal
```

### Styling Recipes

::code-group

```go [search_input.go]
query := ui.UseState(c, "")
edit.TextInput(c, query, edit.TextInputOpts{
	Purpose:     input.TextPurposeSearch,
	Placeholder: "Search files...",
	Label:       "Search files",
	Style:       ui.TextStyle{Size: 13},
	OnCancel:    func() { query.Set("") },
	OnSubmit:    func(q string) { runSearch(q) },
}).W(ui.Px(260)).PadXY(10, 7).Radius(6).
	Bg(ui.Hex(0x0F172A)).Border(ui.Stroke(1, ui.Hex(0x334155)))
```

```go [password_input.go]
secret := ui.UseState(c, "")
reveal := ui.UseState(c, false)
ui.Row(c).W(ui.Px(280)).Cross(ui.AlignCenter).Radius(6).
	Bg(ui.Hex(0x0F172A)).Border(ui.Stroke(1, ui.Hex(0x334155))).
	Body(func() {
		edit.TextInput(c, secret, edit.TextInputOpts{
			Purpose:     input.TextPurposePassword,
			Password:    !reveal.Get(c),
			Placeholder: "Password",
			Label:       "Password",
			Style:       ui.TextStyle{Size: 13},
		}).W(ui.Flex(1)).PadXY(10, 7)

		control.ToggleButton(c, reveal, func(c *ui.Ctx, h ui.Node, shown bool) {
			txt := "Show"
			if shown {
				txt = "Hide"
			}
			h.PadXY(8, 6).Body(func() {
				ui.Text(c, txt, ui.TextStyle{Size: 12}).Fg(ui.Hex(0x94A3B8))
			})
		}, control.ToggleButtonOpts{
			Label:         "Show password",
			PreserveFocus: true,
		})
	})
```

```go [notes_textarea.go]
notes := ui.UseState(c, "")
notesScroll := ui.Use[ui.ScrollState](c)
edit.TextArea(c, notes, edit.TextAreaOpts{
	Scroll:      notesScroll,
	Placeholder: "Write notes… (Cmd/Ctrl+Enter to save)",
	Label:       "Notes",
	Style:       ui.TextStyle{Size: 13},
	OnSubmit:    func(s string) { saveNotes(s) },
}).Size(ui.Fill, ui.Px(140)).PadAll(10).Radius(6).
	Bg(ui.Hex(0x0F172A)).Border(ui.Stroke(1, ui.Hex(0x334155)))
```

```go [opacity_number_input.go]
opacity := ui.UseState(c, 80.0)

edit.NumberInput(c, opacity, func(c *ui.Ctx, p edit.NumberInputParts) {
	p.Root.Cross(ui.AlignCenter).Radius(6).
		Bg(ui.Hex(0x0F172A)).Border(ui.Stroke(1, ui.Hex(0x334155)))

	p.ScrubHandle().PadXY(8, 6).Body(func() {
		ui.Text(c, "Opacity", ui.TextStyle{Size: 12}).Fg(ui.Hex(0x94A3B8))
	})
	p.DecrementBtn().Size(ui.Px(26), ui.Px(28)).Center().Body(func() {
		ui.Text(c, "−", ui.TextStyle{Size: 14})
	})
	p.Input().W(ui.Px(64)).PadXY(6, 5)
	p.IncrementBtn().Size(ui.Px(26), ui.Px(28)).Center().Body(func() {
		ui.Text(c, "+", ui.TextStyle{Size: 14})
	})
}, edit.NumberInputOpts{
	Min:          0,
	Max:          100,
	HasMin:       true,
	HasMax:       true,
	Step:         1,
	LargeStep:    10,
	Precision:    0,
	HasPrecision: true,
	AllowWheel:   true,
	AllowScrub:   true,
	Label:        "Opacity percentage",
	ValueText:    func(v float64) string { return fmt.Sprintf("%.0f%%", v) },
	Style:        ui.TextStyle{Size: 13},
})
```

::

## Recipe: Validated Form

Combine `control.FormField`, `edit.TextInput`, `control.Switch`, `control.Checkbox`, and `*ui.Ref` focus targeting so validation errors announce automatically and jump focus straight to the first invalid field:

```go [signup_form.go]
type signupErrors struct {
	Email    string
	Password string
	Terms    string
}

func SignupForm(c *ui.Ctx, onCreate func(email, password string, updates bool)) {
	email := ui.UseState(c, "")
	password := ui.UseState(c, "")
	updates := ui.UseState(c, true)
	terms := ui.UseState(c, control.CheckUnchecked)
	errs := ui.UseState(c, signupErrors{})

	emailRef := ui.Use[ui.Ref](c)
	passRef := ui.Use[ui.Ref](c)
	termsRef := ui.Use[ui.Ref](c)

	submit := func() {
		var next signupErrors
		var firstInvalid *ui.Ref

		e := strings.TrimSpace(email.Peek())
		p := password.Peek()
		if !strings.Contains(e, "@") || !strings.Contains(e, ".") {
			next.Email = "Enter a valid email address."
			firstInvalid = emailRef
		}
		if len(p) < 8 {
			next.Password = "Password must be at least 8 characters."
			if firstInvalid == nil {
				firstInvalid = passRef
			}
		}
		if terms.Peek() != control.CheckChecked {
			next.Terms = "You must accept the terms to continue."
			if firstInvalid == nil {
				firstInvalid = termsRef
			}
		}

		errs.Set(next)
		if firstInvalid != nil {
			firstInvalid.Focus()
			return
		}
		onCreate(e, p, updates.Peek())
	}

	curErr := errs.Get(c)
	fieldBorder := func(invalid bool) ui.Color {
		if invalid {
			return ui.Hex(0xEF4444)
		}
		return ui.Hex(0x334155)
	}

	ui.Col(c).W(ui.Px(340)).Gap(14).PadAll(20).Radius(10).
		Bg(ui.Hex(0x0F172A)).Border(ui.Stroke(1, ui.Hex(0x1E293B))).
		Body(func() {
			control.FormField(c, func(c *ui.Ctx, p control.FormFieldParts) {
				p.Root.Gap(4)
				p.Label().Body(func() {
					ui.Text(c, "Email *", ui.TextStyle{Size: 12, Weight: 500})
				})
				p.BindControl(
					edit.TextInput(c, email, edit.TextInputOpts{
						Purpose:     input.TextPurposeEmail,
						Placeholder: "you@example.com",
						Invalid:     p.Invalid,
						Style:       ui.TextStyle{Size: 13},
						OnSubmit:    func(string) { passRef.Focus() },
					}).W(ui.Fill).PadXY(10, 7).Radius(6).Border(ui.Stroke(1, fieldBorder(p.Invalid))),
				).Ref(emailRef)
				if p.HasError {
					p.Error().Body(func() {
						ui.Text(c, curErr.Email, ui.TextStyle{Size: 11}).Fg(ui.Hex(0xEF4444))
					})
				}
			}, control.FormFieldOpts{Label: "Email", Error: curErr.Email, Required: true})

			control.FormField(c, func(c *ui.Ctx, p control.FormFieldParts) {
				p.Root.Gap(4)
				p.Label().Body(func() {
					ui.Text(c, "Password *", ui.TextStyle{Size: 12, Weight: 500})
				})
				p.BindControl(
					edit.TextInput(c, password, edit.TextInputOpts{
						Purpose:     input.TextPurposePassword,
						Password:    true,
						Placeholder: "At least 8 characters",
						Invalid:     p.Invalid,
						Style:       ui.TextStyle{Size: 13},
						OnSubmit:    func(string) { submit() },
					}).W(ui.Fill).PadXY(10, 7).Radius(6).Border(ui.Stroke(1, fieldBorder(p.Invalid))),
				).Ref(passRef)
				if p.HasError {
					p.Error().Body(func() {
						ui.Text(c, curErr.Password, ui.TextStyle{Size: 11}).Fg(ui.Hex(0xEF4444))
					})
				}
			}, control.FormFieldOpts{Label: "Password", Error: curErr.Password, Required: true})

			control.Switch(c, updates, func(c *ui.Ctx, h ui.Node, on bool) {
				bg := ui.Hex(0x334155)
				if on {
					bg = ui.Hex(0x2563EB)
				}
				h.Gap(8).Cross(ui.AlignCenter).Body(func() {
					ui.Box(c).Size(ui.Px(32), ui.Px(18)).Radius(9).Bg(bg)
					ui.Text(c, "Send release notes", ui.TextStyle{Size: 12})
				})
			}, control.SwitchOpts{Label: "Send release notes"})

			control.FormField(c, func(c *ui.Ctx, p control.FormFieldParts) {
				p.Root.Gap(4)
				p.BindControl(
					control.Checkbox(c, terms, func(c *ui.Ctx, h ui.Node, st control.CheckState) {
						checked := st == control.CheckChecked
						boxBg := ui.Transparent()
						if checked {
							boxBg = ui.Hex(0x2563EB)
						}
						h.Gap(8).Cross(ui.AlignCenter).Body(func() {
							ui.Box(c).Size(ui.Px(16), ui.Px(16)).Radius(4).Center().
								Bg(boxBg).Border(ui.Stroke(1, fieldBorder(p.Invalid))).
								Body(func() {
									if checked {
										ui.Text(c, "✓", ui.TextStyle{Size: 11}).Fg(ui.Hex(0xFFFFFF))
									}
								})
							ui.Text(c, "I agree to the Terms of Service", ui.TextStyle{Size: 12})
						})
					}, control.CheckboxOpts{
						Label:   "I agree to the Terms of Service",
						Invalid: p.Invalid,
					}),
				).Ref(termsRef)
				if p.HasError {
					p.Error().Body(func() {
						ui.Text(c, curErr.Terms, ui.TextStyle{Size: 11}).Fg(ui.Hex(0xEF4444))
					})
				}
			}, control.FormFieldOpts{Label: "Terms of Service", Error: curErr.Terms, Required: true})

			control.Button(c, submit, control.ButtonOpts{Label: "Create Account"}).
				W(ui.Fill).Center().PadXY(14, 9).Radius(6).
				Bg(ui.Hex(0x2563EB)).
				Interactive(ui.Interactive{
					Hover:  ui.Visual{}.Bg(ui.Hex(0x1D4ED8)),
					Spring: ui.SpringSnappy(),
				}).
				Body(func() {
					ui.Text(c, "Create Account", ui.TextStyle{Size: 13, Weight: 600}).Fg(ui.Hex(0xFFFFFF))
				})
		})
}
```

## Common Pitfalls

- **Omitting `st.OnTextLayout` in custom `Render`:** Caret rects, selection highlights, pointer hit-testing, and OS IME candidate positioning all depend on `st.OnTextLayout`. Prefer `RenderText` on `TextInput` unless you truly need custom chrome.
- **Unbounded `TextArea` with `Scroll`:** Always constrain `TextArea`'s height (`.H(ui.Px(...))` or `.Fill()`) so the scrollport stays bounded instead of expanding to `1e6` DIPs.
- **Reading `value.Get(c)` in the parent scope:** Read the draft with `value.Peek()` inside submit handlers (as `SignupForm` does above) so typing stays isolated to the input's inner scope.
- **Explicit zero bounds on `NumberInput`:** Pair `Min: 0`, `Max: 0`, or `Precision: 0` with `HasMin: true`, `HasMax: true`, or `HasPrecision: true`.

Full `TextBuffer` methods, option fields, context-menu hooks, and macOS/Windows/Linux shortcut tables: [`kit/edit` API Reference](/reference/kit/edit).

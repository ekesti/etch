+++
title = "Text Editing (kit/edit)"
nav_title = "Text Editing"
description = "UTF-16 IME TextBuffer, single-line TextInput, multiline TextArea, NumberInput, and validated form composition in kit/edit."
+++

# Text Editing (`kit/edit`)

Headless UTF-16 IME text and numeric editors (`ekesti.dev/etch/kit/edit`) :badge[L3]{variant="accent"} :badge[UTF-16 IME]{variant="tip"}. See [Headless Kit](./index.md) for composition patterns and [Text and Rich Text](../core/text-and-rich-text.md) for shaping fundamentals.

Desktop editing backed by [`gfx/text`](../core/text-and-rich-text.md) shaping, UTF-16 IME (`input.TextInputClient`), char/word/line pointer selection, clipboard, context menus, and undo/redo coalescing.

## `edit.TextBuffer`

Reusable controller implementing `input.TextInputClient` (pass via `opts.Buffer` or let `TextInput`/`TextArea` manage one).

::param-field
+++
name = "Multiline"
type = 'bool'
default = "false"
+++
Normalizes `\r\n`/`\r` to `\n`; strips newlines when `false`.
::

::param-field
+++
name = "ReadOnly"
type = 'bool'
default = "false"
+++
Blocks mutating edits while preserving selection and copy.
::

::param-field
+++
name = "MaxLength"
type = 'int'
default = "0 (unlimited)"
+++
Max length in Unicode runes.
::

::param-field
+++
name = "MaskChar"
type = 'rune'
default = "0"
+++
Masks `DisplayText()` (e.g. `'•'`) while preserving real `Text()`.
::

::param-field
+++
name = "MaxUndo"
type = 'int'
default = "100"
+++
Max undo deltas (`< 0` disables undo).
::

::param-field
+++
name = "Filter / OnChange"
type = 'func(string) string / func(string)'
+++
Incoming text filter and mutation callback.
::

- **Large-doc scaling**: Unmasked multiline buffers automatically switch to incremental `ui.TextSource` at `>= 4096` UTF-16 units, and paragraph-cached `text.DocLayout` at `>= 16 KB` with newlines.
- **Undo and IME**: Contiguous single-char edits coalesce; group programmatic changes with `BeginTransaction()` / `CommitHistory()`. IME commits produce one clean undo step.

## `edit.TextInput` and `edit.TextArea`

```go [text_signatures.go]
func TextInput(c *ui.Ctx, value *ui.State[string], opts ...TextInputOpts) ui.Node
func TextArea(c *ui.Ctx, value *ui.State[string], opts ...TextAreaOpts) ui.Node
```

Both bind bidirectionally to `value` inside an inner `ui.Memo` and return the root node (`Row` / `Col`).

| Option | Applies To | Behavior |
| --- | --- | --- |
| `Buffer *TextBuffer` | Both | External buffer (unset opts never clobber caller-set fields) |
| `Purpose`, `Password`, `MaskChar` | `TextInput` | IME/AT hint; masks text (`'•'`), sets `AccessPassword`, blocks Cut/Copy |
| `Dir`, `Placeholder`, `Style` | Both | Text direction, placeholder, base font style (auto-scaled by `c.TextScale()`) |
| `AcceptTab`, `NoWrap`, `Scroll` | `TextArea` | Inserts `\t`, disables soft wrap, attaches GPU scrolling following caret |
| `OnSubmit`, `OnCancel`, `OnTextInput` | Both | `OnSubmit`: :kbd[Enter] (`TextInput`) / :kbd[⌘] :kbd[Enter] or :kbd[Ctrl] :kbd[Enter] (`TextArea`); `OnCancel`: :kbd[Esc]; `OnTextInput`: raw text event hook |
| `Render`, `RenderText`, `RenderContextMenu` | `Render`/`RenderContextMenu` (Both), `RenderText` (`TextInput`) | `RenderText` customizes only the text node (e.g. `ui.RichText` query highlighting or `RoleComboBox` access) while preserving built-in selection, IME underlines, `TranslateX(-ScrollX)`, caret blink, and `OnTextLayout`; `Render` replaces the full inner renderer |

:::accordion
::accordion-item{title="Platform keyboard shortcuts (TextInput and TextArea)"}
| Action | macOS | Windows / Linux |
| --- | --- | --- |
| Word move / delete | :kbd[⌥] :kbd[←] / :kbd[→], :kbd[⌥] :kbd[Backspace] / :kbd[Delete] | :kbd[Ctrl] :kbd[←] / :kbd[→], :kbd[Ctrl] :kbd[Backspace] / :kbd[Delete] |
| Line start / end | :kbd[⌘] :kbd[←] / :kbd[→], :kbd[Home] / :kbd[End] | :kbd[Home] / :kbd[End] |
| Document start / end | :kbd[⌘] :kbd[↑] / :kbd[↓], :kbd[⌘] :kbd[Home] / :kbd[End] | :kbd[Ctrl] :kbd[Home] / :kbd[End] |
| Emacs bindings | :kbd[Ctrl] :kbd[A] / :kbd[E] / :kbd[B] / :kbd[F] / :kbd[P] / :kbd[N] / :kbd[D] / :kbd[H] / :kbd[K] | — |
| Clipboard / Select All | :kbd[⌘] :kbd[X] / :kbd[C] / :kbd[V] / :kbd[A] | :kbd[Ctrl] :kbd[X] / :kbd[C] / :kbd[V] / :kbd[A] |
| Undo / Redo | :kbd[⌘] :kbd[Z] / :kbd[⌘] :kbd[⇧] :kbd[Z] | :kbd[Ctrl] :kbd[Z] / :kbd[Ctrl] :kbd[⇧] :kbd[Z] / :kbd[Ctrl] :kbd[Y] |
| Context menu | Right-click, :kbd[Ctrl]+Click, :kbd[⇧] :kbd[F10], `KeyContextMenu` | Right-click, :kbd[⇧] :kbd[F10], `KeyContextMenu` |

Caret blinking pauses while selecting, dragging, unfocused, or under `ReduceMotion`.
::
:::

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

::

## `edit.NumberInput`

```go [number_input_sig.go]
func NumberInput(
	c *ui.Ctx,
	value *ui.State[float64],
	render func(c *ui.Ctx, parts NumberInputParts),
	opts ...NumberInputOpts,
) ui.Node
```

Lazy `*Parts` numeric stepper (`Input()`, `IncrementBtn()`, `DecrementBtn()`, `ScrubHandle()`) with `RoleStepper` AT support, wheel stepping, and horizontal drag scrubbing.

::param-field
+++
name = "Min / Max / HasMin / HasMax"
type = 'float64 / bool'
+++
Numeric bounds (`HasMin`/`HasMax` enable explicit `0`).
::

::param-field
+++
name = "Step / LargeStep"
type = 'float64'
default = "1 / 10*Step"
+++
:kbd[↑] / :kbd[↓] and :kbd[PageUp] / :kbd[PageDown] increments.
::

::param-field
+++
name = "Precision / HasPrecision"
type = 'int / bool'
+++
Fixed decimal places (`HasPrecision: true, Precision: 0` for integers).
::

::param-field
+++
name = "NoClampOnBlur"
type = 'bool'
default = "false"
+++
Disables revert-invalid / clamp-to-bounds on blur.
::

::param-field
+++
name = "AllowWheel / AllowScrub / ScrubSensitivity"
type = 'bool / float64'
default = "4 DIPs/step"
+++
Wheel stepping and drag scrubbing on `ScrubHandle()` (:kbd[Shift]: `LargeStep`, :kbd[Alt]: `0.1*Step`).
::

::param-field
+++
name = "Format / Parse / ValueText"
type = 'funcs'
+++
Custom display formatting, parsing, and spoken AT value text.
::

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

## Recipe: Validated Form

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

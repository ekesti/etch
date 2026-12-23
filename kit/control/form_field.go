package control

import (
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// FormFieldOpts configures a headless FormField coordinator linking Label,
// Control, Description, and Error nodes with A11y relationships and focus forwarding.
type FormFieldOpts struct {
	// Label is the field's accessible name, exposed on the field root
	// (RoleGroup). When empty, the Label() slot's subtree is linked to the bound
	// control through DescribedBy so assistive technology still reads it.
	Label string
	// Description and Error enable the Description() / Error() slots; a
	// non-empty Error also marks the bound control invalid.
	Description string
	Error       string
	Required    bool
	Disabled    bool
	Invalid     bool
	TestID      string
	NoLiveError bool // disables c.Alert announcements on non-empty Error transitions
}

// FormFieldParts exposes lazy slot builders and BindControl for composing any L3
// control inside a FormField in caller-defined visual order without duplicating A11y wiring.
type FormFieldParts struct {
	Root            ui.Node
	Label           func() ui.Node
	Description     func() ui.Node
	Error           func() ui.Node
	LabelText       string
	DescriptionText string
	ErrorText       string
	LabelRef        *ui.Ref
	DescRef         *ui.Ref
	ErrorRef        *ui.Ref
	ControlRef      *ui.Ref
	HasDescription  bool
	HasError        bool
	Invalid         bool
	Required        bool
	Disabled        bool
	BindControl     func(ui.Node) ui.Node
}

type formFieldCtrl struct {
	labelRef   ui.Ref
	controlRef ui.Ref
	descRef    ui.Ref
	errorRef   ui.Ref
	lastAnnErr string
	hasAnnErr  bool
}

// FormField links Label, Control, Description, and Error into an accessible field
// container: clicking Label focuses the bound control, Description links via
// DescribedBy, Error links via ErrorMessage + AccessInvalid, and error transitions
// emit alerts unless NoLiveError is set. Call p.Label(), p.BindControl(...),
// p.Description(), and p.Error() in the desired layout order; call p.Label()
// before p.BindControl(...) so the label link is wired when Opts.Label is empty.
func FormField(
	c *ui.Ctx,
	render func(c *ui.Ctx, p FormFieldParts),
	opts ...FormFieldOpts,
) ui.Node {
	var o FormFieldOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	liveErr := !o.NoLiveError
	invalid := o.Invalid || o.Error != ""
	hasDesc := o.Description != ""
	hasErr := o.Error != ""

	var root ui.Node
	ui.Scope(c, func(c *ui.Ctx) {
		ctrl := ui.Use[formFieldCtrl](c)

		if liveErr {
			if o.Error != "" && (!ctrl.hasAnnErr || ctrl.lastAnnErr != o.Error) {
				ctrl.lastAnnErr = o.Error
				ctrl.hasAnnErr = true
				c.Alert(o.Error)
			} else if o.Error == "" {
				ctrl.lastAnnErr = ""
				ctrl.hasAnnErr = false
			}
		}

		root = ui.Col(c)
		if o.Disabled {
			root = root.Disabled(true)
		}
		if o.Label != "" {
			var states input.AccessStates
			if o.Disabled {
				states |= input.AccessDisabled
			}
			root = root.Access(ui.Access{
				Role:   input.RoleGroup,
				Label:  o.Label,
				TestID: o.TestID,
				States: states,
			})
		} else if o.TestID != "" {
			root = root.TestID(o.TestID)
		}
		labelBuilt := false

		var descRef *ui.Ref
		if hasDesc {
			descRef = &ctrl.descRef
		}
		var errRef *ui.Ref
		if hasErr {
			errRef = &ctrl.errorRef
		}

		root.Body(func() {
			parts := FormFieldParts{
				Root: root,
				Label: func() ui.Node {
					labelBuilt = true
					lblH := ui.Row(c).
						Ref(&ctrl.labelRef).
						OnClick(func(*ui.InputEvent) {
							if !o.Disabled {
								ctrl.controlRef.Focus()
							}
						})
					if !o.Disabled {
						lblH = lblH.Cursor(input.CursorPointer)
					}
					return lblH
				},
				Description: func() ui.Node {
					if !hasDesc {
						return ui.Node{}
					}
					var descH ui.Node
					ui.Key(c, "desc", func() {
						descH = ui.Row(c).Ref(&ctrl.descRef)
					})
					return descH
				},
				Error: func() ui.Node {
					if !hasErr {
						return ui.Node{}
					}
					var errH ui.Node
					ui.Key(c, "error", func() {
						errH = ui.Row(c).
							Ref(&ctrl.errorRef).
							Access(ui.Access{
								Role:  input.RoleAlert,
								Label: o.Error,
							})
					})
					return errH
				},
				LabelText:       o.Label,
				DescriptionText: o.Description,
				ErrorText:       o.Error,
				LabelRef:        &ctrl.labelRef,
				DescRef:        descRef,
				ErrorRef:       errRef,
				ControlRef:     &ctrl.controlRef,
				HasDescription: hasDesc,
				HasError:       hasErr,
				Invalid:        invalid,
				Required:       o.Required,
				Disabled:       o.Disabled,
				BindControl: func(h ui.Node) ui.Node {
					h = h.Ref(&ctrl.controlRef)
					if o.Label == "" && labelBuilt {
						h = h.AddDescribedBy(&ctrl.labelRef)
					}
					if hasDesc {
						h = h.AddDescribedBy(&ctrl.descRef)
					}
					if invalid {
						h = h.SetInvalid(true)
						if hasErr {
							h = h.AddErrorMessage(&ctrl.errorRef)
						}
					}
					return h
				},
			}
			if render != nil {
				render(c, parts)
			}
		})
	})
	return root
}

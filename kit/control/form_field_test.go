package control_test

import (
	"testing"
	"time"

	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/kit/control"
	"ekesti.dev/etch/kit/edit"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestFormFieldFocusForwardDescribedByErrorAndLiveAlert(t *testing.T) {
	t.Parallel()
	email := ui.NewState("")
	errMsg := ui.NewState("")

	var inpRef *ui.Ref

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Fill, ui.Fill).PadAll(12).Body(func() {
			control.FormField(c, func(c *ui.Ctx, p control.FormFieldParts) {
				p.Label().TestID("ff-label").Size(ui.Hug, ui.Px(20)).Body(func() {
					ui.Text(c, "Email address", text.Style{Size: 13})
				})
				inpRef = ui.Use[ui.Ref](c)
				p.BindControl(edit.TextInput(c, email, edit.TextInputOpts{
					Label:  "Email address",
					TestID: "ff-input",
				})).Ref(inpRef).Size(ui.Px(220), ui.Px(28))
				if p.HasDescription {
					p.Description().TestID("ff-desc").Body(func() {
						ui.Text(c, "We never share your email.", text.Style{Size: 11})
					})
				}
				if p.HasError {
					p.Error().TestID("ff-err").Body(func() {
						ui.Text(c, errMsg.Get(c), text.Style{Size: 11})
					})
				}
			}, control.FormFieldOpts{
				Label:       "Email address",
				Description: "We never share your email.",
				Error:       errMsg.Get(c),
				TestID:      "ff-root",
			})
		})
	}, uitest.TestRootOpts{Width: 320, Height: 180, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.SetAccessibility(true)
	tv.StepFrame(0)

	// Verify caller-defined vertical layout order: Label -> Control -> Description.
	lbl := tv.MustFindByTestID(t, "ff-label")
	inp := tv.MustFindByTestID(t, "ff-input")
	desc := tv.MustFindByTestID(t, "ff-desc")
	if !(lbl.Bounds.Y < inp.Bounds.Y && inp.Bounds.Y < desc.Bounds.Y) {
		t.Fatalf("expected vertical order Label(%.1f) < Input(%.1f) < Description(%.1f)",
			lbl.Bounds.Y, inp.Bounds.Y, desc.Bounds.Y)
	}
	tv.Click(lbl)
	tv.StepFrame(16 * time.Millisecond)
	if !inpRef.IsFocused(nil) {
		t.Fatalf("clicking FormField label did not focus bound input")
	}

	tree := tv.AccessTree()
	var inpAX *uitest.AccessNode
	for i := range tree.Nodes {
		if tree.Nodes[i].ID == inp.ID {
			inpAX = &tree.Nodes[i]
			break
		}
	}
	if inpAX == nil || len(inpAX.DescribedBy) != 1 || inpAX.DescribedBy[0] != desc.ID {
		t.Fatalf("expected Input DescribedBy=[%d], got %+v", desc.ID, inpAX)
	}
	if inpAX.States&input.AccessInvalid != 0 {
		t.Fatal("did not expect AccessInvalid before error")
	}

	// Setting error sets AccessInvalid, ErrorMessage, and announces alert cleanly.
	tv.ClearAnnouncements()
	errMsg.Set("Invalid email")
	tv.StepFrame(16 * time.Millisecond)

	errNode := tv.MustFindByTestID(t, "ff-err")
	if !(desc.Bounds.Y < errNode.Bounds.Y) {
		t.Fatalf("expected Description(%.1f) < Error(%.1f)", desc.Bounds.Y, errNode.Bounds.Y)
	}
	tree = tv.AccessTree()
	inpAX = nil
	for i := range tree.Nodes {
		if tree.Nodes[i].ID == inp.ID {
			inpAX = &tree.Nodes[i]
			break
		}
	}
	if inpAX == nil || inpAX.States&input.AccessInvalid == 0 || len(inpAX.ErrorMessage) != 1 || inpAX.ErrorMessage[0] != errNode.ID {
		t.Fatalf("expected AccessInvalid + ErrorMessage=[%d], got %+v", errNode.ID, inpAX)
	}
	alerts := tv.Alerts()
	if len(alerts) != 1 || alerts[0] != "Invalid email" {
		t.Fatalf("expected live alert [Invalid email], got %v", alerts)
	}
}

func TestFormFieldPartsExposesTextStringsAndRadioDirRTL(t *testing.T) {
	t.Parallel()
	var gotLabel, gotDesc, gotErr string
	active := ui.NewState("A")
	var refs [2]*ui.Ref

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Fill().Body(func() {
			control.FormField(c, func(c *ui.Ctx, p control.FormFieldParts) {
				gotLabel = p.LabelText
				gotDesc = p.DescriptionText
				gotErr = p.ErrorText
				p.Root.Body(func() {
					p.Label()
					p.Description()
					p.Error()
				})
			}, control.FormFieldOpts{
				Label:       "Workspace",
				Description: "Visible to team members",
				Error:       "Name is required",
				NoLiveError: true,
			})

			control.RadioGroup(c, active, []string{"A", "B"}, func(c *ui.Ctx, h ui.Node, item string, st control.RadioItemState) {
				refs[st.Index] = ui.Use[ui.Ref](c)
				h.Ref(refs[st.Index]).Size(ui.Px(40), ui.Px(24))
			}, control.RadioGroupOpts[string]{Dir: ui.DirAuto})
		})
	}, uitest.TestRootOpts{Width: 240, Height: 120, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	if gotLabel != "Workspace" || gotDesc != "Visible to team members" || gotErr != "Name is required" {
		t.Fatalf("FormFieldParts text = (%q, %q, %q)", gotLabel, gotDesc, gotErr)
	}

	// RadioGroup DirAuto inherits Env.RightToLeft -> ArrowLeft advances A -> B.
	tv.SetRTL(true)
	refs[0].Focus()
	tv.StepFrame(16 * time.Millisecond)
	tv.PressKey(input.KeyLeft)
	if active.Peek() != "B" {
		t.Fatalf("RTL RadioGroup ArrowLeft = %q, want B", active.Peek())
	}
}

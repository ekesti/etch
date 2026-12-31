package overlay_test

import (
	"testing"
	"time"

	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/os/content"
	osinput "ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/kit/overlay"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/internal/uibridge"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

type mockFlyout struct {
	host           *mockFlyoutHost
	spec           content.FlyoutSpec
	ct             content.Content
	conn           *content.Conn
	shown          bool
	showFocus      bool
	focused        int
	setAnchorCalls int
	closed         bool
	hasRelBounds   bool
	relBounds      [4]float64
	onBeforeClose  []func() bool
	onClosed       []func()
}

func (f *mockFlyout) Show(takeFocus bool) {
	if f.conn != nil && f.conn.Fit != nil {
		f.conn.Fit()
	}
	f.shown = true
	f.showFocus = takeFocus
	if takeFocus {
		f.focused++
	}
}
func (f *mockFlyout) Focus() {
	f.focused++
}
func (f *mockFlyout) CanSetAnchor() bool {
	return f.host == nil || !f.host.disableSetAnchor
}
func (f *mockFlyout) RelativeBounds() ([4]float64, bool) {
	return f.relBounds, f.hasRelBounds
}
func (f *mockFlyout) SetAnchor(a [4]float64) {
	f.setAnchorCalls++
	f.spec.Anchor = a
}
func (f *mockFlyout) Invalidate() {
	if !f.closed && f.conn != nil {
		if f.conn.Changed != nil {
			f.conn.Changed()
		}
		if f.conn.Fit != nil {
			f.conn.Fit()
		}
	}
}
func (f *mockFlyout) Close() {
	if f.closed {
		return
	}
	for _, fn := range append([]func() bool{}, f.onBeforeClose...) {
		if !fn() {
			return
		}
	}
	f.closed = true
	cbs := append([]func(){}, f.onClosed...)
	for _, fn := range cbs {
		fn()
	}
}
func (f *mockFlyout) OnBeforeClose(fn func() bool) {
	f.onBeforeClose = append(f.onBeforeClose, fn)
}
func (f *mockFlyout) OnClosed(fn func()) {
	f.onClosed = append(f.onClosed, fn)
}
func (f *mockFlyout) sendKey(k input.Key) {
	if f.conn != nil && f.conn.Event != nil {
		f.conn.Event(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: k})
	}
	if f.conn != nil && f.conn.Fit != nil {
		f.conn.Fit()
	}
}
func (f *mockFlyout) sendHover(x, y float64) {
	if f.conn != nil && f.conn.Event != nil {
		f.conn.Event(osinput.SurfaceEvent{Kind: osinput.PointerMove, X: x, Y: y})
	}
	if f.conn != nil && f.conn.Fit != nil {
		f.conn.Fit()
	}
}

type mockFlyoutHost struct {
	opened           []*mockFlyout
	disableSetAnchor bool
}

func (h *mockFlyoutHost) open(spec content.FlyoutSpec, ct content.Content) content.Flyout {
	mf := &mockFlyout{host: h, spec: spec, ct: ct}
	mf.conn = &content.Conn{
		Env:      content.Env{Scale: 1, ShowsMaterial: spec.Material},
		FitWidth: func() (float64, float64) { return 0, 400 },
		ContentSize: func(w, h float64) {
			if surf, ok := ct.(*rt.Surface); ok && w > 0 && h > 0 {
				surf.Resize(float32(w), float32(h), 1)
			}
		},
	}
	ct.AttachContent(mf.conn)
	h.opened = append(h.opened, mf)
	return mf
}

func (h *mockFlyoutHost) active() []*mockFlyout {
	var out []*mockFlyout
	for _, f := range h.opened {
		if !f.closed {
			out = append(out, f)
		}
	}
	return out
}

func TestMenuOSFlyoutRootSubmenuKeyboardAndDismiss(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	var picked []string
	var lastContainerSt overlay.OverlayState
	var exportSubOpen bool
	var dismissReasons []focus.DismissReason

	host := &mockFlyoutHost{}

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		items := []overlay.MenuItem{
			{ID: "open", Kind: overlay.MenuAction, Label: "Open"},
			{
				ID:    "export",
				Kind:  overlay.MenuSubmenu,
				Label: "Export",
				Children: []overlay.MenuItem{
					{ID: "csv", Kind: overlay.MenuAction, Label: "CSV"},
					{ID: "pdf", Kind: overlay.MenuAction, Label: "PDF"},
				},
			},
			{ID: "quit", Kind: overlay.MenuAction, Label: "Quit"},
		}
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			overlay.Menu(c, open, items,
				func(c *ui.Ctx, h ui.Node, _ bool) {
					h.Pos(24, 16).Size(ui.Px(90), ui.Px(28)).Body(func() {
						ui.Text(c, "File", text.Style{Size: 13})
					})
				},
				func(c *ui.Ctx, h ui.Node, item overlay.MenuItem, st overlay.MenuRenderItemState) {
					if item.ID == "export" {
						exportSubOpen = st.SubmenuOpen
					}
					h.Size(ui.Px(160), ui.Px(24)).Body(func() {
						ui.Text(c, item.Label, text.Style{Size: 13})
					})
				},
				overlay.MenuOpts{
					Label:            "FileMenu",
					Flyout:           true,
					FlyoutMaterial:   true,
					FlyoutRadius:     10,
					FlyoutFadeIn:     true,
					FlyoutSubmenuPad: 5,
					RenderContainer: func(_ *ui.Ctx, h ui.Node, st overlay.OverlayState) {
						lastContainerSt = st
						h.PadAll(4)
					},
					OnSelect: func(it overlay.MenuItem) {
						picked = append(picked, it.ID)
					},
					OnDismiss: func(r focus.DismissReason) {
						dismissReasons = append(dismissReasons, r)
					},
				},
			)
		})
	}, uitest.TestRootOpts{Width: 420, Height: 320, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	uibridge.Surface(tv.Root()).AttachContent(&content.Conn{Env: uibridge.Surface(tv.Root()).Env(), Flyout: host.open})
	tv.StepFrame(0)

	// Click trigger to open root OS flyout.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, Button: input.ButtonPrimary, X: 40, Y: 26})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, Button: input.ButtonPrimary, X: 40, Y: 26})
	tv.StepFrame(0)
	if !open.Peek() {
		t.Fatal("expected menu open after clicking trigger")
	}
	if len(host.active()) != 1 {
		t.Fatalf("expected 1 active flyout, got %d", len(host.active()))
	}
	rootFl := host.active()[0]
	if rootFl.spec.Side != uint8(ui.AnchorBottom) || rootFl.spec.Align != uint8(ui.AnchorStart) || !rootFl.spec.Focusable || !rootFl.spec.Shadow || !rootFl.spec.Material || rootFl.spec.Radius != 10 || !rootFl.spec.FadeIn {
		t.Fatalf("unexpected root flyout spec: %+v", rootFl.spec)
	}
	if rootFl.spec.Anchor != ([4]float64{24, 16, 90, 28}) {
		t.Fatalf("unexpected root flyout anchor: %+v", rootFl.spec.Anchor)
	}
	if !lastContainerSt.InFlyout || !lastContainerSt.HasMaterial || !lastContainerSt.Open {
		t.Fatalf("expected OverlayState{Open:true, InFlyout:true, HasMaterial:true}, got %+v", lastContainerSt)
	}

	// ArrowDown to "Open" (idx 0), ArrowDown to "Export" (idx 1), ArrowRight opens cascading submenu flyout.
	rootFl.sendKey(input.KeyDown)
	rootFl.sendKey(input.KeyDown)
	rootFl.sendKey(input.KeyRight)
	if len(host.active()) != 2 {
		t.Fatalf("expected 2 active flyouts after ArrowRight on submenu, got %d", len(host.active()))
	}
	if !exportSubOpen {
		t.Fatal("expected parent submenu row to receive SubmenuOpen=true")
	}
	subFl := host.active()[1]
	if subFl.spec.Parent != rootFl {
		t.Fatalf("expected submenu flyout Parent == rootFl")
	}
	if subFl.spec.Side != uint8(ui.AnchorRight) || subFl.spec.Align != uint8(ui.AnchorStart) {
		t.Fatalf("expected submenu Side=AnchorRight Align=AnchorStart, got (%d, %d)", subFl.spec.Side, subFl.spec.Align)
	}
	// Parent row is at Y=4+24=28, H=24; with FlyoutSubmenuPad=5 -> Y=23, H=34!
	if subFl.spec.Anchor[1] != 23 || subFl.spec.Anchor[3] != 34 {
		t.Fatalf("expected submenu anchor shifted by FlyoutSubmenuPad=5 (Y=23, H=34), got %+v", subFl.spec.Anchor)
	}

	// ArrowLeft in submenu closes submenu flyout and returns focus to rootFl.
	prevFocus := rootFl.focused
	subFl.sendKey(input.KeyLeft)
	if len(host.active()) != 1 || !subFl.closed {
		t.Fatalf("expected ArrowLeft to close submenu flyout, active=%d", len(host.active()))
	}
	if rootFl.focused <= prevFocus {
		t.Fatalf("expected ArrowLeft to refocus parent flyout")
	}

	// Reopen submenu with ArrowRight, ArrowDown to PDF, Enter selects PDF and closes all flyouts.
	rootFl.sendKey(input.KeyRight)
	if len(host.active()) != 2 {
		t.Fatalf("expected 2 active flyouts on reopen, got %d", len(host.active()))
	}
	subFl2 := host.active()[1]
	subFl2.sendKey(input.KeyDown)
	subFl2.sendKey(input.KeyEnter)
	tv.StepFrame(0)

	if len(picked) != 1 || picked[0] != "pdf" {
		t.Fatalf("expected picked=[pdf], got %v", picked)
	}
	if open.Peek() || len(host.active()) != 0 {
		t.Fatalf("expected all flyouts closed after selection, open=%v active=%d", open.Peek(), len(host.active()))
	}
	if len(dismissReasons) == 0 || dismissReasons[len(dismissReasons)-1] != focus.DismissSelection {
		t.Fatalf("expected DismissSelection, got %v", dismissReasons)
	}
}

func TestContextMenuOSFlyoutOutsideDismissEscapeAndFallback(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	var dismissReasons []focus.DismissReason
	var containerSt overlay.OverlayState
	host := &mockFlyoutHost{}

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		items := []overlay.MenuItem{
			{ID: "cut", Kind: overlay.MenuAction, Label: "Cut"},
			{ID: "copy", Kind: overlay.MenuAction, Label: "Copy"},
		}
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			overlay.ContextMenu(c, items,
				func(c *ui.Ctx, h ui.Node) {
					h.Pos(10, 10).Size(ui.Px(300), ui.Px(200))
				},
				func(c *ui.Ctx, h ui.Node, item overlay.MenuItem, _ overlay.MenuRenderItemState) {
					h.Size(ui.Px(140), ui.Px(24)).Body(func() {
						ui.Text(c, item.Label, text.Style{Size: 13})
					})
				},
				overlay.ContextMenuOpts{
					Open:           open,
					Label:          "CtxFlyout",
					Flyout:         true,
					FlyoutMaterial: true,
					FlyoutRadius:   8,
					FlyoutFadeIn:   true,
					RenderContainer: func(_ *ui.Ctx, h ui.Node, st overlay.OverlayState) {
						containerSt = st
						h.PadAll(4)
					},
					OnDismiss: func(r focus.DismissReason) {
						dismissReasons = append(dismissReasons, r)
					},
				},
			)
		})
	}, uitest.TestRootOpts{Width: 420, Height: 320, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	uibridge.Surface(tv.Root()).AttachContent(&content.Conn{Env: uibridge.Surface(tv.Root()).Env(), Flyout: host.open})
	tv.StepFrame(0)

	// Right-click at (140, 88) opens ContextMenu OS flyout anchored at (140, 88, 0, 0).
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, Button: input.ButtonSecondary, X: 140, Y: 88})
	tv.StepFrame(0)
	if !open.Peek() || len(host.active()) != 1 {
		t.Fatalf("expected ContextMenu flyout open, open=%v active=%d", open.Peek(), len(host.active()))
	}
	fl := host.active()[0]
	if fl.spec.Anchor != ([4]float64{140, 88, 0, 0}) || fl.spec.Side != uint8(ui.AnchorBottom) || fl.spec.Align != uint8(ui.AnchorStart) {
		t.Fatalf("unexpected context menu flyout anchor/placement: %+v", fl.spec)
	}

	// Simulate OS outside-click dismissal.
	fl.Close()
	tv.StepFrame(0)
	if open.Peek() || len(host.active()) != 0 {
		t.Fatalf("expected outside OS dismissal to close ContextMenu, open=%v active=%d", open.Peek(), len(host.active()))
	}
	if len(dismissReasons) != 1 || dismissReasons[0] != focus.DismissOutside {
		t.Fatalf("expected DismissOutside, got %v", dismissReasons)
	}

	// Reopen and dismiss via Escape key inside flyout.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, Button: input.ButtonSecondary, X: 120, Y: 70})
	tv.StepFrame(0)
	if len(host.active()) != 1 {
		t.Fatalf("expected reopened flyout, got %d", len(host.active()))
	}
	host.active()[0].sendKey(input.KeyEscape)
	tv.StepFrame(0)
	if open.Peek() || len(host.active()) != 0 {
		t.Fatalf("expected Escape to dismiss ContextMenu flyout, open=%v active=%d", open.Peek(), len(host.active()))
	}
	if len(dismissReasons) != 2 || dismissReasons[1] != focus.DismissEscape {
		t.Fatalf("expected DismissEscape, got %v", dismissReasons)
	}

	// Disable flyout opener -> seamless fallback to in-window ui.Portal!
	uibridge.Surface(tv.Root()).AttachContent(&content.Conn{Env: uibridge.Surface(tv.Root()).Env()})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, Button: input.ButtonSecondary, X: 110, Y: 60})
	tv.StepFrame(0)
	if !open.Peek() {
		t.Fatal("expected fallback ContextMenu to open")
	}
	if containerSt.InFlyout || containerSt.HasMaterial {
		t.Fatalf("expected in-window fallback OverlayState{InFlyout:false, HasMaterial:false}, got %+v", containerSt)
	}
	hasMenuRole := false
	if tree, _ := tv.Harness().AccessTree(); tree != nil {
		for _, n := range tree.Nodes {
			if n.Role == input.RoleMenu {
				hasMenuRole = true
				break
			}
		}
	}
	if !hasMenuRole {
		t.Fatal("expected RoleMenu rendered in-window portal during fallback")
	}
}

func TestMenuFlyoutOutsideDismissVetoAndTransition(t *testing.T) {
	t.Parallel()
	open := ui.NewState(true)
	allowDismiss := false
	var vetoReasons []focus.DismissReason
	var containerSt overlay.OverlayState

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		overlay.Menu(c, open, []overlay.MenuItem{{ID: "one", Label: "One"}},
			func(c *ui.Ctx, h ui.Node, _ bool) { h.Pos(10, 10).Size(ui.Px(80), ui.Px(26)) },
			func(c *ui.Ctx, h ui.Node, it overlay.MenuItem, _ overlay.MenuRenderItemState) {
				h.Size(ui.Px(120), ui.Px(24)).Body(func() { ui.Text(c, it.Label, text.Style{Size: 13}) })
			},
			overlay.MenuOpts{
				Flyout:     true,
				Transition: ui.TransitionSpec{Duration: 150 * time.Millisecond},
				OnBeforeDismiss: func(r focus.DismissReason) bool {
					vetoReasons = append(vetoReasons, r)
					return allowDismiss
				},
				RenderContainer: func(c *ui.Ctx, h ui.Node, st overlay.OverlayState) {
					containerSt = st
					h.Bg(ui.Hex(0xFFFFFF))
				},
			},
		)
	}, uitest.TestRootOpts{Width: 320, Height: 240, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	host := tv.EnableFlyouts()
	tv.StepFrame(0)

	if len(host.Opened) != 1 {
		t.Fatalf("expected 1 open flyout, got %d", len(host.Opened))
	}
	if !containerSt.InFlyout || !containerSt.Entering {
		t.Fatalf("expected flyout transition Entering=true, got %+v", containerSt)
	}

	// Outside close vetoed by OnBeforeDismiss -> flyout stays open!
	host.Opened[0].Close()
	tv.StepFrame(16 * time.Millisecond)
	if !open.Peek() || host.Opened[0].Closed {
		t.Fatalf("expected OnBeforeDismiss veto to keep flyout open: open=%v closed=%v", open.Peek(), host.Opened[0].Closed)
	}
	if len(vetoReasons) == 0 || vetoReasons[0] != focus.DismissOutside {
		t.Fatalf("expected DismissOutside veto consultation, got %v", vetoReasons)
	}

	// Allow dismiss -> outside close succeeds.
	allowDismiss = true
	host.Opened[0].Close()
	tv.StepFrame(16 * time.Millisecond)
	if open.Peek() || !host.Opened[0].Closed {
		t.Fatalf("expected outside close after allowing dismiss: open=%v closed=%v", open.Peek(), host.Opened[0].Closed)
	}
}

func TestMenuOSFlyoutReusesSubmenuWindowAcrossSiblings(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	var picked []string
	var renderedSubItems []string
	host := &mockFlyoutHost{}

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		items := []overlay.MenuItem{
			{
				ID:    "export",
				Kind:  overlay.MenuSubmenu,
				Label: "Export",
				Children: []overlay.MenuItem{
					{
						ID:    "nested",
						Kind:  overlay.MenuSubmenu,
						Label: "More Formats",
						Children: []overlay.MenuItem{
							{ID: "epub", Kind: overlay.MenuAction, Label: "EPUB"},
						},
					},
					{ID: "pdf", Kind: overlay.MenuAction, Label: "PDF"},
				},
			},
			{
				ID:    "share",
				Kind:  overlay.MenuSubmenu,
				Label: "Share",
				Children: []overlay.MenuItem{
					{ID: "link", Kind: overlay.MenuAction, Label: "Copy Link"},
					{ID: "mail", Kind: overlay.MenuAction, Label: "Email"},
					{ID: "print", Kind: overlay.MenuAction, Label: "Print"},
				},
			},
		}
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			overlay.Menu(c, open, items,
				func(c *ui.Ctx, h ui.Node, _ bool) {
					h.Pos(20, 12).Size(ui.Px(90), ui.Px(28)).Body(func() {
						ui.Text(c, "Menu", text.Style{Size: 13})
					})
				},
				func(c *ui.Ctx, h ui.Node, item overlay.MenuItem, _ overlay.MenuRenderItemState) {
					if item.ID == "link" || item.ID == "mail" || item.ID == "print" || item.ID == "pdf" {
						renderedSubItems = append(renderedSubItems, item.ID)
					}
					h.Size(ui.Px(160), ui.Px(24)).Body(func() {
						ui.Text(c, item.Label, text.Style{Size: 13})
					})
				},
				overlay.MenuOpts{
					Label:            "SiblingReuse",
					Flyout:           true,
					FlyoutSubmenuPad: 4,
					RenderContainer: func(_ *ui.Ctx, h ui.Node, _ overlay.OverlayState) {
						h.PadAll(4)
					},
					OnSelect: func(it overlay.MenuItem) {
						picked = append(picked, it.ID)
					},
				},
			)
		})
	}, uitest.TestRootOpts{Width: 420, Height: 320, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	uibridge.Surface(tv.Root()).AttachContent(&content.Conn{Env: uibridge.Surface(tv.Root()).Env(), Flyout: host.open})
	tv.StepFrame(0)

	// Open root flyout.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, Button: input.ButtonPrimary, X: 40, Y: 24})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, Button: input.ButtonPrimary, X: 40, Y: 24})
	tv.StepFrame(0)
	if len(host.active()) != 1 {
		t.Fatalf("expected 1 active root flyout, got %d", len(host.active()))
	}
	rootFl := host.active()[0]

	// Hover row 0 ("Export", Y=4..28) -> opens level-1 submenu flyout.
	rootFl.sendHover(50, 16)
	if len(host.active()) != 2 || len(host.opened) != 2 {
		t.Fatalf("expected 2 flyouts after opening Export, active=%d total=%d", len(host.active()), len(host.opened))
	}
	subFl := host.active()[1]
	exportAnchor := subFl.spec.Anchor

	// Open deeper level-2 submenu ("More Formats") inside Export.
	subFl.sendHover(50, 16)
	if len(host.active()) != 3 || len(host.opened) != 3 {
		t.Fatalf("expected 3 flyouts with nested submenu open, active=%d total=%d", len(host.active()), len(host.opened))
	}
	deepFl := host.active()[2]

	// Hover sibling row 1 ("Share", Y=28..52) on rootFl:
	// - level-2 ("More Formats") must close,
	// - level-1 must REUSE subFl in place (no new flyout created!),
	// - subFl anchor must shift down by row height (24px).
	renderedSubItems = renderedSubItems[:0]
	rootFl.sendHover(50, 40)
	if !deepFl.closed {
		t.Fatal("expected deeper level-2 submenu flyout to close when switching sibling level-1 submenu")
	}
	if len(host.active()) != 2 {
		t.Fatalf("expected 2 active flyouts after sibling switch, got %d", len(host.active()))
	}
	if host.active()[1] != subFl || subFl.closed {
		t.Fatal("expected sibling submenu to reuse existing level-1 flyout window")
	}
	if len(host.opened) != 3 {
		t.Fatalf("expected no new flyout allocated on sibling reuse (total opened = %d, want 3)", len(host.opened))
	}
	if subFl.setAnchorCalls == 0 || subFl.spec.Anchor[1] != exportAnchor[1]+24 {
		t.Fatalf("expected reused submenu re-anchored +24px: calls=%d old=%+v new=%+v", subFl.setAnchorCalls, exportAnchor, subFl.spec.Anchor)
	}

	// Hover back and forth 10 times: total opened flyouts must remain 3!
	for i := range 10 {
		if i%2 == 0 {
			rootFl.sendHover(50, 16)
		} else {
			rootFl.sendHover(50, 40)
		}
	}
	if len(host.opened) != 3 {
		t.Fatalf("expected zero new flyouts across 10 sibling hovers, total opened = %d", len(host.opened))
	}

	// ArrowRight focuses the reused "Share" submenu cleanly, ArrowDown + Enter picks "mail".
	prevSubFocus := subFl.focused
	rootFl.sendKey(input.KeyRight)
	if subFl.focused <= prevSubFocus {
		t.Fatalf("expected rootFl ArrowRight to focus reused subFl (before=%d after=%d)", prevSubFocus, subFl.focused)
	}
	subFl.sendKey(input.KeyDown)
	subFl.sendKey(input.KeyEnter)
	tv.StepFrame(0)
	if len(picked) != 1 || picked[0] != "mail" {
		t.Fatalf("expected picked=[mail] from reused submenu, got %v", picked)
	}
	if open.Peek() || len(host.active()) != 0 {
		t.Fatalf("expected all flyouts closed after picking from reused submenu, open=%v active=%d", open.Peek(), len(host.active()))
	}
}

func TestMenuOSFlyoutFallsBackToRemountWhenCannotSetAnchor(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	host := &mockFlyoutHost{disableSetAnchor: true}

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		items := []overlay.MenuItem{
			{
				ID:       "sub1",
				Kind:     overlay.MenuSubmenu,
				Label:    "First",
				Children: []overlay.MenuItem{{ID: "a", Kind: overlay.MenuAction, Label: "A"}},
			},
			{
				ID:       "sub2",
				Kind:     overlay.MenuSubmenu,
				Label:    "Second",
				Children: []overlay.MenuItem{{ID: "b", Kind: overlay.MenuAction, Label: "B"}},
			},
		}
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			overlay.Menu(c, open, items,
				func(c *ui.Ctx, h ui.Node, _ bool) {
					h.Pos(20, 12).Size(ui.Px(90), ui.Px(28)).Body(func() {
						ui.Text(c, "Menu", text.Style{Size: 13})
					})
				},
				func(c *ui.Ctx, h ui.Node, item overlay.MenuItem, _ overlay.MenuRenderItemState) {
					h.Size(ui.Px(140), ui.Px(24)).Body(func() {
						ui.Text(c, item.Label, text.Style{Size: 13})
					})
				},
				overlay.MenuOpts{
					Label:  "NoReposition",
					Flyout: true,
					RenderContainer: func(_ *ui.Ctx, h ui.Node, _ overlay.OverlayState) {
						h.PadAll(4)
					},
				},
			)
		})
	}, uitest.TestRootOpts{Width: 420, Height: 320, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	uibridge.Surface(tv.Root()).AttachContent(&content.Conn{Env: uibridge.Surface(tv.Root()).Env(), Flyout: host.open})
	tv.StepFrame(0)

	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, Button: input.ButtonPrimary, X: 40, Y: 24})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, Button: input.ButtonPrimary, X: 40, Y: 24})
	tv.StepFrame(0)
	rootFl := host.active()[0]

	rootFl.sendHover(50, 16)
	if len(host.active()) != 2 {
		t.Fatalf("expected 2 active flyouts, got %d", len(host.active()))
	}
	firstSub := host.active()[1]

	// With CanSetAnchor()==false, switching siblings must close firstSub and mount a fresh flyout.
	rootFl.sendHover(50, 40)
	if !firstSub.closed {
		t.Fatal("expected first submenu flyout to close when CanSetAnchor() is false")
	}
	if len(host.active()) != 2 || len(host.opened) != 3 {
		t.Fatalf("expected fresh remounted submenu flyout, active=%d total=%d", len(host.active()), len(host.opened))
	}
	if host.active()[1] == firstSub {
		t.Fatal("expected new submenu flyout instance on non-repositionable backend")
	}
}

func TestMenuOSFlyoutSubmenuCloseAndUpwardClampedRelativeBounds(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	host := &mockFlyoutHost{}
	var moveSt, exportSt overlay.MenuRenderItemState

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		items := []overlay.MenuItem{
			{
				ID:    "move",
				Kind:  overlay.MenuSubmenu,
				Label: "Move To",
				Children: []overlay.MenuItem{
					{ID: "g1", Label: "Eng"},
					{ID: "g2", Label: "Jou"},
					{ID: "g3", Label: "Rec"},
					{ID: "g4", Label: "Trav"},
					{ID: "g5", Label: "Mus"},
					{ID: "g6", Label: "Idea"},
					{ID: "g7", Label: "Wor"},
					{ID: "g8", Label: "Evil"},
				},
			},
			{ID: "export", Kind: overlay.MenuAction, Label: "Export"},
		}
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			overlay.Menu(c, open, items,
				func(c *ui.Ctx, h ui.Node, _ bool) {
					h.Pos(20, 10).Size(ui.Px(90), ui.Px(28))
				},
				func(c *ui.Ctx, h ui.Node, item overlay.MenuItem, st overlay.MenuRenderItemState) {
					switch item.ID {
					case "move":
						moveSt = st
					case "export":
						exportSt = st
					}
					h.Size(ui.Px(180), ui.Px(24)).Body(func() {
						ui.Text(c, item.Label, text.Style{Size: 13})
					})
				},
				overlay.MenuOpts{
					Label:  "SheetMenu",
					Flyout: true,
					RenderContainer: func(_ *ui.Ctx, h ui.Node, _ overlay.OverlayState) {
						h.PadAll(4)
					},
				},
			)
		})
	}, uitest.TestRootOpts{Width: 420, Height: 320, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	uibridge.Surface(tv.Root()).AttachContent(&content.Conn{Env: uibridge.Surface(tv.Root()).Env(), Flyout: host.open})
	tv.StepFrame(0)

	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, Button: input.ButtonPrimary, X: 40, Y: 24})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, Button: input.ButtonPrimary, X: 40, Y: 24})
	tv.StepFrame(0)
	rootFl := host.active()[0]

	// Hover "Move To" (Y=4..28) -> opens tall submenu flyout.
	rootFl.sendHover(90, 16)
	if len(host.active()) != 2 {
		t.Fatalf("expected 2 active flyouts, got %d", len(host.active()))
	}
	subFl := host.active()[1]
	// Simulate OS clamping the tall submenu upward so its bottom sits at Y=28
	// (right at the bottom of "Move To", NOT extending 200px downward past "Export").
	subFl.hasRelBounds = true
	subFl.relBounds = [4]float64{184, -172, 180, 200}

	// Move downward onto "Export" (Y=28..52) with slight rightward drift (+10, +24):
	// With the real upward-clamped RelativeBounds, (100, 40) is BELOW the submenu's
	// bottom edge (Y=28), so the submenu closes and hover transfers immediately!
	rootFl.sendHover(100, 40)
	if !subFl.closed || len(host.active()) != 1 {
		t.Fatalf("expected upward-clamped submenu flyout closed immediately, closed=%v active=%d", subFl.closed, len(host.active()))
	}
	if moveSt.Highlighted || moveSt.SubmenuOpen {
		t.Fatalf("Move To should not remain highlighted/open: %+v", moveSt)
	}
	if !exportSt.Highlighted {
		t.Fatalf("Export should be highlighted immediately: %+v", exportSt)
	}
}

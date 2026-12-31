package overlay

import (
	"runtime"
	"strings"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// MenuItemKind distinguishes actionable, toggle, structural, and submenu items.
type MenuItemKind uint8

const (
	MenuAction MenuItemKind = iota
	MenuCheckbox
	MenuRadio
	MenuSeparator
	MenuGroup
	MenuSubmenu
	MenuPalette
)

// MenuItem describes a single entry in a headless Menu, ContextMenu, or MenuBar.
//
// OnSelect runs on activation. OnSelectEvent runs alongside it and receives the
// activating pointer/key event (modifiers, button, position); it is nil when
// the item was activated by assistive technology or MenuRenderItemState.SelectSwatch.
type MenuItem struct {
	ID           string
	Kind         MenuItemKind
	Label        string
	Shortcut     string          // display string (e.g. "⌘X" or "Ctrl+X")
	ShortcutKey  input.Key       // structured shortcut key (e.g. input.KeyX)
	ShortcutMods input.Modifiers // structured shortcut modifiers (e.g. input.ModPrimary)
	// Accelerator is the canonical sys/menu accelerator grammar (e.g.
	// "CmdOrCtrl+X", "Super+Shift+N") so callers building native menus do not
	// need to parse display Shortcut strings.
	Accelerator   string
	Disabled      bool
	Checked       bool
	Swatch        ui.Color
	GroupLabel    string
	Children      []MenuItem
	Data          any
	OnSelect      func()
	OnSelectEvent func(*ui.InputEvent)
}

// NativeAccelerator returns the sys/menu accelerator string for it. When
// Accelerator is set it is returned directly; otherwise ShortcutMods and
// ShortcutKey are formatted into Etch's sys/menu accelerator grammar.
func (it MenuItem) NativeAccelerator() string {
	if it.Accelerator != "" {
		return it.Accelerator
	}
	if it.ShortcutKey == 0 {
		return ""
	}
	name, ok := it.ShortcutKey.Name()
	if !ok || name == "" {
		return ""
	}
	if len(name) == 1 && name[0] >= 'a' && name[0] <= 'z' {
		name = strings.ToUpper(name)
	}
	var parts []string
	m := it.ShortcutMods
	if m&input.ModSuper != 0 {
		parts = append(parts, "Super")
	}
	if m&input.ModCtrl != 0 {
		parts = append(parts, "Ctrl")
	}
	if m&input.ModAlt != 0 {
		parts = append(parts, "Alt")
	}
	if m&input.ModShift != 0 {
		parts = append(parts, "Shift")
	}
	parts = append(parts, name)
	return strings.Join(parts, "+")
}

// MenuRenderItemState passes live interaction and hierarchy state to renderItem.
type MenuRenderItemState struct {
	Highlighted  bool
	Focused      bool
	Disabled     bool
	Checked      bool
	SubmenuOpen  bool
	PaletteIndex int
	SelectSwatch func(swatchIndex int)
	Index        int
	Count        int
}

// MenuCloseMode controls whether activating a menu item dismisses the menu.
type MenuCloseMode uint8

const (
	// MenuCloseDefault closes on MenuAction items and stays open on checkboxes/radios.
	MenuCloseDefault MenuCloseMode = iota
	// MenuCloseAlways closes on every selectable item (including checkboxes/radios).
	MenuCloseAlways
	// MenuCloseNever keeps the menu open after item activation.
	MenuCloseNever
)

// CtrlClickMode controls whether Ctrl+primary-click opens a ContextMenu.
type CtrlClickMode uint8

const (
	// CtrlClickAuto enables Ctrl+click on macOS (darwin) and disables it elsewhere.
	CtrlClickAuto CtrlClickMode = iota
	// CtrlClickEnable always allows Ctrl+click to open the ContextMenu.
	CtrlClickEnable
	// CtrlClickDisable disables Ctrl+click everywhere.
	CtrlClickDisable
)

// MenuOpts configures a headless Menu or AttachMenu overlay.
//
// Disabled marks the trigger disabled, ignores activation, and closes an open
// menu. OnBeforeDismiss is consulted before the menu closes (Escape, outside
// click, trigger toggle, or item selection); returning false vetoes it. A
// vetoed selection still runs the item's OnSelect. DismissReason callbacks use
// focus.DismissReason (an alias for ui.DismissReason).
type MenuOpts struct {
	Anchor           ui.AnchorOpts
	ZOrder           int32
	Disabled         bool
	CloseOnSelect    MenuCloseMode
	NoLoop           bool
	SubmenuSide      ui.AnchorSide
	TypeaheadReset   time.Duration
	Label            string
	Description      string
	TestID           string
	Transition       ui.TransitionSpec
	Flyout           bool
	FlyoutMaterial   bool
	FlyoutRadius     float32
	FlyoutFadeIn     bool
	FlyoutSubmenuPad float32
	// ItemsFunc, when non-nil, builds menu items lazily only while the menu is
	// open instead of requiring callers to allocate an eager []MenuItem slice on
	// closed frames.
	ItemsFunc func() []MenuItem
	// OnNativeOpen, when non-nil, is called with the trigger's window-space
	// anchor rect before opening the drawn menu. Return true if handled natively
	// (e.g. via c.PopupMenu); return false to fall back to the drawn menu.
	OnNativeOpen    func(anchor geom.RectF) bool
	RenderContainer func(c *ui.Ctx, h ui.Node, st OverlayState)
	OnSelect        func(MenuItem)
	OnOpenChange    func(bool)
	OnBeforeDismiss func(focus.DismissReason) bool
	OnDismiss       func(focus.DismissReason)
}

// ContextMenuOpts configures a headless ContextMenu attached to a target region.
// Disabled suppresses opening; OnBeforeDismiss behaves as in MenuOpts.
type ContextMenuOpts struct {
	Open             *ui.State[bool]
	NonFocusable     bool
	Disabled         bool
	ZOrder           int32
	CloseOnSelect    MenuCloseMode
	NoLoop           bool
	SubmenuSide      ui.AnchorSide
	TypeaheadReset   time.Duration
	Label            string
	Description      string
	TestID           string
	CtrlClick        CtrlClickMode
	Transition       ui.TransitionSpec
	Flyout           bool
	FlyoutMaterial   bool
	FlyoutRadius     float32
	FlyoutFadeIn     bool
	FlyoutSubmenuPad float32
	// ItemsFunc, when non-nil, builds menu items lazily only while open.
	ItemsFunc       func() []MenuItem
	RenderContainer func(c *ui.Ctx, h ui.Node, st OverlayState)
	// OnNativeOpen, when non-nil, is called at window DIP (x, y) before opening
	// the drawn portal. Return true if handled natively; return false to fall back
	// to the drawn menu.
	OnNativeOpen    func(x, y float32) bool
	OnSelect        func(MenuItem)
	OnOpenChange    func(bool)
	OnBeforeDismiss func(focus.DismissReason) bool
	OnDismiss       func(focus.DismissReason)
}

// MenuBarSection describes one top-level menu trigger and its items inside MenuBar.
type MenuBarSection struct {
	ID        string
	Label     string
	Disabled  bool
	Items     []MenuItem
	ItemsFunc func() []MenuItem
}

// MenuBarOpts configures a horizontal MenuBar with roving focus and hover-switch.
type MenuBarOpts struct {
	ZOrder           int32
	CloseOnSelect    MenuCloseMode
	NoLoop           bool
	SubmenuSide      ui.AnchorSide
	TypeaheadReset   time.Duration
	Label            string
	Description      string
	TestID           string
	Transition       ui.TransitionSpec
	Flyout           bool
	FlyoutMaterial   bool
	FlyoutRadius     float32
	FlyoutFadeIn     bool
	FlyoutSubmenuPad float32
	RenderContainer  func(c *ui.Ctx, h ui.Node, st OverlayState)
	OnSelect         func(section MenuBarSection, item MenuItem)
	OnOpenChange     func(activeIndex int)
}

type menuTriggerSlot struct {
	open                 *ui.State[bool]
	o                    MenuOpts
	trigRef              *ui.Ref
	baseAccess           ui.Access
	hasBaseAccess        bool
	justDismissedOutside bool
	suppressNextClick    bool
	wasDisabled          bool
	pendingFocus         int
	trigBounds           geom.RectF
}

func (s *menuTriggerSlot) anchorRect() geom.RectF {
	if s.trigRef != nil {
		if b, ok := s.trigRef.Bounds(); ok && (b.W > 0 || b.H > 0) {
			return b
		}
	}
	return s.trigBounds
}

// setOpen applies an open/close transition. Trigger-driven changes pass
// vet=true to honor Disabled, OnNativeOpen (on open), and OnBeforeDismiss
// (on close); panel-driven closes arrive already vetted by the panel.
func (s *menuTriggerSlot) setOpen(next bool, reason focus.DismissReason, vet bool) {
	if vet && s.o.Disabled {
		return
	}
	if s.open != nil && s.open.Peek() == next {
		return
	}
	if vet && next && s.o.OnNativeOpen != nil {
		if s.o.OnNativeOpen(s.anchorRect()) {
			return
		}
	}
	if vet && !next && s.o.OnBeforeDismiss != nil && !s.o.OnBeforeDismiss(reason) {
		return
	}
	if s.open != nil {
		s.open.Set(next)
	}
	if s.o.OnOpenChange != nil {
		s.o.OnOpenChange(next)
	}
	if !next && s.o.OnDismiss != nil {
		s.o.OnDismiss(reason)
	}
}

func (s *menuTriggerSlot) onLayout(b, _ geom.RectF) { s.trigBounds = b }

func (s *menuTriggerSlot) onPointerDown(ev *ui.InputEvent) {
	if ev.Button != 0 {
		return
	}
	if s.justDismissedOutside {
		s.suppressNextClick = true
		s.justDismissedOutside = false
	} else {
		s.suppressNextClick = false
	}
}

func (s *menuTriggerSlot) onPointerCancel(*ui.InputEvent) { s.suppressNextClick = false }

func (s *menuTriggerSlot) onClick(*ui.InputEvent) {
	if s.suppressNextClick {
		s.suppressNextClick = false
		return
	}
	if s.open != nil && s.open.Peek() {
		s.setOpen(false, focus.DismissProgrammatic, true)
	} else {
		s.setOpen(true, focus.DismissProgrammatic, true)
	}
}

func (s *menuTriggerSlot) onKeyDown(ev *ui.InputEvent) {
	if s.o.Disabled {
		return
	}
	switch ev.Key {
	case input.KeyEnter, input.KeySpace, input.KeyDown:
		if ev.Key != input.KeyDown && !isPlainActivateKey(ev) {
			return
		}
		s.suppressNextClick = false
		s.pendingFocus = 1
		s.setOpen(true, focus.DismissProgrammatic, true)
		ev.StopPropagation()
	case input.KeyUp:
		s.suppressNextClick = false
		s.pendingFocus = -1
		s.setOpen(true, focus.DismissProgrammatic, true)
		ev.StopPropagation()
	case input.KeyEscape:
		if s.open != nil && s.open.Peek() {
			s.suppressNextClick = false
			s.setOpen(false, focus.DismissEscape, true)
			ev.StopPropagation()
		}
	}
}

func (s *menuTriggerSlot) onAction(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
	if kind == input.AccessPress && !s.o.Disabled {
		s.suppressNextClick = false
		if s.open != nil && s.open.Peek() {
			s.setOpen(false, focus.DismissProgrammatic, true)
		} else {
			s.pendingFocus = 1
			s.setOpen(true, focus.DismissProgrammatic, true)
		}
		return true
	}
	return false
}

func (s *menuTriggerSlot) wire(h ui.Node) ui.Node {
	return h.
		Ref(s.trigRef).
		OnLayout(s.onLayout).
		Focusable().
		Input(ui.Input{OnPointerDown: s.onPointerDown, OnPointerCancel: s.onPointerCancel}).
		OnClick(s.onClick).
		OnKeyDown(s.onKeyDown)
}

func useMenuTriggerSlot(c *ui.Ctx, open *ui.State[bool], o MenuOpts) *menuTriggerSlot {
	slot := ui.Use[menuTriggerSlot](c)
	slot.trigRef = ui.Use[ui.Ref](c)
	slot.open, slot.o = open, o
	return slot
}

type menuLevelState struct {
	hilite              ui.State[int]
	openSub             ui.State[int]
	pendingSubClose     ui.State[bool]
	subCloseRev         ui.State[uint64]
	paletteTick         ui.State[uint64]
	paletteCursors      map[int]int
	roving              *focus.RovingController
	ta                  focus.Typeahead
	itemRefs            []*ui.Ref
	itemBounds          []geom.RectF
	panelRef            ui.Ref
	subRect             geom.RectF
	subInitialFocus     int
	pendingSubOpen      int
	pendingHilite       int
	subCloseDeadline    time.Duration
	hasSubCloseDeadline bool
	lastPtrX            float32
	lastPtrY            float32
	prevPtrX            float32
	prevPtrY            float32
	closePtrX           float32
	closePtrY           float32
	hoverSubPanel       bool
	hasSubRect          bool
	hasLastPtr          bool
	hasPrevPtr          bool
	hasClosePtr         bool
	graceSubClose       bool
}

func initMenuLevelState(s *menuLevelState, loop bool, typeaheadReset time.Duration) {
	s.hilite.Set(-1)
	s.openSub.Set(-1)
	s.pendingSubOpen = -1
	s.pendingHilite = -1
	s.paletteCursors = make(map[int]int)
	s.roving = focus.NewRovingController(focus.RovingOpts{
		Orientation: focus.Vertical,
		Loop:        loop,
	}, 0)
	s.ta = focus.Typeahead{ResetDelay: typeaheadReset}
}

func newMenuLevelState(loop bool, typeaheadReset time.Duration) *menuLevelState {
	s := &menuLevelState{}
	initMenuLevelState(s, loop, typeaheadReset)
	return s
}

func (s *menuLevelState) clearPendingSubClose() {
	s.hasSubCloseDeadline = false
	s.pendingSubOpen = -1
	s.pendingHilite = -1
	s.graceSubClose = false
	s.pendingSubClose.Set(false)
}

type menuLevelHost struct {
	cfg            menuPanelCfg
	label          string
	active         bool
	isSubmenu      bool
	overlayState   OverlayState
	initFocusDir   int
	needsFocus     bool
	recordBounds   bool
	configurePanel func(ui.Node) ui.Node
	invalidate     func()
	subRectFunc    func() (geom.RectF, bool)
	onPanelHover   func(bool)
	onItemHover    func()
	onOpenSubmenu  func(idx int, takeFocus bool, initFocusDir int)
	onCloseSubmenu func()
	onCloseSelf    func(focus.DismissReason)
	onDismissAll   func(focus.DismissReason)
	onAfterSelect  func(closed bool)
	renderSubmenu  func(c *ui.Ctx, idx int, item MenuItem, itemRef *ui.Ref, subOpen bool)
}

type menuPanelCfg struct {
	items            []MenuItem
	zOrder           int32
	anchorRef        *ui.Ref
	anchor           ui.AnchorOpts
	closeOnSelect    MenuCloseMode
	loop             bool
	submenuSide      ui.AnchorSide
	typeaheadReset   time.Duration
	label            string
	isSubmenu        bool
	parentItemRef    *ui.Ref
	initialFocusDir  *int
	onSelect         func(MenuItem)
	beforeDismiss    func(focus.DismissReason) bool
	onCloseSelf      func(focus.DismissReason)
	onCloseAll       func(focus.DismissReason)
	onBarPrev        func()
	onBarNext        func()
	onOutsidePortal  func()
	onLayoutBounds   func(geom.RectF)
	onPanelHover     func(bool)
	transition       ui.TransitionSpec
	flyout           bool
	flyoutMaterial   bool
	flyoutRadius     float32
	flyoutFadeIn     bool
	flyoutSubmenuPad float32
	flyoutAnchor     geom.RectF
	flyoutHasAnchor  bool
	flyoutIsContext  bool
	renderItem       func(c *ui.Ctx, h ui.Node, item MenuItem, st MenuRenderItemState)
	renderContainer  func(c *ui.Ctx, h ui.Node, st OverlayState)
	onMountedRef     func(*ui.Ref)
}

// allowDismiss reports whether the whole menu may close for reason r
// (consulting the caller's OnBeforeDismiss veto hook).
func (cfg *menuPanelCfg) allowDismiss(r focus.DismissReason) bool {
	return cfg.beforeDismiss == nil || cfg.beforeDismiss(r)
}

func isPaletteSwatchNavigable(it MenuItem) bool {
	return !it.Disabled && it.Kind != MenuSeparator && it.Kind != MenuGroup
}

func defaultPaletteSwatch(children []MenuItem) int {
	first := -1
	for i, ch := range children {
		if !isPaletteSwatchNavigable(ch) {
			continue
		}
		if ch.Checked {
			return i
		}
		if first < 0 {
			first = i
		}
	}
	return first
}

func stepPaletteSwatch(children []MenuItem, cur, delta int, loop bool) int {
	n := len(children)
	if n == 0 {
		return -1
	}
	if cur < 0 || cur >= n || !isPaletteSwatchNavigable(children[cur]) {
		return defaultPaletteSwatch(children)
	}
	dir := 1
	if delta < 0 {
		dir = -1
	}
	for step := 1; step <= n; step++ {
		nxt := cur + dir*step
		if loop {
			nxt = ((nxt % n) + n) % n
		} else if nxt < 0 || nxt >= n {
			return cur
		}
		if isPaletteSwatchNavigable(children[nxt]) {
			return nxt
		}
	}
	return cur
}

func ensurePaletteSwatch(state *menuLevelState, itemIdx int, it MenuItem) int {
	if it.Kind != MenuPalette || it.Disabled {
		return -1
	}
	if cur, ok := state.paletteCursors[itemIdx]; ok && cur >= 0 && cur < len(it.Children) && isPaletteSwatchNavigable(it.Children[cur]) {
		return cur
	}
	def := defaultPaletteSwatch(it.Children)
	if def >= 0 {
		state.paletteCursors[itemIdx] = def
	}
	return def
}

func isMenuNavigable(it MenuItem) bool {
	if it.Disabled {
		return false
	}
	if it.Kind == MenuPalette {
		return defaultPaletteSwatch(it.Children) >= 0
	}
	return it.Kind != MenuSeparator && it.Kind != MenuGroup
}

func flattenMenuItems(items []MenuItem) []MenuItem {
	hasNestedGroup := false
	for i := range items {
		if items[i].Kind == MenuGroup && len(items[i].Children) > 0 {
			hasNestedGroup = true
			break
		}
	}
	if !hasNestedGroup {
		return items
	}
	out := make([]MenuItem, 0, len(items))
	for i := range items {
		it := items[i]
		if it.Kind == MenuGroup && len(it.Children) > 0 {
			hdr := it
			hdr.Children = nil
			out = append(out, hdr)
			out = append(out, it.Children...)
			continue
		}
		out = append(out, it)
	}
	return out
}

func menuAnchorOrDefault(a ui.AnchorOpts) ui.AnchorOpts {
	if a == (ui.AnchorOpts{}) {
		return ui.AnchorOpts{
			Side:   ui.AnchorBottom,
			Align:  ui.AnchorStart,
			Offset: 4,
			Margin: 8,
		}
	}
	return a
}

func submenuSideOrDefault(s ui.AnchorSide) ui.AnchorSide {
	if s == 0 {
		return ui.AnchorRight
	}
	return s
}

// Menu renders a trigger button and a headless keyboard-navigable dropdown menu
// supporting actions, checkboxes, radio items, separators, group headers,
// typeahead search, and nested submenus. It returns the trigger handle (style
// it inside renderTrigger; the returned handle is for keys and composition).
func Menu(
	c *ui.Ctx,
	open *ui.State[bool],
	items []MenuItem,
	renderTrigger func(c *ui.Ctx, h ui.Node, open bool),
	renderItem func(c *ui.Ctx, h ui.Node, item MenuItem, st MenuRenderItemState),
	opts ...MenuOpts,
) ui.Node {
	var o MenuOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	loop := !o.NoLoop
	anchor := menuAnchorOrDefault(o.Anchor)
	subSide := submenuSideOrDefault(o.SubmenuSide)

	var out ui.Node
	ui.Scope(c, func(c *ui.Ctx) {
		slot := useMenuTriggerSlot(c, open, o)
		trigH := slot.wire(ui.Box(c))
		out = renderMenuTrigger(c, slot, trigH, false, items, renderTrigger, renderItem, loop, anchor, subSide)
	})
	return out
}

// AttachMenu attaches Menu trigger behavior (toggle on click, Enter/Space/
// ArrowDown/ArrowUp, Escape/outside dismissal, optional OnNativeOpen and lazy
// ItemsFunc, and PopupMenu accessibility) to an already-created handle el, and
// renders the anchored menu overlay. Existing Access fields on el (such as
// Role, Label, Description, TestID, States, and OnAction from control.Button)
// are preserved and merged rather than overwritten. AttachMenu must be called
// in the same build that created el; it returns el.
func AttachMenu(
	c *ui.Ctx,
	el ui.Node,
	open *ui.State[bool],
	items []MenuItem,
	renderItem func(c *ui.Ctx, h ui.Node, item MenuItem, st MenuRenderItemState),
	opts ...MenuOpts,
) ui.Node {
	if c == nil || el.Key() == 0 {
		return el
	}
	var o MenuOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	loop := !o.NoLoop
	anchor := menuAnchorOrDefault(o.Anchor)
	subSide := submenuSideOrDefault(o.SubmenuSide)

	ui.Key(c, el.Key(), func() {
		ui.Key(c, "menu", func() {
			slot := useMenuTriggerSlot(c, open, o)
			el.UpdateAccess(func(a *ui.Access) {
				slot.baseAccess = *a
				slot.hasBaseAccess = true
			})
			el = slot.wire(el)
			ui.Scope(c, func(c *ui.Ctx) {
				renderMenuTrigger(c, slot, el, true, items, nil, renderItem, loop, anchor, subSide)
			})
		})
	})
	return el
}

func renderMenuTrigger(
	c *ui.Ctx,
	slot *menuTriggerSlot,
	trigH ui.Node,
	attached bool,
	items []MenuItem,
	renderTrigger func(c *ui.Ctx, h ui.Node, open bool),
	renderItem func(c *ui.Ctx, h ui.Node, item MenuItem, st MenuRenderItemState),
	loop bool,
	anchor ui.AnchorOpts,
	subSide ui.AnchorSide,
) ui.Node {
	o := slot.o
	open := slot.open
	isOpen := false
	if open != nil {
		isOpen = open.Get(c)
	}
	if o.Disabled && isOpen {
		open.Set(false)
		isOpen = false
		if o.OnOpenChange != nil {
			o.OnOpenChange(false)
		}
	}
	if !isOpen {
		slot.justDismissedOutside = false
		slot.pendingFocus = 0
	}

	resolvedItems := items
	if isOpen && o.ItemsFunc != nil {
		resolvedItems = o.ItemsFunc()
		if len(resolvedItems) == 0 {
			if open != nil {
				open.Set(false)
			}
			isOpen = false
			if o.OnOpenChange != nil {
				o.OnOpenChange(false)
			}
		}
	}

	trigH = applyDisabled(trigH, o.Disabled, &slot.wasDisabled)
	if !o.Disabled {
		trigH = trigH.Cursor(input.CursorPointer)
	}
	if attached {
		trigH = trigH.UpdateAccess(func(a *ui.Access) {
			if slot.hasBaseAccess {
				*a = slot.baseAccess
			}
			if a.Role == 0 {
				a.Role = input.RoleButton
			}
			if a.Label == "" && o.Label != "" {
				a.Label = o.Label
			}
			if a.Description == "" && o.Description != "" {
				a.Description = o.Description
			}
			if a.TestID == "" && o.TestID != "" {
				a.TestID = o.TestID
			}
			if o.Disabled {
				a.States = (a.States &^ (input.AccessFocusable | input.AccessExpanded)) | input.AccessDisabled
			} else {
				a.States = (a.States &^ input.AccessDisabled) | input.AccessFocusable
				if isOpen {
					a.States |= input.AccessExpanded
				} else {
					a.States &^= input.AccessExpanded
				}
			}
			a.HasPopup = input.PopupMenu
			a.Actions |= input.ActionPress
			baseOnAction := slot.baseAccess.OnAction
			a.OnAction = func(kind input.AccessActionKind, ev input.AccessActionEvent) bool {
				if slot.onAction(kind, ev) {
					return true
				}
				if baseOnAction != nil {
					return baseOnAction(kind, ev)
				}
				return false
			}
		})
	} else {
		trigStates := input.AccessFocusable
		if isOpen {
			trigStates |= input.AccessExpanded
		}
		if o.Disabled {
			trigStates = input.AccessDisabled
		}
		trigH = trigH.Access(ui.Access{
			Role:        input.RoleButton,
			Label:       o.Label,
			Description: o.Description,
			TestID:      o.TestID,
			States:      trigStates,
			HasPopup:    input.PopupMenu,
			Actions:     input.ActionPress,
			OnAction:    slot.onAction,
		})
	}

	if renderTrigger != nil {
		renderTrigger(c, trigH, isOpen)
	}

	trigAnchor := slot.anchorRect()
	renderMenuPanel(c, isOpen, o.Transition, menuPanelCfg{
		items:            resolvedItems,
		zOrder:           o.ZOrder,
		anchorRef:        slot.trigRef,
		anchor:           anchor,
		closeOnSelect:    o.CloseOnSelect,
		loop:             loop,
		submenuSide:      subSide,
		typeaheadReset:   o.TypeaheadReset,
		label:            o.Label,
		transition:       o.Transition,
		flyout:           o.Flyout,
		flyoutMaterial:   o.FlyoutMaterial,
		flyoutRadius:     o.FlyoutRadius,
		flyoutFadeIn:     o.FlyoutFadeIn,
		flyoutSubmenuPad: o.FlyoutSubmenuPad,
		flyoutAnchor:     trigAnchor,
		flyoutHasAnchor:  true,
		initialFocusDir:  &slot.pendingFocus,
		onSelect:         o.OnSelect,
		beforeDismiss:    o.OnBeforeDismiss,
		onCloseSelf: func(r focus.DismissReason) {
			slot.setOpen(false, r, false)
			if r == focus.DismissEscape || r == focus.DismissSelection {
				slot.trigRef.Focus()
			}
		},
		onCloseAll: func(r focus.DismissReason) {
			slot.setOpen(false, r, false)
			if r == focus.DismissEscape || r == focus.DismissSelection {
				slot.trigRef.Focus()
			}
		},
		onOutsidePortal: func() {
			slot.justDismissedOutside = true
		},
		renderItem:      renderItem,
		renderContainer: o.RenderContainer,
		onMountedRef: func(r *ui.Ref) {
			if isOpen {
				trigH.AddControls(r)
			}
		},
	})
	return trigH
}

func renderMenuPanel(c *ui.Ctx, shown bool, transition ui.TransitionSpec, cfg menuPanelCfg) {
	if cfg.flyout && !cfg.isSubmenu && renderMenuFlyout(c, shown, cfg) {
		return
	}
	runOverlayTransition(c, shown, transition, func(c *ui.Ctx, st OverlayState) {
		renderMenuPanelBody(c, shown, st, cfg)
	})
}

func growSlice[T any](s []T, n int) []T {
	if cap(s) >= n {
		return s[:n]
	}
	grown := make([]T, n)
	copy(grown, s)
	return grown
}

func menuItemAccess(
	it MenuItem,
	subOpen bool,
	posInSet, setSize int,
	onAction func(input.AccessActionKind, input.AccessActionEvent) bool,
) ui.Access {
	var role input.AccessRole
	var states input.AccessStates
	var actions input.AccessActions
	var hasPopup input.AccessPopup
	if !it.Disabled {
		states |= input.AccessFocusable
		actions |= input.ActionPress
	} else {
		states |= input.AccessDisabled
	}
	switch it.Kind {
	case MenuCheckbox:
		role = input.RoleMenuItemCheckBox
		if it.Checked {
			states |= input.AccessChecked
		}
	case MenuRadio:
		role = input.RoleMenuItemRadio
		if it.Checked {
			states |= input.AccessChecked
		}
	case MenuSubmenu:
		role = input.RoleMenuItem
		hasPopup = input.PopupMenu
		states |= input.AccessExpandable
		if subOpen {
			states |= input.AccessExpanded
		}
		actions |= input.ActionExpand | input.ActionCollapse
	default:
		role = input.RoleMenuItem
	}
	return ui.Access{
		Role: role, Label: it.Label, KeyShortcuts: it.Shortcut, TestID: it.ID,
		States: states, HasPopup: hasPopup, PosInSet: posInSet, SetSize: setSize,
		Actions: actions, OnAction: onAction,
	}
}

func renderMenuPanelBody(c *ui.Ctx, shown bool, st OverlayState, cfg menuPanelCfg) {
	items := flattenMenuItems(cfg.items)
	state := ui.Use(c, func(s *menuLevelState) {
		initMenuLevelState(s, cfg.loop, cfg.typeaheadReset)
	})
	prevShown := ui.Use(c, func(b *bool) { *b = shown })
	if *prevShown != shown {
		*prevShown = shown
		if !shown {
			state.hilite.Set(-1)
			state.openSub.Set(-1)
			state.clearPendingSubClose()
			state.hoverSubPanel = false
			state.graceSubClose = false
			state.hasPrevPtr = false
			clear(state.paletteCursors)
			if state.hasLastPtr {
				state.closePtrX = state.lastPtrX
				state.closePtrY = state.lastPtrY
				state.hasClosePtr = true
			}
		}
	}

	initFocusDir := 0
	if shown && cfg.initialFocusDir != nil {
		initFocusDir = *cfg.initialFocusDir
		*cfg.initialFocusDir = 0
	}

	active := shown && !st.Exiting
	renderMenuLevelBody(c, items, state, menuLevelHost{
		cfg:          cfg,
		label:        cfg.label,
		active:       active,
		isSubmenu:    cfg.isSubmenu,
		overlayState: st,
		initFocusDir: initFocusDir,
		needsFocus:   initFocusDir != 0,
		configurePanel: func(panel ui.Node) ui.Node {
			panel = panel.
				Absolute().
				Portal(ui.PortalOpts{
					ZOrder:           cfg.zOrder,
					DismissOnOutside: active,
					DismissOnEscape:  active,
					AnchorRef:        cfg.anchorRef,
					Anchor:           cfg.anchor,
					OnDismiss: func(r ui.DismissReason) {
						// ui.DismissReason and focus.DismissReason share numbering.
						fr := focus.DismissReason(r)
						if !cfg.isSubmenu && !cfg.allowDismiss(fr) {
							return
						}
						if r == ui.DismissOutside && cfg.onOutsidePortal != nil {
							cfg.onOutsidePortal()
						}
						if cfg.onCloseSelf != nil {
							cfg.onCloseSelf(fr)
						}
					},
				})
			if cfg.onLayoutBounds != nil {
				panel = panel.OnLayout(func(b, _ geom.RectF) {
					cfg.onLayoutBounds(b)
				})
			}
			return panel
		},
		onPanelHover: cfg.onPanelHover,
		onCloseSelf: func(r focus.DismissReason) {
			if cfg.onCloseSelf != nil {
				cfg.onCloseSelf(r)
			}
			if cfg.isSubmenu && cfg.parentItemRef != nil {
				cfg.parentItemRef.Focus()
			}
		},
		renderSubmenu: func(c *ui.Ctx, _ int, it MenuItem, itemRef *ui.Ref, subOpen bool) {
			subCfg := cfg
			if subCfg.zOrder != 0 {
				subCfg.zOrder++
			}
			subCfg.items = it.Children
			subCfg.anchorRef = itemRef
			subCfg.anchor = ui.AnchorOpts{Side: cfg.submenuSide, Align: ui.AnchorStart, Offset: 2, Margin: 8}
			subCfg.label = it.Label
			subCfg.isSubmenu = true
			subCfg.flyout = false
			subCfg.parentItemRef = itemRef
			subCfg.initialFocusDir = &state.subInitialFocus
			subCfg.onBarPrev, subCfg.onBarNext, subCfg.onOutsidePortal, subCfg.onMountedRef = nil, nil, nil, nil
			subCfg.onCloseSelf = func(r focus.DismissReason) {
				if r == focus.DismissOutside && state.hoverSubPanel {
					return
				}
				state.openSub.Set(-1)
				state.clearPendingSubClose()
				if r == focus.DismissEscape {
					itemRef.Focus()
				}
			}
			subCfg.onLayoutBounds = func(b geom.RectF) {
				state.subRect, state.hasSubRect = b, true
			}
			subCfg.onPanelHover = func(entered bool) {
				state.hoverSubPanel = entered
				if entered {
					state.clearPendingSubClose()
				}
			}
			renderMenuPanel(c, subOpen && active, cfg.transition, subCfg)
		},
	})
}

func renderMenuLevelBody(c *ui.Ctx, items []MenuItem, state *menuLevelState, host menuLevelHost) {
	cfg := host.cfg
	state.roving.SetOpts(focus.RovingOpts{Orientation: focus.Vertical, Loop: cfg.loop})
	state.ta.ResetDelay = cfg.typeaheadReset

	state.itemRefs = growSlice(state.itemRefs, len(items))
	for i := range items {
		if state.itemRefs[i] == nil {
			state.itemRefs[i] = &ui.Ref{}
		}
	}
	if host.recordBounds {
		state.itemBounds = growSlice(state.itemBounds, len(items))
	}

	// Count actionable items for WAI-ARIA PosInSet / SetSize.
	setSize := 0
	state.roving.Begin(len(items))
	for i := range items {
		if items[i].Kind != MenuSeparator && items[i].Kind != MenuGroup {
			setSize++
		}
		state.roving.Register(i, state.itemRefs[i], !isMenuNavigable(items[i]))
	}

	initFocusTarget := -1
	if host.needsFocus && host.initFocusDir != 0 {
		var ok bool
		if host.initFocusDir > 0 {
			initFocusTarget, ok = state.roving.FirstEnabled()
		} else {
			initFocusTarget, ok = state.roving.LastEnabled()
		}
		if ok {
			state.hilite.Set(initFocusTarget)
		} else {
			initFocusTarget = -1
		}
	}

	currentIdx := func() int {
		for i, r := range state.itemRefs {
			if r != nil && r.IsFocused(nil) {
				return i
			}
		}
		if cur := state.hilite.Peek(); cur >= 0 && cur < len(items) {
			return cur
		}
		return -1
	}

	moveTo := func(idx int) {
		if idx < 0 || idx >= len(items) || !isMenuNavigable(items[idx]) {
			return
		}
		state.clearPendingSubClose()
		if items[idx].Kind == MenuPalette {
			ensurePaletteSwatch(state, idx, items[idx])
		}
		state.hilite.Set(idx)
		state.roving.FocusItem(idx)
		if host.invalidate != nil {
			host.invalidate()
		}
	}

	focusHoveredItem := func(idx int) {
		if idx < 0 || idx >= len(items) || !isMenuNavigable(items[idx]) {
			return
		}
		state.hilite.Set(idx)
		state.roving.SetActive(idx)
		if idx < len(state.itemRefs) && state.itemRefs[idx] != nil {
			state.itemRefs[idx].Focus(ui.FocusOpts{Quiet: true, PreventScroll: true})
		}
		if host.onItemHover != nil {
			host.onItemHover()
		}
	}

	openSubmenu := func(idx int, takeFocus bool, initDir int) {
		state.subInitialFocus = initDir
		state.clearPendingSubClose()
		state.openSub.Set(idx)
		if host.onOpenSubmenu != nil {
			host.onOpenSubmenu(idx, takeFocus, initDir)
		}
		if host.invalidate != nil {
			host.invalidate()
		}
	}

	closeSubmenu := func() {
		state.openSub.Set(-1)
		state.clearPendingSubClose()
		if host.onCloseSubmenu != nil {
			host.onCloseSubmenu()
		}
		if host.invalidate != nil {
			host.invalidate()
		}
	}

	settlePendingSubClose := func() (newHi, newOpenSub int, settled bool) {
		if !state.pendingSubClose.Peek() || state.hoverSubPanel {
			return state.hilite.Peek(), state.openSub.Peek(), false
		}
		nextSub := state.pendingSubOpen
		nextHi := state.pendingHilite
		if nextSub >= 0 && nextSub < len(items) && items[nextSub].Kind == MenuSubmenu && !items[nextSub].Disabled {
			state.clearPendingSubClose()
			focusHoveredItem(nextSub)
			openSubmenu(nextSub, false, 0)
			return nextSub, nextSub, true
		}
		closeSubmenu()
		if nextHi >= 0 && nextHi < len(items) && isMenuNavigable(items[nextHi]) {
			focusHoveredItem(nextHi)
			if host.invalidate != nil {
				host.invalidate()
			}
			return nextHi, -1, true
		}
		return state.hilite.Peek(), -1, true
	}

	activateSwatch := func(itemIdx, swatchIdx int, ev *ui.InputEvent) {
		if itemIdx < 0 || itemIdx >= len(items) {
			return
		}
		it := items[itemIdx]
		if it.Kind != MenuPalette || it.Disabled || swatchIdx < 0 || swatchIdx >= len(it.Children) {
			return
		}
		sw := it.Children[swatchIdx]
		if !isPaletteSwatchNavigable(sw) {
			return
		}
		state.paletteCursors[itemIdx] = swatchIdx
		state.paletteTick.Set(state.paletteTick.Peek() + 1)

		closeSel := sw.Kind != MenuCheckbox
		switch cfg.closeOnSelect {
		case MenuCloseAlways:
			closeSel = true
		case MenuCloseNever:
			closeSel = false
		}
		closeSel = closeSel && cfg.allowDismiss(focus.DismissSelection)
		if closeSel {
			if host.onDismissAll != nil {
				host.onDismissAll(focus.DismissSelection)
			} else if cfg.onCloseAll != nil {
				cfg.onCloseAll(focus.DismissSelection)
			}
		}
		if sw.OnSelect != nil {
			sw.OnSelect()
		}
		if sw.OnSelectEvent != nil {
			sw.OnSelectEvent(ev)
		}
		if cfg.onSelect != nil {
			cfg.onSelect(sw)
		}
		if host.onAfterSelect != nil {
			host.onAfterSelect(closeSel)
		}
	}

	activateIdx := func(idx int, ev *ui.InputEvent) {
		if idx < 0 || idx >= len(items) || !isMenuNavigable(items[idx]) {
			return
		}
		it := items[idx]
		if it.Kind == MenuPalette {
			swIdx := ensurePaletteSwatch(state, idx, it)
			if swIdx >= 0 {
				activateSwatch(idx, swIdx, ev)
			}
			return
		}
		if it.Kind == MenuSubmenu {
			state.clearPendingSubClose()
			state.hilite.Set(idx)
			openSubmenu(idx, true, 1)
			return
		}
		closeSel := it.Kind == MenuAction
		switch cfg.closeOnSelect {
		case MenuCloseAlways:
			closeSel = true
		case MenuCloseNever:
			closeSel = false
		}
		closeSel = closeSel && cfg.allowDismiss(focus.DismissSelection)
		if closeSel {
			if host.onDismissAll != nil {
				host.onDismissAll(focus.DismissSelection)
			} else if cfg.onCloseAll != nil {
				cfg.onCloseAll(focus.DismissSelection)
			}
		}
		if it.OnSelect != nil {
			it.OnSelect()
		}
		if it.OnSelectEvent != nil {
			it.OnSelectEvent(ev)
		}
		if cfg.onSelect != nil {
			cfg.onSelect(it)
		}
		if host.onAfterSelect != nil {
			host.onAfterSelect(closeSel)
		}
	}

	handleKeyDown := func(ev *ui.InputEvent) {
		if ev == nil || ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) != 0 {
			return
		}
		cur := currentIdx()
		switch ev.Key {
		case input.KeyDown:
			if cur < 0 {
				if nxt, ok := state.roving.FirstEnabled(); ok {
					moveTo(nxt)
					ev.StopPropagation()
				}
				return
			}
			if nxt, ok := state.roving.Move(cur, 1); ok {
				moveTo(nxt)
				ev.StopPropagation()
			}
		case input.KeyUp:
			if cur < 0 {
				if nxt, ok := state.roving.LastEnabled(); ok {
					moveTo(nxt)
					ev.StopPropagation()
				}
				return
			}
			if nxt, ok := state.roving.Move(cur, -1); ok {
				moveTo(nxt)
				ev.StopPropagation()
			}
		case input.KeyHome:
			if nxt, ok := state.roving.FirstEnabled(); ok {
				moveTo(nxt)
				ev.StopPropagation()
			}
		case input.KeyEnd:
			if nxt, ok := state.roving.LastEnabled(); ok {
				moveTo(nxt)
				ev.StopPropagation()
			}
		case input.KeyPageUp, input.KeyPageDown:
			if nxt, moved := state.roving.HandleKey(c, max(cur, 0), ev); moved {
				state.hilite.Set(nxt)
				if host.invalidate != nil {
					host.invalidate()
				}
			}
		case input.KeyEnter, input.KeySpace:
			if !isPlainActivateKey(ev) {
				return
			}
			if cur >= 0 {
				activateIdx(cur, ev)
				ev.StopPropagation()
			}
		case input.KeyRight:
			if cur >= 0 && items[cur].Kind == MenuPalette && !items[cur].Disabled {
				swIdx := ensurePaletteSwatch(state, cur, items[cur])
				nxt := stepPaletteSwatch(items[cur].Children, swIdx, 1, cfg.loop)
				if nxt >= 0 {
					state.paletteCursors[cur] = nxt
					state.paletteTick.Set(state.paletteTick.Peek() + 1)
					if host.invalidate != nil {
						host.invalidate()
					}
				}
				ev.StopPropagation()
			} else if cur >= 0 && items[cur].Kind == MenuSubmenu && !items[cur].Disabled {
				openSubmenu(cur, true, 1)
				ev.StopPropagation()
			} else if !host.isSubmenu && cfg.onBarNext != nil {
				cfg.onBarNext()
				ev.StopPropagation()
			}
		case input.KeyLeft:
			if cur >= 0 && items[cur].Kind == MenuPalette && !items[cur].Disabled {
				swIdx := ensurePaletteSwatch(state, cur, items[cur])
				nxt := stepPaletteSwatch(items[cur].Children, swIdx, -1, cfg.loop)
				if nxt >= 0 {
					state.paletteCursors[cur] = nxt
					state.paletteTick.Set(state.paletteTick.Peek() + 1)
					if host.invalidate != nil {
						host.invalidate()
					}
				}
				ev.StopPropagation()
			} else if host.isSubmenu {
				if host.onCloseSelf != nil {
					host.onCloseSelf(focus.DismissProgrammatic)
				}
				ev.StopPropagation()
			} else if cfg.onBarPrev != nil {
				cfg.onBarPrev()
				ev.StopPropagation()
			}
		case input.KeyEscape:
			if host.onCloseSelf != nil && (host.isSubmenu || cfg.allowDismiss(focus.DismissEscape)) {
				host.onCloseSelf(focus.DismissEscape)
			}
			ev.StopPropagation()
		default:
			if idx, ok := state.ta.MatchKey(
				ev,
				len(items),
				max(cur, 0),
				func(i int) string { return items[i].Label },
				func(i int) bool { return !isMenuNavigable(items[i]) },
			); ok {
				moveTo(idx)
				ev.StopPropagation()
			}
		}
	}

	handleTextInput := func(ev *ui.InputEvent) {
		if ev.Text == "" || ev.Text == " " {
			return
		}
		cur := currentIdx()
		if idx, ok := state.ta.MatchText(
			ev.Text,
			ev.Timestamp,
			len(items),
			max(cur, 0),
			func(i int) string { return items[i].Label },
			func(i int) bool { return !isMenuNavigable(items[i]) },
		); ok {
			moveTo(idx)
			ev.StopPropagation()
		}
	}

	panel := ui.Col(c).Cross(ui.AlignStretch).Ref(&state.panelRef)
	if host.configurePanel != nil {
		panel = host.configurePanel(panel)
	}
	if !host.active {
		panel = panel.PassThrough()
	}
	panel = panel.
		Access(ui.Access{
			Role:   input.RoleMenu,
			Label:  host.label,
			States: input.AccessVertical,
		}).
		OnKeyDown(handleKeyDown).
		Input(ui.Input{
			Opaque:      true,
			OnTextInput: handleTextInput,
			OnPointerDown: func(ev *ui.InputEvent) {
				ev.StopPropagation()
			},
			OnPointerUp: func(ev *ui.InputEvent) {
				ev.StopPropagation()
			},
			OnClick: func(ev *ui.InputEvent) {
				ev.StopPropagation()
			},
			OnPointerHover: func(entered bool, _ *ui.InputEvent) {
				if host.onPanelHover != nil {
					host.onPanelHover(entered)
				}
			},
			OnPointerMove: func(ev *ui.InputEvent) {
				if ev != nil {
					moved := state.hasLastPtr && (state.lastPtrX != ev.WindowX || state.lastPtrY != ev.WindowY)
					if moved && state.pendingSubClose.Peek() && state.openSub.Peek() >= 0 && !state.hoverSubPanel {
						if !headingToSubmenu(state, host, ev) {
							settlePendingSubClose()
						}
					}
					if moved {
						state.prevPtrX, state.prevPtrY, state.hasPrevPtr = state.lastPtrX, state.lastPtrY, true
					}
					state.lastPtrX = ev.WindowX
					state.lastPtrY = ev.WindowY
					state.hasLastPtr = true
					state.hasClosePtr = false
				}
			},
		})

	if cfg.renderContainer != nil {
		cfg.renderContainer(c, panel, host.overlayState)
	}
	if !host.active {
		panel = panel.PassThrough()
	}
	if cfg.onMountedRef != nil {
		cfg.onMountedRef(&state.panelRef)
	}

	panel.Body(func() {
		hi := state.hilite.Get(c)
		openSub := state.openSub.Get(c)
		pendClose := state.pendingSubClose.Get(c)
		_ = state.subCloseRev.Get(c)
		_ = state.paletteTick.Get(c)
		if pendClose && openSub >= 0 {
			now := c.Now()
			if !state.hasSubCloseDeadline {
				state.subCloseDeadline = now + submenuSafeTriangleDelay
				state.hasSubCloseDeadline = true
			}
			if now >= state.subCloseDeadline {
				state.hasSubCloseDeadline = false
				if nextHi, nextSub, ok := settlePendingSubClose(); ok {
					hi, openSub = nextHi, nextSub
				}
			} else {
				c.WakeAfter(state.subCloseDeadline - now)
			}
		} else {
			state.hasSubCloseDeadline = false
		}
		posInSet := 0

		for i := range items {
			idx := i
			it := items[i]
			nav := isMenuNavigable(it)
			subOpen := it.Kind == MenuSubmenu && openSub == idx && !it.Disabled

			if it.Kind != MenuSeparator && it.Kind != MenuGroup {
				posInSet++
			}
			itemPosInSet := posInSet

			ui.Key(c, idx, func() {
				if it.Kind == MenuSeparator || it.Kind == MenuGroup {
					acc := ui.Access{Role: input.RoleSeparator}
					if it.Kind == MenuGroup {
						lbl := it.GroupLabel
						if lbl == "" {
							lbl = it.Label
						}
						acc = ui.Access{Role: input.RoleHeading, Label: lbl}
					}
					h := ui.Row(c).Access(acc)
					if cfg.renderItem != nil {
						cfg.renderItem(c, h, it, MenuRenderItemState{
							Disabled: true,
							Index:    idx,
							Count:    len(items),
						})
					}
					if !host.active {
						h = h.PassThrough()
					}
					return
				}

				itemRef := state.itemRefs[idx]
				itemH := ui.Row(c).Ref(itemRef)
				if host.recordBounds {
					itemH = itemH.OnLayout(func(b, _ geom.RectF) {
						if idx < len(state.itemBounds) {
							state.itemBounds[idx] = b
						}
					})
				}
				itemH = itemH.
					Focusable().
					Disabled(it.Disabled).
					TabIndex(state.roving.TabIndex(c, idx)).
					Access(menuItemAccess(it, subOpen, itemPosInSet, setSize, func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
						if it.Disabled {
							return false
						}
						switch kind {
						case input.AccessPress:
							activateIdx(idx, nil)
							return true
						case input.AccessExpand:
							if it.Kind == MenuSubmenu {
								openSubmenu(idx, true, 1)
								return true
							}
						case input.AccessCollapse:
							if it.Kind == MenuSubmenu && state.openSub.Peek() == idx {
								closeSubmenu()
								return true
							}
						}
						return false
					}))
				state.roving.Register(idx, itemRef, !nav)

				if nav {
					itemH = itemH.
						Cursor(input.CursorPointer).
						Input(ui.Input{
							OnPointerHover: func(entered bool, ev *ui.InputEvent) {
								if !entered {
									return
								}
								if state.hasClosePtr && ev != nil && ev.WindowX == state.closePtrX && ev.WindowY == state.closePtrY {
									return
								}
								// Entering a row on this panel proves the pointer is no longer
								// inside a child submenu (important across separate OS flyout
								// windows where parent PointerMove can precede child Leave).
								wasInSub := state.hoverSubPanel
								state.hoverSubPanel = false
								curOpenSub := state.openSub.Peek()
								if curOpenSub >= 0 && curOpenSub != idx && !wasInSub && headingToSubmenu(state, host, ev) {
									// Pointer is moving diagonally toward the open submenu:
									// hold the submenu and its trigger highlight during the
									// safe-triangle grace window so crossing sibling rows does
									// not flicker or dismiss the submenu prematurely.
									state.pendingHilite = idx
									if it.Kind == MenuSubmenu {
										state.pendingSubOpen = idx
									} else {
										state.pendingSubOpen = -1
									}
									state.graceSubClose = true
									state.hasSubCloseDeadline = false
									state.pendingSubClose.Set(true)
									state.subCloseRev.Set(state.subCloseRev.Peek() + 1)
									if host.invalidate != nil {
										host.invalidate()
									}
									return
								}

								changed := state.hilite.Peek() != idx
								focusHoveredItem(idx)
								if it.Kind == MenuSubmenu {
									if curOpenSub == idx {
										state.clearPendingSubClose()
									} else {
										state.clearPendingSubClose()
										openSubmenu(idx, false, 0)
										changed = false
									}
								} else if curOpenSub != -1 {
									// Vertical sibling move or movement away from the open
									// submenu: close immediately and transfer hover in one frame.
									closeSubmenu()
									changed = false
								}
								if changed && host.invalidate != nil {
									host.invalidate()
								}
							},
						}).
						OnClick(func(ev *ui.InputEvent) {
							if it.Kind != MenuPalette {
								activateIdx(idx, ev)
							}
						})
				}

				if cfg.renderItem != nil {
					palIdx := -1
					var selectSwatch func(int)
					if it.Kind == MenuPalette {
						if idx == hi || itemRef.IsFocused(c) {
							palIdx = ensurePaletteSwatch(state, idx, it)
						}
						selectSwatch = func(swIdx int) {
							activateSwatch(idx, swIdx, nil)
						}
					}
					cfg.renderItem(c, itemH, it, MenuRenderItemState{
						Highlighted:  idx == hi,
						Focused:      itemRef.IsFocused(c),
						Disabled:     it.Disabled,
						Checked:      it.Checked,
						SubmenuOpen:  subOpen,
						PaletteIndex: palIdx,
						SelectSwatch: selectSwatch,
						Index:        idx,
						Count:        len(items),
					})
				}
				if !host.active {
					itemH = itemH.PassThrough()
				}

				if it.Kind == MenuSubmenu && host.renderSubmenu != nil {
					host.renderSubmenu(c, idx, it, itemRef, subOpen)
				}
			})
		}

		if host.needsFocus {
			switch {
			case initFocusTarget >= 0:
				state.roving.FocusItem(initFocusTarget)
			case hi >= 0 && hi < len(state.itemRefs) && state.itemRefs[hi] != nil:
				state.itemRefs[hi].Focus(ui.FocusOpts{Quiet: true})
			default:
				state.panelRef.Focus(ui.FocusOpts{Quiet: true})
			}
		} else if initFocusTarget >= 0 {
			state.roving.FocusItem(initFocusTarget)
		}
	})
}

const (
	// submenuSafeTriangleDelay is the grace window used while the pointer is
	// travelling diagonally inside the safe triangle toward an open submenu.
	// Vertical moves to sibling items or moves away close immediately.
	submenuSafeTriangleDelay = 400 * time.Millisecond
)

// headingToSubmenu reports whether the pointer event ev lies inside the safe
// triangle spanned by the previous pointer sample and the open submenu's near
// edge, i.e. the pointer is moving diagonally toward the submenu.
func headingToSubmenu(state *menuLevelState, host menuLevelHost, ev *ui.InputEvent) bool {
	if ev == nil || state.hoverSubPanel {
		return state.hoverSubPanel
	}
	rect, hasRect := state.subRect, state.hasSubRect
	if host.subRectFunc != nil {
		if r, ok := host.subRectFunc(); ok {
			rect, hasRect = r, true
		}
	}
	if !hasRect {
		return false
	}
	ax, ay, ok := state.lastPtrX, state.lastPtrY, state.hasLastPtr
	if ok && ax == ev.WindowX && ay == ev.WindowY {
		ax, ay, ok = state.prevPtrX, state.prevPtrY, state.hasPrevPtr
	}
	return ok && pointInSafeTriangle(ax, ay, ev.WindowX, ev.WindowY, rect)
}

func pointInSafeTriangle(ax, ay, px, py float32, rect geom.RectF) bool {
	if rect.W <= 0 || rect.H <= 0 {
		return false
	}
	edgeX := float32(rect.X)
	if float32(rect.X)+float32(rect.W) <= ax {
		edgeX = float32(rect.X) + float32(rect.W)
	}
	dx := px - ax
	dy := py - ay
	// Require strict horizontal progress toward the submenu's near edge.
	if edgeX > ax && dx <= 0 {
		return false
	}
	if edgeX < ax && dx >= 0 {
		return false
	}
	// Reject nearly-vertical sibling moves with minor horizontal hand wobble:
	// moving down/up to another entry has |dx| << |dy|, whereas aiming toward
	// a cascading submenu has meaningful horizontal intent.
	adx := dx
	if adx < 0 {
		adx = -adx
	}
	ady := dy
	if ady < 0 {
		ady = -ady
	}
	if adx < ady*0.35 {
		return false
	}
	bx, by := edgeX, float32(rect.Y)
	cx, cy := edgeX, float32(rect.Y)+float32(rect.H)
	sign := func(x1, y1, x2, y2, x3, y3 float32) float32 {
		return (x1-x3)*(y2-y3) - (x2-x3)*(y1-y3)
	}
	d1 := sign(px, py, ax, ay, bx, by)
	d2 := sign(px, py, bx, by, cx, cy)
	d3 := sign(px, py, cx, cy, ax, ay)
	hasNeg := d1 < 0 || d2 < 0 || d3 < 0
	hasPos := d1 > 0 || d2 > 0 || d3 > 0
	return !(hasNeg && hasPos)
}

// EditMenuItems returns the standard clipboard and selection edit actions
// ("Cut", "Copy", "Paste", "Select All") with both platform display shortcuts
// and structured ShortcutKey / ShortcutMods / Accelerator fields, querying
// enabled(cmd) for disabled state and invoking run(cmd) on selection.
func EditMenuItems(enabled func(cmd string) bool, run func(cmd string)) []MenuItem {
	prefix := "Ctrl+"
	if runtime.GOOS == "darwin" {
		prefix = "⌘"
	}
	defs := [4]struct {
		id, label, keyStr string
		key               input.Key
	}{
		{"cut", "Cut", "X", input.KeyX},
		{"copy", "Copy", "C", input.KeyC},
		{"paste", "Paste", "V", input.KeyV},
		{"selectAll", "Select All", "A", input.KeyA},
	}
	items := make([]MenuItem, 0, len(defs))
	for _, d := range defs {
		cmd := d.id
		items = append(items, MenuItem{
			ID:           cmd,
			Kind:         MenuAction,
			Label:        d.label,
			Shortcut:     prefix + d.keyStr,
			ShortcutKey:  d.key,
			ShortcutMods: input.ModPrimary,
			Accelerator:  "CmdOrCtrl+" + d.keyStr,
			Disabled:     enabled != nil && !enabled(cmd),
			OnSelect: func() {
				if run != nil {
					run(cmd)
				}
			},
		})
	}
	return items
}

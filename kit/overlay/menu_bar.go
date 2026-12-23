package overlay

import (
	"runtime"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

type contextMenuSlot struct {
	open         ui.State[bool]
	posX, posY   ui.State[float32]
	targetRef    *ui.Ref
	o            ContextMenuOpts
	ctrlClick    bool
	rtl          bool
	pendingFocus int
}

func (s *contextMenuSlot) openState() *ui.State[bool] {
	if s.o.Open != nil {
		return s.o.Open
	}
	return &s.open
}

func (s *contextMenuSlot) setOpen(next bool) {
	openState := s.openState()
	if openState.Peek() == next {
		return
	}
	openState.Set(next)
	if s.o.OnOpenChange != nil {
		s.o.OnOpenChange(next)
	}
}

func (s *contextMenuSlot) openAt(x, y float32, focusFirst bool) {
	if s.o.Disabled {
		return
	}
	if s.o.OnNativeOpen != nil && s.o.OnNativeOpen(x, y) {
		return
	}
	s.posX.Set(x)
	s.posY.Set(y)
	if focusFirst {
		s.pendingFocus = 1
	} else {
		s.pendingFocus = 0
	}
	if !s.openState().Peek() {
		s.setOpen(true)
	}
}

func (s *contextMenuSlot) openAtTargetEdge() {
	var x, y float32
	if b, ok := s.targetRef.Bounds(); ok {
		if s.rtl {
			x = float32(b.X + b.W)
		} else {
			x = float32(b.X)
		}
		y = float32(b.Y + b.H)
	}
	s.openAt(x, y, true)
}

func (s *contextMenuSlot) onPointerDown(ev *ui.InputEvent) {
	secondary := ev.Button == input.ButtonSecondary || (s.ctrlClick && ev.Button == input.ButtonPrimary && ev.Mods&input.ModCtrl != 0)
	if secondary {
		s.openAt(ev.WindowX, ev.WindowY, false)
		ev.PreventDefault()
		ev.StopPropagation()
	}
}

func (s *contextMenuSlot) onKeyDown(ev *ui.InputEvent) {
	if ev.Key == input.KeyContextMenu || (ev.Key == input.KeyF10 && ev.Mods&input.ModShift != 0) {
		s.openAtTargetEdge()
		ev.StopPropagation()
	}
}

func useContextMenuSlot(c *ui.Ctx, o ContextMenuOpts) *contextMenuSlot {
	slot := ui.Use[contextMenuSlot](c)
	slot.targetRef = ui.Use[ui.Ref](c)
	slot.o = o
	slot.rtl = c != nil && c.EffectiveDir() == ui.DirRTL
	ctrlClick := runtime.GOOS == "darwin"
	switch o.CtrlClick {
	case CtrlClickEnable:
		ctrlClick = true
	case CtrlClickDisable:
		ctrlClick = false
	}
	slot.ctrlClick = ctrlClick
	return slot
}

// ContextMenu wraps a target region and opens a positioned menu on secondary
// pointer click (button 2 or optional Ctrl+click) and KeyContextMenu / Shift+F10.
// It returns the target handle (style it inside renderTarget).
func ContextMenu(
	c *ui.Ctx,
	items []MenuItem,
	renderTarget func(c *ui.Ctx, h ui.Node),
	renderItem func(c *ui.Ctx, h ui.Node, item MenuItem, st MenuRenderItemState),
	opts ...ContextMenuOpts,
) ui.Node {
	var o ContextMenuOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	loop := !o.NoLoop
	subSide := submenuSideOrDefault(o.SubmenuSide)

	slot := useContextMenuSlot(c, o)
	targetH := ui.Box(c).Ref(slot.targetRef)
	if !o.NonFocusable {
		targetH = targetH.Focusable()
	}
	var actions input.AccessActions
	if !o.Disabled {
		actions = input.ActionShowMenu
	}
	targetH = targetH.
		Access(ui.Access{
			Role:        input.RoleGroup,
			Label:       o.Label,
			Description: o.Description,
			TestID:      o.TestID,
			Actions:     actions,
			OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
				if kind == input.AccessShowMenu && !o.Disabled {
					slot.openAtTargetEdge()
					return true
				}
				return false
			},
		})
	if renderTarget != nil {
		renderTarget(c, targetH)
	}
	targetH = targetH.
		Input(ui.Input{OnPointerDown: slot.onPointerDown}).
		OnKeyDown(slot.onKeyDown)

	ui.Scope(c, func(c *ui.Ctx) {
		openState := slot.openState()
		isOpen := openState.Get(c)
		px := slot.posX.Get(c)
		py := slot.posY.Get(c)
		if o.Disabled && isOpen {
			slot.setOpen(false)
			isOpen = false
		}
		renderContextMenuPanel(c, isOpen, px, py, slot.targetRef, geom.RectF{}, &slot.pendingFocus, slot.setOpen, items, renderItem, o, loop, subSide)
	})
	return targetH
}

// AttachContextMenu attaches ContextMenu behavior (secondary click, optional
// Ctrl+click, KeyContextMenu / Shift+F10) to an already-created handle el and
// renders the positioned menu. Unlike ContextMenu it leaves el's accessibility
// semantics untouched (no Role/Label/ActionShowMenu override) and does not
// make el focusable; it must be called in the same build that created el.
// It returns el.
func AttachContextMenu(
	c *ui.Ctx,
	el ui.Node,
	items []MenuItem,
	renderItem func(c *ui.Ctx, h ui.Node, item MenuItem, st MenuRenderItemState),
	opts ...ContextMenuOpts,
) ui.Node {
	if c == nil || el.Key() == 0 {
		return el
	}
	var o ContextMenuOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	loop := !o.NoLoop
	subSide := submenuSideOrDefault(o.SubmenuSide)

	// Key slot allocation and the portal scope by el.Key() (plus a widget tag
	// so composing AttachContextMenu with AttachTooltip/AttachPopover on the same
	// handle never collides). Handlers stay in the caller's scope (which owns el)
	// so a context-menu-only rebuild never chains duplicate handlers onto el.
	ui.Key(c, el.Key(), func() {
		ui.Key(c, "context-menu", func() {
			slot := useContextMenuSlot(c, o)
			el = el.
				Ref(slot.targetRef).
				Input(ui.Input{OnPointerDown: slot.onPointerDown}).
				OnKeyDown(slot.onKeyDown)

			ui.Scope(c, func(c *ui.Ctx) {
				openState := slot.openState()
				isOpen := openState.Get(c)
				px := slot.posX.Get(c)
				py := slot.posY.Get(c)
				if o.Disabled && isOpen {
					slot.setOpen(false)
					isOpen = false
				}
				renderContextMenuPanel(c, isOpen, px, py, slot.targetRef, geom.RectF{}, &slot.pendingFocus, slot.setOpen, items, renderItem, o, loop, subSide)
			})
		})
	})
	return el
}

// PopupContextMenuOpts configures PopupContextMenu. The embedded
// ContextMenuOpts carries the controlled Open state and shared menu options.
type PopupContextMenuOpts struct {
	ContextMenuOpts
	// X, Y are the window DIP coordinates where the menu opens.
	X, Y float32
	// Target is the node the menu is logically attached to (focus return,
	// outside-dismiss exclusion). TargetBounds is its window-space rect.
	Target       *ui.Ref
	TargetBounds geom.RectF
	Items        []MenuItem
	RenderItem   func(c *ui.Ctx, h ui.Node, item MenuItem, st MenuRenderItemState)
}

type popupContextMenuSlot struct {
	pendingFocus int
	lastOpen     bool
	inNative     bool
}

// PopupContextMenu renders a controlled context-menu overlay anchored at
// window DIP coordinates (opts.X, opts.Y) relative to opts.Target when
// opts.Open is true, without wrapping the caller's target node.
// When opts.OnNativeOpen is set, it is consulted once per closed->open
// transition; returning true suppresses the drawn menu and closes opts.Open.
func PopupContextMenu(c *ui.Ctx, opts PopupContextMenuOpts) {
	o := opts.ContextMenuOpts
	open := o.Open
	px, py := opts.X, opts.Y
	targetRef, targetBounds := opts.Target, opts.TargetBounds
	items, renderItem := opts.Items, opts.RenderItem
	loop := !o.NoLoop
	subSide := submenuSideOrDefault(o.SubmenuSide)

	ui.Scope(c, func(c *ui.Ctx) {
		slot := ui.Use[popupContextMenuSlot](c)
		isOpen := false
		if open != nil {
			isOpen = open.Get(c) && !o.Disabled
		}
		if isOpen {
			if o.OnNativeOpen != nil && !slot.lastOpen && !slot.inNative {
				slot.inNative = true
				handled := o.OnNativeOpen(px, py)
				slot.inNative = false
				if handled {
					if open != nil {
						open.Set(false)
					}
					isOpen = false
				}
			}
			slot.lastOpen = isOpen
		} else {
			slot.lastOpen = false
		}
		setOpen := func(next bool) {
			if open != nil {
				if open.Peek() == next {
					return
				}
				open.Set(next)
			}
			if o.OnOpenChange != nil {
				o.OnOpenChange(next)
			}
		}
		renderContextMenuPanel(c, isOpen, px, py, targetRef, targetBounds, &slot.pendingFocus, setOpen, items, renderItem, o, loop, subSide)
	})
}

func renderContextMenuPanel(
	c *ui.Ctx,
	isOpen bool,
	px, py float32,
	targetRef *ui.Ref,
	fallbackBounds geom.RectF,
	pendingFocus *int,
	setOpen func(bool),
	items []MenuItem,
	renderItem func(c *ui.Ctx, h ui.Node, item MenuItem, st MenuRenderItemState),
	o ContextMenuOpts,
	loop bool,
	subSide ui.AnchorSide,
) {
	resolvedItems := items
	if isOpen && o.ItemsFunc != nil {
		resolvedItems = o.ItemsFunc()
		if len(resolvedItems) == 0 {
			setOpen(false)
			isOpen = false
		}
	}

	// Anchor the menu portal to a 0x0 pass-through point portal at (px, py) so
	// vertical flip (AnchorBottom <-> AnchorTop) and RTL alignment (AnchorStart
	// -> AnchorEnd opening leftward from cursor) operate around the cursor point
	// rather than mirroring/reflecting across the target widget bounds.
	// Keep pointNode mounted across the exit transition so an exiting menu
	// never teleports back to targetRef before its transition completes.
	// Using AnchorRight+NoFlip+NoClamp on the point portal keeps it RTL-invariant
	// while preserving the logical AnchorRef FocusWithin/Escape chain to targetRef.
	pointRef := ui.Use[ui.Ref](c)
	menuAnchorRef := targetRef
	pointMounted := runOverlayTransition(c, isOpen, o.Transition, func(c *ui.Ctx, _ OverlayState) {
		pointZOrder := o.ZOrder
		if pointZOrder > 1 {
			pointZOrder--
		}
		pointDir := ui.DirAuto
		if c != nil && c.EffectiveDir() == ui.DirRTL {
			pointDir = ui.DirRTL
		}
		var tb geom.RectF
		hasTB := false
		if targetRef != nil {
			if b, ok := targetRef.Bounds(); ok {
				tb, hasTB = b, true
			} else if fallbackBounds.W > 0 || fallbackBounds.H > 0 {
				tb, hasTB = fallbackBounds, true
			}
		}
		pointNode := ui.Box(c).
			Size(ui.Px(0), ui.Px(0)).
			PassThrough().
			Dir(pointDir).
			Ref(pointRef)
		if targetRef != nil && hasTB {
			pointNode.Portal(ui.PortalOpts{
				ZOrder:    pointZOrder,
				AnchorRef: targetRef,
				Anchor: ui.AnchorOpts{
					Side:        ui.AnchorRight,
					Align:       ui.AnchorStart,
					Offset:      px - float32(tb.X+tb.W),
					CrossOffset: py - float32(tb.Y),
					NoFlip:      true,
					NoClamp:     true,
				},
			})
		} else {
			pointNode.
				InsetTop(py).
				InsetLeft(px).
				Portal(ui.PortalOpts{ZOrder: pointZOrder})
		}
	})
	if pointMounted {
		menuAnchorRef = pointRef
	}
	anchor := ui.AnchorOpts{
		Side:        ui.AnchorBottom,
		Align:       ui.AnchorStart,
		Offset:      0,
		CrossOffset: 0,
		Margin:      8,
		NoFlip:      false,
	}

	renderMenuPanel(c, isOpen, o.Transition, menuPanelCfg{
		items:            resolvedItems,
		zOrder:           o.ZOrder,
		anchorRef:        menuAnchorRef,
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
		flyoutAnchor:     geom.RectF{X: float64(px), Y: float64(py)},
		flyoutHasAnchor:  true,
		flyoutIsContext:  true,
		initialFocusDir:  pendingFocus,
		onSelect:         o.OnSelect,
		beforeDismiss:    o.OnBeforeDismiss,
		onCloseSelf: func(r focus.DismissReason) {
			setOpen(false)
			if o.OnDismiss != nil {
				o.OnDismiss(r)
			}
			if targetRef != nil && (r == focus.DismissEscape || r == focus.DismissSelection) {
				targetRef.Focus()
			}
		},
		onCloseAll: func(r focus.DismissReason) {
			setOpen(false)
			if o.OnDismiss != nil {
				o.OnDismiss(r)
			}
			if targetRef != nil && (r == focus.DismissEscape || r == focus.DismissSelection) {
				targetRef.Focus()
			}
		},
		renderItem:      renderItem,
		renderContainer: o.RenderContainer,
	})
}

// MenuBarTriggerParts is passed to MenuBar's renderTrigger for each section:
// the pre-wired trigger Handle (RoleMenuItem, roving focus, hover-switch), the
// section, its index, and whether its menu is open.
type MenuBarTriggerParts struct {
	Handle  ui.Node
	Section MenuBarSection
	Index   int
	Open    bool
}

type menuBarSlot struct {
	activeIdx            ui.State[int]
	roving               *focus.RovingController
	triggerRefs          []*ui.Ref
	justDismissedOutside bool
	dismissedIdx         int
	suppressNextClick    bool
	pendingMenuFocus     int
}

// MenuBar renders a horizontal RoleMenuBar with roving ArrowLeft/ArrowRight
// navigation, hover-switching while any menu is open, and coordinated dropdowns.
func MenuBar(
	c *ui.Ctx,
	sections []MenuBarSection,
	renderTrigger func(c *ui.Ctx, p MenuBarTriggerParts),
	renderItem func(c *ui.Ctx, h ui.Node, item MenuItem, st MenuRenderItemState),
	opts ...MenuBarOpts,
) ui.Node {
	var o MenuBarOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	loop := !o.NoLoop
	subSide := submenuSideOrDefault(o.SubmenuSide)

	barH := ui.Row(c).
		Access(ui.Access{
			Role:        input.RoleMenuBar,
			Label:       o.Label,
			Description: o.Description,
			TestID:      o.TestID,
			States:      input.AccessHorizontal,
		})

	isRTL := c != nil && c.EffectiveDir() == ui.DirRTL
	slot := ui.Use(c, func(s *menuBarSlot) {
		s.activeIdx.Set(-1)
		s.roving = focus.NewRovingController(focus.RovingOpts{
			Orientation: focus.Horizontal,
			Loop:        loop,
			RTL:         isRTL,
		}, 0)
		s.dismissedIdx = -1
	})
	slot.roving.SetOpts(focus.RovingOpts{
		Orientation: focus.Horizontal,
		Loop:        loop,
		RTL:         isRTL,
	})
	slot.roving.Begin(len(sections))
	if cap(slot.triggerRefs) < len(sections) {
		grown := make([]*ui.Ref, len(sections))
		copy(grown, slot.triggerRefs)
		slot.triggerRefs = grown
	} else {
		slot.triggerRefs = slot.triggerRefs[:len(sections)]
	}
	for i := range sections {
		if slot.triggerRefs[i] == nil {
			slot.triggerRefs[i] = &ui.Ref{}
		}
		// Pre-register every section before the TabIndex loop so disabling a
		// trailing active section falls back cleanly instead of dropping the bar
		// out of Tab order.
		slot.roving.Register(i, slot.triggerRefs[i], sections[i].Disabled)
	}

	barH.Body(func() {
		curOpen := slot.activeIdx.Get(c)
		if curOpen < 0 {
			slot.justDismissedOutside = false
			slot.dismissedIdx = -1
		}

		setActive := func(idx int) {
			if slot.activeIdx.Peek() == idx {
				return
			}
			slot.activeIdx.Set(idx)
			if o.OnOpenChange != nil {
				o.OnOpenChange(idx)
			}
		}

		moveSection := func(from, dir int, openMenu bool) {
			nxt, ok := slot.roving.Move(from, dir)
			if !ok {
				return
			}
			slot.roving.FocusItem(nxt)
			if openMenu {
				slot.pendingMenuFocus = 1
				setActive(nxt)
			}
		}

		for i := range sections {
			idx := i
			sec := sections[i]
			secOpen := curOpen == idx && !sec.Disabled
			ui.Key(c, idx, func() {
				trigH := ui.Row(c).Ref(slot.triggerRefs[idx])

				states := input.AccessFocusable
				if sec.Disabled {
					states = input.AccessDisabled
				} else if secOpen {
					states |= input.AccessExpanded
				}

				trigH = trigH.
					Focusable().
					Disabled(sec.Disabled).
					TabIndex(slot.roving.TabIndex(c, idx)).
					Access(ui.Access{
						Role:     input.RoleMenuItem,
						Label:    sec.Label,
						HasPopup: input.PopupMenu,
						States:   states,
						PosInSet: idx + 1,
						SetSize:  len(sections),
						Actions:  input.ActionPress,
						OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
							if !sec.Disabled && kind == input.AccessPress {
								slot.suppressNextClick = false
								if slot.activeIdx.Peek() == idx {
									setActive(-1)
								} else {
									slot.pendingMenuFocus = 1
									setActive(idx)
								}
								return true
							}
							return false
						},
					}).
					Input(ui.Input{
						OnPointerDown: func(ev *ui.InputEvent) {
							if ev.Button != 0 {
								return
							}
							if slot.justDismissedOutside {
								slot.justDismissedOutside = false
								slot.suppressNextClick = slot.dismissedIdx == idx
							} else {
								slot.suppressNextClick = false
							}
						},
						OnPointerCancel: func(*ui.InputEvent) {
							slot.suppressNextClick = false
						},
						OnPointerHover: func(entered bool, _ *ui.InputEvent) {
							if entered && !sec.Disabled {
								cur := slot.activeIdx.Peek()
								if cur >= 0 && cur != idx {
									slot.roving.FocusItem(idx, ui.FocusOpts{Quiet: true, PreventScroll: true})
									slot.pendingMenuFocus = 0
									setActive(idx)
								}
							}
						},
					}).
					OnClick(func(*ui.InputEvent) {
						if sec.Disabled {
							return
						}
						if slot.suppressNextClick {
							slot.suppressNextClick = false
							return
						}
						if slot.activeIdx.Peek() == idx {
							setActive(-1)
						} else {
							slot.roving.SetActive(idx)
							slot.pendingMenuFocus = 0
							setActive(idx)
						}
					}).
					OnKeyDown(func(ev *ui.InputEvent) {
						if sec.Disabled || ev == nil || ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) != 0 {
							return
						}
						leftDir, rightDir := -1, 1
						if isRTL {
							leftDir, rightDir = 1, -1
						}
						switch ev.Key {
						case input.KeyLeft:
							slot.suppressNextClick = false
							moveSection(idx, leftDir, slot.activeIdx.Peek() >= 0)
							ev.StopPropagation()
						case input.KeyRight:
							slot.suppressNextClick = false
							moveSection(idx, rightDir, slot.activeIdx.Peek() >= 0)
							ev.StopPropagation()
						case input.KeyDown, input.KeyEnter, input.KeySpace:
							if ev.Key != input.KeyDown && !isPlainActivateKey(ev) {
								return
							}
							slot.suppressNextClick = false
							slot.roving.SetActive(idx)
							slot.pendingMenuFocus = 1
							setActive(idx)
							ev.StopPropagation()
						case input.KeyUp:
							slot.suppressNextClick = false
							slot.roving.SetActive(idx)
							slot.pendingMenuFocus = -1
							setActive(idx)
							ev.StopPropagation()
						case input.KeyEscape:
							if slot.activeIdx.Peek() >= 0 {
								slot.suppressNextClick = false
								setActive(-1)
								ev.StopPropagation()
							}
						}
					})
				if !sec.Disabled {
					trigH = trigH.Cursor(input.CursorPointer)
				}

				if renderTrigger != nil {
					renderTrigger(c, MenuBarTriggerParts{Handle: trigH, Section: sec, Index: idx, Open: secOpen})
				}
			})
		}

		ui.Box(c).Absolute().Body(func() {
			ui.Scope(c, func(c *ui.Ctx) {
				openIdx := slot.activeIdx.Get(c)
				for i := range sections {
					idx := i
					sec := sections[i]
					secOpen := openIdx == idx && !sec.Disabled
					trigRef := slot.triggerRefs[idx]

					ui.Key(c, idx, func() {
						barTrigBounds, _ := trigRef.Bounds()
						secItems := sec.Items
						if secOpen && sec.ItemsFunc != nil {
							secItems = sec.ItemsFunc()
						}
						renderMenuPanel(c, secOpen, o.Transition, menuPanelCfg{
							items:            secItems,
							zOrder:           o.ZOrder,
							anchorRef:        trigRef,
							anchor:           ui.AnchorOpts{Side: ui.AnchorBottom, Align: ui.AnchorStart, Margin: 8},
							closeOnSelect:    o.CloseOnSelect,
							loop:             loop,
							submenuSide:      subSide,
							typeaheadReset:   o.TypeaheadReset,
							label:            sec.Label,
							transition:       o.Transition,
							flyout:           o.Flyout,
							flyoutMaterial:   o.FlyoutMaterial,
							flyoutRadius:     o.FlyoutRadius,
							flyoutFadeIn:     o.FlyoutFadeIn,
							flyoutSubmenuPad: o.FlyoutSubmenuPad,
							flyoutAnchor:     barTrigBounds,
							flyoutHasAnchor:  true,
							initialFocusDir:  &slot.pendingMenuFocus,
							onSelect: func(it MenuItem) {
								if o.OnSelect != nil {
									o.OnSelect(sec, it)
								}
							},
							onCloseSelf: func(r focus.DismissReason) {
								if r == focus.DismissOutside && slot.activeIdx.Peek() != idx {
									return
								}
								setActive(-1)
								if r == focus.DismissEscape || r == focus.DismissSelection {
									trigRef.Focus()
								}
							},
							onCloseAll: func(r focus.DismissReason) {
								setActive(-1)
								if r == focus.DismissEscape || r == focus.DismissSelection {
									trigRef.Focus()
								}
							},
							onBarPrev: func() {
								dir := -1
								if isRTL {
									dir = 1
								}
								moveSection(idx, dir, true)
							},
							onBarNext: func() {
								dir := 1
								if isRTL {
									dir = -1
								}
								moveSection(idx, dir, true)
							},
							onOutsidePortal: func() {
								slot.justDismissedOutside = true
								slot.dismissedIdx = idx
							},
							renderItem:      renderItem,
							renderContainer: o.RenderContainer,
						})
					})
				}
			})
		})
	})

	return barH
}

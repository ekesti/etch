package overlay

import (
	"math"
	"slices"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/ui"
)

type menuFlyoutSession struct {
	cfg        menuPanelCfg
	parentCtx  *ui.Ctx
	rev        ui.State[int]
	rtl        bool
	wasShown   bool
	fallback   bool
	rootAnchor geom.RectF
	levels     []*menuFlyoutLevel
}

type menuFlyoutLevel struct {
	subIdx          int
	gen             uint64
	side            ui.AnchorSide
	anchor          geom.RectF
	pendingFocusDir int
	needsFocus      bool
	outsideApproved bool
	state           *menuLevelState
	handle          *ui.Flyout
}

// Dispose closes all open OS flyout levels when the enclosing scope unmounts.
func (s *menuFlyoutSession) Dispose() { s.closeFrom(0) }

func renderMenuFlyout(c *ui.Ctx, shown bool, cfg menuPanelCfg) bool {
	sess := ui.Use[menuFlyoutSession](c)
	_ = sess.rev.Get(c)
	sess.cfg, sess.parentCtx, sess.rtl = cfg, c, c.EffectiveDir() == ui.DirRTL

	if !shown {
		sess.wasShown = false
		sess.closeFrom(0)
		// If we fell back to in-window Portal during this open cycle, let its exit transition finish.
		return !sess.fallback
	}
	if !sess.wasShown {
		sess.wasShown = true
		sess.fallback = false
	}
	if sess.fallback {
		return false
	}

	anchor := sess.resolveRootAnchor()
	if len(sess.levels) == 0 {
		if !sess.openRoot(anchor) {
			sess.fallback = true
			return false
		}
		return true
	}

	if anchor != sess.rootAnchor && (anchor.W > 0 || anchor.H > 0 || cfg.flyoutIsContext) {
		sess.rootAnchor = anchor
		sess.closeFrom(1)
		if len(sess.levels) > 0 {
			sess.levels[0].state.openSub.Set(-1)
			sess.levels[0].state.clearPendingSubClose()
			sess.levels[0].handle.SetAnchor(anchor)
		}
	}
	sess.syncAndInvalidate()
	return true
}

func (s *menuFlyoutSession) resolveRootAnchor() geom.RectF {
	if s.cfg.flyoutHasAnchor && (s.cfg.flyoutIsContext || s.cfg.flyoutAnchor.W > 0 || s.cfg.flyoutAnchor.H > 0) {
		return s.cfg.flyoutAnchor
	}
	if s.cfg.anchorRef != nil {
		if b, ok := s.cfg.anchorRef.Bounds(); ok {
			return b
		}
	}
	return s.cfg.flyoutAnchor
}

func (s *menuFlyoutSession) rootPlacement() (ui.AnchorSide, ui.AnchorAlign, int) {
	if s.cfg.flyoutIsContext {
		if s.rtl {
			return ui.AnchorBottom, ui.AnchorEnd, 0
		}
		return ui.AnchorBottom, ui.AnchorStart, 0
	}
	side, align := flyoutPlacementFromAnchor(s.cfg.anchor, s.rtl)
	return side, align, int(math.Round(float64(s.cfg.anchor.Offset)))
}

func flyoutPlacementFromAnchor(a ui.AnchorOpts, rtl bool) (ui.AnchorSide, ui.AnchorAlign) {
	side := a.Side
	align := a.Align
	if (side == ui.AnchorBottom || side == ui.AnchorTop) && rtl {
		if align == ui.AnchorStart {
			align = ui.AnchorEnd
		} else if align == ui.AnchorEnd {
			align = ui.AnchorStart
		}
	}
	return side, align
}

func (s *menuFlyoutSession) mountLevel(subIdx, initFocusDir int, takeFocus bool, spec ui.FlyoutSpec) bool {
	if s.parentCtx == nil {
		return false
	}
	lv := &menuFlyoutLevel{
		subIdx:          subIdx,
		side:            spec.Side,
		anchor:          spec.Anchor,
		pendingFocusDir: initFocusDir,
		needsFocus:      takeFocus,
		state:           newMenuLevelState(s.cfg.loop, s.cfg.typeaheadReset),
	}
	spec.Focusable = true
	spec.Shadow = true
	spec.Material = s.cfg.flyoutMaterial
	spec.Radius = s.cfg.flyoutRadius
	spec.FadeIn = s.cfg.flyoutFadeIn
	s.levels = append(s.levels, lv)
	h := s.parentCtx.OpenFlyout(spec, func(fc *ui.Ctx) { s.buildLevel(fc, lv) })
	if h == nil {
		s.levels = s.levels[:len(s.levels)-1]
		return false
	}
	lv.handle = h
	if subIdx < 0 {
		h.OnBeforeClose(func() bool {
			// Programmatic closeFrom removes lv from s.levels before calling Close().
			// If lv is still at level 0, this is an outside/OS-initiated dismiss.
			if slices.Index(s.levels, lv) == 0 {
				ok := s.cfg.allowDismiss(focus.DismissOutside)
				lv.outsideApproved = ok
				return ok
			}
			return true
		})
	}
	h.OnClosed(func() { s.onLevelClosed(lv) })
	h.Show(takeFocus)
	return true
}

func (s *menuFlyoutSession) openRoot(anchor geom.RectF) bool {
	initDir := 0
	if s.cfg.initialFocusDir != nil {
		initDir = *s.cfg.initialFocusDir
		*s.cfg.initialFocusDir = 0
	}
	side, align, gap := s.rootPlacement()
	s.rootAnchor = anchor
	s.levels = s.levels[:0]
	return s.mountLevel(-1, initDir, true, ui.FlyoutSpec{Anchor: anchor, Side: side, Align: align, Gap: gap})
}

func (s *menuFlyoutSession) openSubmenu(parentLevelIdx, itemIdx int, takeFocus bool, initFocusDir int) bool {
	if parentLevelIdx < 0 || parentLevelIdx >= len(s.levels) {
		return false
	}
	if next := parentLevelIdx + 1; next < len(s.levels) && s.levels[next].subIdx == itemIdx {
		if takeFocus {
			subLv := s.levels[next]
			if initFocusDir != 0 {
				subLv.pendingFocusDir = initFocusDir
			}
			subLv.needsFocus = true
			subLv.handle.Focus()
			subLv.handle.Invalidate()
		}
		return true
	}
	above := s.levels[parentLevelIdx]
	var row geom.RectF
	if itemIdx >= 0 && itemIdx < len(above.state.itemRefs) && above.state.itemRefs[itemIdx] != nil {
		if b, ok := above.state.itemRefs[itemIdx].Bounds(); ok && (b.W > 0 || b.H > 0) {
			row = b
		}
	}
	if row.W <= 0 && row.H <= 0 && itemIdx >= 0 && itemIdx < len(above.state.itemBounds) {
		row = above.state.itemBounds[itemIdx]
	}
	pad := float64(s.cfg.flyoutSubmenuPad)
	side := ui.AnchorRight
	if s.cfg.submenuSide == ui.AnchorLeft || (s.cfg.submenuSide == 0 && s.rtl) {
		side = ui.AnchorLeft
	}
	anchor := geom.RectF{X: row.X, Y: row.Y - pad, W: row.W, H: row.H + 2*pad}

	if next := parentLevelIdx + 1; next < len(s.levels) {
		subLv := s.levels[next]
		if subLv.handle != nil && subLv.side == side && subLv.handle.CanSetAnchor() {
			// Reuse the open submenu flyout window in place: close only deeper levels,
			// reset submenu state, invalidate content, then re-anchor atomically.
			s.closeFrom(next + 1)
			above.state.hoverSubPanel = false
			above.state.hasSubRect = false
			subLv.subIdx = itemIdx
			subLv.gen++
			subLv.anchor = anchor
			subLv.pendingFocusDir = initFocusDir
			subLv.needsFocus = takeFocus
			subLv.state = newMenuLevelState(s.cfg.loop, s.cfg.typeaheadReset)
			subLv.handle.Invalidate()
			subLv.handle.SetAnchor(anchor)
			if takeFocus {
				subLv.handle.Focus()
			}
			return true
		}
	}

	s.closeFrom(parentLevelIdx + 1)
	return s.mountLevel(itemIdx, initFocusDir, takeFocus, ui.FlyoutSpec{
		Parent: above.handle,
		Anchor: anchor,
		Side:   side,
		Align:  ui.AnchorStart,
	})
}

func (s *menuFlyoutSession) closeFrom(k int) {
	k = max(k, 0)
	if k >= len(s.levels) {
		return
	}
	if k > 0 {
		s.levels[k-1].state.hasSubRect = false
	}
	gone := append([]*menuFlyoutLevel(nil), s.levels[k:]...)
	s.levels = s.levels[:k]
	for i := len(gone) - 1; i >= 0; i-- {
		if gone[i].handle != nil {
			gone[i].handle.Close()
		}
	}
}

func (s *menuFlyoutSession) resetParent(parentIdx int, focusParent bool) {
	parent := s.levels[parentIdx]
	parent.state.openSub.Set(-1)
	parent.state.clearPendingSubClose()
	parent.state.hoverSubPanel = false
	parent.state.hasSubRect = false
	parent.needsFocus = true
	if parent.handle != nil {
		if focusParent {
			parent.handle.Focus()
		}
		parent.handle.Invalidate()
	}
}

func (s *menuFlyoutSession) onLevelClosed(lv *menuFlyoutLevel) {
	k := slices.Index(s.levels, lv)
	if k < 0 {
		return
	}
	if k == 0 && !lv.outsideApproved && !s.cfg.allowDismiss(focus.DismissOutside) {
		s.closeFrom(1)
		s.levels = s.levels[:0]
		_ = s.openRoot(s.resolveRootAnchor())
		return
	}
	s.closeFrom(k + 1)
	s.levels = s.levels[:k]
	if k == 0 {
		if s.cfg.onOutsidePortal != nil {
			s.cfg.onOutsidePortal()
		}
		if s.cfg.onCloseAll != nil {
			s.cfg.onCloseAll(focus.DismissOutside)
		}
		return
	}
	s.resetParent(k-1, false)
}

func (s *menuFlyoutSession) dismissAll(reason focus.DismissReason) {
	s.closeFrom(0)
	if s.cfg.onCloseAll != nil {
		s.cfg.onCloseAll(reason)
	}
}

func (s *menuFlyoutSession) syncAndInvalidate() {
	for k := 1; k < len(s.levels); k++ {
		if _, _, ok := s.itemsForLevel(k); !ok {
			s.closeFrom(k)
			s.levels[k-1].state.openSub.Set(-1)
			s.levels[k-1].state.clearPendingSubClose()
			break
		}
	}
	for _, lv := range s.levels {
		if lv.handle != nil {
			lv.handle.Invalidate()
		}
	}
}

func (s *menuFlyoutSession) itemsForLevel(k int) ([]MenuItem, string, bool) {
	if k < 0 || k >= len(s.levels) {
		return nil, "", false
	}
	items := flattenMenuItems(s.cfg.items)
	label := s.cfg.label
	for i := 1; i <= k; i++ {
		subIdx := s.levels[i].subIdx
		if subIdx < 0 || subIdx >= len(items) || items[subIdx].Kind != MenuSubmenu || items[subIdx].Disabled {
			return nil, "", false
		}
		label = items[subIdx].Label
		items = flattenMenuItems(items[subIdx].Children)
	}
	return items, label, true
}

func (s *menuFlyoutSession) closeFromIndex(lv *menuFlyoutLevel, offset int) {
	if idx := slices.Index(s.levels, lv); idx >= 0 {
		s.closeFrom(idx + offset)
	}
}

func (s *menuFlyoutSession) buildLevel(fc *ui.Ctx, lv *menuFlyoutLevel) {
	k := slices.Index(s.levels, lv)
	items, label, ok := s.itemsForLevel(k)
	if !ok {
		return
	}
	runOverlayTransition(fc, true, s.cfg.transition, func(fc *ui.Ctx, st OverlayState) {
		initDir := 0
		needsFocus := lv.needsFocus
		if needsFocus {
			initDir, lv.needsFocus, lv.pendingFocusDir = lv.pendingFocusDir, false, 0
		}
		st.InFlyout = true
		st.HasMaterial = fc.Env().ShowsMaterial
		ui.Key(fc, lv.gen, func() {
			renderMenuLevelBody(fc, items, lv.state, menuLevelHost{
				cfg:          s.cfg,
				label:        label,
				active:       true,
				isSubmenu:    k > 0,
				overlayState: st,
				initFocusDir: initDir,
				needsFocus:   needsFocus,
				recordBounds: true,
				configurePanel: func(panel ui.Node) ui.Node {
					panel = panel.Focusable().TabIndex(-1)
					if k > 0 {
						panel = panel.OnLayout(func(b, _ geom.RectF) {
							if b.W <= 0 || b.H <= 0 {
								return
							}
							idx := slices.Index(s.levels, lv)
							if idx <= 0 {
								return
							}
							parent := s.levels[idx-1]
							// Express the child flyout's bounds in parent-flyout-local DIPs
							// (matching ev.WindowX/Y on the parent flyout window).
							x := lv.anchor.X + lv.anchor.W
							if lv.side == ui.AnchorLeft {
								x = lv.anchor.X - b.W
							}
							parent.state.subRect = geom.RectF{X: x, Y: lv.anchor.Y, W: b.W, H: b.H}
							parent.state.hasSubRect = true
						})
					}
					return panel
				},
				invalidate: func() {
					if lv.handle != nil {
						lv.handle.Invalidate()
					}
				},
				subRectFunc: func() (geom.RectF, bool) {
					idx := slices.Index(s.levels, lv)
					if idx >= 0 && idx+1 < len(s.levels) {
						if sub := s.levels[idx+1]; sub.handle != nil {
							if r, ok := sub.handle.RelativeBounds(); ok {
								return r, true
							}
						}
					}
					if lv.state.hasSubRect {
						return lv.state.subRect, true
					}
					return geom.RectF{}, false
				},
				onPanelHover: func(entered bool) {
					if idx := slices.Index(s.levels, lv); idx > 0 {
						parent := s.levels[idx-1]
						parent.state.hoverSubPanel = entered
						if entered {
							parent.state.clearPendingSubClose()
						}
					}
				},
				onItemHover: func() {
					if slices.Index(s.levels, lv) > 0 && lv.handle != nil {
						lv.handle.Focus()
					}
				},
				onOpenSubmenu: func(idx int, takeFocus bool, initFocusDir int) {
					s.openSubmenu(slices.Index(s.levels, lv), idx, takeFocus, initFocusDir)
				},
				onCloseSubmenu: func() { s.closeFromIndex(lv, 1) },
				onCloseSelf: func(r focus.DismissReason) {
					if idx := slices.Index(s.levels, lv); idx > 0 {
						s.closeFrom(idx)
						s.resetParent(idx-1, true)
					} else {
						s.dismissAll(r)
					}
				},
				onDismissAll: s.dismissAll,
				onAfterSelect: func(closed bool) {
					if !closed {
						s.rev.Set(s.rev.Peek() + 1)
						s.syncAndInvalidate()
					}
				},
			})
		})
	})
}

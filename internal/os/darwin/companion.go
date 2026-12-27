//go:build darwin && !ios

package darwin

// isAttachedPanel reports whether w is a parent-scoped non-activating
// companion panel (WindowOptions.Panel && WindowOptions.AttachedPanel && Parent != nil).
func (w *window) isAttachedPanel() bool {
	return w != nil && !w.closed && w.opts != nil &&
		w.opts.Panel && w.opts.AttachedPanel && w.parent != nil && !w.parent.closed
}

// showAttachedPanelInactive orders a non-activating attached NSPanel relative
// to its parent without activating the application or stealing key focus.
func (w *window) showAttachedPanelInactive() {
	if w.closed || w.win == 0 {
		return
	}
	w.hiddenWithParent, w.hidMiniaturized = false, false
	if w.isChild() && w.parent.onScreen() {
		w.b.orderingChildren = true
		w.orderAbove(w.parent.frontmost(w))
		w.b.orderingChildren = false
	} else if w.b.suppressActivation() {
		w.orderBackground()
	} else {
		// Keep a parent-scoped companion out of other apps' window stacks
		// when the parent is not currently on screen.
		send(w.win, "orderFront:", 0)
	}
	w.attach()
	w.orderChildrenLater()
}

// focusAttachedPanel orders an attached companion panel above its parent and
// takes key focus for temporary text input without activating the application
// or disturbing the parent's main-window status.
func (w *window) focusAttachedPanel() {
	if w.closed || w.win == 0 {
		return
	}
	if w.b.suppressActivation() {
		w.showAttachedPanelInactive()
		return
	}
	w.hiddenWithParent, w.hidMiniaturized = false, false
	if w.isChild() && w.parent.onScreen() {
		w.showAboveParent(true)
	} else {
		send(w.win, "orderFront:", 0)
		w.attach()
		w.orderChildrenLater()
	}
	w.takeKeyWithoutActivating()
}

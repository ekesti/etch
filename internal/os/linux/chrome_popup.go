//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"math"
	"strings"

	"ekesti.dev/wlx/proto/wlr"
	wlxdg "ekesti.dev/wlx/proto/xdg"

	"ekesti.dev/etch/internal/os/driver"
)

const (
	popupPadY          = 6
	popupClipInset     = popupPadY - 2
	popupRowHeight     = 30
	popupSepHeight     = 9
	popupSepPadX       = 10
	popupMinWidth      = 150
	popupMaxWidth      = 460
	popupCornerRadius  = 8
	popupHoverInsetX   = 4
	popupHoverInsetY   = 1
	popupHoverRadius   = 5
	popupTextX         = 14
	popupCheckTextX    = 28
	popupCheckCenterX  = 15.0
	popupRadioRadius   = 3.2
	popupRightPad      = 14
	popupLabelTrailPad = 18
	popupRightColGap   = 22
	popupSubmenuGap    = 0
)

// formatAccelerator converts Etch cross-platform accelerator tokens to Linux display labels.
func formatAccelerator(acc string) string {
	if acc == "" {
		return ""
	}
	parts := strings.Split(acc, "+")
	for i, part := range parts {
		switch strings.ToLower(strings.TrimSpace(part)) {
		case "cmdorctrl", "commandorcontrol", "control", "ctrl":
			parts[i] = "Ctrl"
		case "cmd", "command", "super", "meta":
			parts[i] = "Super"
		case "option", "alt":
			parts[i] = "Alt"
		case "shift":
			parts[i] = "Shift"
		}
	}
	return strings.Join(parts, "+")
}

type popupMenuRow struct {
	item   *driver.MenuItem
	label  string
	accel  string
	accelW int
	hasSub bool
	y, h   int
	sep    bool
}

func (r popupMenuRow) clickable() bool { return !r.sep && r.item != nil && r.item.Enabled }

func (r popupMenuRow) hasSubmenuItems() bool {
	return r.hasSub && r.item != nil && r.item.Submenu != nil && len(r.item.Submenu.Items) > 0
}

type popupMenu struct {
	layer      chromeLayer
	b          *Backend
	parent     *window
	parentMenu *popupMenu
	child      *popupMenu
	xdgPop     wlxdg.Popup

	rows          []popupMenuRow
	width         int
	contentWidth  int
	height        int
	contentHeight int
	scrollY       int
	scale         float64
	hasChecks     bool
	hoverIdx      int
	pressedIdx    int
	openSubIdx    int
	hasGrab       bool
	grabSerial    uint32
	done          bool
	chosenID      int
	dark          bool
	rtl           bool
}

func (pm *popupMenu) rootMenu() *popupMenu {
	cur := pm
	for cur.parentMenu != nil {
		cur = cur.parentMenu
	}
	return cur
}

func (pm *popupMenu) deepest() *popupMenu {
	cur := pm.rootMenu()
	for cur.child != nil {
		cur = cur.child
	}
	return cur
}

func (pm *popupMenu) containsSurface(cs chromeSurface) bool {
	if pm == nil || cs == nil {
		return false
	}
	for cur := pm.rootMenu(); cur != nil; cur = cur.child {
		if cur == cs {
			return true
		}
	}
	return false
}

func (pm *popupMenu) textX() int {
	if pm.hasChecks {
		return popupCheckTextX
	}
	return popupTextX
}

func (pm *popupMenu) canOpenSubmenu(idx int) bool {
	return idx >= 0 && idx < len(pm.rows) && pm.rows[idx].clickable() && pm.rows[idx].hasSub
}

func (b *Backend) showPopupMenu(m *driver.Menu, pw driver.Window, pos *driver.Point) {
	if m == nil || len(m.Items) == 0 || b.wl.Compositor.IsZero() || b.wl.XdgWmBase.IsZero() || b.wl.Shm.IsZero() {
		return
	}
	parent := b.resolvePopupParent(pw)
	if parent == nil {
		return
	}

	b.abortActivePopup()
	b.closeConflictingPopups(nil, parent)
	if parent.closed || (parent.xdgSurface.IsZero() && parent.layerSurface.IsZero()) {
		return
	}

	ax, ay := int(b.pointerX), int(b.pointerY)
	if pos != nil {
		ax, ay = pos.X, pos.Y
	}
	// xdg_positioner anchors are relative to parent xdg_surface window geometry,
	// which starts at y = -parent.csdHeight() when the CSD titlebar is active.
	ay += parent.csdHeight()
	parent.held.LiftAll(b.mods, parent.send)

	root := b.createPopupMenu(m.Items, m.RightToLeft, parent, nil, driver.Rect{X: ax, Y: ay, Width: 1, Height: 1})
	if root == nil {
		return
	}

	b.activePopup = root
	b.runChromeLoop(&root.done)
	if b.activePopup == root {
		b.activePopup = nil
	}
	chosen := root.chosenID
	root.destroy()

	if chosen != 0 {
		if !parent.closed && parent.h != nil {
			parent.h.MenuItemClicked(chosen)
		} else if b.h != nil {
			b.h.MenuItemClicked(chosen)
		}
	}
}

func (b *Backend) resolvePopupParent(pw driver.Window) *window {
	parent, _ := pw.(*window)
	if parent == nil {
		parent = b.pointerFocus
	}
	if parent == nil {
		for _, w := range b.windows {
			if w.visible && !w.closed && (!w.xdgSurface.IsZero() || !w.layerSurface.IsZero()) {
				parent = w
				break
			}
		}
	}
	if parent == nil || parent.closed || (parent.xdgSurface.IsZero() && parent.layerSurface.IsZero()) {
		return nil
	}
	return parent
}

func (b *Backend) abortActivePopup() {
	if b.activePopup != nil {
		b.activePopup.abort()
		b.activePopup = nil
	}
}

func (pm *popupMenu) layoutRows(items []*driver.MenuItem) bool {
	for _, it := range items {
		if it != nil && it.Visible && (it.Checked || it.Type == driver.MenuItemCheckbox || it.Type == driver.MenuItemRadio) {
			pm.hasChecks = true
			break
		}
	}

	textX := pm.textX()
	y := popupPadY
	maxW := popupMinWidth
	for _, it := range items {
		if it == nil || !it.Visible {
			continue
		}
		if it.Type == driver.MenuItemSeparator {
			pm.rows = append(pm.rows, popupMenuRow{item: it, y: y, h: popupSepHeight, sep: true})
			y += popupSepHeight
			continue
		}
		label := it.LabelWithSubtitleAndBadge()
		accel := formatAccelerator(it.Accelerator)
		hasSub := (it.Submenu != nil && len(it.Submenu.Items) > 0) || it.Type == driver.MenuItemSubmenu
		rowW := textX + measureChromeLine(label, false) + popupLabelTrailPad
		var accelW int
		if accel != "" {
			accelW = measureChromeLine(accel, true)
			rowW += accelW + popupRightColGap
		} else if hasSub {
			rowW += popupRightColGap
		}
		maxW = max(maxW, rowW)
		pm.rows = append(pm.rows, popupMenuRow{
			item:   it,
			label:  label,
			accel:  accel,
			accelW: accelW,
			hasSub: hasSub,
			y:      y,
			h:      popupRowHeight,
		})
		y += popupRowHeight
	}
	if len(pm.rows) == 0 {
		return false
	}
	pm.contentWidth = min(maxW, popupMaxWidth)
	pm.width = pm.contentWidth
	pm.contentHeight = y + popupPadY
	pm.height = pm.contentHeight
	return true
}

func (b *Backend) createPopupMenu(items []*driver.MenuItem, rtl bool, parent *window, parentMenu *popupMenu, anchor driver.Rect) *popupMenu {
	isRoot := parentMenu == nil
	if isRoot {
		if parent == nil {
			return nil
		}
		b.closeConflictingPopups(nil, parent)
		if parent.closed || (parent.xdgSurface.IsZero() && parent.layerSurface.IsZero()) {
			return nil
		}
	}
	parentXdgSurf := parent.xdgSurface
	var parentLayer wlr.LayerSurfaceV1
	var grabSerial uint32
	canGrab := true
	if !isRoot {
		parentXdgSurf = parentMenu.layer.xdgSurf
		canGrab = parentMenu.hasGrab
		grabSerial = parentMenu.grabSerial
		if grabSerial == 0 {
			grabSerial = parentMenu.rootMenu().grabSerial
		}
	} else {
		if parentXdgSurf.IsZero() {
			parentLayer = parent.layerSurface
		}
		grabSerial = b.grabSerial()
		if parent != nil && !parent.xdgPopup.IsZero() {
			canGrab = parent.hasGrab
			if grabSerial == 0 {
				grabSerial = parent.grabSerial
			}
		}
	}

	pm := &popupMenu{
		b:          b,
		parent:     parent,
		parentMenu: parentMenu,
		scale:      chromeScaleFor(b, parent),
		hoverIdx:   -1,
		pressedIdx: -1,
		openSubIdx: -1,
		grabSerial: grabSerial,
		dark:       theme{b}.IsDark(),
		rtl:        rtl,
	}
	if !pm.layoutRows(items) {
		return nil
	}
	if err := pm.layer.initXdgSurface(b, pm, pm.render); err != nil {
		return nil
	}

	flyout := driver.Flyout{Anchor: anchor, Side: driver.SideBottom, Align: driver.AlignStart}
	if isRoot {
		if rtl {
			flyout.Align = driver.AlignEnd
		}
	} else {
		flyout.Side = driver.SideRight
		flyout.Gap = popupSubmenuGap
	}
	posObj, err := b.buildPositioner(flyout, pm.width, pm.height)
	if err != nil {
		pm.layer.destroy(pm)
		return nil
	}
	if !isRoot {
		// Submenus must flip cleanly to the opposite side of the parent menu
		// rather than sliding horizontally on top of parent items.
		_ = posObj.SetConstraintAdjustment(xdgConstraintSubmenu)
	}
	xdgPop, err := pm.layer.xdgSurf.GetPopup(parentXdgSurf, posObj)
	_ = posObj.Destroy()
	if err != nil {
		pm.layer.destroy(pm)
		return nil
	}
	if isRoot && parentXdgSurf.IsZero() && !parentLayer.IsZero() {
		if err := parentLayer.GetPopup(xdgPop); err != nil {
			_ = xdgPop.Destroy()
			pm.layer.destroy(pm)
			return nil
		}
	}
	pm.xdgPop = xdgPop
	// Grab only when protocol-legal: root menus anchored to a non-popup parent
	// or child popups whose popup parent itself obtained an explicit grab.
	if canGrab && !b.seat().IsZero() && pm.grabSerial != 0 {
		if err := pm.xdgPop.Grab(b.seat(), pm.grabSerial); err == nil {
			pm.hasGrab = true
		}
	}
	pm.xdgPop.SetListener(wlxdg.PopupListener{
		Configure: func(_, _, w, h int32) {
			if cw := int(w); cw > 0 {
				pm.width = max(min(cw, pm.contentWidth), 1)
			}
			if ch := int(h); ch > 0 {
				if ch < pm.contentHeight {
					pm.height = max(ch, 1)
				} else {
					pm.height = pm.contentHeight
				}
				pm.clampScroll()
			}
		},
		PopupDone: func() {
			if pm.parentMenu != nil {
				pm.parentMenu.closeChild()
			} else {
				pm.done = true
			}
		},
	})

	pm.layer.commit()
	return pm
}

func (pm *popupMenu) closeChild() {
	if pm.child == nil {
		pm.openSubIdx = -1
		return
	}
	child := pm.child
	pm.child = nil
	pm.openSubIdx = -1
	child.destroy()
}

func (pm *popupMenu) openSubmenu(rowIdx int, selectFirst bool) {
	if rowIdx < 0 || rowIdx >= len(pm.rows) {
		return
	}
	row := pm.rows[rowIdx]
	if !row.hasSubmenuItems() || pm.layer.xdgSurf.IsZero() {
		return
	}
	if pm.openSubIdx == rowIdx && pm.child != nil {
		if selectFirst {
			pm.child.hoverIdx = -1
			pm.child.stepSelection(1)
		}
		return
	}
	pm.closeChild()
	// Anchor spans the full width of the parent popup so SideRight places the
	// submenu outside the right edge, and FLIP_X flips it outside the left edge.
	anchor := driver.Rect{X: 0, Y: row.y - pm.scrollY - popupPadY, Width: pm.width, Height: row.h}
	child := pm.b.createPopupMenu(row.item.Submenu.Items, pm.rtl, pm.parent, pm, anchor)
	if child == nil {
		return
	}
	pm.child = child
	pm.openSubIdx = rowIdx
	if selectFirst {
		child.stepSelection(1)
	}
}

func (pm *popupMenu) clampScroll() {
	pm.scrollY = max(0, min(pm.scrollY, max(pm.contentHeight-pm.height, 0)))
}

func (pm *popupMenu) ensureRowVisible(idx int) {
	if idx < 0 || idx >= len(pm.rows) || pm.contentHeight <= pm.height {
		return
	}
	row := pm.rows[idx]
	if row.y < pm.scrollY+popupPadY {
		pm.scrollY = row.y - popupPadY
	} else if row.y+row.h > pm.scrollY+pm.height-popupPadY {
		pm.scrollY = row.y + row.h - pm.height + popupPadY
	}
	pm.clampScroll()
}

func (pm *popupMenu) stepSelection(dir int) {
	n := len(pm.rows)
	if n == 0 || dir == 0 {
		return
	}
	idx := pm.hoverIdx
	for range n {
		idx = wrapIndex(idx, n, dir)
		if pm.rows[idx].clickable() {
			pm.hoverIdx = idx
			pm.ensureRowVisible(idx)
			pm.render()
			return
		}
	}
}

func (pm *popupMenu) activateRow(idx int, selectFirst bool) {
	if idx < 0 || idx >= len(pm.rows) || !pm.rows[idx].clickable() {
		return
	}
	row := pm.rows[idx]
	if row.hasSubmenuItems() {
		pm.openSubmenu(idx, selectFirst)
		return
	}
	root := pm.rootMenu()
	root.chosenID = row.item.ID
	root.done = true
}

func (pm *popupMenu) destroy() {
	// Wayland xdg_popup requires destroying child popups before their parent (LIFO).
	pm.closeChild()
	if !pm.xdgPop.IsZero() {
		_ = pm.xdgPop.Destroy()
		pm.xdgPop = wlxdg.Popup{}
	}
	pm.layer.destroy(pm)
}

func (pm *popupMenu) abort() {
	root := pm.rootMenu()
	root.done = true
	root.chosenID = 0
	root.destroy()
}

func (pm *popupMenu) render() {
	if !pm.layer.canRender() {
		return
	}
	pal := paletteFor(pm.dark)
	c := pm.layer.acquireCanvas(pm.width, pm.height, pm.scale, true)
	c.fillRoundRect(0, 0, pm.width, pm.height, popupCornerRadius, pal.bg)
	c.strokeRoundRect(0, 0, pm.width, pm.height, popupCornerRadius, pal.border)

	textX := pm.textX()
	for i, row := range pm.rows {
		ry := row.y - pm.scrollY
		if ry+row.h <= popupClipInset || ry >= pm.height-popupClipInset {
			continue
		}
		if row.sep {
			if sepW := pm.width - 2*popupSepPadX; sepW > 0 {
				c.fillHairlineH(popupSepPadX, ry+row.h/2, sepW, pal.separator)
			}
			continue
		}
		if i == pm.hoverIdx && row.clickable() {
			if hoverW := pm.width - 2*popupHoverInsetX; hoverW > 0 {
				c.fillRoundRect(popupHoverInsetX, ry+popupHoverInsetY, hoverW, row.h-2*popupHoverInsetY, popupHoverRadius, pal.hover)
			}
		}
		tc := pal.text
		if !row.clickable() {
			tc = pal.muted
		}
		cy := float64(ry) + float64(row.h)/2.0
		if row.item.Checked {
			if row.item.Type == driver.MenuItemRadio {
				c.drawCircle(popupCheckCenterX, cy, popupRadioRadius, pal.accent)
			} else {
				c.drawCheckmark(popupCheckCenterX, cy, pal.accent)
			}
		}

		drawAccel := false
		accelW := 0
		rightReserve := popupRightPad
		if row.accel != "" {
			accelW = row.accelW
			if accelW == 0 {
				accelW = measureChromeLine(row.accel, true)
			}
			if pm.width-popupRightPad-accelW > textX+popupLabelTrailPad {
				drawAccel = true
				rightReserve = popupRightPad + accelW + popupLabelTrailPad
			}
		} else if row.hasSub && pm.width-popupRightPad > textX+popupRightColGap/2 {
			rightReserve = popupRightPad + popupRightColGap
		}

		label := row.label
		if label == "" {
			label = row.item.Label
		}
		if avail := pm.width - textX - rightReserve; avail > 0 {
			if measureChromeLine(label, false) > avail {
				label = truncateChromeText(label, avail, false)
			}
			c.drawChromeTextCentered(textX, cy, label, false, tc)
		}

		if drawAccel {
			c.drawChromeTextCentered(pm.width-popupRightPad-accelW, cy, row.accel, true, pal.muted)
		} else if row.hasSub && pm.width > popupRightPad+4 {
			c.drawSubmenuChevron(float64(pm.width-popupRightPad), cy, pal.muted)
		}
	}
	if pm.contentHeight > pm.height {
		// Re-stroke rounded border cleanly over clipped scroll content.
		c.strokeRoundRect(0, 0, pm.width, pm.height, popupCornerRadius, pal.border)
	}

	pm.layer.present(c, false)
}

func (pm *popupMenu) rowAt(x, y float64) int {
	if x < 0 || x >= float64(pm.width) || y < 0 || y >= float64(pm.height) {
		return -1
	}
	yi := int(y) + pm.scrollY
	for i, row := range pm.rows {
		if !row.sep && yi >= row.y && yi < row.y+row.h {
			return i
		}
	}
	return -1
}

func (pm *popupMenu) onPointerScroll(dy float64) {
	if pm.contentHeight <= pm.height || dy == 0 {
		return
	}
	prev := pm.scrollY
	pm.scrollY += int(math.Round(dy))
	pm.clampScroll()
	if pm.scrollY != prev {
		pm.render()
	}
}

func (pm *popupMenu) onPointerMove(x, y float64) {
	idx := pm.rowAt(x, y)
	if idx != pm.hoverIdx {
		pm.hoverIdx = idx
		pm.render()
	}
	if pm.canOpenSubmenu(idx) {
		pm.openSubmenu(idx, false)
	} else if pm.child != nil {
		pm.closeChild()
	}
}

func (pm *popupMenu) onPointerLeave() {
	pm.pressedIdx = -1
	if pm.child != nil && pm.openSubIdx >= 0 {
		// Keep the submenu's parent row highlighted while the pointer moves
		// from the parent menu into the open submenu.
		if pm.hoverIdx != pm.openSubIdx {
			pm.hoverIdx = pm.openSubIdx
			pm.render()
		}
		return
	}
	if pm.hoverIdx != -1 {
		pm.hoverIdx = -1
		pm.render()
	}
}

func (pm *popupMenu) onPointerButton(btn int, pressed bool, x, y float64, _ uint32) {
	if btn != etchMouseLeft {
		return
	}
	idx := pm.rowAt(x, y)
	if pressed {
		pm.pressedIdx = idx
		return
	}
	downIdx := pm.pressedIdx
	pm.pressedIdx = -1
	if idx >= 0 && idx == downIdx {
		pm.hoverIdx = idx
		pm.activateRow(idx, false)
	}
}

func (pm *popupMenu) onKey(key driver.Key, pressed bool) {
	if !pressed {
		return
	}
	target := pm.deepest()
	switch key {
	case driver.KeyEscape, driver.KeyLeft:
		if target.parentMenu != nil {
			target.parentMenu.closeChild()
		} else {
			target.done = true
		}
	case driver.KeyDown:
		target.stepSelection(1)
	case driver.KeyUp:
		target.stepSelection(-1)
	case driver.KeyRight:
		if target.canOpenSubmenu(target.hoverIdx) {
			target.openSubmenu(target.hoverIdx, true)
		}
	case driver.KeyEnter, driver.KeySpace:
		target.activateRow(target.hoverIdx, true)
	}
}

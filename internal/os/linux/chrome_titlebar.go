//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"math"
	"os"
	"slices"
	"strings"

	wlxdg "ekesti.dev/wlx/proto/xdg"
	wlsurf "ekesti.dev/wlx/surface"

	"ekesti.dev/etch/internal/os/driver"
)

const (
	winBtnMinimize = "minimize"
	winBtnMaximize = "maximize"
	winBtnClose    = "close"

	titleBarDefaultHeight = 34
	csdTitleBarHeight     = titleBarDefaultHeight
	winBtnStep            = 30
	winBtnHoverRadius     = 11.0
	winBtnIconHalf        = 4
	winBtnStripPad        = 6
	csdEdgePad            = 8
	csdTitleGap           = 6
	csdMinTitleWidth      = 20
	csdResizeInset        = 5.0
	csdResizeCorner       = 14.0
)

var tilingDesktops = [...]string{"niri", "hyprland", "sway", "river", "i3", "bspwm", "dwm", "awesome"}

func isTilingDesktop() bool {
	d := strings.ToLower(os.Getenv("XDG_CURRENT_DESKTOP") + ":" + os.Getenv("XDG_SESSION_DESKTOP"))
	for _, wm := range tilingDesktops {
		if strings.Contains(d, wm) {
			return true
		}
	}
	return false
}

// parseButtonTokens splits a comma-separated GNOME button-layout segment.
// When filterControls is true, only minimize/maximize/close tokens are kept.
func parseButtonTokens(spec string, filterControls bool) []string {
	if spec == "" {
		return nil
	}
	var out []string
	for raw := range strings.SplitSeq(spec, ",") {
		tok := strings.TrimSpace(raw)
		if tok == "" {
			continue
		}
		if filterControls && tok != winBtnMinimize && tok != winBtnMaximize && tok != winBtnClose {
			continue
		}
		out = append(out, tok)
	}
	return out
}

func (w *window) controlButtonEnabled(kind string) bool {
	if w == nil {
		return false
	}
	switch kind {
	case winBtnMinimize:
		return w.minimizable
	case winBtnMaximize:
		return w.maximizable && w.resizable
	case winBtnClose:
		return w.closable
	default:
		return false
	}
}

func (w *window) invokeControlButton(kind string) {
	if w == nil || !w.controlButtonEnabled(kind) {
		return
	}
	switch kind {
	case winBtnMinimize:
		w.Minimize()
	case winBtnMaximize:
		if w.maximized {
			w.Unmaximize()
		} else {
			w.Maximize()
		}
	case winBtnClose:
		if w.h == nil || w.h.ShouldClose() {
			w.Close()
		}
	}
}

func stripWidth(n int) int {
	if n == 0 {
		return 0
	}
	return n*winBtnStep + 2*winBtnStripPad
}

func stripButtonAt(x, startX float64, buttons []string) int {
	if x < startX {
		return -1
	}
	if idx := int(x-startX) / winBtnStep; idx >= 0 && idx < len(buttons) {
		return idx
	}
	return -1
}

func drawWindowControlButton(c *bgraCanvas, cx, cy float64, kind string, enabled, hovered, dimmed bool, pal chromePalette) {
	if hovered {
		bg := pal.hover
		if kind == winBtnClose {
			bg = pal.destructive
		}
		c.drawCircle(cx, cy, winBtnHoverRadius, bg)
	}
	ic := pal.text
	if !enabled || dimmed {
		ic = pal.muted
	}
	if hovered && kind == winBtnClose {
		ic = pal.accentText
	}
	ix, iy := int(math.Round(cx)), int(math.Round(cy))
	const h = winBtnIconHalf
	switch kind {
	case winBtnMinimize:
		c.fillRect(ix-h, iy+1, 2*h+1, 1, ic)
	case winBtnMaximize:
		c.strokeRoundRect(ix-h, iy-h, 2*h+1, 2*h+1, 1, ic)
	case winBtnClose:
		c.drawLine(ix-h, iy-h, ix+h, iy+h, ic)
		c.drawLine(ix+h, iy-h, ix-h, iy+h, ic)
	}
}

func drawButtonStrip(c *bgraCanvas, w *window, startX, cy float64, buttons []string, hoverIdx int, dimmed bool, pal chromePalette) {
	for i, kind := range buttons {
		cx := startX + float64(i*winBtnStep) + float64(winBtnStep)/2.0
		enabled := w.controlButtonEnabled(kind)
		drawWindowControlButton(c, cx, cy, kind, enabled, enabled && i == hoverIdx, dimmed, pal)
	}
}

// --- Hidden TitleBar Window Controls Overlay (wl_subsurface) ---

type windowButtonsOverlay struct {
	w           *window
	layer       chromeLayer
	buttons     []string
	leading     bool
	width       int
	height      int
	hoverIdx    int
	pressedIdx  int
	themeSource string
}

func resolveWindowButtons(b *Backend) (buttons []string, leading bool) {
	lead, trail := b.WindowButtons()
	switch {
	case len(trail) > 0:
		return trail, false
	case len(lead) > 0:
		return lead, true
	default:
		return nil, false
	}
}

func (w *window) wantsTitleBarControls() bool {
	if w.opts == nil || w.opts.HideWindowButtons || w.opts.Frameless || w.opts.Flyout != nil || w.opts.Panel {
		return false
	}
	if w.opts.TitleBarStyle != "hidden" && w.opts.TitleBarStyle != "hiddenInset" {
		return false
	}
	return !isTilingDesktop()
}

func (w *window) initTitleBarControls() {
	if !w.wantsTitleBarControls() || w.surface.IsZero() {
		return
	}
	btns, isLeading := resolveWindowButtons(w.b)
	if len(btns) == 0 {
		return
	}

	h := w.opts.TitleBarHeight
	if h <= 0 {
		h = titleBarDefaultHeight
	}
	ov := &windowButtonsOverlay{
		w:           w,
		buttons:     btns,
		leading:     isLeading,
		width:       stripWidth(len(btns)),
		height:      h,
		hoverIdx:    -1,
		pressedIdx:  -1,
		themeSource: w.buttonsTheme,
	}
	if !ov.layer.initSubsurface(w.b, w.surface, ov) {
		return
	}
	w.controls = ov
	if w.ignoreMouse {
		ov.setIgnoreMouse(true)
	}
	ov.reposition()
	if w.visible && !w.fullscreen {
		ov.render()
	}
}

func (w *window) reconcileTitleBarControls() {
	if w.closed {
		return
	}
	want := w.wantsTitleBarControls()
	var btns []string
	if want {
		btns, _ = resolveWindowButtons(w.b)
	}
	switch {
	case !want || len(btns) == 0:
		if w.controls == nil {
			return
		}
		w.controls.destroy()
		w.controls = nil
		if w.h != nil {
			w.h.TitleBarChanged()
		}
	case w.controls == nil:
		w.initTitleBarControls()
		if w.controls == nil {
			return
		}
		if w.visible && w.canBareCommit() {
			_ = w.surface.Commit()
			w.b.flush()
		}
		if w.h != nil {
			w.h.TitleBarChanged()
		}
	default:
		w.controls.reloadLayout()
		if w.h != nil {
			w.h.TitleBarChanged()
		}
	}
}

func (ov *windowButtonsOverlay) reposition() {
	if ov == nil {
		return
	}
	x := 0
	if !ov.leading {
		x = max(ov.w.width-ov.width, 0)
	}
	ov.layer.setPosition(x, 0)
}

func (ov *windowButtonsOverlay) setVisible(visible bool) {
	if ov == nil || ov.layer.surface.IsZero() {
		return
	}
	if visible {
		ov.render()
		return
	}
	ov.hoverIdx, ov.pressedIdx = -1, -1
	ov.layer.unmap()
}

func (ov *windowButtonsOverlay) setIgnoreMouse(ignore bool) {
	if ov == nil || ov.layer.surface.IsZero() || ov.w == nil || ov.w.b.wl.Compositor.IsZero() {
		return
	}
	if !ignore {
		wlsurf.ClearInputRegion(ov.layer.surface)
	} else {
		wlsurf.SetInputRegion(ov.w.b.wl.Compositor, ov.layer.surface, nil)
	}
	ov.layer.commit()
}

func (ov *windowButtonsOverlay) reloadLayout() {
	if ov == nil || ov.w == nil {
		return
	}
	ov.buttons, ov.leading = resolveWindowButtons(ov.w.b)
	ov.hoverIdx, ov.pressedIdx = -1, -1
	ov.width = stripWidth(len(ov.buttons))
	if len(ov.buttons) == 0 {
		ov.setVisible(false)
		return
	}
	ov.reposition()
	if ov.w.visible && !ov.w.fullscreen {
		ov.render()
		if ov.w.canBareCommit() {
			// wl_subsurface.set_position takes effect on the next parent commit.
			_ = ov.w.surface.Commit()
			ov.w.b.flush()
		}
	}
}

func (ov *windowButtonsOverlay) render() {
	if ov == nil || !ov.layer.canRender() || ov.w.fullscreen || len(ov.buttons) == 0 {
		return
	}
	dark := theme{ov.w.b}.IsDark()
	switch ov.themeSource {
	case "light":
		dark = false
	case "dark":
		dark = true
	}
	c := ov.layer.acquireCanvas(ov.width, ov.height, chromeScaleFor(ov.w.b, ov.w), true)
	drawButtonStrip(c, ov.w, winBtnStripPad, float64(ov.height)/2.0, ov.buttons, ov.hoverIdx, false, paletteFor(dark))
	ov.layer.present(c, false)
}

func (ov *windowButtonsOverlay) destroy() {
	if ov != nil {
		ov.layer.destroy(ov)
	}
}

func (ov *windowButtonsOverlay) buttonAt(x, y float64) int {
	if y < 0 || y >= float64(ov.height) {
		return -1
	}
	return stripButtonAt(x, winBtnStripPad, ov.buttons)
}

func (ov *windowButtonsOverlay) onPointerMove(x, y float64) {
	idx := ov.buttonAt(x, y)
	if idx >= 0 && !ov.w.controlButtonEnabled(ov.buttons[idx]) {
		idx = -1
	}
	if idx != ov.hoverIdx {
		ov.hoverIdx = idx
		ov.render()
	}
}

func (ov *windowButtonsOverlay) onPointerLeave() {
	ov.pressedIdx = -1
	if ov.hoverIdx != -1 {
		ov.hoverIdx = -1
		ov.render()
	}
}

func (ov *windowButtonsOverlay) onPointerButton(btn int, pressed bool, x, y float64, _ uint32) {
	if btn != etchMouseLeft {
		return
	}
	idx := ov.buttonAt(x, y)
	if pressed {
		ov.pressedIdx = idx
		return
	}
	downIdx := ov.pressedIdx
	ov.pressedIdx = -1
	if idx >= 0 && idx == downIdx {
		ov.w.invokeControlButton(ov.buttons[idx])
	}
}

func (*windowButtonsOverlay) onKey(driver.Key, bool) {}

// --- Fallback Client-Side Decoration (CSD) TitleBar (wl_subsurface) ---
// Shown for TitleBarDefault windows when the compositor requests client-side
// decorations (zxdg_toplevel_decoration_v1.configure(client_side)) or does not
// advertise zxdg_decoration_manager_v1. Positioned at (0, -csdTitleBarHeight)
// with xdg_surface.set_window_geometry covering both bar and content.

type csdTitleBar struct {
	w                *window
	layer            chromeLayer
	leading          []string
	trailing         []string
	width            int
	height           int
	visible          bool
	hoverKind        string
	pressedKind      string
	resizeEdge       uint32
	clicks           driver.ClickCounter
	cachedTitleSrc   string
	cachedTitleAvail int
	cachedTitle      string
	cachedTitleW     int
}

func resolveCSDButtons(b *Backend) (leading, trailing []string) {
	start, end := b.portal.ButtonLayout()
	leading = parseButtonTokens(start, true)
	trailing = parseButtonTokens(end, true)
	if len(leading) == 0 && len(trailing) == 0 {
		trailing = []string{winBtnMinimize, winBtnMaximize, winBtnClose}
	}
	return leading, trailing
}

func (w *window) syncCSD() {
	if w.closed || w.surface.IsZero() || w.xdgSurface.IsZero() || w.xdgToplevel.IsZero() {
		return
	}
	csdChanged := false
	if !w.wantsCSD() || !w.visible {
		if w.csdBar != nil && w.csdBar.visible {
			w.csdBar.setVisible(false)
			csdChanged = true
		}
	} else {
		if w.csdBar == nil {
			lead, trail := resolveCSDButtons(w.b)
			bar := &csdTitleBar{w: w, leading: lead, trailing: trail, height: csdTitleBarHeight}
			if !bar.layer.initSubsurface(w.b, w.surface, bar) {
				return
			}
			w.csdBar = bar
			csdChanged = true
		}
		bar := w.csdBar
		newW := max(w.width, 1)
		if !bar.visible || bar.width != newW {
			csdChanged = true
		}
		bar.width = newW
		bar.visible = true
		bar.layer.setPosition(0, -bar.height)
		bar.render()
	}
	// Defer xdg_surface.set_window_geometry and any parent wl_surface.commit
	// until the next buffer-attach commit whenever no buffer is mapped yet or
	// a size/scale/opaque mismatch is pending (LINUX-01 / LINUX-13 Pt 4).
	// When an already-mapped surface toggles CSD visibility/geometry without a
	// pending resize or scale mismatch, apply geometry and commit the parent
	// now so wl_subsurface.set_position and set_window_geometry take effect.
	if w.bufferCommitted && w.canBareCommit() && (csdChanged || w.windowGeometryDirty()) {
		w.applyWindowGeometry()
		_ = w.surface.Commit()
		w.b.flush()
	}
}

func (bar *csdTitleBar) setVisible(visible bool) {
	if bar == nil || bar.layer.surface.IsZero() || visible == bar.visible {
		return
	}
	bar.visible = visible
	if visible {
		bar.render()
		return
	}
	bar.hoverKind, bar.pressedKind = "", ""
	bar.resizeEdge = wlxdg.ToplevelResizeEdgeNone
	bar.layer.unmap()
}

func (bar *csdTitleBar) reloadLayout() {
	if bar == nil || bar.w == nil {
		return
	}
	bar.leading, bar.trailing = resolveCSDButtons(bar.w.b)
	bar.hoverKind, bar.pressedKind = "", ""
	bar.render()
}

func (bar *csdTitleBar) trailingStartX() float64 {
	return float64(bar.width - csdEdgePad - len(bar.trailing)*winBtnStep)
}

func (bar *csdTitleBar) buttonAt(x, y float64) string {
	if y < 0 || y >= float64(bar.height) {
		return ""
	}
	if idx := stripButtonAt(x, csdEdgePad, bar.leading); idx >= 0 {
		return bar.leading[idx]
	}
	if idx := stripButtonAt(x, bar.trailingStartX(), bar.trailing); idx >= 0 {
		return bar.trailing[idx]
	}
	return ""
}

func (bar *csdTitleBar) render() {
	if bar == nil || !bar.visible || !bar.layer.canRender() || bar.width <= 0 || bar.height <= 0 {
		return
	}
	pal := paletteFor(theme{bar.w.b}.IsDark())
	c := bar.layer.acquireCanvas(bar.width, bar.height, chromeScaleFor(bar.w.b, bar.w), false)
	bg := pal.surface
	if !bar.w.focused {
		bg = pal.bg
	}
	bg.A = 255
	c.fillRect(0, 0, bar.width, bar.height, bg)
	c.fillHairlineH(0, bar.height-1, bar.width, pal.separator)

	cy := float64(bar.height) / 2.0
	dimmed := !bar.w.focused
	drawButtonStrip(c, bar.w, csdEdgePad, cy, bar.leading, slices.Index(bar.leading, bar.hoverKind), dimmed, pal)
	drawButtonStrip(c, bar.w, bar.trailingStartX(), cy, bar.trailing, slices.Index(bar.trailing, bar.hoverKind), dimmed, pal)

	title := bar.w.title
	if title == "" {
		title = bar.w.b.appName
	}
	if title != "" {
		leftMargin := csdEdgePad + len(bar.leading)*winBtnStep + csdTitleGap
		rightMargin := csdEdgePad + len(bar.trailing)*winBtnStep + csdTitleGap
		if avail := bar.width - leftMargin - rightMargin; avail > csdMinTitleWidth {
			if title != bar.cachedTitleSrc || avail != bar.cachedTitleAvail {
				bar.cachedTitleSrc = title
				bar.cachedTitleAvail = avail
				bar.cachedTitle = truncateChromeText(title, avail, false)
				bar.cachedTitleW = measureChromeLine(bar.cachedTitle, false)
			}
			tw := bar.cachedTitleW
			tx := max((bar.width-tw)/2, leftMargin)
			if tx+tw > bar.width-rightMargin {
				tx = leftMargin
			}
			tc := pal.text
			if dimmed {
				tc = pal.muted
			}
			c.drawChromeTextCentered(tx, cy, bar.cachedTitle, false, tc)
		}
	}

	bar.layer.present(c, true)
}

func (bar *csdTitleBar) destroy() {
	if bar != nil {
		bar.visible = false
		bar.layer.destroy(bar)
	}
}

func (bar *csdTitleBar) resizeEdgeAt(x, y float64) uint32 {
	w := bar.w
	if w == nil || w.closed || w.xdgToplevel.IsZero() || !w.resizable || w.maximized || w.fullscreen || w.tiled {
		return wlxdg.ToplevelResizeEdgeNone
	}
	fw := float64(bar.width)
	top := y < csdResizeInset
	left := x < csdResizeInset
	right := x >= fw-csdResizeInset
	if !top && !left && !right {
		return wlxdg.ToplevelResizeEdgeNone
	}
	top = top || ((left || right) && y < csdResizeCorner)
	left = left || (top && x < csdResizeCorner)
	right = right || (top && x >= fw-csdResizeCorner)
	var edge uint32
	if top {
		edge |= wlxdg.ToplevelResizeEdgeTop
	}
	if left {
		edge |= wlxdg.ToplevelResizeEdgeLeft
	} else if right {
		edge |= wlxdg.ToplevelResizeEdgeRight
	}
	return edge
}

func (bar *csdTitleBar) onPointerMove(x, y float64) {
	edge := bar.resizeEdgeAt(x, y)
	if edge != bar.resizeEdge {
		bar.resizeEdge = edge
		if bar.w != nil {
			bar.w.b.applyCursor(resizeEdgeCursor(edge))
		}
	}
	kind := ""
	if edge == wlxdg.ToplevelResizeEdgeNone {
		kind = bar.buttonAt(x, y)
		if kind != "" && !bar.w.controlButtonEnabled(kind) {
			kind = ""
		}
	}
	if kind != bar.hoverKind {
		bar.hoverKind = kind
		bar.render()
	}
}

func (bar *csdTitleBar) onPointerLeave() {
	bar.pressedKind = ""
	bar.resizeEdge = wlxdg.ToplevelResizeEdgeNone
	if bar.hoverKind != "" {
		bar.hoverKind = ""
		bar.render()
	}
}

func (bar *csdTitleBar) onPointerButton(btn int, pressed bool, x, y float64, serial uint32) {
	w := bar.w
	if w == nil || w.closed || w.xdgToplevel.IsZero() {
		return
	}
	b := w.b
	if btn == etchMouseRight {
		if pressed && !b.seat().IsZero() && serial != 0 {
			_ = w.xdgToplevel.ShowWindowMenu(b.seat(), serial, int32(x), int32(y)-int32(bar.height))
			b.flush()
		}
		return
	}
	if btn != etchMouseLeft {
		return
	}
	if !pressed {
		downKind := bar.pressedKind
		bar.pressedKind = ""
		if downKind != "" && bar.buttonAt(x, y) == downKind {
			w.invokeControlButton(downKind)
		}
		return
	}
	bar.pressedKind = ""
	if edge := bar.resizeEdgeAt(x, y); edge != wlxdg.ToplevelResizeEdgeNone {
		w.startResize(edge, serial)
		return
	}
	if kind := bar.buttonAt(x, y); kind != "" {
		bar.pressedKind = kind
		return
	}
	ms := uint32(driver.MonotonicNow().Milliseconds())
	if bar.clicks.Press(btn, x, y, ms, b.doubleClick()) >= 2 {
		bar.clicks = driver.ClickCounter{}
		w.invokeControlButton(winBtnMaximize)
		return
	}
	w.startMove(serial)
}

func (*csdTitleBar) onKey(driver.Key, bool) {}

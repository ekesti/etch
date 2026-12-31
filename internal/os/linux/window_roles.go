//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"ekesti.dev/wlx/proto/core"
	"ekesti.dev/wlx/proto/wlr"
	wlxdg "ekesti.dev/wlx/proto/xdg"

	"ekesti.dev/etch/internal/os/driver"
)

const (
	xdgConstraintAll = wlxdg.PositionerConstraintAdjustmentSlideX |
		wlxdg.PositionerConstraintAdjustmentSlideY |
		wlxdg.PositionerConstraintAdjustmentFlipX |
		wlxdg.PositionerConstraintAdjustmentFlipY |
		wlxdg.PositionerConstraintAdjustmentResizeX |
		wlxdg.PositionerConstraintAdjustmentResizeY
	xdgConstraintSubmenu = wlxdg.PositionerConstraintAdjustmentSlideY |
		wlxdg.PositionerConstraintAdjustmentFlipX |
		wlxdg.PositionerConstraintAdjustmentFlipY |
		wlxdg.PositionerConstraintAdjustmentResizeY
	layerAnchorTopLeft = wlr.LayerSurfaceV1AnchorTop | wlr.LayerSurfaceV1AnchorLeft

	layerShellOnDemandMinVersion = 4
	xdgPopupRepositionMinVersion = 3

	resizeBorderInset = 6.0
	resizeCornerInset = 14.0
)

// overlayWindow reports whether opts describes an OSD/overlay surface that
// should use zwlr_layer_shell_v1 (frameless, floating/higher level, out of
// taskbar, with no parent or other dedicated role).
func overlayWindow(opts *driver.WindowOptions) bool {
	return opts != nil && opts.Level >= driver.LevelFloating && opts.SkipTaskbar && opts.Frameless &&
		!opts.Panel && opts.Flyout == nil && opts.Parent == nil
}

func (w *window) initXdgSurface() error {
	xs, err := w.b.wl.XdgWmBase.GetXdgSurface(w.surface)
	if err != nil {
		return fmt.Errorf("wayland: xdg_wm_base.get_xdg_surface: %w", err)
	}
	w.xdgSurface = xs
	xs.SetListener(wlxdg.SurfaceListener{
		Configure: w.handleXdgSurfaceConfigure,
	})
	return nil
}

func (w *window) usesLayerShell() bool {
	return w.opts != nil && (w.opts.Panel || w.level >= driver.LevelStatus || overlayWindow(w.opts)) && !w.b.wl.LayerShell.IsZero()
}

func (w *window) layerShellLayer() uint32 {
	if w.isOverlay || w.level >= driver.LevelStatus {
		return wlr.LayerShellV1LayerOverlay
	}
	return wlr.LayerShellV1LayerTop
}

func (w *window) layerExclusiveZone() int32 {
	if w.isOverlay || w.level >= driver.LevelStatus {
		// Overlays and status-tier surfaces ignore panel exclusive zones so they
		// can sit anywhere on the output, including over top bars.
		return -1
	}
	return 0
}

func (w *window) initRole() error {
	if w.usesLayerShell() {
		return w.createLayerSurface()
	}
	if err := w.initXdgSurface(); err != nil {
		return err
	}
	if w.hasFlyoutSpec {
		return w.createPopup(w.flyoutSpec, true)
	}
	return w.createToplevel()
}

// --- xdg_toplevel ---

func (w *window) createToplevel() error {
	top, err := w.xdgSurface.GetToplevel()
	if err != nil {
		return fmt.Errorf("wayland: xdg_surface.get_toplevel: %w", err)
	}
	w.xdgToplevel = top
	w.role = roleToplevel
	top.SetListener(wlxdg.ToplevelListener{
		Configure: w.handleToplevelConfigure,
		Close: func() {
			if w.closed {
				return
			}
			if w.h == nil || w.h.ShouldClose() {
				w.Close()
			}
		},
	})

	if !w.b.wl.DecorationMgr.IsZero() {
		if dec, err := w.b.wl.DecorationMgr.GetToplevelDecoration(w.xdgToplevel); err == nil {
			w.decoration = dec
			dec.SetListener(wlxdg.ToplevelDecorationV1Listener{
				Configure: func(mode uint32) {
					if !w.closed {
						w.pendingCSD = mode == wlxdg.ToplevelDecorationV1ModeClientSide
						w.hasPendingCSD = true
					}
				},
			})
		}
	} else if !w.undecorated() {
		// Compositor lacks zxdg_decoration_manager_v1 (e.g. GNOME/Mutter):
		// draw fallback client-side titlebar so windows have title & controls.
		w.csdMode = true
	}

	w.replayToplevelState(w.opts != nil && w.opts.Maximized, w.opts != nil && w.opts.FullScreen)
	return nil
}

func (w *window) replayToplevelState(maximized, fullscreen bool) {
	if w.closed || w.xdgToplevel.IsZero() {
		return
	}
	if w.title != "" {
		_ = w.xdgToplevel.SetTitle(w.title)
	}
	if appID := strings.TrimSuffix(w.b.appID, ".desktop"); appID != "" {
		_ = w.xdgToplevel.SetAppId(appID)
	}
	if parent := w.parentWindow(); parent != nil && !parent.xdgToplevel.IsZero() {
		_ = w.xdgToplevel.SetParent(parent.xdgToplevel)
	}
	if !w.decoration.IsZero() {
		mode := uint32(wlxdg.ToplevelDecorationV1ModeServerSide)
		if w.undecorated() {
			mode = wlxdg.ToplevelDecorationV1ModeClientSide
		}
		_ = w.decoration.SetMode(mode)
	}
	w.applySizeLimits(false)
	if maximized {
		_ = w.xdgToplevel.SetMaximized()
	}
	if fullscreen {
		_ = w.xdgToplevel.SetFullscreen(core.Output{})
	}
}

// --- zwlr_layer_surface_v1 ---

func (w *window) createLayerSurface() error {
	w.isOverlay = overlayWindow(w.opts)
	ls, err := w.b.wl.LayerShell.GetLayerSurface(w.surface, core.Output{}, w.layerShellLayer(), "etch-panel")
	if err != nil {
		return fmt.Errorf("wayland: zwlr_layer_shell_v1.get_layer_surface: %w", err)
	}
	w.layerSurface = ls
	w.role = roleLayer
	if w.opts != nil && !w.opts.Center && (w.opts.X != 0 || w.opts.Y != 0) {
		w.layerX, w.layerY, w.hasLayerPos = w.opts.X, w.opts.Y, true
	}
	w.replayLayerState(w.wantsLayerKeyboard(!w.b.suppressActivation()))

	ls.SetListener(wlr.LayerSurfaceV1Listener{
		Configure: w.handleLayerConfigure,
		Closed:    w.Close,
	})
	return nil
}

func (w *window) wantsLayerKeyboard(activate bool) bool {
	return activate && !w.isOverlay && w.opts != nil && w.opts.Focus == driver.FocusDefault
}

func (w *window) replayLayerState(takeKeyboard bool) {
	if w.layerSurface.IsZero() || w.closed {
		return
	}
	_ = w.layerSurface.SetSize(uint32(max(w.width, 1)), uint32(max(w.height, 1)))
	if zone := w.layerExclusiveZone(); zone != 0 {
		_ = w.layerSurface.SetExclusiveZone(zone)
	}
	if w.hasLayerPos {
		_ = w.layerSurface.SetAnchor(layerAnchorTopLeft)
		_ = w.layerSurface.SetMargin(int32(w.layerY), 0, 0, int32(w.layerX))
	}
	w.applyLayerKeyboard(takeKeyboard)
}

func (w *window) layerKeyboardMode(take bool) uint32 {
	if w.opts != nil && w.opts.Focus == driver.FocusNever {
		return wlr.LayerSurfaceV1KeyboardInteractivityNone
	}
	if w.opts != nil && w.opts.Focus == driver.FocusOnDemand {
		if !take {
			return wlr.LayerSurfaceV1KeyboardInteractivityNone
		}
		if w.layerSurface.Version() >= layerShellOnDemandMinVersion {
			return wlr.LayerSurfaceV1KeyboardInteractivityOnDemand
		}
		return wlr.LayerSurfaceV1KeyboardInteractivityExclusive
	}
	switch {
	case take && !w.isOverlay:
		return wlr.LayerSurfaceV1KeyboardInteractivityExclusive
	case w.layerSurface.Version() >= layerShellOnDemandMinVersion:
		return wlr.LayerSurfaceV1KeyboardInteractivityOnDemand
	default:
		return wlr.LayerSurfaceV1KeyboardInteractivityNone
	}
}

func (w *window) applyLayerKeyboard(take bool) {
	if w.layerSurface.IsZero() || w.closed {
		return
	}
	_ = w.layerSurface.SetKeyboardInteractivity(w.layerKeyboardMode(take))
}

// --- xdg_popup & xdg_positioner ---

// isAncestorOf reports whether cand is target or an ancestor of target in the
// active xdg_popup ancestry chain.
func isAncestorOf(cand, target *window) bool {
	if cand == nil || target == nil {
		return false
	}
	for cur, depth := target, 0; cur != nil && depth < 64; cur, depth = cur.popupParent, depth+1 {
		if cur == cand {
			return true
		}
	}
	return false
}

// closeConflictingPopups dismisses active popups outside parent's ancestor
// chain (including sibling/descendant branches under parent) in deepest-first
// order so parent and its ancestors stay intact and xdg_popup destruction
// obeys LIFO stack order.
func (b *Backend) closeConflictingPopups(exclude, parent *window) {
	var victims []*window
	for _, other := range b.windows {
		if other == exclude || other.closed || other.xdgPopup.IsZero() {
			continue
		}
		if isAncestorOf(other, parent) {
			continue
		}
		victims = append(victims, other)
	}
	slices.SortFunc(victims, func(a, b *window) int {
		return cmp.Compare(b.popupDepth(), a.popupDepth())
	})
	for _, victim := range victims {
		if !victim.closed {
			victim.Close()
		}
	}
}

func (w *window) createPopup(f driver.Flyout, allowToplevelFallback bool) error {
	parent := w.parentWindow()
	var parentXdg wlxdg.Surface
	var parentLayer wlr.LayerSurfaceV1
	if parent != nil {
		parentXdg = parent.xdgSurface
		parentLayer = parent.layerSurface
	}
	if parentXdg.IsZero() && parentLayer.IsZero() {
		if !allowToplevelFallback {
			return errWayland("xdg_popup remap missing live parent surface")
		}
		// xdg_popup requires either an xdg_surface parent or a layer_surface
		// parent; fall back to a toplevel rather than triggering a protocol error.
		return w.createToplevel()
	}
	w.b.abortActivePopup()
	if f.Focusable {
		w.b.closeConflictingPopups(w, parent)
	}
	// Re-check parent after dismissing conflicting popups in case a Close callback
	// closed or unmapped the parent surface.
	if parent.closed || (parent.xdgSurface.IsZero() && parent.layerSurface.IsZero()) {
		return errWayland("xdg_popup parent closed before creation")
	}
	parentXdg = parent.xdgSurface
	parentLayer = parent.layerSurface
	f.Anchor.Y += parent.csdHeight()

	pos, err := w.b.buildPositioner(f, w.width, w.height)
	if err != nil {
		return fmt.Errorf("wayland: xdg_wm_base.create_positioner: %w", err)
	}
	pop, err := w.xdgSurface.GetPopup(parentXdg, pos)
	_ = pos.Destroy()
	if err != nil {
		return fmt.Errorf("wayland: xdg_surface.get_popup: %w", err)
	}
	if parentXdg.IsZero() && !parentLayer.IsZero() {
		if err := parentLayer.GetPopup(pop); err != nil {
			_ = pop.Destroy()
			return fmt.Errorf("wayland: zwlr_layer_surface_v1.get_popup: %w", err)
		}
	}
	w.xdgPopup = pop
	w.role = rolePopup
	w.popupParent = parent
	w.hasGrab = false
	w.grabSerial = 0

	// xdg-shell only allows an explicit popup grab when the parent is either not
	// a popup or is itself a popup that holds an explicit grab.
	if f.Focusable {
		seat := w.b.seat()
		if !seat.IsZero() {
			parentIsPopup := !parent.xdgPopup.IsZero()
			canGrab := !parentIsPopup || parent.hasGrab
			serial := w.b.grabSerial()
			if serial == 0 && parentIsPopup {
				serial = parent.grabSerial
			}
			if canGrab && serial != 0 {
				if err := w.xdgPopup.Grab(seat, serial); err == nil {
					w.hasGrab = true
					w.grabSerial = serial
				}
			}
		}
	}
	pop.SetListener(wlxdg.PopupListener{
		Configure: func(_, _, width, height int32) {
			pw, ph := int(width), int(height)
			if pw > 0 || ph > 0 {
				w.pendingW, w.pendingH = pw, ph
				w.pendingConf = true
			}
		},
		PopupDone: func() {
			if w.closed {
				return
			}
			if w.h == nil || w.h.ShouldClose() {
				w.Close()
			} else if w.visible {
				w.Hide()
			} else {
				w.teardownPopupRole()
			}
		},
	})
	return nil
}

// teardownPopupRole destroys an inactive popup's xdg_popup and xdg_surface in
// strict protocol order and unmaps the underlying wl_surface so a later Show()
// constructs a fresh xdg_surface + xdg_popup pair cleanly on Mutter and wlroots.
func (w *window) teardownPopupRole() {
	if w.closed || w.role != rolePopup {
		return
	}
	w.closeChildPopups()
	destroyProtocolObject(&w.xdgPopup)
	w.popupParent = nil
	w.hasGrab = false
	w.grabSerial = 0
	destroyProtocolObject(&w.xdgSurface)
	w.configured = false
	w.unmapped = true
	w.bufferCommitted = false
	w.failedPresentPending = false
	w.pendingVulkanPresent = false
	w.invalidateAppliedSurfaceState()
	w.b.unmapSurface(w.surface)
	w.armUnmapSync()
}

func xdgPositionerAnchor(g driver.Gravity) uint32 {
	switch {
	case g.X < 0 && g.Y < 0:
		return wlxdg.PositionerAnchorTopLeft
	case g.X == 0 && g.Y < 0:
		return wlxdg.PositionerAnchorTop
	case g.X > 0 && g.Y < 0:
		return wlxdg.PositionerAnchorTopRight
	case g.X < 0 && g.Y == 0:
		return wlxdg.PositionerAnchorLeft
	case g.X > 0 && g.Y == 0:
		return wlxdg.PositionerAnchorRight
	case g.X < 0 && g.Y > 0:
		return wlxdg.PositionerAnchorBottomLeft
	case g.X == 0 && g.Y > 0:
		return wlxdg.PositionerAnchorBottom
	case g.X > 0 && g.Y > 0:
		return wlxdg.PositionerAnchorBottomRight
	default:
		return wlxdg.PositionerAnchorNone
	}
}

func (b *Backend) buildPositioner(f driver.Flyout, width, height int) (wlxdg.Positioner, error) {
	pos, err := b.wl.XdgWmBase.CreatePositioner()
	if err != nil {
		return wlxdg.Positioner{}, err
	}
	fail := func(err error) (wlxdg.Positioner, error) {
		_ = pos.Destroy()
		return wlxdg.Positioner{}, err
	}
	if err := pos.SetSize(int32(max(width, 1)), int32(max(height, 1))); err != nil {
		return fail(err)
	}
	ax, ay := int32(f.Anchor.X), int32(f.Anchor.Y)
	aw, ah := int32(max(f.Anchor.Width, 1)), int32(max(f.Anchor.Height, 1))
	if err := pos.SetAnchorRect(ax, ay, aw, ah); err != nil {
		return fail(err)
	}
	ra, wa, dx, dy := f.Gravities()
	// xdg_positioner.gravity is the direction the popup extends toward, which is
	// opposite the popup corner (wa) pinned to the anchor point (ra).
	if err := pos.SetAnchor(xdgPositionerAnchor(ra)); err != nil {
		return fail(err)
	}
	if err := pos.SetGravity(xdgPositionerAnchor(driver.Gravity{X: -wa.X, Y: -wa.Y})); err != nil {
		return fail(err)
	}
	if err := pos.SetConstraintAdjustment(xdgConstraintAll); err != nil {
		return fail(err)
	}
	if dx != 0 || dy != 0 {
		if err := pos.SetOffset(int32(dx), int32(dy)); err != nil {
			return fail(err)
		}
	}
	return pos, nil
}

func (w *window) CanRepositionFlyout() bool {
	return !w.closed && !w.xdgPopup.IsZero() && w.xdgPopup.Version() >= xdgPopupRepositionMinVersion
}

func (w *window) PlaceFlyout(f driver.Flyout, size driver.Size) {
	if w.closed {
		return
	}
	// Persist the updated flyout spec and requested size before checking popup
	// mapping/version so hidden remaps, v<3 compositors, tray toplevel flyouts,
	// and devhost IPC callers all honor the latest placement and dimensions.
	// Never mutate w.flyoutSpec with parent.csdHeight() (add CSD offset only on
	// a local copy before building the positioner so repeated calls do not drift).
	w.flyoutSpec = f
	w.hasFlyoutSpec = true
	if size.Width > 0 && size.Height > 0 {
		w.flyoutSize = size
	}
	if w.role == roleToplevel {
		if size.Width > 0 && size.Height > 0 {
			w.SetContentBounds(driver.Rect{Width: size.Width, Height: size.Height})
		}
		return
	}
	if w.role != rolePopup {
		return
	}
	if w.xdgPopup.IsZero() {
		if w.flyoutSize.Width > 0 && w.flyoutSize.Height > 0 {
			w.width = w.flyoutSize.Width
			w.height = w.flyoutSize.Height
			w.recordNormalSize()
		}
		return
	}
	if w.xdgPopup.Version() < xdgPopupRepositionMinVersion {
		// Keep live w.width/w.height aligned with the mapped buffer on v1/v2
		// compositors; w.flyoutSize is applied on the next completeRemap.
		return
	}
	// Do not mutate w.width/w.height on a live mapped v3+ xdg_popup before
	// xdg_popup.reposition; let the compositor's xdg_popup.configure drive
	// applyPendingSize so resized==true triggers Resized() + SurfaceResize.
	reqW, reqH := w.width, w.height
	if size.Width > 0 && size.Height > 0 {
		reqW, reqH = size.Width, size.Height
	} else if w.flyoutSize.Width > 0 && w.flyoutSize.Height > 0 {
		reqW, reqH = w.flyoutSize.Width, w.flyoutSize.Height
	}
	local := f
	if parent := w.parentWindow(); parent != nil {
		local.Anchor.Y += parent.csdHeight()
	}
	pos, err := w.b.buildPositioner(local, reqW, reqH)
	if err != nil {
		return
	}
	w.b.popupRepositionToken++
	_ = w.xdgPopup.Reposition(pos, w.b.popupRepositionToken)
	_ = pos.Destroy()
	w.b.flush()
}

// closeChildPopups tears down any context popup menu or child xdg_popup windows
// parented to w in deepest-first LIFO order so Wayland never sees a parent
// unmapped or destroyed while a child xdg_popup is still alive.
func (w *window) closeChildPopups() {
	if pm := w.b.activePopup; pm != nil && isAncestorOf(w, pm.parent) {
		pm.abort()
		w.b.activePopup = nil
	}
	var children []*window
	for _, other := range w.b.windows {
		if other == w || other.closed || other.xdgPopup.IsZero() {
			continue
		}
		if other.popupParent == w || (other.popupParent == nil && other.opts != nil && other.opts.Parent == driver.Window(w)) {
			children = append(children, other)
		}
	}
	slices.SortFunc(children, func(a, b *window) int {
		return cmp.Compare(b.popupDepth(), a.popupDepth())
	})
	for _, child := range children {
		if !child.closed {
			child.Close()
		}
	}
}

// --- Visibility & unmap/remap handshake ---

func (w *window) Show()         { w.show(!w.b.suppressActivation()) }
func (w *window) ShowInactive() { w.show(false) }

func (w *window) show(activate bool) {
	if w.closed {
		return
	}
	if w.b.suppressActivation() {
		activate = false
	}
	wasVisible := w.visible
	w.visible = true
	w.appHid = false
	w.b.appHidden = false
	w.syncATSPIWindow()
	if !w.unmapSync.IsZero() {
		// Wait for the compositor to process the preceding unmap commit before
		// sending the remap commit, avoiding stale-configure protocol errors.
		w.pendingShow = true
		w.pendingShowAct = activate
		return
	}
	if !w.configured && !w.surface.IsZero() {
		w.completeRemap(activate, true)
		return
	}
	if !w.layerSurface.IsZero() {
		w.applyLayerKeyboard(w.wantsLayerKeyboard(activate))
		if w.canBareCommit() {
			_ = w.surface.Commit()
			w.b.flush()
		}
	}
	if w.configured && !wasVisible {
		if w.controls != nil {
			w.controls.setVisible(!w.fullscreen)
		}
		w.syncCSD()
		w.send(driver.SurfaceEvent{Kind: driver.SurfaceShown})
		w.flushPendingShm()
	}
	if activate && !w.closed && w.visible {
		w.b.activateWithPendingToken(w)
	}
	if !w.closed && w.visible && w.frameRequested {
		w.armFrameCallback()
	}
}

func (w *window) completeRemap(activate, roundtrip bool) {
	if w.closed || w.surface.IsZero() {
		return
	}
	// Remapping an unmapped xdg_surface / layer_surface requires driving the
	// actual established role (not opts.Flyout alone, since tray flyouts fall
	// back to roleToplevel) and issuing a fresh bufferless commit + configure +
	// ack_configure sequence before attaching a new buffer.
	switch w.role {
	case roleToplevel:
		if !w.xdgToplevel.IsZero() {
			w.replayToplevelState(w.maximized, w.fullscreen)
		}
	case roleLayer:
		if !w.layerSurface.IsZero() {
			w.replayLayerState(w.wantsLayerKeyboard(activate))
		}
	case rolePopup:
		if w.hasFlyoutSpec && w.xdgPopup.IsZero() {
			if w.flyoutSize.Width > 0 && w.flyoutSize.Height > 0 {
				w.width = w.flyoutSize.Width
				w.height = w.flyoutSize.Height
				w.recordNormalSize()
			}
			createdXdg := false
			if w.xdgSurface.IsZero() {
				if err := w.initXdgSurface(); err != nil {
					w.visible = false
					return
				}
				createdXdg = true
			}
			if err := w.createPopup(w.flyoutSpec, false); err != nil {
				if createdXdg {
					destroyProtocolObject(&w.xdgSurface)
				}
				w.visible = false
				return
			}
		}
	}
	w.invalidateAppliedSurfaceState()
	w.bufferCommitted = false
	w.failedPresentPending = false
	w.pendingVulkanPresent = false
	w.applyOpaqueRegion()
	_ = w.surface.Commit()
	if roundtrip && w.b.conn != nil {
		if err := w.b.conn.Roundtrip(); err != nil {
			err = fmt.Errorf("wayland: completeRemap roundtrip: %w", err)
			w.b.loopErr = err
			w.b.markQuitting()
			return
		}
	} else {
		w.b.flush()
	}
	if w.closed || !w.visible {
		return
	}
	if activate {
		w.b.activateWithPendingToken(w)
	}
	if w.frameRequested {
		w.armFrameCallback()
	}
}

func (w *window) Hide() {
	if w.closed || !w.visible {
		return
	}
	w.closeChildPopups()

	w.visible = false
	w.pendingShow = false
	w.syncATSPIWindow()
	w.dropPendingShm()
	w.shmState.reset()
	w.invalidateAppliedSurfaceState()
	w.frameImmediate = false
	w.framePacedWake = false
	w.frameDeferred = false
	w.armedThisPresent = false
	w.pendingVulkanPresent = false
	cancelCallback(&w.frameCallback)

	w.controls.setVisible(false)
	w.csdBar.setVisible(false)
	wasPopup := w.role == rolePopup && (!w.xdgPopup.IsZero() || !w.xdgSurface.IsZero())
	hadRoleSurface := !w.xdgSurface.IsZero() || !w.layerSurface.IsZero()
	if w.role == rolePopup {
		// Destroy both xdg_popup and xdg_surface in reverse dependency order on
		// Hide so remapping creates a fresh xdg_surface + xdg_popup pair instead
		// of calling get_popup twice on a constructed xdg_surface (fatal on Mutter).
		destroyProtocolObject(&w.xdgPopup)
		w.popupParent = nil
		w.hasGrab = false
		w.grabSerial = 0
		destroyProtocolObject(&w.xdgSurface)
		w.configured = false
		w.unmapped = true
	}
	// Detach buffer to unmap surface on Wayland; once a buffer has been mapped
	// (or a failed Vulkan present left uncommitted state), both xdg-shell and
	// wlr-layer-shell reset configured state on unmap and require a fresh
	// commit + configure + ack_configure before remapping. If no buffer is
	// currently committed on a toplevel/layer surface (including initial Show
	// or post-remap Show before buffer attach), skip unmapSurface so we do not
	// desync or wedge configured state against the compositor.
	hadBuffer := w.bufferCommitted || w.failedPresentPending
	w.bufferCommitted = false
	w.failedPresentPending = false
	needSync := wasPopup || (hadRoleSurface && hadBuffer)
	if needSync {
		w.configured = false
		w.unmapped = true
		w.b.unmapSurface(w.surface)
		w.armUnmapSync()
	} else if !hadRoleSurface {
		w.b.unmapSurface(w.surface)
	}
	w.send(driver.SurfaceEvent{Kind: driver.SurfaceHidden})
}

func (w *window) armUnmapSync() {
	if w.b.conn == nil {
		return
	}
	cancelCallback(&w.unmapSync)
	cb, err := core.DisplayFromObject(w.b.conn.Display()).Sync()
	if err != nil {
		return
	}
	w.unmapSync = cb
	cb.SetListener(core.CallbackListener{
		Done: func(uint32) {
			if w.unmapSync.ID() == cb.ID() {
				w.unmapSync = core.Callback{}
			}
			cb.DestroyProxy()
			if !w.closed && w.pendingShow {
				act := w.pendingShowAct
				w.pendingShow = false
				w.completeRemap(act, false)
			}
		},
	})
	w.b.flush()
}

// --- Window state commands & interactive move/resize ---

func (w *window) Focus() {
	if w.closed || w.surface.IsZero() || w.b.suppressActivation() {
		return
	}
	if w.opts != nil && w.opts.Focus == driver.FocusNever {
		return
	}
	if w.role == roleLayer && !w.layerSurface.IsZero() && w.opts != nil && w.opts.Focus == driver.FocusOnDemand {
		w.applyLayerKeyboard(true)
		_ = w.surface.Commit()
		w.b.flush()
		return
	}
	w.b.activateWithPendingToken(w)
}

func (w *window) Minimize() {
	if w.closed || w.xdgToplevel.IsZero() {
		return
	}
	wasMin := w.minimized
	w.minimized = true
	w.syncATSPIWindow()
	_ = w.xdgToplevel.SetMinimized()
	w.b.flush()
	if !wasMin && w.h != nil && !w.closed {
		w.h.Minimized()
	}
}

func (w *window) Maximize() {
	if w.closed || w.xdgToplevel.IsZero() {
		return
	}
	_ = w.xdgToplevel.SetMaximized()
	w.b.flush()
}

func (w *window) Unmaximize() {
	if w.closed || w.xdgToplevel.IsZero() {
		return
	}
	_ = w.xdgToplevel.UnsetMaximized()
	w.b.flush()
}

func (w *window) Restore() {
	if w.fullscreen {
		w.SetFullScreen(false)
	}
	if w.maximized {
		w.Unmaximize()
	}
	if w.minimized {
		w.minimized = false
		if !w.b.suppressActivation() {
			w.b.activateWithPendingToken(w)
		}
		if w.h != nil && !w.closed {
			w.h.Restored()
		}
	}
}

func (w *window) SetFullScreen(v bool) {
	if w.closed || w.xdgToplevel.IsZero() {
		return
	}
	if v {
		_ = w.xdgToplevel.SetFullscreen(core.Output{})
	} else {
		_ = w.xdgToplevel.UnsetFullscreen()
	}
	w.b.flush()
}

func (w *window) Center() {
	if !w.layerSurface.IsZero() && !w.closed {
		_ = w.layerSurface.SetAnchor(0)
		w.hasLayerPos = false
		if w.canBareCommit() {
			_ = w.surface.Commit()
			w.b.flush()
		}
	}
}

func (w *window) resizeEdgeAt(x, y float64) uint32 {
	csd := w != nil && w.wantsCSD()
	if w == nil || w.closed || w.xdgToplevel.IsZero() || (!w.undecorated() && !csd) || !w.resizable || w.maximized || w.fullscreen || w.tiled {
		return wlxdg.ToplevelResizeEdgeNone
	}
	fw, fh := float64(w.width), float64(w.height)
	top, bottom := !csd && y < resizeBorderInset, y >= fh-resizeBorderInset
	left, right := x < resizeBorderInset, x >= fw-resizeBorderInset
	if !top && !bottom && !left && !right {
		return wlxdg.ToplevelResizeEdgeNone
	}
	top = !csd && (top || (left || right) && y < resizeCornerInset)
	bottom = bottom || (left || right) && y >= fh-resizeCornerInset
	left = left || (top || bottom) && x < resizeCornerInset
	right = right || (top || bottom) && x >= fw-resizeCornerInset
	var edge uint32
	if top {
		edge |= wlxdg.ToplevelResizeEdgeTop
	} else if bottom {
		edge |= wlxdg.ToplevelResizeEdgeBottom
	}
	if left {
		edge |= wlxdg.ToplevelResizeEdgeLeft
	} else if right {
		edge |= wlxdg.ToplevelResizeEdgeRight
	}
	return edge
}

func resizeEdgeCursor(edge uint32) driver.Cursor {
	switch edge {
	case wlxdg.ToplevelResizeEdgeTop:
		return driver.CursorResizeN
	case wlxdg.ToplevelResizeEdgeBottom:
		return driver.CursorResizeS
	case wlxdg.ToplevelResizeEdgeLeft:
		return driver.CursorResizeW
	case wlxdg.ToplevelResizeEdgeRight:
		return driver.CursorResizeE
	case wlxdg.ToplevelResizeEdgeTopLeft, wlxdg.ToplevelResizeEdgeBottomRight:
		return driver.CursorResizeNWSE
	case wlxdg.ToplevelResizeEdgeTopRight, wlxdg.ToplevelResizeEdgeBottomLeft:
		return driver.CursorResizeNESW
	default:
		return driver.CursorDefault
	}
}

func (w *window) startResize(edge, serial uint32) {
	seat := w.b.seat()
	if w.closed || w.xdgToplevel.IsZero() || edge == wlxdg.ToplevelResizeEdgeNone || seat.IsZero() || serial == 0 {
		return
	}
	_ = w.xdgToplevel.Resize(seat, serial, edge)
	w.b.flush()
}

func (w *window) startMove(serial uint32) {
	seat := w.b.seat()
	if w.closed || !w.movable || w.xdgToplevel.IsZero() || seat.IsZero() || serial == 0 {
		return
	}
	_ = w.xdgToplevel.Move(seat, serial)
	w.b.flush()
}

func (w *window) StartDrag() {
	w.startMove(w.b.lastPressSerial)
}

func (w *window) TitleBarDoubleClicked() {
	if w.maximized {
		w.Unmaximize()
	} else if w.maximizable {
		w.Maximize()
	}
}

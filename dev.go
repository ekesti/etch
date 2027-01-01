package etch

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	devclient "ekesti.dev/etch/internal/devhost/client"
	hostdevparam "ekesti.dev/etch/internal/devhost/devparam"
	"ekesti.dev/etch/internal/devparam"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

type devReloadSnapshot struct {
	Windows map[string]WindowState    `json:"windows,omitempty"`
	State   map[string]jsontext.Value `json:"state,omitempty"`
}

type devWindowInfo struct {
	ID             int    `json:"id"`
	Title          string `json:"title"`
	StateKey       string `json:"state_key,omitempty"`
	X              int    `json:"x"`
	Y              int    `json:"y"`
	Width          int    `json:"width"`
	Height         int    `json:"height"`
	Maximized      bool   `json:"maximized,omitzero"`
	FullScreen     bool   `json:"fullscreen,omitzero"`
	Focused        bool   `json:"focused,omitzero"`
	VirtualFocused bool   `json:"virtual_focused,omitzero"`
	Hidden         bool   `json:"hidden,omitzero"`
	Selected       bool   `json:"selected,omitzero"`
}

type devI18nInfo struct {
	Locale             string   `json:"locale"`
	ChosenLocale       string   `json:"chosen_locale,omitempty"`
	DevOverride        string   `json:"dev_override,omitempty"`
	PreferredLanguages []string `json:"preferred_languages,omitempty"`
	SupportedLanguages []string `json:"supported_languages,omitempty"`
	RightToLeft        bool     `json:"right_to_left"`
	Pseudo             bool     `json:"pseudo,omitzero"`
	Catalogs           any      `json:"catalogs,omitempty"`
}

var (
	devCtlMu     sync.Mutex
	devCtlUnsubs []func()

	// ctlVirtualFocus holds the window with simulated (virtual) dev/ctl focus,
	// allowing etch ctl and ETCH_BACKGROUND=1 sessions to run as an active,
	// focused window without stealing OS foreground activation. Always nil in
	// normal production runs.
	ctlVirtualFocus atomic.Pointer[Window]
)

func envBackgroundMode() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("ETCH_BACKGROUND"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func appBackgroundMode() bool {
	return App.background.Load() || envBackgroundMode()
}

func isVirtuallyFocused(w *Window) bool {
	return w != nil && !w.destroyed.Load() && ctlVirtualFocus.Load() == w
}

func (w *Window) isFocusedEffective() bool {
	if w == nil || w.destroyed.Load() {
		return false
	}
	if vf := ctlVirtualFocus.Load(); vf != nil {
		return vf == w
	}
	return w.native != nil && w.native.IsFocused()
}

// blurWindowContentAndCallbacks transitions w out of focused state for its
// content connection (Env.Focused + SurfaceBlur/residency) and OnBlur listeners.
// Main thread only.
func blurWindowContentAndCallbacks(w *Window) {
	if w == nil || w.native == nil || w.destroyed.Load() {
		return
	}
	if c := w.conn.Load(); c != nil {
		if c.Env.Focused {
			c.Env.Focused = false
			if c.EnvChanged != nil {
				c.EnvChanged(c.Env, content.EnvFocused)
			}
		}
		(&windowHandler{w}).dispatchSurfaceEvent(driver.SurfaceEvent{
			Kind:      driver.SurfaceBlur,
			Timestamp: driver.MonotonicNow(),
		})
	}
	fire(&w.onBlur)
}

// setVirtualFocus engages simulated (virtual) focus on w without activating the
// OS application or raising native windows over other apps. Main thread only.
func setVirtualFocus(w *Window) {
	if w == nil || w.native == nil || w.destroyed.Load() {
		return
	}
	windows.Lock()
	prev := windows.focused
	prevVirtual := ctlVirtualFocus.Load()
	ctlVirtualFocus.Store(w)
	windows.focused = w
	windows.Unlock()

	if prev != nil && prev != w && prev.native != nil && !prev.destroyed.Load() {
		blurWindowContentAndCallbacks(prev)
	}

	focusCount++
	w.focusKnown, w.focusedAt = true, focusCount
	w.lastFocusSeq.Store(focusCount)
	w.visible.Store(w.native.IsVisible())

	wasEnvFocused := false
	if c := w.conn.Load(); c != nil {
		if c.Env.Occluded && w.visible.Load() {
			c.Env.Occluded = false
			if c.EnvChanged != nil {
				c.EnvChanged(c.Env, content.EnvOccluded)
			}
			(&windowHandler{w}).dispatchSurfaceEvent(driver.SurfaceEvent{
				Kind:      driver.SurfaceShown,
				Timestamp: driver.MonotonicNow(),
			})
		}
		wasEnvFocused = c.Env.Focused
		if !c.Env.Focused {
			c.Env.Focused = true
			if c.EnvChanged != nil {
				c.EnvChanged(c.Env, content.EnvFocused)
			}
		}
		(&windowHandler{w}).dispatchSurfaceEvent(driver.SurfaceEvent{
			Kind:      driver.SurfaceFocus,
			Timestamp: driver.MonotonicNow(),
		})
	}
	updateActive()
	if prev != w || (prevVirtual != w && !wasEnvFocused) {
		fire(&w.onFocus)
	}
}

// clearVirtualFocus releases simulated focus back to real OS focus state.
// Main thread only.
func clearVirtualFocus() {
	vf := ctlVirtualFocus.Swap(nil)
	if vf == nil {
		return
	}
	var realFocused *Window
	withWindowsSnapshot(func(list []*Window) {
		for _, x := range list {
			if x != nil && x.native != nil && !x.destroyed.Load() && x.native.IsFocused() {
				realFocused = x
				break
			}
		}
	})
	windows.Lock()
	windows.focused = realFocused
	windows.Unlock()

	if vf != realFocused && vf.native != nil && !vf.destroyed.Load() {
		blurWindowContentAndCallbacks(vf)
		if c := vf.conn.Load(); c != nil {
			if s := vf.native.Surface(); s != nil {
				if occ := s.Occluded(); occ != c.Env.Occluded {
					c.Env.Occluded = occ
					if c.EnvChanged != nil {
						c.EnvChanged(c.Env, content.EnvOccluded)
					}
					kind := driver.SurfaceShown
					if occ {
						kind = driver.SurfaceHidden
					}
					(&windowHandler{vf}).dispatchSurfaceEvent(driver.SurfaceEvent{
						Kind:      kind,
						Timestamp: driver.MonotonicNow(),
					})
				}
			}
		}
	}
	if realFocused != nil && realFocused != vf {
		if c := realFocused.conn.Load(); c != nil {
			if !c.Env.Focused {
				c.Env.Focused = true
				if c.EnvChanged != nil {
					c.EnvChanged(c.Env, content.EnvFocused)
				}
			}
			(&windowHandler{realFocused}).dispatchSurfaceEvent(driver.SurfaceEvent{
				Kind:      driver.SurfaceFocus,
				Timestamp: driver.MonotonicNow(),
			})
		}
		fire(&realFocused.onFocus)
	}
	updateActive()
}

// releaseVirtualFocusForHiddenWindow releases simulated focus when the virtually
// focused window is hidden, transferring it in background mode to another
// visible non-flyout window if one is already open. Main thread only.
func releaseVirtualFocusForHiddenWindow(w *Window) {
	if !isVirtuallyFocused(w) {
		return
	}
	if !ctlVirtualFocus.CompareAndSwap(w, nil) {
		return
	}
	windows.Lock()
	if windows.focused == w {
		windows.focused = nil
	}
	windows.Unlock()
	blurWindowContentAndCallbacks(w)
	updateActive()

	if !appBackgroundMode() || backend().App().IsActive() {
		return
	}
	var next *Window
	var bestSeq uint64
	withWindowsSnapshot(func(list []*Window) {
		for _, cand := range list {
			if cand == nil || cand == w || cand.native == nil || cand.destroyed.Load() || cand.flyout != nil || !cand.visible.Load() {
				continue
			}
			seq := cand.lastFocusSeq.Load()
			if next == nil || seq >= bestSeq {
				next, bestSeq = cand, seq
			}
		}
	})
	if next != nil {
		setVirtualFocus(next)
	}
}

// maybeEngageBackgroundVirtualFocus automatically gives the first shown
// non-flyout window simulated focus under ETCH_BACKGROUND=1 when the OS did
// not activate the app, so the app starts active without stealing OS focus.
// Main thread only.
func (w *Window) maybeEngageBackgroundVirtualFocus() {
	if !appBackgroundMode() || w == nil || w.native == nil || w.destroyed.Load() || w.flyout != nil || !w.visible.Load() {
		return
	}
	if w.native.IsFocused() || backend().App().IsActive() {
		return
	}
	windows.Lock()
	hasFocused := windows.focused != nil && !windows.focused.destroyed.Load() && windows.focused.visible.Load()
	windows.Unlock()
	if hasFocused || ctlVirtualFocus.Load() != nil {
		return
	}
	setVirtualFocus(w)
}

func ensureCtlInputFocus(windowID int) {
	if windowID <= 0 {
		return
	}
	onMain(func() {
		var target *Window
		withWindowsSnapshot(func(list []*Window) {
			for _, w := range list {
				if w != nil && w.native != nil && !w.destroyed.Load() && w.id == windowID {
					target = w
					break
				}
			}
		})
		if target == nil {
			return
		}
		if isVirtuallyFocused(target) {
			if c := target.conn.Load(); c != nil && !c.Env.Focused {
				c.Env.Focused = true
				if c.EnvChanged != nil {
					c.EnvChanged(c.Env, content.EnvFocused)
				}
			}
			return
		}
		if !target.native.IsFocused() || ctlVirtualFocus.Load() != nil || appBackgroundMode() {
			setVirtualFocus(target)
		}
	})
}

func restoreDevWindowState(key string, p *driver.WindowOptions) {
	if key == "" || p == nil || !hostdevparam.IsDev() {
		return
	}
	raw, ok := hostdevparam.ClaimWindowState(key)
	if !ok {
		return
	}
	var st WindowState
	if json.Unmarshal(raw, &st) != nil || st.Width <= 0 || st.Height <= 0 {
		return
	}
	restoreWindowStateFrom(st, p, backend())
}

func devWindowKey(w *Window) string {
	if w.stateKey != "" {
		return w.stateKey
	}
	return fmt.Sprintf("__dev_win_%d", w.id)
}

func captureDevReloadSnapshot() devReloadSnapshot {
	snap := devReloadSnapshot{
		Windows: make(map[string]WindowState),
		State:   hostdevparam.CaptureState(),
	}
	vaultBackend := devclient.ActiveBackend()

	withWindowsSnapshot(func(list []*Window) {
		for _, w := range list {
			if w == nil || w.native == nil || w.flyout != nil {
				continue
			}
			key := devWindowKey(w)
			var prev WindowState
			if w.stateKey != "" {
				windowStates.mu.Lock()
				prev = windowStates.byKey[w.stateKey]
				windowStates.mu.Unlock()
			}
			st := captureWindowState(prev, w.native)
			// Preserve maximized/fullscreen windows that have no prior normal
			// bounds, but never fall back to Bounds() while minimized because
			// Win32 GetWindowRect returns iconic (-32000, -32000) coordinates.
			if (st.Width <= 0 || st.Height <= 0) && !w.native.IsMinimized() {
				b := w.native.Bounds()
				if b.Width > 0 && b.Height > 0 {
					st.X, st.Y, st.Width, st.Height = b.X, b.Y, b.Width, b.Height
					if nw, ok := w.native.(driver.WindowStateWindow); ok {
						px := nw.WindowStateBounds()
						if px.Width > 0 && px.Height > 0 {
							st.PixelX, st.PixelY, st.PixelWidth, st.PixelHeight = px.X, px.Y, px.Width, px.Height
						}
					}
				}
			}
			if st.Width > 0 && st.Height > 0 {
				snap.Windows[key] = st
				if vaultBackend != nil {
					if winJSON, merr := json.Marshal(st); merr == nil {
						_ = vaultBackend.StatePut(hostdevparam.VaultWindowPrefix+key, winJSON)
					}
				}
			}
		}
	})

	if len(snap.Windows) == 0 {
		snap.Windows = nil
	}
	return snap
}

func devWindowSnapshot(w *Window) devWindowInfo {
	b := w.native.Bounds()
	return devWindowInfo{
		ID:             w.id,
		Title:          w.Title(),
		StateKey:       w.stateKey,
		X:              b.X,
		Y:              b.Y,
		Width:          b.Width,
		Height:         b.Height,
		Maximized:      w.native.IsMaximized(),
		FullScreen:     w.native.IsFullScreen(),
		Focused:        w.isFocusedEffective(),
		VirtualFocused: isVirtuallyFocused(w),
		Hidden:         !w.native.IsVisible(),
		Selected:       ctl.SelectedTarget() == w.id,
	}
}

func resolveDevWindowTarget(candidates []int) int {
	if len(candidates) == 0 {
		return 0
	}
	windows.Lock()
	focused := windows.focused
	list := make([]*Window, len(windows.list))
	copy(list, windows.list)
	windows.Unlock()

	inCandidates := func(id int) bool {
		return slices.Contains(candidates, id)
	}
	// 1. Focused visible non-flyout window.
	if focused != nil && !focused.destroyed.Load() && focused.visible.Load() && focused.flyout == nil && inCandidates(focused.id) {
		return focused.id
	}
	// 2. Focused visible window (e.g. focused flyout/panel).
	if focused != nil && !focused.destroyed.Load() && focused.visible.Load() && inCandidates(focused.id) {
		return focused.id
	}
	// 3. Most-recently focused (or first) visible non-flyout window.
	var best *Window
	var bestSeq uint64
	for _, w := range list {
		if w == nil || w.destroyed.Load() || !w.visible.Load() || w.flyout != nil || !inCandidates(w.id) {
			continue
		}
		seq := w.lastFocusSeq.Load()
		if best == nil || seq > bestSeq {
			best, bestSeq = w, seq
		}
	}
	if best != nil {
		return best.id
	}
	// 4. Any visible window.
	for _, w := range list {
		if w == nil || w.destroyed.Load() || !w.visible.Load() || !inCandidates(w.id) {
			continue
		}
		seq := w.lastFocusSeq.Load()
		if best == nil || seq > bestSeq {
			best, bestSeq = w, seq
		}
	}
	if best != nil {
		return best.id
	}
	// 5. Fallback: any non-flyout candidate, else most recently registered candidate.
	for _, w := range list {
		if w != nil && !w.destroyed.Load() && w.flyout == nil && inCandidates(w.id) {
			return w.id
		}
	}
	return candidates[len(candidates)-1]
}

func snapshotDevWindows() []devWindowInfo {
	var out []devWindowInfo
	onMain(func() {
		withWindowsSnapshot(func(list []*Window) {
			for _, w := range list {
				if w != nil && w.native != nil {
					out = append(out, devWindowSnapshot(w))
				}
			}
		})
	})
	return out
}

func handleDevWindowsCommand(args []string) (any, error) {
	if len(args) == 0 {
		return snapshotDevWindows(), nil
	}
	switch strings.ToLower(args[0]) {
	case "select":
		if len(args) != 2 {
			return nil, errors.New("usage: windows select <id|auto>")
		}
		arg := strings.TrimSpace(args[1])
		if strings.EqualFold(arg, "auto") || strings.EqualFold(arg, "clear") || strings.EqualFold(arg, "reset") || arg == "0" {
			ctl.SelectTarget(0)
			return snapshotDevWindows(), nil
		}
		targetID, err := strconv.Atoi(arg)
		if err != nil || targetID <= 0 {
			return nil, fmt.Errorf("invalid window id %q", args[1])
		}
		var out []devWindowInfo
		onMain(func() {
			withWindowsSnapshot(func(list []*Window) {
				for _, w := range list {
					if w != nil && w.native != nil && w.id == targetID {
						ctl.SelectTarget(targetID)
						out = []devWindowInfo{devWindowSnapshot(w)}
						return
					}
				}
			})
		})
		if len(out) == 0 {
			return nil, fmt.Errorf("window #%d not found", targetID)
		}
		return out, nil

	case "focus":
		if len(args) < 2 || len(args) > 3 {
			return nil, errors.New("usage: windows focus <id [--os]|off|auto>")
		}
		if len(args) == 2 {
			arg := strings.TrimSpace(args[1])
			if strings.EqualFold(arg, "off") || strings.EqualFold(arg, "auto") || strings.EqualFold(arg, "clear") || strings.EqualFold(arg, "reset") {
				onMain(clearVirtualFocus)
				return snapshotDevWindows(), nil
			}
		}
		var (
			idToken string
			osFocus bool
		)
		for _, tok := range args[1:] {
			t := strings.TrimSpace(tok)
			if t == "--os" || t == "-os" {
				if osFocus {
					return nil, errors.New("usage: windows focus <id [--os]|off|auto>")
				}
				osFocus = true
				continue
			}
			if idToken != "" {
				return nil, errors.New("usage: windows focus <id [--os]|off|auto>")
			}
			idToken = t
		}
		if idToken == "" {
			return nil, errors.New("usage: windows focus <id [--os]|off|auto>")
		}
		targetID, err := strconv.Atoi(idToken)
		if err != nil || targetID <= 0 {
			return nil, fmt.Errorf("invalid window id %q", idToken)
		}
		var out []devWindowInfo
		onMain(func() {
			withWindowsSnapshot(func(list []*Window) {
				for _, w := range list {
					if w != nil && w.native != nil && w.id == targetID {
						if osFocus {
							clearVirtualFocus()
							backend().App().Activate()
							if !w.native.IsVisible() {
								w.show()
							}
							if w.native != nil {
								w.native.Focus()
								focusCount++
								w.focusKnown, w.focusedAt = true, focusCount
								w.lastFocusSeq.Store(focusCount)
								ctl.SelectTarget(targetID)
								out = []devWindowInfo{devWindowSnapshot(w)}
							}
							return
						}
						if !w.native.IsVisible() {
							w.showQuiet()
						}
						if w.native != nil {
							setVirtualFocus(w)
							ctl.SelectTarget(targetID)
							out = []devWindowInfo{devWindowSnapshot(w)}
						}
						return
					}
				}
			})
		})
		if len(out) == 0 {
			return nil, fmt.Errorf("window #%d not found", targetID)
		}
		return out, nil

	case "resize":
		if len(args) != 3 && len(args) != 4 {
			return nil, errors.New("usage: windows resize <width> <height> [id]")
		}
		width, err := strconv.Atoi(args[1])
		if err != nil || width <= 0 {
			return nil, fmt.Errorf("invalid resize width %q", args[1])
		}
		height, err := strconv.Atoi(args[2])
		if err != nil || height <= 0 {
			return nil, fmt.Errorf("invalid resize height %q", args[2])
		}
		var targetID int
		if len(args) == 4 {
			targetID, err = strconv.Atoi(args[3])
			if err != nil || targetID <= 0 {
				return nil, fmt.Errorf("invalid window id %q", args[3])
			}
		}

		var out []devWindowInfo
		onMain(func() {
			withWindowsSnapshot(func(list []*Window) {
				var target *Window
				if targetID == 0 {
					var cands []int
					for _, w := range list {
						if w != nil && w.native != nil {
							cands = append(cands, w.id)
						}
					}
					if sel := ctl.SelectedTarget(); sel > 0 && slices.Contains(cands, sel) {
						targetID = sel
					} else if pref := resolveDevWindowTarget(cands); pref > 0 {
						targetID = pref
					}
				}
				for _, w := range list {
					if w == nil || w.native == nil {
						continue
					}
					if targetID > 0 {
						if w.id == targetID {
							target = w
							break
						}
						continue
					}
					if w.flyout == nil {
						target = w
						break
					}
				}
				if target == nil {
					return
				}
				if !target.setFlyoutSize(width, height) {
					b := target.native.Bounds()
					b.Width = width
					b.Height = height
					target.native.SetBounds(b)
				}
				out = []devWindowInfo{devWindowSnapshot(target)}
			})
		})
		if len(out) == 0 {
			if targetID > 0 {
				return nil, fmt.Errorf("window #%d not found", targetID)
			}
			return nil, errors.New("no open window available to resize")
		}
		return out, nil

	default:
		return nil, fmt.Errorf("unknown windows subcommand %q (usage: windows [select <id|auto>|focus <id [--os]|off|auto>|resize <width> <height> [id]])", args[0])
	}
}

func devI18nSnapshot() devI18nInfo {
	var info devI18nInfo
	if host.LocaleCurrent != nil {
		info.Locale = host.LocaleCurrent()
	}
	if host.LocaleChosen != nil {
		info.ChosenLocale = host.LocaleChosen()
	}
	if host.LocaleDevOverride != nil {
		info.DevOverride = host.LocaleDevOverride()
	}
	if host.LocalePreferred != nil {
		info.PreferredLanguages = host.LocalePreferred()
	}
	if host.LocaleLanguages != nil {
		info.SupportedLanguages = host.LocaleLanguages()
	}
	if host.LocaleRTL != nil {
		info.RightToLeft = host.LocaleRTL()
	}
	if strings.EqualFold(info.Locale, "en-XA") || strings.EqualFold(info.Locale, "ar-XB") {
		info.Pseudo = true
	}
	if host.I18nStats != nil {
		info.Catalogs = host.I18nStats()
	}
	return info
}

func handleDevI18nCommand(args []string) (any, error) {
	if len(args) == 0 || strings.EqualFold(args[0], "status") || strings.EqualFold(args[0], "get") {
		var out devI18nInfo
		onMain(func() {
			out = devI18nSnapshot()
		})
		if out.Locale == "" && !isMainThread() {
			out = devI18nSnapshot()
		}
		return out, nil
	}
	if strings.EqualFold(args[0], "locale") {
		if len(args) != 2 {
			return nil, errors.New("usage: i18n locale <tag|reset>")
		}
		tag := strings.TrimSpace(args[1])
		if strings.EqualFold(tag, "reset") || strings.EqualFold(tag, "clear") || strings.EqualFold(tag, "system") {
			tag = ""
		}
		if host.LocaleSetDevOverride == nil {
			return nil, errors.New("locale subsystem not initialized")
		}
		if err := host.LocaleSetDevOverride(tag); err != nil {
			return nil, err
		}
		var out devI18nInfo
		onMain(func() {
			out = devI18nSnapshot()
		})
		if out.Locale == "" && !isMainThread() {
			out = devI18nSnapshot()
		}
		return out, nil
	}
	return nil, fmt.Errorf("unknown i18n subcommand %q (usage: i18n [locale <tag|reset>])", args[0])
}

func startDevControl() {
	if hostdevparam.IsDev() {
		hostdevparam.EnsureStateLoaded()
		hostdevparam.HydrateFromVault()
	}
	if ctl.EnvAddr() == "" {
		return
	}

	// Register all dev control commands and hooks before opening the control
	// socket so clients connecting as soon as `ping` responds immediately see
	// `windows`, `i18n`, `session`, `devparam`, and input/menu hooks.
	devCtlMu.Lock()
	needRegister := len(devCtlUnsubs) == 0
	if needRegister {
		devCtlUnsubs = append(devCtlUnsubs,
			ctl.RegisterTargetResolver(resolveDevWindowTarget),
			ctl.RegisterInputFocusHook(ensureCtlInputFocus),
			ctl.RegisterCommand("windows", handleDevWindowsCommand),
			ctl.RegisterCommand("i18n", handleDevI18nCommand),
			ctl.RegisterCommand(ctl.CmdSession, func(args []string) (any, error) {
				if len(args) == 0 {
					return nil, errors.New("usage: session <reload-prepare [noquit]|reload-clear|quit [reloading]>")
				}
				sub := strings.ToLower(args[0])
				switch sub {
				case "reload-prepare":
					var snap devReloadSnapshot
					onMain(func() {
						snap = captureDevReloadSnapshot()
					})
					noQuit := len(args) > 1 && strings.EqualFold(args[1], "noquit")
					if !noQuit {
						// Let the control server encode and flush the response line before quitting.
						time.AfterFunc(15*time.Millisecond, func() {
							App.quitForReload()
						})
					}
					return snap, nil
				case "reload-clear":
					hostdevparam.ClearReloadState()
					return map[string]bool{"cleared": true}, nil
				case "quit":
					reloading := len(args) > 1 && strings.EqualFold(args[1], "reloading")
					time.AfterFunc(10*time.Millisecond, func() {
						App.quitWith(reloading)
					})
					return map[string]bool{"quitting": true}, nil
				default:
					return nil, fmt.Errorf("unknown session subcommand %q (expected reload-prepare|reload-clear|quit)", sub)
				}
			}),
			ctl.RegisterRawCommand("devparam", devparam.HandleCtlCommand),
			ctl.RegisterMenuShortcutHook(func(k input.Key, mods input.Modifiers, roles bool) bool {
				if host.AppMenuSnapshot == nil || host.MenuItemClicked == nil {
					return false
				}
				matched := false
				onMain(func() {
					m := host.AppMenuSnapshot()
					if m == nil {
						return
					}
					id, ok := ctl.MatchMenuShortcut([]*driver.Menu{m}, k, mods, roles)
					if !ok {
						return
					}
					target := FocusedWindow()
					if target == nil {
						withWindowsSnapshot(func(list []*Window) {
							for _, w := range list {
								if w != nil && w.native != nil && w.flyout == nil {
									target = w
									break
								}
							}
						})
					}
					host.MenuItemClicked(id, target)
					matched = true
				})
				return matched
			}),
		)
	}
	devCtlMu.Unlock()

	srv, err := ctl.StartEnv(probe.Default())
	if err != nil || srv == nil {
		if needRegister {
			devCtlMu.Lock()
			unsubs := append([]func(){}, devCtlUnsubs...)
			devCtlUnsubs = nil
			devCtlMu.Unlock()
			for _, fn := range unsubs {
				if fn != nil {
					fn()
				}
			}
		}
		return
	}
}

func stopDevControl() {
	_ = ctl.CloseActive()
	ctl.SelectTarget(0)
	ctlVirtualFocus.Store(nil)
	devCtlMu.Lock()
	unsubs := append([]func(){}, devCtlUnsubs...)
	devCtlUnsubs = nil
	devCtlMu.Unlock()
	for _, fn := range unsubs {
		if fn != nil {
			fn()
		}
	}
}

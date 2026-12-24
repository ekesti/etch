//go:build linux && !android && (amd64 || arm64)

package xdg

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"ekesti.dev/etch/internal/logging"
	"ekesti.dev/etch/internal/os/accel"
	"ekesti.dev/etch/internal/os/driver"
)

var log = logging.New("Shortcuts")

const (
	PortalDest = "org.freedesktop.portal.Desktop"
	PortalPath = dbus.ObjectPath("/org/freedesktop/portal/desktop")

	AppearanceSettingsNS     = "org.freedesktop.appearance"
	GnomeInterfaceSettingsNS = "org.gnome.desktop.interface"
	GnomeWMSettingsNS        = "org.gnome.desktop.wm.preferences"
	GnomePeripheralsMouseNS  = "org.gnome.desktop.peripherals.mouse"

	FileChooserPortalIface     = "org.freedesktop.portal.FileChooser"
	SettingsPortalIface        = "org.freedesktop.portal.Settings"
	GlobalShortcutsPortalIface = "org.freedesktop.portal.GlobalShortcuts"
	InhibitPortalIface         = "org.freedesktop.portal.Inhibit"
	OpenURIPortalIface         = "org.freedesktop.portal.OpenURI"
	PortalRequestIface         = "org.freedesktop.portal.Request"
	PortalSessionIface         = "org.freedesktop.portal.Session"

	portalRespSuccess  uint32 = 0
	portalRespCanceled uint32 = 1
	portalRespOther    uint32 = 2
)

var (
	errPortalClosed = errors.New("xdg: portal closed")

	portalSettingsNamespaces = []string{
		AppearanceSettingsNS,
		GnomeInterfaceSettingsNS,
		GnomeWMSettingsNS,
		GnomePeripheralsMouseNS,
	}
)

type portalResponseFunc func(code uint32, results map[string]dbus.Variant)

type portalRequest struct {
	owner string
	done  portalResponseFunc
}

func portalRandomToken(prefix string) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b[:]), nil
}

type portalDerivedSettings struct {
	colorScheme   uint32
	colorSchemeOK bool
	buttonStart   string
	buttonEnd     string
	uiFont        string
	iconTheme     string
	fontRendering driver.FontRendering
	doubleClick   driver.DoubleClick
	prefs         driver.Preferences
}

// Portal wraps XDG Desktop Portal calls, request/response correlation,
// settings monitoring, file choosers, and global shortcuts over godbus.
type Portal struct {
	bus *Bus

	// Per-subscription mutexes serialize lazy one-time D-Bus signal subscription
	// setup so callers never issue portal calls before Response/event match rules
	// are installed, without allowing one subscription path (e.g. shortcuts ->
	// Version -> owner watch) to self-deadlock on another.
	// settingsLoadMu serializes cold Settings.ReadAll cache population.
	// Lock ordering: settingsLoadMu / *SubMu before mu; Close never acquires any of them.
	ownerSubMu     sync.Mutex
	requestSubMu   sync.Mutex
	settingsSubMu  sync.Mutex
	shortcutsSubMu sync.Mutex
	settingsLoadMu sync.Mutex
	bgWG           sync.WaitGroup

	mu                   sync.Mutex
	ctx                  context.Context
	cancel               context.CancelFunc
	closed               bool
	registered           bool
	ownerListening       bool
	requestListening     bool
	settingsWatchStarted bool
	settingsLoading      bool
	settingsListening    bool
	settingsLoaded       bool
	settingsAvailable    bool
	settingsHadButtons   bool
	settingsGen          uint64
	settingsLoadGen      uint64
	settingsCache        map[string]map[string]dbus.Variant
	derived              portalDerivedSettings
	versions             map[string]uint32
	versionTimeout       time.Duration // test hook; 0 uses 500ms
	unsubs               []func()
	requests             map[dbus.ObjectPath]portalRequest
	settingsListeners    []func(ns, key string, val dbus.Variant)

	shortcuts portalShortcuts
}

// NewPortal creates a Portal helper backed by bus.
func NewPortal(bus *Bus) *Portal {
	ctx, cancel := context.WithCancel(context.Background())
	return &Portal{
		bus:      bus,
		ctx:      ctx,
		cancel:   cancel,
		requests: map[dbus.ObjectPath]portalRequest{},
	}
}

func (p *Portal) context() context.Context {
	p.mu.Lock()
	if p.ctx == nil {
		p.ctx, p.cancel = context.WithCancel(context.Background())
		if p.closed {
			p.cancel()
		}
	}
	ctx := p.ctx
	p.mu.Unlock()
	return ctx
}

func (p *Portal) rawSessionObjContext(ctx context.Context) (*dbus.Conn, dbus.BusObject, error) {
	conn, err := p.bus.SessionContext(ctx)
	if err != nil {
		return nil, nil, err
	}
	return conn, conn.Object(PortalDest, PortalPath), nil
}

func (p *Portal) rawSessionObj() (*dbus.Conn, dbus.BusObject, error) {
	return p.rawSessionObjContext(p.context())
}

func (p *Portal) sessionObj() (*dbus.Conn, dbus.BusObject, error) {
	conn, obj, err := p.rawSessionObj()
	if err != nil {
		return nil, nil, err
	}
	p.registerOnce(conn)
	return conn, obj, nil
}

func (p *Portal) registerOnce(conn *dbus.Conn) {
	p.mu.Lock()
	if p.registered || p.closed {
		p.mu.Unlock()
		return
	}
	p.registered = true
	p.mu.Unlock()

	_ = conn.Object(PortalDest, PortalPath).Call(
		"org.freedesktop.host.portal.Registry.Register", 0,
		desktopAppID(), map[string]dbus.Variant{},
	).Err
}

// subscribeOnce runs setup at most once (serialized by subMu) to install
// portal signal subscriptions, cleaning them up if Close raced with setup.
func (p *Portal) subscribeOnce(subMu *sync.Mutex, done *bool, setup func() ([]func(), error)) error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return errPortalClosed
	}
	if *done {
		p.mu.Unlock()
		return nil
	}
	p.mu.Unlock()

	subMu.Lock()
	defer subMu.Unlock()

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return errPortalClosed
	}
	if *done {
		p.mu.Unlock()
		return nil
	}
	p.mu.Unlock()

	unsubs, err := setup()
	if err != nil {
		return err
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		for _, u := range unsubs {
			u()
		}
		return errPortalClosed
	}
	*done = true
	p.unsubs = append(p.unsubs, unsubs...)
	p.mu.Unlock()
	return nil
}

func (p *Portal) ensurePortalOwnerWatchContext(ctx context.Context) error {
	return p.subscribeOnce(&p.ownerSubMu, &p.ownerListening, func() ([]func(), error) {
		unsub, err := p.bus.subscribeNameOwnerChangedContext(ctx, PortalDest, p.handlePortalOwnerChanged)
		if err != nil {
			return nil, err
		}
		return []func(){unsub}, nil
	})
}

func (p *Portal) ensurePortalOwnerWatch() error {
	return p.ensurePortalOwnerWatchContext(p.context())
}

// Version returns the cached version property of a portal interface, querying
// org.freedesktop.portal.Desktop with a bounded timeout on cache miss.
func (p *Portal) Version(iface string) uint32 {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return 0
	}
	if ver, ok := p.versions[iface]; ok {
		p.mu.Unlock()
		return ver
	}
	timeout := p.versionTimeout
	p.mu.Unlock()

	if timeout <= 0 {
		timeout = 500 * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(p.context(), timeout)
	defer cancel()

	_, obj, err := p.rawSessionObjContext(ctx)
	if err != nil {
		return 0
	}
	var v dbus.Variant
	callErr := obj.CallWithContext(ctx, dbusPropsIface+".Get", 0, iface, "version").Store(&v)
	var ver uint32
	if callErr == nil {
		ver, _ = toUint32(v)
	}
	// Never cache 0 on timeout or cancellation (e.g. cold portal activation);
	// only cache confirmed D-Bus replies/errors, and subscribe to portal owner
	// changes so restarts invalidate cached versions.
	if ctx.Err() == nil {
		_ = p.ensurePortalOwnerWatchContext(ctx)
		if ctx.Err() == nil {
			p.mu.Lock()
			if !p.closed {
				if p.versions == nil {
					p.versions = map[string]uint32{}
				}
				p.versions[iface] = ver
			}
			p.mu.Unlock()
		}
	}
	return ver
}

func (p *Portal) inhibit(flags uint32, reason string) (func(), bool) {
	_, obj, err := p.sessionObj()
	if err != nil {
		return nil, false
	}
	var handle dbus.ObjectPath
	err = obj.Call(
		InhibitPortalIface+".Inhibit", 0,
		"", flags, map[string]dbus.Variant{"reason": dbus.MakeVariant(reason)},
	).Store(&handle)
	if err != nil || handle == "" {
		return nil, false
	}
	var once sync.Once
	return func() {
		once.Do(func() { p.CloseRequest(handle) })
	}, true
}

// --- Settings Portal ---

func isCachedSettingsNS(ns string) bool {
	switch ns {
	case AppearanceSettingsNS, GnomeInterfaceSettingsNS, GnomeWMSettingsNS, GnomePeripheralsMouseNS:
		return true
	}
	return false
}

func (p *Portal) ensureSettingsWatch() error {
	if err := p.ensurePortalOwnerWatch(); err != nil {
		return err
	}
	return p.subscribeOnce(&p.settingsSubMu, &p.settingsListening, func() ([]func(), error) {
		unsub, err := p.bus.subscribeSessionContext(p.context(), signalFilter{
			Sender: PortalDest,
			Path:   PortalPath,
			Iface:  SettingsPortalIface,
			Member: "SettingChanged",
		}, p.handleSettingChanged)
		if err != nil {
			return nil, err
		}
		return []func(){unsub}, nil
	})
}

func (p *Portal) handleSettingChanged(sig *dbus.Signal) {
	if sig == nil || len(sig.Body) < 3 {
		return
	}
	ns, ok1 := sig.Body[0].(string)
	key, ok2 := sig.Body[1].(string)
	if !ok1 || !ok2 {
		return
	}
	val, _ := sig.Body[2].(dbus.Variant)

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.settingsGen++
	if p.settingsLoaded && isCachedSettingsNS(ns) {
		if p.settingsCache == nil {
			p.settingsCache = map[string]map[string]dbus.Variant{}
		}
		if p.settingsCache[ns] == nil {
			p.settingsCache[ns] = map[string]dbus.Variant{}
		}
		p.settingsCache[ns][key] = val
		p.settingsAvailable = true
		p.rebuildDerivedSettingsLocked()
		p.settingsHadButtons = p.derived.buttonStart != "" || p.derived.buttonEnd != ""
	}
	listeners := slices.Clone(p.settingsListeners)
	p.mu.Unlock()

	for _, l := range listeners {
		l(ns, key, val)
	}
}

func (p *Portal) loadSettingsCache(expectedLoadGen uint64) bool {
	p.settingsLoadMu.Lock()
	defer p.settingsLoadMu.Unlock()

	for range 2 {
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return false
		}
		if expectedLoadGen != 0 && p.settingsLoadGen != expectedLoadGen {
			p.mu.Unlock()
			return false
		}
		if p.settingsLoaded {
			if expectedLoadGen != 0 && p.settingsLoadGen == expectedLoadGen {
				p.settingsLoading = false
			}
			p.mu.Unlock()
			return true
		}
		gen := p.settingsGen
		loadGen := p.settingsLoadGen
		p.mu.Unlock()

		_, obj, err := p.rawSessionObj()
		if err != nil {
			return false
		}
		var all map[string]map[string]dbus.Variant
		callErr := obj.CallWithContext(p.context(), SettingsPortalIface+".ReadAll", 0, portalSettingsNamespaces).Store(&all)

		p.mu.Lock()
		if p.closed || p.settingsLoadGen != loadGen {
			p.mu.Unlock()
			return false
		}
		if p.settingsGen != gen {
			// A SettingChanged arrived while ReadAll was in flight;
			// retry once so we never overwrite newer values with a stale snapshot.
			p.mu.Unlock()
			continue
		}
		p.settingsLoaded = true
		if expectedLoadGen != 0 {
			p.settingsLoading = false
		}
		if callErr == nil {
			p.settingsAvailable = true
			p.settingsCache = all
		} else {
			p.settingsAvailable = false
			p.settingsCache = nil
		}
		p.rebuildDerivedSettingsLocked()
		p.mu.Unlock()
		return true
	}
	return false
}

// settingsCachedOrPending reports whether the live portal settings cache is
// ready to read, or whether an async settings load is currently in flight
// (in which case startup readers should return safe defaults without blocking
// on D-Bus roundtrips; listeners are notified on the main thread once loaded).
func (p *Portal) settingsCachedOrPending() (ready, pending bool) {
	p.mu.Lock()
	ready = p.settingsLoaded
	pending = !ready && p.settingsLoading && !p.closed
	p.mu.Unlock()
	return ready, pending
}

func (p *Portal) ensureSettingsCached() bool {
	p.mu.Lock()
	if p.settingsLoaded {
		p.mu.Unlock()
		return true
	}
	watching := p.settingsWatchStarted && !p.closed
	p.mu.Unlock()
	if !watching {
		return false
	}
	if p.ensureSettingsWatch() != nil {
		return false
	}
	return p.loadSettingsCache(0)
}

func (p *Portal) rebuildDerivedSettingsLocked() {
	all := p.settingsCache
	app := all[AppearanceSettingsNS]
	gnome := all[GnomeInterfaceSettingsNS]
	wm := all[GnomeWMSettingsNS]
	mouse := all[GnomePeripheralsMouseNS]

	var d portalDerivedSettings
	if n, ok := toUint32(app["color-scheme"]); ok && n != 0 {
		d.colorScheme, d.colorSchemeOK = n, true
	} else if s, ok := toString(gnome["color-scheme"]); ok {
		switch s {
		case "prefer-dark":
			d.colorScheme, d.colorSchemeOK = 1, true
		case "prefer-light":
			d.colorScheme, d.colorSchemeOK = 2, true
		}
	}
	if raw, ok := toString(wm["button-layout"]); ok && raw != "" {
		d.buttonStart, d.buttonEnd = parseButtonLayout(raw)
	}
	if spec, ok := toString(gnome["font-name"]); ok {
		d.uiFont = parseFontFamily(spec)
	}
	if theme, ok := toString(gnome["icon-theme"]); ok {
		d.iconTheme = strings.TrimSpace(theme)
	}
	d.fontRendering = portalFontRendering(gnome)
	ms := 400
	if n, ok := toUint32(mouse["double-click"]); ok && n > 0 {
		ms = int(n)
	}
	d.doubleClick = driver.DoubleClick{Time: time.Duration(ms) * time.Millisecond, DX: 5, DY: 5}
	d.prefs = portalPreferences(all)
	p.derived = d
}

// ReadAllSettings reads all settings for the given namespaces from
// org.freedesktop.portal.Settings.
func (p *Portal) ReadAllSettings(namespaces ...string) (map[string]map[string]dbus.Variant, bool) {
	if len(namespaces) > 0 {
		allCached := true
		for _, ns := range namespaces {
			if !isCachedSettingsNS(ns) {
				allCached = false
				break
			}
		}
		if allCached && p.ensureSettingsCached() {
			p.mu.Lock()
			if !p.settingsAvailable {
				p.mu.Unlock()
				return nil, false
			}
			out := make(map[string]map[string]dbus.Variant, len(namespaces))
			for _, ns := range namespaces {
				if m := p.settingsCache[ns]; m != nil {
					out[ns] = maps.Clone(m)
				}
			}
			p.mu.Unlock()
			return out, true
		}
	}
	_, obj, err := p.rawSessionObj()
	if err != nil {
		return nil, false
	}
	var all map[string]map[string]dbus.Variant
	if err := obj.CallWithContext(p.context(), SettingsPortalIface+".ReadAll", 0, namespaces).Store(&all); err != nil {
		return nil, false
	}
	return all, true
}

// ReadSetting reads a single setting from org.freedesktop.portal.Settings.
func (p *Portal) ReadSetting(namespace, key string) (any, bool) {
	if isCachedSettingsNS(namespace) && p.ensureSettingsCached() {
		p.mu.Lock()
		avail := p.settingsAvailable
		v, ok := p.settingsCache[namespace][key]
		p.mu.Unlock()
		if !avail || !ok {
			return nil, false
		}
		return unwrapVariant(v), true
	}
	_, obj, err := p.rawSessionObj()
	if err != nil {
		return nil, false
	}
	var v dbus.Variant
	if err := obj.CallWithContext(p.context(), SettingsPortalIface+".Read", 0, namespace, key).Store(&v); err != nil {
		return nil, false
	}
	return unwrapVariant(v), true
}

func (p *Portal) readSettingString(namespace, key string) (string, bool) {
	v, ok := p.ReadSetting(namespace, key)
	if !ok {
		return "", false
	}
	return toString(v)
}

func (p *Portal) startSettingsLoadLocked() (uint64, bool) {
	if p.closed {
		return 0, false
	}
	p.settingsLoadGen++
	p.settingsLoading = true
	p.bgWG.Add(1)
	return p.settingsLoadGen, true
}

func (p *Portal) runSettingsLoad(loadGen uint64) {
	defer p.bgWG.Done()
	defer func() {
		p.mu.Lock()
		if p.settingsLoadGen == loadGen {
			p.settingsLoading = false
		}
		p.mu.Unlock()
	}()
	if p.ensureSettingsWatch() != nil {
		return
	}
	if !p.loadSettingsCache(loadGen) {
		return
	}
	p.bus.post(func() {
		p.notifySettingsLoaded(loadGen)
	})
}

func (p *Portal) notifySettingsLoaded(loadGen uint64) {
	p.mu.Lock()
	if p.closed || p.settingsLoadGen != loadGen || !p.settingsLoaded || !p.settingsAvailable {
		p.mu.Unlock()
		return
	}
	hasButtons := p.derived.buttonStart != "" || p.derived.buttonEnd != ""
	notifyButtons := hasButtons || p.settingsHadButtons
	p.settingsHadButtons = hasButtons
	listeners := slices.Clone(p.settingsListeners)
	p.mu.Unlock()

	for _, l := range listeners {
		l(AppearanceSettingsNS, "color-scheme", dbus.Variant{})
		if notifyButtons {
			l(GnomeWMSettingsNS, "button-layout", dbus.Variant{})
		}
	}
}

// WatchSettings subscribes to SettingChanged signals from the Settings portal
// and warms the live settings cache asynchronously so startup does not block on
// D-Bus roundtrips.
func (p *Portal) WatchSettings(fn func(ns, key string, val dbus.Variant)) {
	if fn == nil {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.settingsListeners = append(p.settingsListeners, fn)
	var (
		start   bool
		loadGen uint64
	)
	if !p.settingsWatchStarted {
		p.settingsWatchStarted = true
		loadGen, start = p.startSettingsLoadLocked()
	}
	p.mu.Unlock()

	if start {
		go p.runSettingsLoad(loadGen)
	}
}

// ColorScheme reads org.freedesktop.appearance color-scheme (falling back to
// org.gnome.desktop.interface color-scheme): 1 = dark, 2 = light, 0 = no preference.
func (p *Portal) ColorScheme() (uint32, bool) {
	if ready, pending := p.settingsCachedOrPending(); ready {
		p.mu.Lock()
		n, ok := p.derived.colorScheme, p.derived.colorSchemeOK
		p.mu.Unlock()
		return n, ok
	} else if pending {
		return 0, false
	}
	if v, ok := p.ReadSetting(AppearanceSettingsNS, "color-scheme"); ok {
		if n, ok := toUint32(v); ok && n != 0 {
			return n, true
		}
	}
	if s, ok := p.readSettingString(GnomeInterfaceSettingsNS, "color-scheme"); ok {
		switch s {
		case "prefer-dark":
			return 1, true
		case "prefer-light":
			return 2, true
		}
	}
	return 0, false
}

// ButtonLayout reads window decoration button layout (e.g. "appmenu:minimize,maximize,close")
// from the settings portal, returning ("", "") if unset.
func (p *Portal) ButtonLayout() (start, end string) {
	if ready, pending := p.settingsCachedOrPending(); ready {
		p.mu.Lock()
		start, end = p.derived.buttonStart, p.derived.buttonEnd
		p.mu.Unlock()
		return start, end
	} else if pending {
		return "", ""
	}
	if raw, ok := p.readSettingString(GnomeWMSettingsNS, "button-layout"); ok && raw != "" {
		return parseButtonLayout(raw)
	}
	return "", ""
}

func parseButtonLayout(raw string) (start, end string) {
	filter := func(side string) string {
		var kept []string
		for part := range strings.SplitSeq(side, ",") {
			switch part = strings.TrimSpace(part); part {
			case "minimize", "maximize", "close":
				kept = append(kept, part)
			}
		}
		return strings.Join(kept, ",")
	}
	if left, right, ok := strings.Cut(raw, ":"); ok {
		return filter(left), filter(right)
	}
	return filter(raw), ""
}

// UIFont reads the desktop interface font family from the settings portal
// (stripping style/size suffix such as "Cantarell 11" -> "Cantarell").
func (p *Portal) UIFont() string {
	if ready, pending := p.settingsCachedOrPending(); ready {
		p.mu.Lock()
		font := p.derived.uiFont
		p.mu.Unlock()
		return font
	} else if pending {
		return ""
	}
	spec, _ := p.readSettingString(GnomeInterfaceSettingsNS, "font-name")
	return parseFontFamily(spec)
}

// IconTheme returns the active desktop icon theme from the cached Settings
// portal snapshot without issuing blocking D-Bus calls if still loading.
func (p *Portal) IconTheme() string {
	if p == nil {
		return ""
	}
	if ready, pending := p.settingsCachedOrPending(); ready {
		p.mu.Lock()
		theme := p.derived.iconTheme
		p.mu.Unlock()
		return theme
	} else if pending {
		return ""
	}
	theme, _ := p.readSettingString(GnomeInterfaceSettingsNS, "icon-theme")
	return strings.TrimSpace(theme)
}

func parseFontFamily(spec string) string {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return ""
	}
	if family, _, ok := strings.Cut(spec, ","); ok {
		spec = strings.TrimSpace(family)
	}
	fields := strings.Fields(spec)
	// Strip trailing font size if numeric.
	for len(fields) > 0 {
		last := strings.TrimSuffix(strings.TrimSuffix(fields[len(fields)-1], "px"), "pt")
		if _, err := strconv.ParseFloat(last, 64); err == nil {
			fields = fields[:len(fields)-1]
			continue
		}
		break
	}
	// Strip trailing style/weight keywords commonly appended in Pango specs.
	for len(fields) > 1 {
		switch strings.ToLower(fields[len(fields)-1]) {
		case "regular", "normal", "bold", "italic", "oblique", "medium", "light",
			"thin", "semibold", "semi-bold", "demibold", "extrabold", "ultrabold",
			"black", "heavy", "condensed", "expanded", "book":
			fields = fields[:len(fields)-1]
		default:
			return strings.Join(fields, " ")
		}
	}
	return strings.Join(fields, " ")
}

func portalFontRendering(ns map[string]dbus.Variant) driver.FontRendering {
	var r driver.FontRendering
	if s, ok := toString(ns["font-hinting"]); ok {
		switch s {
		case "none", "slight", "medium", "full":
			r.Hinting = s
		}
	}
	if s, ok := toString(ns["font-rgba-order"]); ok {
		switch s {
		case "rgb", "bgr", "vrgb", "vbgr":
			r.Subpixels = s
		}
	}
	if s, ok := toString(ns["font-antialiasing"]); ok {
		switch s {
		case "none":
			r.Antialias = "none"
		case "grayscale":
			r.Antialias = "gray"
		case "rgba":
			r.Antialias = "subpixel"
		}
	}
	return r
}

// FontRendering reads font antialiasing/hinting/subpixel preferences from the
// settings portal.
func (p *Portal) FontRendering() driver.FontRendering {
	if ready, pending := p.settingsCachedOrPending(); ready {
		p.mu.Lock()
		r := p.derived.fontRendering
		p.mu.Unlock()
		return r
	} else if pending {
		return driver.FontRendering{}
	}
	all, ok := p.ReadAllSettings(GnomeInterfaceSettingsNS)
	if !ok {
		return driver.FontRendering{}
	}
	return portalFontRendering(all[GnomeInterfaceSettingsNS])
}

// DoubleClick reads the double-click time threshold from the settings portal,
// defaulting to 400ms / 5px.
func (p *Portal) DoubleClick() driver.DoubleClick {
	if ready, pending := p.settingsCachedOrPending(); ready {
		p.mu.Lock()
		dc := p.derived.doubleClick
		p.mu.Unlock()
		return dc
	} else if pending {
		return driver.DoubleClick{Time: 400 * time.Millisecond, DX: 5, DY: 5}
	}
	ms := 400
	if v, ok := p.ReadSetting(GnomePeripheralsMouseNS, "double-click"); ok {
		if n, ok := toUint32(v); ok && n > 0 {
			ms = int(n)
		}
	}
	return driver.DoubleClick{
		Time: time.Duration(ms) * time.Millisecond,
		DX:   5,
		DY:   5,
	}
}

// Preferences reads desktop accessibility/appearance preferences from the
// Settings portal (reduced motion, accent color, high contrast, text scale).
func (p *Portal) Preferences() driver.Preferences {
	if ready, pending := p.settingsCachedOrPending(); ready {
		p.mu.Lock()
		prefs := p.derived.prefs
		p.mu.Unlock()
		return prefs
	} else if pending {
		return driver.Preferences{}
	}
	all, ok := p.ReadAllSettings(AppearanceSettingsNS, GnomeInterfaceSettingsNS)
	if !ok {
		return driver.Preferences{}
	}
	return portalPreferences(all)
}

func portalPreferences(all map[string]map[string]dbus.Variant) driver.Preferences {
	app := all[AppearanceSettingsNS]
	gnome := all[GnomeInterfaceSettingsNS]

	prefs := driver.Preferences{
		ReduceMotion: portalReducesMotion(all),
	}
	if rgb, ok := toRGBFloat64(app["accent-color"]); ok &&
		rgb[0] >= 0 && rgb[0] <= 1 && rgb[1] >= 0 && rgb[1] <= 1 && rgb[2] >= 0 && rgb[2] <= 1 {
		prefs.Accent = driver.Color{
			R: uint8(rgb[0]*255 + 0.5),
			G: uint8(rgb[1]*255 + 0.5),
			B: uint8(rgb[2]*255 + 0.5),
			A: 255,
		}
	}
	if n, ok := toUint32(app["contrast"]); ok && n == 1 {
		prefs.HighContrast = true
	} else if s, ok := toString(gnome["gtk-theme"]); ok && strings.Contains(strings.ToLower(s), "highcontrast") {
		prefs.HighContrast = true
	}
	if f, ok := toFloat64(gnome["text-scaling-factor"]); ok && f >= 0.5 && f <= 5 {
		prefs.TextScale = f
	}
	return prefs
}

func portalReducesMotion(all map[string]map[string]dbus.Variant) bool {
	if n, ok := toUint32(all[AppearanceSettingsNS]["reduced-motion"]); ok {
		return n == 1
	}
	if b, ok := toBool(all[GnomeInterfaceSettingsNS]["enable-animations"]); ok {
		return !b
	}
	return false
}

// --- Portal Request / Session Lifecycle ---

func (p *Portal) ensureRequestListener() error {
	if err := p.subscribeOnce(&p.requestSubMu, &p.requestListening, func() ([]func(), error) {
		unsubResp, err := p.bus.subscribeSessionContext(p.context(), signalFilter{
			Sender: PortalDest,
			Iface:  PortalRequestIface,
			Member: "Response",
		}, p.handleRequestResponse)
		if err != nil {
			return nil, err
		}
		return []func(){unsubResp}, nil
	}); err != nil {
		return err
	}
	_ = p.ensurePortalOwnerWatch()
	return nil
}

func (p *Portal) handleRequestResponse(sig *dbus.Signal) {
	if sig == nil || sig.Sender == "" || len(sig.Body) < 2 {
		return
	}
	code, ok1 := sig.Body[0].(uint32)
	results, ok2 := sig.Body[1].(map[string]dbus.Variant)
	if !ok1 || !ok2 {
		return
	}
	p.mu.Lock()
	req, ok := p.requests[sig.Path]
	if !ok || (req.owner != "" && sig.Sender != req.owner) {
		p.mu.Unlock()
		return
	}
	delete(p.requests, sig.Path)
	p.mu.Unlock()
	if req.done != nil {
		req.done(code, results)
	}
}

func (p *Portal) handlePortalOwnerChanged(oldOwner, newOwner string) {
	p.mu.Lock()
	closed := p.closed
	p.registered = false
	p.versions = nil
	p.settingsLoaded = false
	p.settingsLoading = false
	p.settingsAvailable = false
	p.settingsCache = nil
	p.derived = portalDerivedSettings{}
	p.settingsGen++
	p.settingsLoadGen++

	var pending []portalResponseFunc
	if oldOwner != "" {
		for path, req := range p.requests {
			if req.owner == "" || req.owner == oldOwner || (newOwner != "" && req.owner != newOwner) {
				if req.done != nil {
					pending = append(pending, req.done)
				}
				delete(p.requests, path)
			}
		}
	} else if newOwner != "" {
		for path, req := range p.requests {
			if req.owner == "" {
				req.owner = newOwner
				p.requests[path] = req
			}
		}
	}

	var (
		reloadSettings bool
		loadGen        uint64
	)
	if !closed && newOwner != "" && p.settingsWatchStarted {
		loadGen, reloadSettings = p.startSettingsLoadLocked()
	}

	if oldOwner != "" {
		p.shortcuts.session = ""
		p.shortcuts.busy = false
		p.shortcuts.stale = false
		p.shortcuts.gen++
	}
	resyncShortcuts := !closed && newOwner != "" && len(p.shortcuts.shortcuts) > 0 && p.shortcuts.session == "" && !p.shortcuts.busy
	p.mu.Unlock()

	if reloadSettings {
		go p.runSettingsLoad(loadGen)
	}
	for _, done := range pending {
		done(portalRespOther, nil)
	}
	if resyncShortcuts {
		if err := p.syncShortcuts(); err != nil {
			log.Warn("could not restore global shortcuts after the portal restarted", "error", err)
		}
	}
}

func portalSenderName(conn *dbus.Conn) string {
	for _, n := range conn.Names() {
		if after, ok := strings.CutPrefix(n, ":"); ok {
			return strings.ReplaceAll(after, ".", "_")
		}
	}
	return ""
}

// CallRequest invokes a portal method whose final argument is an options
// a{sv} dict containing handle_token, invoking done when the Response signal
// arrives. It returns the request object path for cancellation.
func (p *Portal) CallRequest(
	iface, method string,
	args []any,
	options map[string]dbus.Variant,
	done func(code uint32, results map[string]dbus.Variant),
) (dbus.ObjectPath, error) {
	conn, obj, err := p.sessionObj()
	if err != nil {
		return "", err
	}
	if err := p.ensureRequestListener(); err != nil {
		return "", err
	}

	token, err := portalRandomToken("etch_")
	if err != nil {
		return "", err
	}
	owner := p.bus.sessionOwner(PortalDest)

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return "", errPortalClosed
	}
	expectedPath := dbus.ObjectPath(string(PortalPath) + "/request/" + portalSenderName(conn) + "/" + token)
	p.requests[expectedPath] = portalRequest{owner: owner, done: done}
	p.mu.Unlock()

	opts := maps.Clone(options)
	if opts == nil {
		opts = map[string]dbus.Variant{}
	}
	opts["handle_token"] = dbus.MakeVariant(token)

	var handle dbus.ObjectPath
	err = obj.Call(iface+"."+method, 0, append(slices.Clip(args), opts)...).Store(&handle)
	if err != nil {
		p.mu.Lock()
		delete(p.requests, expectedPath)
		p.mu.Unlock()
		return "", err
	}
	if handle == "" {
		handle = expectedPath
	}
	if owner == "" {
		owner, _ = queryNameOwner(conn, PortalDest)
	}

	p.mu.Lock()
	if p.closed {
		delete(p.requests, expectedPath)
		p.mu.Unlock()
		_ = conn.Object(PortalDest, handle).Call(PortalRequestIface+".Close", 0).Err
		return "", errPortalClosed
	}
	if req, ok := p.requests[expectedPath]; ok {
		if req.owner == "" && owner != "" {
			req.owner = owner
		}
		if handle != expectedPath {
			delete(p.requests, expectedPath)
			p.requests[handle] = req
		} else {
			p.requests[expectedPath] = req
		}
	}
	p.mu.Unlock()
	return handle, nil
}

func (p *Portal) closeObject(handle dbus.ObjectPath, iface string) {
	if handle == "" {
		return
	}
	conn := p.bus.existingSession()
	if conn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	_ = conn.Object(PortalDest, handle).CallWithContext(ctx, iface+".Close", 0).Err
}

// CloseRequest cancels an open portal request and drops its response handler.
func (p *Portal) CloseRequest(handle dbus.ObjectPath) {
	if handle == "" {
		return
	}
	p.mu.Lock()
	delete(p.requests, handle)
	p.mu.Unlock()
	p.closeObject(handle, PortalRequestIface)
}

func (p *Portal) closeSession(sess dbus.ObjectPath) {
	p.closeObject(sess, PortalSessionIface)
}

// Close cancels any open portal requests (invoking their response handlers as
// canceled so awaiting callers unblock) and closes any active GlobalShortcuts
// session.
func (p *Portal) Close() {
	p.mu.Lock()
	p.closed = true
	cancel := p.cancel
	pending := p.requests
	p.requests = map[dbus.ObjectPath]portalRequest{}
	p.settingsListeners = nil
	p.settingsLoaded = false
	p.settingsLoading = false
	p.settingsAvailable = false
	p.settingsCache = nil
	p.derived = portalDerivedSettings{}
	p.versions = nil
	p.settingsGen++
	p.settingsLoadGen++
	sess := p.shortcuts.session
	p.shortcuts.session = ""
	p.shortcuts.busy = false
	p.shortcuts.stale = false
	p.shortcuts.gen++
	unsubs := p.unsubs
	p.unsubs = nil
	p.mu.Unlock()

	// Cancel in-flight contextualized Settings.ReadAll / AddMatch RPCs BEFORE
	// waiting on bgWG so a hung portal daemon can never stall shutdown.
	if cancel != nil {
		cancel()
	}
	p.bgWG.Wait()

	for _, unsub := range unsubs {
		unsub()
	}
	if len(pending) > 0 {
		conn := p.bus.existingSession()
		for handle, req := range pending {
			if conn != nil {
				dest := req.owner
				if dest == "" {
					dest = PortalDest
				}
				closeCtx, closeCancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
				_ = conn.Object(dest, handle).CallWithContext(closeCtx, PortalRequestIface+".Close", 0).Err
				closeCancel()
			}
			if req.done != nil {
				req.done(portalRespCanceled, nil)
			}
		}
	}
	p.closeSession(sess)
}

// --- FileChooser Portal ---

type portalFilterRule struct {
	Type    uint32 // 0 = glob, 1 = MIME type
	Pattern string
}

type portalFilter struct {
	Name  string
	Rules []portalFilterRule
}

func buildPortalFilters(filters []driver.FileFilter) []portalFilter {
	var items []portalFilter
	for _, f := range filters {
		var rules []portalFilterRule
		for _, e := range f.Extensions {
			e = strings.TrimPrefix(e, ".")
			if e == "" {
				continue
			}
			if e == "*" {
				rules = append(rules, portalFilterRule{Type: 0, Pattern: "*"})
				continue
			}
			for _, cand := range [3]string{e, strings.ToLower(e), strings.ToUpper(e)} {
				pat := "*." + cand
				dup := false
				for _, existing := range rules {
					if existing.Type == 0 && existing.Pattern == pat {
						dup = true
						break
					}
				}
				if !dup {
					rules = append(rules, portalFilterRule{Type: 0, Pattern: pat})
				}
			}
		}
		for _, m := range f.MIMETypes {
			if m != "" {
				rules = append(rules, portalFilterRule{Type: 1, Pattern: m})
			}
		}
		if len(rules) == 0 {
			continue
		}
		name := f.Name
		if name == "" {
			name = strings.Join(slices.Concat(f.Extensions, f.MIMETypes), ", ")
		}
		items = append(items, portalFilter{Name: name, Rules: rules})
	}
	return items
}

func portalDefaultPath(defaultPath string, save bool) (folder, name string) {
	if defaultPath == "" {
		return "", ""
	}
	isDir := strings.HasSuffix(defaultPath, string(filepath.Separator))
	if !isDir {
		if st, err := os.Stat(defaultPath); err == nil && st.IsDir() {
			isDir = true
		}
	}
	dir := defaultPath
	if !isDir {
		if save {
			name = filepath.Base(defaultPath)
		}
		if !strings.ContainsRune(defaultPath, filepath.Separator) {
			return "", name
		}
		dir = filepath.Dir(defaultPath)
	}
	if abs, err := filepath.Abs(dir); err == nil {
		return abs, name
	}
	return dir, name
}

func decodeFileURIs(results map[string]dbus.Variant) []string {
	uris, ok := unwrapVariant(results["uris"]).([]string)
	if !ok {
		return nil
	}
	paths := make([]string, 0, len(uris))
	for _, raw := range uris {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "file" || u.Path == "" || (u.Host != "" && u.Host != "localhost") || strings.ContainsRune(u.Path, 0) {
			continue
		}
		paths = append(paths, u.Path)
	}
	return paths
}

func baseFileDialogOptions(parentHandle, buttonLabel string, filters []driver.FileFilter) map[string]dbus.Variant {
	options := map[string]dbus.Variant{
		"modal": dbus.MakeVariant(parentHandle != ""),
	}
	if buttonLabel != "" {
		options["accept_label"] = dbus.MakeVariant(buttonLabel)
	}
	if f := buildPortalFilters(filters); len(f) > 0 {
		options["filters"] = dbus.MakeVariant(f)
	}
	return options
}

func openDialogOptions(parentHandle string, opts *driver.OpenDialogOptions) map[string]dbus.Variant {
	var filters []driver.FileFilter
	if !opts.OpenDirectories {
		filters = opts.Filters
	}
	options := baseFileDialogOptions(parentHandle, opts.ButtonLabel, filters)
	if opts.Multiple {
		options["multiple"] = dbus.MakeVariant(true)
	}
	if opts.OpenDirectories {
		options["directory"] = dbus.MakeVariant(true)
	}
	if folder, _ := portalDefaultPath(opts.DefaultPath, false); folder != "" {
		options["current_folder"] = dbus.MakeVariant(append([]byte(folder), 0))
	}
	return options
}

func saveDialogOptions(parentHandle string, opts *driver.SaveDialogOptions) map[string]dbus.Variant {
	options := baseFileDialogOptions(parentHandle, opts.ButtonLabel, opts.Filters)
	folder, name := portalDefaultPath(opts.DefaultPath, true)
	if name != "" {
		options["current_name"] = dbus.MakeVariant(name)
	}
	if folder != "" {
		options["current_folder"] = dbus.MakeVariant(append([]byte(folder), 0))
	}
	return options
}

func (p *Portal) runFileChooser(
	method, label, parentHandle, title string,
	options map[string]dbus.Variant,
	cb func(paths []string, err error),
) func() {
	var once sync.Once
	finish := func(paths []string, err error) {
		once.Do(func() { cb(paths, err) })
	}
	handle, err := p.CallRequest(FileChooserPortalIface, method, []any{parentHandle, title}, options,
		func(code uint32, results map[string]dbus.Variant) {
			switch code {
			case portalRespSuccess:
				finish(decodeFileURIs(results), nil)
			case portalRespCanceled:
				finish(nil, nil)
			default:
				finish(nil, fmt.Errorf("etch: %s failed (code %d)", label, code))
			}
		})
	if err != nil {
		finish(nil, fmt.Errorf("etch: %s: %w", label, err))
		return nil
	}
	return func() {
		p.CloseRequest(handle)
		finish(nil, nil)
	}
}

// ShowOpenDialog opens a native desktop file chooser via XDG FileChooser Portal.
// Returns a cancel function (nil on synchronous error).
func (p *Portal) ShowOpenDialog(
	parentHandle string,
	opts *driver.OpenDialogOptions,
	cb func(paths []string, err error),
) (cancel func()) {
	if opts == nil {
		opts = &driver.OpenDialogOptions{}
	}
	title := opts.Title
	if title == "" {
		tx := driver.CurrentTexts()
		if opts.OpenDirectories {
			title = tx.SelectFolder
		} else {
			title = tx.Open
		}
	}
	return p.runFileChooser("OpenFile", "file chooser portal", parentHandle, title, openDialogOptions(parentHandle, opts), cb)
}

// ShowSaveDialog opens a native desktop save dialog via XDG FileChooser Portal.
func (p *Portal) ShowSaveDialog(
	parentHandle string,
	opts *driver.SaveDialogOptions,
	cb func(path string, err error),
) (cancel func()) {
	if opts == nil {
		opts = &driver.SaveDialogOptions{}
	}
	title := opts.Title
	if title == "" {
		title = driver.CurrentTexts().Save
	}
	return p.runFileChooser("SaveFile", "save dialog portal", parentHandle, title, saveDialogOptions(parentHandle, opts),
		func(paths []string, err error) {
			if len(paths) > 0 {
				cb(paths[0], err)
				return
			}
			cb("", err)
		})
}

// --- GlobalShortcuts Portal ---

type portalShortcut struct {
	accel.Accelerator
	description string
}

type portalShortcutSpec struct {
	ID    string
	Props map[string]dbus.Variant
}

type portalShortcuts struct {
	available bool
	shortcuts map[int]portalShortcut
	session   dbus.ObjectPath
	busy      bool
	stale     bool
	gen       uint64
	onPressed func(id int, activationToken string)
	onBound   func(id int, trigger string)
}

// SetHotkeyCallbacks configures callbacks invoked when global shortcuts are
// bound or activated.
func (p *Portal) SetHotkeyCallbacks(onPressed func(id int, activationToken string), onBound func(id int, trigger string)) {
	p.mu.Lock()
	p.shortcuts.onPressed = onPressed
	p.shortcuts.onBound = onBound
	p.mu.Unlock()
}

func (p *Portal) ensureShortcutsAvailable() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return errPortalClosed
	}
	if p.shortcuts.available {
		p.mu.Unlock()
		return nil
	}
	p.mu.Unlock()

	if err := p.ensurePortalOwnerWatch(); err != nil {
		return err
	}
	if p.Version(GlobalShortcutsPortalIface) == 0 {
		return fmt.Errorf("etch: global shortcuts require a desktop with the GlobalShortcuts portal: %w", driver.ErrUnsupported)
	}
	return p.subscribeOnce(&p.shortcutsSubMu, &p.shortcuts.available, func() ([]func(), error) {
		unsubAct, err := p.bus.subscribeSessionContext(p.context(), signalFilter{
			Sender: PortalDest,
			Path:   PortalPath,
			Iface:  GlobalShortcutsPortalIface,
			Member: "Activated",
		}, p.handleShortcutActivated)
		if err != nil {
			return nil, err
		}
		unsubChange, err := p.bus.subscribeSessionContext(p.context(), signalFilter{
			Sender: PortalDest,
			Path:   PortalPath,
			Iface:  GlobalShortcutsPortalIface,
			Member: "ShortcutsChanged",
		}, p.handleShortcutsChanged)
		if err != nil {
			unsubAct()
			return nil, err
		}
		return []func(){unsubAct, unsubChange}, nil
	})
}

// RegisterHotkey binds a global shortcut through org.freedesktop.portal.GlobalShortcuts.
func (p *Portal) RegisterHotkey(id int, acc, description string) error {
	a, err := accel.Parse(acc, "linux")
	if err != nil {
		return err
	}
	if err := p.ensureShortcutsAvailable(); err != nil {
		return err
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return errPortalClosed
	}
	if p.shortcuts.shortcuts == nil {
		p.shortcuts.shortcuts = map[int]portalShortcut{}
	}
	p.shortcuts.shortcuts[id] = portalShortcut{Accelerator: a, description: description}
	p.mu.Unlock()

	if err := p.syncShortcuts(); err != nil {
		p.mu.Lock()
		delete(p.shortcuts.shortcuts, id)
		p.mu.Unlock()
		return err
	}
	return nil
}

// UnregisterHotkey unbinds a global shortcut.
func (p *Portal) UnregisterHotkey(id int) {
	p.mu.Lock()
	_, ok := p.shortcuts.shortcuts[id]
	delete(p.shortcuts.shortcuts, id)
	p.mu.Unlock()
	if ok {
		if err := p.syncShortcuts(); err != nil {
			log.Warn("could not unregister a global shortcut", "id", id, "error", err)
		}
	}
}

// shortcutPortalIDsLocked assigns each registered shortcut a deterministic,
// unique XDG portal shortcut ID. Unique accelerators keep their canonical
// s.String() so persisted user bindings across restarts remain stable; any
// colliding registrations receive a deterministic "#<id>" suffix.
func (p *Portal) shortcutPortalIDsLocked() ([]int, map[int]string) {
	ids := make([]int, 0, len(p.shortcuts.shortcuts))
	for id := range p.shortcuts.shortcuts {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	portalIDs := make(map[int]string, len(ids))
	used := make(map[string]bool, len(ids))
	for _, id := range ids {
		base := p.shortcuts.shortcuts[id].String()
		pid := base
		if used[pid] {
			pid = fmt.Sprintf("%s#%d", base, id)
		}
		used[pid] = true
		portalIDs[id] = pid
	}
	return ids, portalIDs
}

func (p *Portal) shortcutSpecsLocked() []portalShortcutSpec {
	ids, portalIDs := p.shortcutPortalIDsLocked()
	out := make([]portalShortcutSpec, len(ids))
	for i, id := range ids {
		s := p.shortcuts.shortcuts[id]
		desc := s.description
		if desc == "" {
			desc = s.String()
		}
		out[i] = portalShortcutSpec{
			ID: portalIDs[id],
			Props: map[string]dbus.Variant{
				"description":       dbus.MakeVariant(desc),
				"preferred_trigger": dbus.MakeVariant(s.XDGTrigger()),
			},
		}
	}
	return out
}

func shortcutSessionToken() (string, error) {
	return portalRandomToken("etch_session_")
}

func (p *Portal) completeShortcutSync(gen uint64, keys map[string]string, warning string, args ...any) {
	p.mu.Lock()
	if p.closed || p.shortcuts.gen != gen {
		p.mu.Unlock()
		return
	}
	p.shortcuts.busy = false
	stale := p.shortcuts.stale
	p.shortcuts.stale = false
	p.mu.Unlock()

	if warning != "" {
		log.Warn(warning, args...)
	}
	p.reportShortcuts(keys, false)
	if stale {
		if err := p.syncShortcuts(); err != nil {
			log.Warn("could not update global shortcuts", "error", err)
		}
	}
}

func (p *Portal) syncShortcuts() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	if p.shortcuts.busy {
		p.shortcuts.stale = true
		p.mu.Unlock()
		return nil
	}
	oldSess := p.shortcuts.session
	p.shortcuts.session = ""
	specs := p.shortcutSpecsLocked()
	if len(specs) == 0 {
		p.shortcuts.stale = false
		p.mu.Unlock()
		p.closeSession(oldSess)
		return nil
	}
	p.shortcuts.busy = true
	p.shortcuts.stale = false
	p.shortcuts.gen++
	gen := p.shortcuts.gen
	p.mu.Unlock()

	p.closeSession(oldSess)
	sessToken, err := shortcutSessionToken()
	if err != nil {
		p.mu.Lock()
		if p.shortcuts.gen == gen {
			p.shortcuts.busy = false
			p.shortcuts.stale = false
		}
		p.mu.Unlock()
		return fmt.Errorf("etch: global shortcuts: %w", err)
	}
	options := map[string]dbus.Variant{
		"session_handle_token": dbus.MakeVariant(sessToken),
		"shortcuts":            dbus.MakeVariant(specs),
	}
	_, err = p.CallRequest(GlobalShortcutsPortalIface, "CreateSession", nil, options,
		func(code uint32, results map[string]dbus.Variant) {
			p.onShortcutsSessionCreated(gen, code, results)
		})
	if err != nil {
		p.mu.Lock()
		if p.shortcuts.gen == gen {
			p.shortcuts.busy = false
			p.shortcuts.stale = false
		}
		p.mu.Unlock()
		if strings.Contains(err.Error(), "Error.NotAllowed") {
			return fmt.Errorf("etch: global shortcuts on Wayland need the app installed, with its desktop entry %s: %w", DesktopEntryID(), err)
		}
		return fmt.Errorf("etch: global shortcuts: %w", err)
	}
	return nil
}

func (p *Portal) onShortcutsSessionCreated(gen uint64, code uint32, results map[string]dbus.Variant) {
	sessStr, _ := toString(results["session_handle"])
	session := dbus.ObjectPath(sessStr)
	if code != portalRespSuccess || session == "" {
		p.closeSession(session)
		p.completeShortcutSync(gen, nil, "the desktop portal did not create a global shortcut session", "response", code)
		return
	}

	p.mu.Lock()
	if p.closed || p.shortcuts.gen != gen {
		p.mu.Unlock()
		p.closeSession(session)
		return
	}
	p.shortcuts.stale = false
	specs := p.shortcutSpecsLocked()
	if len(specs) == 0 {
		p.shortcuts.busy = false
		p.mu.Unlock()
		p.closeSession(session)
		return
	}
	p.shortcuts.session = session
	p.mu.Unlock()

	if _, err := p.CallRequest(GlobalShortcutsPortalIface, "BindShortcuts",
		[]any{session, specs, ""}, nil,
		func(code uint32, results map[string]dbus.Variant) {
			if code != portalRespSuccess {
				p.completeShortcutSync(gen, nil, "the desktop did not bind the global shortcuts", "response", code)
				return
			}
			p.completeShortcutSync(gen, extractShortcutTriggers(results["shortcuts"]), "")
		}); err != nil {
		p.completeShortcutSync(gen, nil, "could not bind global shortcuts", "error", err)
	}
}

func extractShortcutTriggers(v any) map[string]string {
	keys := map[string]string{}
	items, ok := unwrapVariant(v).([][]any)
	if !ok {
		return keys
	}
	for _, item := range items {
		if len(item) < 2 {
			continue
		}
		id, ok := item[0].(string)
		if !ok {
			continue
		}
		props, _ := item[1].(map[string]dbus.Variant)
		trig, _ := toString(props["trigger_description"])
		keys[id] = trig
	}
	return keys
}

func (p *Portal) reportShortcuts(keys map[string]string, changed bool) {
	type item struct {
		id       int
		portalID string
		s        portalShortcut
	}
	p.mu.Lock()
	onBound := p.shortcuts.onBound
	ids, portalIDs := p.shortcutPortalIDsLocked()
	list := make([]item, 0, len(ids))
	for _, id := range ids {
		list = append(list, item{id: id, portalID: portalIDs[id], s: p.shortcuts.shortcuts[id]})
	}
	p.mu.Unlock()
	for _, it := range list {
		k, listed := keys[it.portalID]
		if changed && !listed {
			continue
		}
		if k == "" {
			log.Warn("the desktop did not assign any keys", "shortcut", it.s.String())
		}
		if onBound != nil {
			onBound(it.id, k)
		}
	}
}

func (p *Portal) handleShortcutsChanged(sig *dbus.Signal) {
	if len(sig.Body) < 2 {
		return
	}
	sess, _ := toString(sig.Body[0])
	p.mu.Lock()
	cur := p.shortcuts.session
	p.mu.Unlock()
	if cur == "" || dbus.ObjectPath(sess) != cur {
		return
	}
	p.reportShortcuts(extractShortcutTriggers(sig.Body[1]), true)
}

func (p *Portal) handleShortcutActivated(sig *dbus.Signal) {
	if len(sig.Body) < 4 {
		return
	}
	sess, _ := toString(sig.Body[0])
	name, _ := toString(sig.Body[1])
	opts, _ := sig.Body[3].(map[string]dbus.Variant)
	token, _ := toString(opts["activation_token"])

	p.mu.Lock()
	cur := p.shortcuts.session
	onPressed := p.shortcuts.onPressed
	foundID := 0
	found := false
	if cur != "" && dbus.ObjectPath(sess) == cur {
		ids, portalIDs := p.shortcutPortalIDsLocked()
		for _, id := range ids {
			if portalIDs[id] == name {
				foundID = id
				found = true
				break
			}
		}
	}
	p.mu.Unlock()
	if found && onPressed != nil {
		onPressed(foundID, token)
	}
}

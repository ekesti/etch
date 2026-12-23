//go:build linux && !android && (amd64 || arm64)

// Package xdg implements Linux desktop integration over D-Bus and FreeDesktop
// specifications: XDG Desktop Portals, StatusNotifierItem + DBusMenu tray
// icons, AT-SPI2 accessibility, notifications, power, network, Secret Service
// credentials, trash, desktop entries/icons, and URL scheme / autostart setup.
package xdg

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	dbusDest       = "org.freedesktop.DBus"
	dbusPath       = dbus.ObjectPath("/org/freedesktop/DBus")
	dbusPropsIface = "org.freedesktop.DBus.Properties"

	// Well-known session D-Bus service names probed by Backend.Capabilities.
	SNIWatcherDest    = sniWatcherDest
	SecretServiceDest = secretDest
)

type signalHandler func(*dbus.Signal)

type signalFilter struct {
	Sender string
	Path   dbus.ObjectPath
	Iface  string
	Member string
	Arg0   string
}

func isWellKnownBusName(name string) bool {
	return name != "" && name != dbusDest && !strings.HasPrefix(name, ":")
}

func nameOwnerChangedFilter(dest string) signalFilter {
	return signalFilter{
		Sender: dbusDest,
		Path:   dbusPath,
		Iface:  dbusDest,
		Member: "NameOwnerChanged",
		Arg0:   dest,
	}
}

func isDBusNameHasNoOwner(err error) bool {
	var derr dbus.Error
	return errors.As(err, &derr) && derr.Name == "org.freedesktop.DBus.Error.NameHasNoOwner"
}

func queryNameOwner(conn *dbus.Conn, name string) (string, error) {
	return queryNameOwnerContext(context.Background(), conn, name)
}

func queryNameOwnerContext(ctx context.Context, conn *dbus.Conn, name string) (string, error) {
	var owner string
	if err := conn.BusObject().CallWithContext(ctx, dbusDest+".GetNameOwner", 0, name).Store(&owner); err != nil {
		return "", err
	}
	return owner, nil
}

func (f signalFilter) matchOptions() []dbus.MatchOption {
	var opts []dbus.MatchOption
	if f.Sender != "" {
		opts = append(opts, dbus.WithMatchSender(f.Sender))
	}
	if f.Path != "" {
		opts = append(opts, dbus.WithMatchObjectPath(f.Path))
	}
	if f.Iface != "" {
		opts = append(opts, dbus.WithMatchInterface(f.Iface))
	}
	if f.Member != "" {
		opts = append(opts, dbus.WithMatchMember(f.Member))
	}
	if f.Arg0 != "" {
		opts = append(opts, dbus.WithMatchArg(0, f.Arg0))
	}
	return opts
}

type ownerEntry struct {
	owner string
	seq   dbus.Sequence
	refs  int
}

type signalSub struct {
	filter  signalFilter
	handler signalHandler
}

func (s signalSub) matches(sig *dbus.Signal) bool {
	return s.matchesWithOwners(sig, nil)
}

func (s signalSub) matchesWithOwners(sig *dbus.Signal, owners map[string]ownerEntry) bool {
	if sig == nil {
		return false
	}
	f := s.filter
	if f.Sender != "" {
		if isWellKnownBusName(f.Sender) {
			entry, ok := owners[f.Sender]
			if !ok || entry.owner == "" || sig.Sender != entry.owner {
				return false
			}
		} else if sig.Sender != f.Sender {
			return false
		}
	}
	if f.Path != "" && sig.Path != f.Path {
		return false
	}
	if f.Iface != "" || f.Member != "" {
		dot := strings.LastIndexByte(sig.Name, '.')
		if dot < 0 {
			return false
		}
		if f.Iface != "" && sig.Name[:dot] != f.Iface {
			return false
		}
		if f.Member != "" && sig.Name[dot+1:] != f.Member {
			return false
		}
	}
	if f.Arg0 != "" {
		if len(sig.Body) == 0 {
			return false
		}
		if v, ok := sig.Body[0].(string); !ok || v != f.Arg0 {
			return false
		}
	}
	return true
}

func parseNameOwnerChanged(sig *dbus.Signal) (name, oldOwner, newOwner string, ok bool) {
	if sig == nil || sig.Sender != dbusDest || sig.Path != dbusPath || sig.Name != dbusDest+".NameOwnerChanged" || len(sig.Body) < 3 {
		return "", "", "", false
	}
	name, ok1 := sig.Body[0].(string)
	oldOwner, ok2 := sig.Body[1].(string)
	newOwner, ok3 := sig.Body[2].(string)
	return name, oldOwner, newOwner, ok1 && ok2 && ok3
}

type busDial struct {
	done chan struct{}
	conn *dbus.Conn
	err  error
}

// busEndpoint holds one lazily opened D-Bus connection (session or system),
// its active signal subscriptions, and tracked unique owners for well-known
// bus names.
type busEndpoint struct {
	ownerMu sync.Mutex // serializes owner tracking setup/teardown; lock before Bus.mu
	dial    *busDial   // single-flight in-progress dial (guarded by Bus.mu)
	conn    *dbus.Conn
	done    chan struct{}
	ch      chan *dbus.Signal
	subs    map[uint64]signalSub
	owners  map[string]ownerEntry
}

// Bus manages shared lazy Session and System D-Bus connections and routes
// subscribed signals onto the caller's main thread via dispatch.
type Bus struct {
	mu       sync.Mutex
	ctx      context.Context
	cancel   context.CancelFunc
	dispatch func(func())
	appName  string
	session  busEndpoint
	system   busEndpoint
	nextSub      uint64
	closed       bool
	serviceAvail map[string]bool

	// Test hooks for intercepting D-Bus dial without touching Bus.mu.
	connectSessionFn func(ctx context.Context) (*dbus.Conn, error)
	connectSystemFn  func(ctx context.Context) (*dbus.Conn, error)
}

// NewBus creates a Bus manager. dispatch marshals signal callbacks onto the
// backend's main thread; if nil, callbacks run directly on the signal goroutine.
func NewBus(dispatch func(func())) *Bus {
	ctx, cancel := context.WithCancel(context.Background())
	return &Bus{
		ctx:      ctx,
		cancel:   cancel,
		dispatch: dispatch,
		session: busEndpoint{
			subs:   map[uint64]signalSub{},
			owners: map[string]ownerEntry{},
		},
		system: busEndpoint{
			subs:   map[uint64]signalSub{},
			owners: map[string]ownerEntry{},
		},
	}
}

func (b *Bus) dialContextLocked() context.Context {
	if b.ctx == nil {
		b.ctx, b.cancel = context.WithCancel(context.Background())
		if b.closed {
			b.cancel()
		}
	}
	return b.ctx
}

func (b *Bus) dialContext() context.Context {
	if b == nil {
		return context.Background()
	}
	b.mu.Lock()
	ctx := b.dialContextLocked()
	b.mu.Unlock()
	return ctx
}

// existingSession returns the already-open session bus connection without
// initiating a new D-Bus dial (used during shutdown cleanup).
func (b *Bus) existingSession() *dbus.Conn {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	var conn *dbus.Conn
	if !b.closed {
		conn = b.session.conn
	}
	b.mu.Unlock()
	return conn
}

func (b *Bus) isClosed() bool {
	if b == nil {
		return true
	}
	b.mu.Lock()
	closed := b.closed
	b.mu.Unlock()
	return closed
}

// post schedules fn on the Bus's main-thread dispatcher (or runs it directly
// when no dispatcher is installed), suppressing execution once the Bus closes.
func (b *Bus) post(fn func()) {
	if b == nil || fn == nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	disp := b.dispatch
	b.mu.Unlock()

	run := func() {
		if b.isClosed() {
			return
		}
		fn()
	}
	if disp != nil {
		disp(run)
	} else {
		run()
	}
}

func (b *Bus) sessionOwner(name string) string {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	owner := b.session.owners[name].owner
	b.mu.Unlock()
	return owner
}

// SetAppName sets the human-readable application name used by notifications,
// tray items, and inhibitors.
func (b *Bus) SetAppName(name string) {
	b.mu.Lock()
	b.appName = name
	b.mu.Unlock()
}

// AppName returns the configured application name or "Etch".
func (b *Bus) AppName() string {
	b.mu.Lock()
	name := b.appName
	b.mu.Unlock()
	if name == "" {
		return "Etch"
	}
	return name
}

// Session returns a shared connection to the session D-Bus, connecting lazily.
func (b *Bus) Session() (*dbus.Conn, error) { return b.connectContext(b.dialContext(), &b.session, false) }

// SessionContext returns a shared connection to the session D-Bus, honoring
// caller ctx cancellation if the lazy dial/auth is blocked.
func (b *Bus) SessionContext(ctx context.Context) (*dbus.Conn, error) {
	return b.connectContext(ctx, &b.session, false)
}

// ServiceAvailable reports whether well-known session D-Bus service name is
// currently owned or activatable on the session bus, caching confirmed replies
// so repeated UI-thread Capabilities queries do not issue D-Bus roundtrips.
func (b *Bus) ServiceAvailable(name string) bool {
	if b == nil || name == "" {
		return false
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return false
	}
	if avail, ok := b.serviceAvail[name]; ok {
		b.mu.Unlock()
		return avail
	}
	b.mu.Unlock()

	ctx, cancel := context.WithTimeout(b.dialContext(), 500*time.Millisecond)
	defer cancel()

	conn, err := b.SessionContext(ctx)
	if err != nil {
		return false
	}
	var ok bool
	var hasOwner bool
	if err := conn.BusObject().CallWithContext(ctx, dbusDest+".NameHasOwner", 0, name).Store(&hasOwner); err == nil && hasOwner {
		ok = true
	} else if ctx.Err() == nil {
		var activatable []string
		if err := conn.BusObject().CallWithContext(ctx, dbusDest+".ListActivatableNames", 0).Store(&activatable); err == nil {
			ok = slices.Contains(activatable, name)
		}
	}
	if ctx.Err() == nil {
		b.mu.Lock()
		if !b.closed {
			if b.serviceAvail == nil {
				b.serviceAvail = map[string]bool{}
			}
			b.serviceAvail[name] = ok
		}
		b.mu.Unlock()
	}
	return ok
}

// System returns a shared connection to the system D-Bus, connecting lazily.
func (b *Bus) System() (*dbus.Conn, error) { return b.connectContext(b.dialContext(), &b.system, true) }

// SystemContext returns a shared connection to the system D-Bus, honoring
// caller ctx cancellation if the lazy dial/auth is blocked.
func (b *Bus) SystemContext(ctx context.Context) (*dbus.Conn, error) {
	return b.connectContext(ctx, &b.system, true)
}

func (b *Bus) connectContext(ctx context.Context, ep *busEndpoint, system bool) (*dbus.Conn, error) {
	if ctx == nil {
		ctx = b.dialContext()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, fmt.Errorf("xdg: bus closed")
	}
	if ep.conn != nil {
		conn := ep.conn
		b.mu.Unlock()
		return conn, nil
	}
	d := ep.dial
	if d == nil {
		d = &busDial{done: make(chan struct{})}
		ep.dial = d
		busCtx := b.dialContextLocked()
		connectSessionFn := b.connectSessionFn
		connectSystemFn := b.connectSystemFn
		b.mu.Unlock()

		// Run the blocking dial/auth in a single-flight goroutine driven by
		// busCtx without holding Bus.mu, so individual callers (e.g. Portal or
		// ATSPI closing before Bus.Close) can unblock immediately on ctx.Done().
		go func() {
			var (
				conn *dbus.Conn
				err  error
			)
			if system {
				if connectSystemFn != nil {
					conn, err = connectSystemFn(busCtx)
				} else {
					conn, err = dbus.ConnectSystemBus(dbus.WithContext(busCtx))
				}
			} else {
				if connectSessionFn != nil {
					conn, err = connectSessionFn(busCtx)
				} else {
					conn, err = dbus.ConnectSessionBus(dbus.WithContext(busCtx))
				}
			}

			b.mu.Lock()
			if ep.dial == d {
				ep.dial = nil
			}
			if err != nil {
				d.err = err
				b.mu.Unlock()
				close(d.done)
				return
			}
			if b.closed {
				d.err = fmt.Errorf("xdg: bus closed")
				b.mu.Unlock()
				_ = conn.Close()
				close(d.done)
				return
			}
			if ep.subs == nil {
				ep.subs = map[uint64]signalSub{}
			}
			if ep.owners == nil {
				ep.owners = map[string]ownerEntry{}
			}
			ep.conn = conn
			ep.ch = make(chan *dbus.Signal, 64)
			ep.done = make(chan struct{})
			conn.Signal(ep.ch)
			go b.pump(ep, ep.ch, ep.done)
			d.conn = conn
			b.mu.Unlock()
			close(d.done)
		}()
	} else {
		b.mu.Unlock()
	}

	select {
	case <-d.done:
		return d.conn, d.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (b *Bus) removeMatchBounded(conn *dbus.Conn, opts []dbus.MatchOption) {
	if conn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(b.dialContext(), 250*time.Millisecond)
	defer cancel()
	_ = conn.RemoveMatchSignalContext(ctx, opts...)
}

// Close closes any open session and system bus connections and stops signal
// pumps.
func (b *Bus) Close() {
	type closingConn struct {
		conn *dbus.Conn
		ch   chan *dbus.Signal
		done chan struct{}
	}
	var toClose [2]closingConn
	nClose := 0

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	cancel := b.cancel
	for _, ep := range [2]*busEndpoint{&b.session, &b.system} {
		if ep.conn != nil {
			toClose[nClose] = closingConn{conn: ep.conn, ch: ep.ch, done: ep.done}
			nClose++
		}
		ep.conn = nil
		ep.ch = nil
		ep.done = nil
		ep.subs = map[uint64]signalSub{}
		ep.owners = map[string]ownerEntry{}
	}
	b.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	for i := range nClose {
		c := toClose[i]
		c.conn.RemoveSignal(c.ch)
		close(c.done)
		_ = c.conn.Close()
	}
}

func (b *Bus) subscribeSession(filter signalFilter, handler signalHandler) (func(), error) {
	return b.subscribeContext(b.dialContext(), &b.session, false, filter, handler)
}

func (b *Bus) subscribeSessionContext(ctx context.Context, filter signalFilter, handler signalHandler) (func(), error) {
	return b.subscribeContext(ctx, &b.session, false, filter, handler)
}

func (b *Bus) subscribeSystem(filter signalFilter, handler signalHandler) (func(), error) {
	return b.subscribeContext(b.dialContext(), &b.system, true, filter, handler)
}

func (b *Bus) subscribeNameOwnerChanged(dest string, fn func(oldOwner, newOwner string)) (func(), error) {
	return b.subscribeNameOwnerChangedContext(b.dialContext(), dest, fn)
}

func (b *Bus) subscribeNameOwnerChangedContext(ctx context.Context, dest string, fn func(oldOwner, newOwner string)) (func(), error) {
	return b.subscribeSessionContext(ctx, nameOwnerChangedFilter(dest), func(sig *dbus.Signal) {
		if _, oldOwner, newOwner, ok := parseNameOwnerChanged(sig); ok && oldOwner != newOwner {
			fn(oldOwner, newOwner)
		}
	})
}

func (b *Bus) retainOwnerContext(ctx context.Context, ep *busEndpoint, conn *dbus.Conn, name string) (func(), error) {
	ep.ownerMu.Lock()
	defer ep.ownerMu.Unlock()

	b.mu.Lock()
	if b.closed || ep.conn != conn {
		b.mu.Unlock()
		return func() {}, fmt.Errorf("xdg: bus closed")
	}
	if entry, ok := ep.owners[name]; ok {
		entry.refs++
		ep.owners[name] = entry
		b.mu.Unlock()
		return func() { b.releaseOwner(ep, conn, name) }, nil
	}
	b.mu.Unlock()

	ownerOpts := nameOwnerChangedFilter(name).matchOptions()
	if err := conn.AddMatchSignalContext(ctx, ownerOpts...); err != nil {
		return func() {}, err
	}

	b.mu.Lock()
	if b.closed || ep.conn != conn {
		b.mu.Unlock()
		b.removeMatchBounded(conn, ownerOpts)
		return func() {}, fmt.Errorf("xdg: bus closed")
	}
	ep.owners[name] = ownerEntry{refs: 1}
	b.mu.Unlock()

	var curOwner string
	call := conn.BusObject().CallWithContext(ctx, dbusDest+".GetNameOwner", 0, name)
	if call.Err == nil {
		_ = call.Store(&curOwner)
	} else if !isDBusNameHasNoOwner(call.Err) {
		b.releaseOwnerLocked(ep, conn, name)
		return func() {}, call.Err
	}

	b.mu.Lock()
	if !b.closed && ep.conn == conn {
		if entry, ok := ep.owners[name]; ok {
			if entry.seq == 0 || (call.ResponseSequence != 0 && call.ResponseSequence >= entry.seq) {
				entry.owner = curOwner
				if call.ResponseSequence != 0 {
					entry.seq = call.ResponseSequence
				}
				ep.owners[name] = entry
			}
		}
	}
	b.mu.Unlock()

	return func() { b.releaseOwner(ep, conn, name) }, nil
}

func (b *Bus) releaseOwnerLocked(ep *busEndpoint, conn *dbus.Conn, name string) {
	b.mu.Lock()
	if b.closed || ep.conn != conn {
		b.mu.Unlock()
		return
	}
	entry, ok := ep.owners[name]
	if !ok {
		b.mu.Unlock()
		return
	}
	entry.refs--
	removeMatch := false
	if entry.refs <= 0 {
		delete(ep.owners, name)
		removeMatch = true
	} else {
		ep.owners[name] = entry
	}
	b.mu.Unlock()
	if removeMatch {
		b.removeMatchBounded(conn, nameOwnerChangedFilter(name).matchOptions())
	}
}

func (b *Bus) releaseOwner(ep *busEndpoint, conn *dbus.Conn, name string) {
	ep.ownerMu.Lock()
	defer ep.ownerMu.Unlock()
	b.releaseOwnerLocked(ep, conn, name)
}

func (b *Bus) subscribeContext(ctx context.Context, ep *busEndpoint, system bool, filter signalFilter, handler signalHandler) (func(), error) {
	if err := ctx.Err(); err != nil {
		return func() {}, err
	}
	conn, err := b.connectContext(ctx, ep, system)
	if err != nil {
		return func() {}, err
	}
	releaseOwner := func() {}
	if isWellKnownBusName(filter.Sender) {
		releaseOwner, err = b.retainOwnerContext(ctx, ep, conn, filter.Sender)
		if err != nil {
			return func() {}, err
		}
	}
	opts := filter.matchOptions()
	if err := conn.AddMatchSignalContext(ctx, opts...); err != nil {
		releaseOwner()
		return func() {}, err
	}
	b.mu.Lock()
	if b.closed || ep.conn != conn {
		b.mu.Unlock()
		b.removeMatchBounded(conn, opts)
		releaseOwner()
		return func() {}, fmt.Errorf("xdg: bus closed")
	}
	b.nextSub++
	id := b.nextSub
	ep.subs[id] = signalSub{filter: filter, handler: handler}
	b.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			b.mu.Lock()
			closed := b.closed || ep.conn != conn
			delete(ep.subs, id)
			b.mu.Unlock()
			if !closed {
				b.removeMatchBounded(conn, opts)
			}
			releaseOwner()
		})
	}, nil
}

func (b *Bus) dispatchSignal(ep *busEndpoint, sig *dbus.Signal) {
	if sig == nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	if name, _, newOwner, ok := parseNameOwnerChanged(sig); ok {
		if entry, tracked := ep.owners[name]; tracked {
			if sig.Sequence == 0 || entry.seq == 0 || sig.Sequence >= entry.seq {
				entry.owner = newOwner
				if sig.Sequence != 0 {
					entry.seq = sig.Sequence
				}
				ep.owners[name] = entry
			}
		}
	}
	var matched []signalHandler
	for _, sub := range ep.subs {
		if sub.matchesWithOwners(sig, ep.owners) {
			matched = append(matched, sub.handler)
		}
	}
	disp := b.dispatch
	b.mu.Unlock()

	if len(matched) == 0 {
		return
	}
	run := func() {
		if b.isClosed() {
			return
		}
		for _, fn := range matched {
			fn(sig)
		}
	}
	if disp != nil {
		disp(run)
	} else {
		run()
	}
}

func (b *Bus) pump(ep *busEndpoint, ch <-chan *dbus.Signal, done <-chan struct{}) {
	for {
		select {
		case <-done:
			return
		case sig, ok := <-ch:
			if !ok || sig == nil {
				return
			}
			b.dispatchSignal(ep, sig)
		}
	}
}

var (
	processPIDStr = strconv.Itoa(os.Getpid())

	fallbackDesktopEntryID = sync.OnceValue(func() string {
		exe, _ := os.Executable()
		if exe == "" {
			return "etch.desktop"
		}
		return filepath.Base(exe) + ".desktop"
	})
)

// DesktopEntryID returns the filename of the app's desktop entry (e.g. "app.desktop").
func DesktopEntryID() string {
	if p := os.Getenv("GIO_LAUNCHED_DESKTOP_FILE"); p != "" {
		if pidStr := os.Getenv("GIO_LAUNCHED_DESKTOP_FILE_PID"); pidStr == "" || pidStr == processPIDStr {
			return filepath.Base(p)
		}
	}
	if p := os.Getenv("BAMF_DESKTOP_FILE_HINT"); p != "" {
		return filepath.Base(p)
	}
	return fallbackDesktopEntryID()
}

func desktopAppID() string {
	return strings.TrimSuffix(DesktopEntryID(), ".desktop")
}

func unwrapVariant(v any) any {
	for {
		dv, ok := v.(dbus.Variant)
		if !ok {
			return v
		}
		v = dv.Value()
	}
}

func toFloat64(v any) (float64, bool) {
	switch x := unwrapVariant(v).(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int32:
		return float64(x), true
	case uint32:
		return float64(x), true
	case int64:
		return float64(x), true
	case uint64:
		return float64(x), true
	}
	return 0, false
}

func toUint32(v any) (uint32, bool) {
	switch x := unwrapVariant(v).(type) {
	case uint32:
		return x, true
	case int32:
		if x >= 0 {
			return uint32(x), true
		}
	case uint64:
		if x <= math.MaxUint32 {
			return uint32(x), true
		}
	case int64:
		if x >= 0 && x <= math.MaxUint32 {
			return uint32(x), true
		}
	}
	return 0, false
}

func toString(v any) (string, bool) {
	switch x := unwrapVariant(v).(type) {
	case string:
		return x, true
	case dbus.ObjectPath:
		return string(x), true
	}
	return "", false
}

func toBool(v any) (bool, bool) {
	b, ok := unwrapVariant(v).(bool)
	return b, ok
}

func toRGBFloat64(v any) ([3]float64, bool) {
	sl, ok := unwrapVariant(v).([]any)
	if !ok || len(sl) != 3 {
		return [3]float64{}, false
	}
	var out [3]float64
	for i := range 3 {
		f, ok := toFloat64(sl[i])
		if !ok {
			return [3]float64{}, false
		}
		out[i] = f
	}
	return out, true
}

func xdgDir(env, fallback string) string {
	if v := os.Getenv(env); v != "" && filepath.IsAbs(v) {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, fallback)
}

func xdgSearchDirs(homeEnv, homeFallback, dirsEnv, dirsFallback string) []string {
	var dirs []string
	if home := xdgDir(homeEnv, homeFallback); home != "" {
		dirs = append(dirs, home)
	}
	env := os.Getenv(dirsEnv)
	if env == "" {
		env = dirsFallback
	}
	for d := range strings.SplitSeq(env, ":") {
		if d != "" && filepath.IsAbs(d) {
			dirs = append(dirs, d)
		}
	}
	return dirs
}

// scanINI iterates non-comment Key=Value entries in INI-style FreeDesktop
// files (.desktop, mimeapps.list). Returning false from fn stops scanning.
func scanINI(data []byte, fn func(section, key, val string) bool) {
	section := ""
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		if line[0] == '[' && line[len(line)-1] == ']' {
			section = line
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			if !fn(section, strings.TrimSpace(k), strings.TrimSpace(v)) {
				return
			}
		}
	}
}

func splitSemicolon(v string) []string {
	if v == "" {
		return nil
	}
	out := make([]string, 0, strings.Count(v, ";")+1)
	for p := range strings.SplitSeq(v, ";") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

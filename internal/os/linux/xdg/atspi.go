//go:build linux && !android && (amd64 || arm64)

package xdg

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/godbus/dbus/v5"

	"ekesti.dev/etch/internal/os/driver"
)

const (
	atspiBusDest       = "org.a11y.Bus"
	atspiBusPath       = dbus.ObjectPath("/org/a11y/bus")
	atspiBusIface      = "org.a11y.Bus"
	atspiStatusIface   = "org.a11y.Status"
	atspiRegistryDest  = "org.a11y.atspi.Registry"
	atspiRegistryRoot  = dbus.ObjectPath("/org/a11y/atspi/accessible/root")
	atspiSocketIface   = "org.a11y.atspi.Socket"
	atspiAppIface      = "org.a11y.atspi.Application"
	atspiAccessIface   = "org.a11y.atspi.Accessible"
	atspiCompIface     = "org.a11y.atspi.Component"
	atspiActionIface   = "org.a11y.atspi.Action"
	atspiTextIface     = "org.a11y.atspi.Text"
	atspiEditTextIface = "org.a11y.atspi.EditableText"
	atspiValueIface    = "org.a11y.atspi.Value"
	atspiEventObjIface = "org.a11y.atspi.Event.Object"
	atspiEventWinIface = "org.a11y.atspi.Event.Window"

	atspiAppRootPath = dbus.ObjectPath("/org/a11y/atspi/accessible/root")
	atspiPrefix      = "/org/a11y/atspi/accessible/etch"
)

// atspiWindow holds the current accessibility tree for one top-level window.
type atspiWindow struct {
	id         uint64
	title      string
	width      int
	height     int
	focused    bool
	visible    bool
	minimized  bool
	tree       *driver.AccessTree
	byID       map[uint64]int
	childrenOf map[uint64][]uint64 // 0 = window root's direct children
	onAction   func(ev driver.SurfaceEvent)
}

func (w *atspiWindow) node(id uint64) *driver.AccessNode {
	if w == nil || w.tree == nil || id == 0 {
		return nil
	}
	idx, ok := w.byID[id]
	if !ok || idx < 0 || idx >= len(w.tree.Nodes) {
		return nil
	}
	return &w.tree.Nodes[idx]
}

func (w *atspiWindow) childIDs(n *driver.AccessNode) []uint64 {
	if n != nil {
		return w.childrenOf[n.ID]
	}
	return w.childrenOf[0]
}

func (w *atspiWindow) focusedText() (val string, selStart, selEnd int, ok bool) {
	if w.tree == nil || w.tree.Focus == 0 {
		return "", 0, 0, false
	}
	n := w.node(w.tree.Focus)
	if n == nil || (n.Role != driver.RoleTextField && n.Role != driver.RoleText) {
		return "", 0, 0, false
	}
	return n.Value, n.SelStart, n.SelEnd, true
}

func (w *atspiWindow) rebuildIndex() {
	if w.byID == nil {
		w.byID = make(map[uint64]int)
	} else {
		clear(w.byID)
	}
	if w.childrenOf == nil {
		w.childrenOf = make(map[uint64][]uint64)
	} else {
		for k, s := range w.childrenOf {
			w.childrenOf[k] = s[:0]
		}
	}
	if w.tree == nil {
		clear(w.childrenOf)
		return
	}
	for i := range w.tree.Nodes {
		w.byID[w.tree.Nodes[i].ID] = i
	}
	for i := range w.tree.Nodes {
		n := &w.tree.Nodes[i]
		pid := parentIDOf(w.tree, n)
		if pid != 0 {
			if _, ok := w.byID[pid]; !ok {
				pid = 0
			}
		}
		w.childrenOf[pid] = append(w.childrenOf[pid], n.ID)
	}
	for k, s := range w.childrenOf {
		if len(s) == 0 {
			delete(w.childrenOf, k)
		}
	}
}

func parentIDOf(tree *driver.AccessTree, n *driver.AccessNode) uint64 {
	if n.ParentID != 0 {
		return n.ParentID
	}
	if tree != nil && n.Parent >= 0 && n.Parent < len(tree.Nodes) {
		return tree.Nodes[n.Parent].ID
	}
	return 0
}

// ATSPI implements a pure-Go AT-SPI2 D-Bus accessibility bridge without ATK or
// GTK. It connects lazily when org.a11y.Status reports assistive technology is
// enabled.
type ATSPI struct {
	bus      *Bus
	dispatch func(func())

	connectMu sync.Mutex // serializes AT-SPI bus dial/Auth/Hello/Embed off-main
	bgWG      sync.WaitGroup

	mu          sync.RWMutex
	ctx         context.Context
	cancel      context.CancelFunc
	closed      bool
	enabled     bool
	conn        *dbus.Conn
	busName     string
	registryRef atspiRef
	windows     map[uint64]*atspiWindow
	winOrder    []uint64
	onEnabled   func(bool)
	unsubs      []func()
}

// NewATSPI creates an AT-SPI2 bridge backed by bus. onEnabled is called on the
// main thread whenever desktop assistive technology toggles on or off.
func NewATSPI(bus *Bus, dispatch func(func()), onEnabled func(bool)) *ATSPI {
	ctx, cancel := context.WithCancel(context.Background())
	return &ATSPI{
		bus:       bus,
		dispatch:  dispatch,
		ctx:       ctx,
		cancel:    cancel,
		windows:   map[uint64]*atspiWindow{},
		onEnabled: onEnabled,
	}
}

func (a *ATSPI) context() context.Context {
	a.mu.Lock()
	if a.ctx == nil {
		a.ctx, a.cancel = context.WithCancel(context.Background())
		if a.closed {
			a.cancel()
		}
	}
	ctx := a.ctx
	a.mu.Unlock()
	return ctx
}

func (a *ATSPI) runBG(fn func()) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.bgWG.Add(1)
	a.mu.Unlock()
	go func() {
		defer a.bgWG.Done()
		fn()
	}()
}

func cancelUnsubs(fns []func()) {
	for _, fn := range fns {
		if fn != nil {
			fn()
		}
	}
}

// Watch checks org.a11y.Status.IsEnabled and subscribes to status changes and
// org.a11y.Bus restarts on the session bus.
func (a *ATSPI) Watch() {
	a.mu.RLock()
	closed := a.closed
	a.mu.RUnlock()
	if closed {
		return
	}

	ctx := a.context()
	conn, err := a.bus.SessionContext(ctx)
	if err != nil {
		return
	}

	unsubProps, _ := a.bus.subscribeSessionContext(ctx, signalFilter{
		Sender: atspiBusDest,
		Path:   atspiBusPath,
		Iface:  dbusPropsIface,
		Member: "PropertiesChanged",
		Arg0:   atspiStatusIface,
	}, func(sig *dbus.Signal) {
		if len(sig.Body) < 2 {
			return
		}
		changed, ok := sig.Body[1].(map[string]dbus.Variant)
		if !ok {
			return
		}
		if v, ok := changed["IsEnabled"]; ok {
			if on, ok := toBool(v); ok {
				// Bus.dispatchSignal runs on the UI main thread; offload
				// blocking AT-SPI dial/Auth/Embed onto a tracked goroutine.
				a.runBG(func() { a.setEnabled(on) })
			}
		}
	})

	unsubOwner, _ := a.bus.subscribeNameOwnerChangedContext(ctx, atspiBusDest, func(_, newOwner string) {
		if newOwner != "" {
			a.runBG(func() { a.syncStatus(conn) })
		}
	})

	nextUnsubs := []func(){unsubProps, unsubOwner}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		cancelUnsubs(nextUnsubs)
		return
	}
	prevUnsubs := a.unsubs
	a.unsubs = nextUnsubs
	a.mu.Unlock()
	cancelUnsubs(prevUnsubs)

	a.syncStatus(conn)
}

func (a *ATSPI) syncStatus(sess *dbus.Conn) {
	ctx := a.context()
	var v dbus.Variant
	if err := sess.Object(atspiBusDest, atspiBusPath).CallWithContext(
		ctx, dbusPropsIface+".Get", 0, atspiStatusIface, "IsEnabled",
	).Store(&v); err == nil {
		if on, ok := toBool(v); ok {
			a.setEnabled(on)
		}
	}
}

// Enabled reports whether desktop accessibility is currently active.
func (a *ATSPI) Enabled() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.enabled
}

func (a *ATSPI) setEnabled(on bool) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	changed := a.enabled != on
	a.enabled = on
	needConnect := on && (a.conn == nil || !a.conn.Connected())
	a.mu.Unlock()

	if needConnect {
		_ = a.connect()
	}
	if changed && a.onEnabled != nil {
		a.onEnabled(on)
	}
}

func (a *ATSPI) connect() error {
	a.connectMu.Lock()
	defer a.connectMu.Unlock()

	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return fmt.Errorf("atspi: closed")
	}
	if a.conn != nil && a.conn.Connected() {
		a.mu.Unlock()
		return nil
	}
	stale := a.conn
	a.conn = nil
	a.busName = ""
	a.registryRef = atspiRef{}
	a.mu.Unlock()
	if stale != nil {
		_ = stale.Close()
	}

	ctx := a.context()
	sess, err := a.bus.SessionContext(ctx)
	if err != nil {
		return err
	}
	var addr string
	if err := sess.Object(atspiBusDest, atspiBusPath).CallWithContext(ctx, atspiBusIface+".GetAddress", 0).Store(&addr); err != nil {
		return fmt.Errorf("atspi: GetAddress failed: %w", err)
	}
	if addr == "" {
		return fmt.Errorf("atspi: empty accessibility bus address")
	}
	conn, err := dbus.Dial(addr, dbus.WithContext(ctx))
	if err != nil {
		return err
	}
	// Export all AT-SPI2 objects/subtrees before Auth starts godbus's inWorker
	// so defaultHandler's subtree interface maps are never mutated concurrently.
	if err := a.exportRoot(conn); err != nil {
		_ = conn.Close()
		return err
	}
	if err := conn.Auth(nil); err != nil {
		_ = conn.Close()
		return err
	}
	if err := conn.Hello(); err != nil {
		_ = conn.Close()
		return err
	}

	busName := ""
	if names := conn.Names(); len(names) > 0 {
		busName = names[0]
	}

	a.mu.Lock()
	if a.closed || (a.conn != nil && a.conn.Connected()) {
		a.mu.Unlock()
		_ = conn.Close()
		return nil
	}
	a.conn = conn
	a.busName = busName
	a.mu.Unlock()

	// Embed our application root in the desktop AT-SPI2 registry.
	var regRef atspiRef
	if err := conn.Object(atspiRegistryDest, atspiRegistryRoot).CallWithContext(
		ctx, atspiSocketIface+".Embed", 0, atspiRef{BusName: busName, Path: atspiAppRootPath},
	).Store(&regRef); err == nil {
		a.mu.Lock()
		if a.conn == conn {
			a.registryRef = regRef
		}
		a.mu.Unlock()
	}
	return nil
}

// Close shuts down the AT-SPI2 connection and subscriptions.
func (a *ATSPI) Close() {
	a.mu.Lock()
	a.closed = true
	a.enabled = false
	cancel := a.cancel
	conn := a.conn
	unsubs := a.unsubs
	a.conn = nil
	a.busName = ""
	a.registryRef = atspiRef{}
	a.unsubs = nil
	a.windows = map[uint64]*atspiWindow{}
	a.winOrder = nil
	a.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	cancelUnsubs(unsubs)
	if conn != nil {
		_ = conn.Close()
	}
	a.bgWG.Wait()
}

// RegisterWindow registers a window with the AT-SPI2 bridge.
func (a *ATSPI) RegisterWindow(winID uint64, title string, onAction func(driver.SurfaceEvent)) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	added := false
	if _, exists := a.windows[winID]; !exists {
		a.windows[winID] = &atspiWindow{
			id:         winID,
			title:      title,
			byID:       map[uint64]int{},
			childrenOf: map[uint64][]uint64{},
			onAction:   onAction,
		}
		a.winOrder = append(a.winOrder, winID)
		added = true
	}
	conn := a.conn
	busName := a.busName
	idx := len(a.winOrder) - 1
	a.mu.Unlock()

	if added && conn != nil {
		a.emitObjectEvent(conn, atspiAppRootPath, "ChildrenChanged", "add", int32(idx), 0,
			dbus.MakeVariant(atspiRef{BusName: busName, Path: a.windowPath(winID)}))
	}
}

// UnregisterWindow removes a window from the AT-SPI2 bridge.
func (a *ATSPI) UnregisterWindow(winID uint64) {
	a.mu.Lock()
	delete(a.windows, winID)
	idx := slices.Index(a.winOrder, winID)
	if idx >= 0 {
		a.winOrder = slices.Delete(a.winOrder, idx, idx+1)
	}
	conn := a.conn
	busName := a.busName
	a.mu.Unlock()

	if conn != nil && idx >= 0 {
		a.emitObjectEvent(conn, atspiAppRootPath, "ChildrenChanged", "remove", int32(idx), 0,
			dbus.MakeVariant(atspiRef{BusName: busName, Path: a.windowPath(winID)}))
	}
}

// SetWindowTitle updates the accessible name of winID and emits
// Object:PropertyChange:accessible-name when changed.
func (a *ATSPI) SetWindowTitle(winID uint64, title string) {
	a.mu.Lock()
	w := a.windows[winID]
	if w == nil || w.title == title {
		a.mu.Unlock()
		return
	}
	w.title = title
	conn := a.conn
	a.mu.Unlock()

	if conn != nil {
		a.emitObjectEvent(conn, a.windowPath(winID), "PropertyChange", "accessible-name", 0, 0, dbus.MakeVariant(title))
	}
}

// SetWindowBounds records the window frame's logical size for AT-SPI2 Component
// GetExtents and GetSize queries.
func (a *ATSPI) SetWindowBounds(winID uint64, width, height int) {
	a.mu.Lock()
	if w := a.windows[winID]; w != nil {
		w.width = max(width, 0)
		w.height = max(height, 0)
	}
	a.mu.Unlock()
}

// SetWindowState updates winID's active/visible/iconified state and emits
// AT-SPI2 window and state-changed signals outside a.mu.
func (a *ATSPI) SetWindowState(winID uint64, focused, visible, minimized bool) {
	a.mu.Lock()
	w := a.windows[winID]
	if w == nil {
		a.mu.Unlock()
		return
	}
	prevActive := w.focused && w.visible && !w.minimized
	prevVisible := w.visible && !w.minimized
	prevMinimized := w.minimized
	w.focused = focused
	w.visible = visible
	w.minimized = minimized
	active := w.focused && w.visible && !w.minimized
	nowVisible := w.visible && !w.minimized
	title := w.title
	conn := a.conn
	a.mu.Unlock()

	if conn == nil {
		return
	}
	path := a.windowPath(winID)
	if active != prevActive {
		v := int32(0)
		winMember := "Deactivate"
		if active {
			v = 1
			winMember = "Activate"
		}
		a.emitObjectEvent(conn, path, "StateChanged", "active", v, 0, dbus.MakeVariant(int32(0)))
		_ = conn.Emit(path, atspiEventWinIface+"."+winMember, "", int32(0), int32(0), dbus.MakeVariant(title), map[string]dbus.Variant{})
	}
	if nowVisible != prevVisible {
		v := int32(0)
		if nowVisible {
			v = 1
		}
		a.emitObjectEvent(conn, path, "StateChanged", "visible", v, 0, dbus.MakeVariant(int32(0)))
		a.emitObjectEvent(conn, path, "StateChanged", "showing", v, 0, dbus.MakeVariant(int32(0)))
	}
	if minimized != prevMinimized {
		v := int32(0)
		if minimized {
			v = 1
		}
		a.emitObjectEvent(conn, path, "StateChanged", "iconified", v, 0, dbus.MakeVariant(int32(0)))
	}
}

// UpdateTree replaces a window's full accessibility tree and emits focus /
// announcement events.
func (a *ATSPI) UpdateTree(winID uint64, title string, tree *driver.AccessTree) {
	a.replaceTree(winID, title, nil, func(*driver.AccessTree) (*driver.AccessTree, bool) { return tree, true })
}

// ApplyDelta applies an incremental AccessDelta to a window's tree.
func (a *ATSPI) ApplyDelta(winID uint64, title string, delta *driver.AccessDelta) {
	if delta == nil {
		return
	}
	a.replaceTree(winID, title, delta, nil)
}

func (a *ATSPI) replaceTree(winID uint64, title string, delta *driver.AccessDelta, nextFn func(prev *driver.AccessTree) (*driver.AccessTree, bool)) {
	a.mu.Lock()
	w := a.windows[winID]
	if w == nil {
		a.mu.Unlock()
		return
	}

	var prevFocus uint64
	if w.tree != nil {
		prevFocus = w.tree.Focus
	}
	prevText, prevSelStart, prevSelEnd, hadPrevText := w.focusedText()
	type stateChangeEv struct {
		id    uint64
		name  string
		value int32
	}
	var stateEvents []stateChangeEv
	appendStateDiff := func(id uint64, ps, ns driver.AccessStates) {
		if ps == ns {
			return
		}
		for _, sc := range [...]struct {
			flag driver.AccessStates
			name string
		}{
			{driver.AccessChecked, "checked"},
			{driver.AccessExpanded, "expanded"},
			{driver.AccessSelected, "selected"},
		} {
			if (ps & sc.flag) != (ns & sc.flag) {
				v := int32(0)
				if ns&sc.flag != 0 {
					v = 1
				}
				stateEvents = append(stateEvents, stateChangeEv{id: id, name: sc.name, value: v})
			}
		}
	}

	var prevStates map[uint64]driver.AccessStates
	if a.conn != nil && w.tree != nil {
		if delta != nil && !delta.Reset {
			// Only nodes touched by delta.Upserts can change states; diff directly
			// against w.byID without allocating a full-tree prevStates map.
			for i := range delta.Upserts {
				u := &delta.Upserts[i]
				if pn := w.node(u.ID); pn != nil {
					appendStateDiff(u.ID, pn.States, u.States)
				}
			}
		} else if len(w.tree.Nodes) > 0 {
			prevStates = make(map[uint64]driver.AccessStates, len(w.tree.Nodes))
			for i := range w.tree.Nodes {
				pn := &w.tree.Nodes[i]
				prevStates[pn.ID] = pn.States
			}
		}
	}

	var (
		tree             *driver.AccessTree
		structureChanged bool
	)
	if delta != nil {
		tree, structureChanged = delta.ApplyInPlaceIndexed(w.tree, w.byID)
	} else {
		tree, structureChanged = nextFn(w.tree)
	}
	w.title = title
	w.tree = tree
	if structureChanged {
		w.rebuildIndex()
	}

	var (
		newFocus      uint64
		newText       string
		newSelStart   int
		newSelEnd     int
		hasNewText    bool
		announcements []string
		alerts        []string
	)
	if tree != nil {
		newFocus = tree.Focus
		if newFocus != 0 && newFocus == prevFocus && hadPrevText {
			newText, newSelStart, newSelEnd, hasNewText = w.focusedText()
		}
		if a.conn != nil {
			if len(prevStates) > 0 {
				for i := range tree.Nodes {
					nn := &tree.Nodes[i]
					if ps, had := prevStates[nn.ID]; had {
						appendStateDiff(nn.ID, ps, nn.States)
					}
				}
			}
			if len(tree.Announcements) > 0 {
				announcements = append([]string(nil), tree.Announcements...)
			}
			if len(tree.Alerts) > 0 {
				alerts = append([]string(nil), tree.Alerts...)
			}
		}
	}
	conn := a.conn
	hasTree := tree != nil
	a.mu.Unlock()

	if conn == nil || !hasTree {
		return
	}
	if newFocus != prevFocus {
		if prevFocus != 0 {
			a.emitObjectEvent(conn, a.nodePath(winID, prevFocus), "StateChanged", "focused", 0, 0, dbus.MakeVariant(int32(0)))
		}
		if newFocus != 0 {
			a.emitObjectEvent(conn, a.nodePath(winID, newFocus), "StateChanged", "focused", 1, 0, dbus.MakeVariant(int32(0)))
		}
	} else if hasNewText {
		p := a.nodePath(winID, newFocus)
		if prevText != newText {
			start, delText, delLen, insText, insLen := diffTextRunes(prevText, newText)
			if delLen > 0 {
				a.emitObjectEvent(conn, p, "TextChanged", "delete", int32(start), int32(delLen), dbus.MakeVariant(delText))
			}
			if insLen > 0 {
				a.emitObjectEvent(conn, p, "TextChanged", "insert", int32(start), int32(insLen), dbus.MakeVariant(insText))
			}
		}
		if prevSelEnd != newSelEnd {
			a.emitObjectEvent(conn, p, "TextCaretMoved", "", int32(newSelEnd), 0, dbus.MakeVariant(int32(0)))
		}
		if prevSelStart != newSelStart || prevSelEnd != newSelEnd {
			a.emitObjectEvent(conn, p, "TextSelectionChanged", "", 0, 0, dbus.MakeVariant(int32(0)))
		}
	}
	for _, se := range stateEvents {
		a.emitObjectEvent(conn, a.nodePath(winID, se.id), "StateChanged", se.name, se.value, 0, dbus.MakeVariant(int32(0)))
	}
	// ATSPI_LIVE_POLITE = 1, ATSPI_LIVE_ASSERTIVE = 2; message goes in any_data.
	for _, msg := range announcements {
		a.emitObjectEvent(conn, a.windowPath(winID), "Announcement", "", 1, 0, dbus.MakeVariant(msg))
	}
	for _, msg := range alerts {
		a.emitObjectEvent(conn, a.windowPath(winID), "Announcement", "", 2, 0, dbus.MakeVariant(msg))
	}
}

func (a *ATSPI) windowPath(winID uint64) dbus.ObjectPath {
	return dbus.ObjectPath(fmt.Sprintf("%s/w%d", atspiPrefix, winID))
}

func (a *ATSPI) nodePath(winID, nodeID uint64) dbus.ObjectPath {
	return dbus.ObjectPath(fmt.Sprintf("%s/w%d/n%d", atspiPrefix, winID, nodeID))
}

func parseATSPIPath(p dbus.ObjectPath) (winID, nodeID uint64, isRoot, ok bool) {
	if p == atspiAppRootPath {
		return 0, 0, true, true
	}
	rest, found := strings.CutPrefix(string(p), atspiPrefix+"/w")
	if !found {
		return 0, 0, false, false
	}
	wStr, nStr, hasNode := strings.Cut(rest, "/n")
	wid, err := strconv.ParseUint(wStr, 10, 64)
	if err != nil {
		return 0, 0, false, false
	}
	if !hasNode {
		return wid, 0, false, true
	}
	nid, err := strconv.ParseUint(nStr, 10, 64)
	if err != nil {
		return 0, 0, false, false
	}
	return wid, nid, false, true
}

func diffTextRunes(oldStr, newStr string) (start int, delText string, delLen int, insText string, insLen int) {
	oldR, newR := []rune(oldStr), []rune(newStr)
	minLen := min(len(oldR), len(newR))
	prefix := 0
	for prefix < minLen && oldR[prefix] == newR[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < minLen-prefix && oldR[len(oldR)-1-suffix] == newR[len(newR)-1-suffix] {
		suffix++
	}
	del := oldR[prefix : len(oldR)-suffix]
	ins := newR[prefix : len(newR)-suffix]
	return prefix, string(del), len(del), string(ins), len(ins)
}

func (a *ATSPI) emitObjectEvent(conn *dbus.Conn, path dbus.ObjectPath, member, detail string, d1, d2 int32, anyData dbus.Variant) {
	_ = conn.Emit(path, atspiEventObjIface+"."+member, detail, d1, d2, anyData, map[string]dbus.Variant{})
}

func (a *ATSPI) dispatchAction(fn func(driver.SurfaceEvent), nodeID uint64, act driver.AccessActionKind, text string) bool {
	if fn == nil || nodeID == 0 {
		return false
	}
	ev := driver.SurfaceEvent{Kind: driver.AccessAction, ID: nodeID, Action: act, Text: text}
	if a.dispatch != nil {
		a.dispatch(func() { fn(ev) })
	} else {
		fn(ev)
	}
	return true
}

func (a *ATSPI) dispatchSelectText(fn func(driver.SurfaceEvent), nodeID uint64, from, to int) bool {
	if fn == nil || nodeID == 0 {
		return false
	}
	ev := driver.SurfaceEvent{Kind: driver.AccessAction, ID: nodeID, Action: driver.AccessSelectText, From: from, To: to}
	if a.dispatch != nil {
		a.dispatch(func() { fn(ev) })
	} else {
		fn(ev)
	}
	return true
}

func (a *ATSPI) dispatchEvents(fn func(driver.SurfaceEvent), evs ...driver.SurfaceEvent) bool {
	if fn == nil || len(evs) == 0 {
		return false
	}
	run := func() {
		for _, ev := range evs {
			fn(ev)
		}
	}
	if a.dispatch != nil {
		a.dispatch(run)
	} else {
		run()
	}
	return true
}

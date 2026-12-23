//go:build linux && !android && (amd64 || arm64)

package xdg

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"slices"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	xdraw "golang.org/x/image/draw"

	"ekesti.dev/etch/internal/os/driver"
)

const (
	notifyDest  = "org.freedesktop.Notifications"
	notifyPath  = dbus.ObjectPath("/org/freedesktop/Notifications")
	notifyIface = "org.freedesktop.Notifications"

	notifyImageBox = 256
)

// notifyImageData matches the FreeDesktop Notifications "image-data" hint
// wire signature (iiibiiay).
type notifyImageData struct {
	Width         int32
	Height        int32
	Rowstride     int32
	HasAlpha      bool
	BitsPerSample int32
	Channels      int32
	Data          []byte
}

func encodeNotifyImage(raw []byte) (notifyImageData, bool) {
	if len(raw) == 0 {
		return notifyImageData{}, false
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return notifyImageData{}, false
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return notifyImageData{}, false
	}
	dstW, dstH := w, h
	if w > notifyImageBox || h > notifyImageBox {
		dstW, dstH = driver.FitIcon(w, h, notifyImageBox)
		if dstW <= 0 || dstH <= 0 {
			return notifyImageData{}, false
		}
	}
	rgba := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	if dstW == w && dstH == h {
		xdraw.Copy(rgba, image.Point{}, src, b, xdraw.Src, nil)
	} else {
		xdraw.CatmullRom.Scale(rgba, rgba.Bounds(), src, b, xdraw.Src, nil)
	}
	return notifyImageData{
		Width:         int32(dstW),
		Height:        int32(dstH),
		Rowstride:     int32(rgba.Stride),
		HasAlpha:      true,
		BitsPerSample: 8,
		Channels:      4,
		Data:          rgba.Pix,
	}, true
}

type notifyKey struct {
	owner  string
	dbusID uint32
}

// Notifications implements desktop notifications over org.freedesktop.Notifications.
type Notifications struct {
	bus       *Bus
	onClicked func(id string)

	subMu      sync.Mutex
	subscribed bool

	mu             sync.Mutex
	supportedKnown bool
	supported      bool
	byDBusID       map[notifyKey]string
	byAppID        map[string]notifyKey
}

// NewNotifications creates a Notifications manager.
func NewNotifications(bus *Bus, onClicked func(id string)) *Notifications {
	return &Notifications{
		bus:       bus,
		onClicked: onClicked,
		byDBusID:  map[notifyKey]string{},
		byAppID:   map[string]notifyKey{},
	}
}

// Supported reports whether a FreeDesktop notifications service is running or
// D-Bus-activatable on the session bus, caching the result so repeated UI-thread
// queries do not issue synchronous D-Bus roundtrips.
func (n *Notifications) Supported() bool {
	if n == nil || n.bus == nil {
		return false
	}
	n.mu.Lock()
	if n.supportedKnown {
		ok := n.supported
		n.mu.Unlock()
		return ok
	}
	n.mu.Unlock()

	ctx, cancel := context.WithTimeout(n.bus.dialContext(), 500*time.Millisecond)
	defer cancel()

	conn, err := n.bus.SessionContext(ctx)
	if err != nil {
		return false
	}

	var ok bool
	var hasOwner bool
	if err := conn.BusObject().CallWithContext(ctx, dbusDest+".NameHasOwner", 0, notifyDest).Store(&hasOwner); err == nil && hasOwner {
		ok = true
	} else if ctx.Err() == nil {
		var activatable []string
		if err := conn.BusObject().CallWithContext(ctx, dbusDest+".ListActivatableNames", 0).Store(&activatable); err == nil {
			ok = slices.Contains(activatable, notifyDest)
		}
	}
	if ctx.Err() == nil {
		n.mu.Lock()
		n.supported = ok
		n.supportedKnown = true
		n.mu.Unlock()
	}
	return ok
}

// Show displays or replaces a desktop notification.
func (n *Notifications) Show(notif *driver.Notification) error {
	if notif == nil {
		return nil
	}
	if n == nil || n.bus == nil {
		return driver.ErrUnsupported
	}
	conn, err := n.bus.Session()
	if err != nil {
		return fmt.Errorf("etch: notifications need a D-Bus session: %w: %w", driver.ErrUnsupported, err)
	}
	n.ensureSubscribed()

	hints := map[string]dbus.Variant{}
	if entry := desktopAppID(); entry != "" {
		hints["desktop-entry"] = dbus.MakeVariant(entry)
	}
	if notif.Silent {
		hints["suppress-sound"] = dbus.MakeVariant(true)
	}
	rawImg := notif.Image
	if len(rawImg) == 0 && notif.Sender != nil && len(notif.Sender.Avatar) > 0 {
		rawImg = notif.Sender.Avatar
	}
	if img, ok := encodeNotifyImage(rawImg); ok {
		hints["image-data"] = dbus.MakeVariant(img)
	}
	title := notif.Title
	if title == "" && notif.Sender != nil {
		title = notif.Sender.Name
	}
	body := notif.Body
	if notif.Subtitle != "" {
		if body != "" {
			body = notif.Subtitle + "\n" + body
		} else {
			body = notif.Subtitle
		}
	}

	var replaceID uint32
	if notif.ID != "" {
		curOwner := n.bus.sessionOwner(notifyDest)
		n.mu.Lock()
		if prev, ok := n.byAppID[notif.ID]; ok && curOwner != "" && prev.owner == curOwner {
			replaceID = prev.dbusID
		}
		n.mu.Unlock()
	}

	ctx := n.bus.dialContext()
	var dbusID uint32
	err = conn.Object(notifyDest, notifyPath).CallWithContext(
		ctx,
		notifyIface+".Notify", 0,
		n.bus.AppName(),
		replaceID,
		"",
		title,
		body,
		[]string{"default", "Open"},
		hints,
		int32(-1),
	).Store(&dbusID)
	if err != nil {
		return err
	}

	if notif.ID != "" {
		owner, err := queryNameOwnerContext(ctx, conn, notifyDest)
		if err != nil {
			owner = n.bus.sessionOwner(notifyDest)
		}
		n.recordNotification(owner, dbusID, notif.ID)
	}
	return nil
}

func (n *Notifications) recordNotification(owner string, dbusID uint32, appID string) {
	if appID == "" {
		return
	}
	key := notifyKey{owner: owner, dbusID: dbusID}
	n.mu.Lock()
	if prev, ok := n.byAppID[appID]; ok && prev != key {
		delete(n.byDBusID, prev)
	}
	n.byDBusID[key] = appID
	n.byAppID[appID] = key
	n.mu.Unlock()
}

// Remove closes the notification with id if active.
func (n *Notifications) Remove(id string) {
	if n == nil {
		return
	}
	n.mu.Lock()
	key, ok := n.byAppID[id]
	if ok {
		delete(n.byAppID, id)
		delete(n.byDBusID, key)
	}
	n.mu.Unlock()
	if !ok {
		return
	}
	if conn := n.bus.existingSession(); conn != nil {
		dest := key.owner
		if dest == "" {
			dest = notifyDest
		}
		ctx, cancel := context.WithTimeout(n.bus.dialContext(), 500*time.Millisecond)
		_ = conn.Object(dest, notifyPath).CallWithContext(ctx, notifyIface+".CloseNotification", 0, key.dbusID).Err
		cancel()
	}
}

// RemoveAll closes all active notifications tracked by this app.
func (n *Notifications) RemoveAll() {
	if n == nil {
		return
	}
	n.mu.Lock()
	keys := make([]notifyKey, 0, len(n.byDBusID))
	for key := range n.byDBusID {
		keys = append(keys, key)
	}
	clear(n.byDBusID)
	clear(n.byAppID)
	n.mu.Unlock()
	if len(keys) == 0 {
		return
	}
	conn := n.bus.existingSession()
	if conn == nil {
		return
	}
	for _, key := range keys {
		dest := key.owner
		if dest == "" {
			dest = notifyDest
		}
		ctx, cancel := context.WithTimeout(n.bus.dialContext(), 500*time.Millisecond)
		_ = conn.Object(dest, notifyPath).CallWithContext(ctx, notifyIface+".CloseNotification", 0, key.dbusID).Err
		cancel()
	}
}

func (n *Notifications) handleActionInvoked(sig *dbus.Signal) {
	if sig == nil || sig.Sender == "" || len(sig.Body) < 1 || n.onClicked == nil {
		return
	}
	dbusID, ok := toUint32(sig.Body[0])
	if !ok {
		return
	}
	key := notifyKey{owner: sig.Sender, dbusID: dbusID}
	n.mu.Lock()
	id, found := n.byDBusID[key]
	n.mu.Unlock()
	if found {
		n.onClicked(id)
	}
}

func (n *Notifications) handleNotificationClosed(sig *dbus.Signal) {
	if sig == nil || sig.Sender == "" || len(sig.Body) < 1 {
		return
	}
	dbusID, ok := toUint32(sig.Body[0])
	if !ok {
		return
	}
	key := notifyKey{owner: sig.Sender, dbusID: dbusID}
	n.mu.Lock()
	if id, found := n.byDBusID[key]; found {
		delete(n.byDBusID, key)
		if n.byAppID[id] == key {
			delete(n.byAppID, id)
		}
	}
	n.mu.Unlock()
}

func (n *Notifications) handleOwnerChanged(oldOwner, newOwner string) {
	if oldOwner == newOwner {
		return
	}
	n.mu.Lock()
	if newOwner != "" {
		n.supported = true
		n.supportedKnown = true
	} else {
		n.supportedKnown = false
	}
	if oldOwner != "" {
		for key, appID := range n.byDBusID {
			if key.owner == oldOwner || key.owner == "" {
				delete(n.byDBusID, key)
				if n.byAppID[appID] == key {
					delete(n.byAppID, appID)
				}
			}
		}
	}
	n.mu.Unlock()
}

func (n *Notifications) ensureSubscribed() {
	n.subMu.Lock()
	defer n.subMu.Unlock()
	if n.subscribed {
		return
	}

	unsubAct, err1 := n.bus.subscribeSession(signalFilter{
		Sender: notifyDest,
		Path:   notifyPath,
		Iface:  notifyIface,
		Member: "ActionInvoked",
	}, n.handleActionInvoked)
	if err1 != nil {
		return
	}

	unsubClose, err2 := n.bus.subscribeSession(signalFilter{
		Sender: notifyDest,
		Path:   notifyPath,
		Iface:  notifyIface,
		Member: "NotificationClosed",
	}, n.handleNotificationClosed)
	if err2 != nil {
		unsubAct()
		return
	}

	_, err3 := n.bus.subscribeNameOwnerChanged(notifyDest, n.handleOwnerChanged)
	if err3 != nil {
		unsubClose()
		unsubAct()
		return
	}

	n.subscribed = true
}

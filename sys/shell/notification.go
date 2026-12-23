package shell

import (
	"cmp"
	"context"
	"crypto/rand"
	"slices"
	"sync"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
)

// NotificationOptions configures a desktop notification.
type NotificationOptions struct {
	ID       string
	Title    string
	Subtitle string
	Body     string
	Silent   bool
	Group    string
	Image    []byte
	Sender   *NotificationSender
}

// NotificationSender describes the sender of an incoming direct message.
type NotificationSender struct {
	ID     string
	Name   string
	Avatar []byte
}

// Notification is a desktop notification.
type Notification struct {
	id      string
	opts    NotificationOptions
	onClick *host.Listeners[func()]
}

type notificationEntry struct {
	id      string
	onClick *host.Listeners[func()]
}

const maxTrackedNotifications = 1024

var notifications struct {
	sync.Mutex
	byID  map[string]*notificationEntry
	order []string
}

func (n *Notification) clickListeners() *host.Listeners[func()] {
	if n.onClick != nil {
		return n.onClick
	}
	notifications.Lock()
	if n.onClick == nil {
		n.onClick = &host.Listeners[func()]{}
	}
	l := n.onClick
	notifications.Unlock()
	return l
}

func evictNotificationsLocked() {
	for len(notifications.byID) > maxTrackedNotifications && len(notifications.order) > 0 {
		oldest := notifications.order[0]
		notifications.order = notifications.order[1:]
		delete(notifications.byID, oldest)
	}
	if len(notifications.order) > maxTrackedNotifications*2 {
		compacted := make([]string, 0, len(notifications.byID))
		for _, id := range notifications.order {
			if _, ok := notifications.byID[id]; ok {
				compacted = append(compacted, id)
			}
		}
		notifications.order = compacted
	}
}

// NotificationsSupported reports whether desktop notifications can be shown.
func NotificationsSupported() bool {
	host.NeedsApp("NotificationsSupported")
	return host.OnMainValue(func() bool { return host.Backend().NotificationsSupported() })
}

// NewNotification creates a notification; call Show to display it.
func NewNotification(opts NotificationOptions) *Notification {
	id := opts.ID
	if id == "" {
		id = "etch-" + rand.Text()
	}
	opts.Image = slices.Clone(opts.Image)
	if opts.Sender != nil {
		sender := *opts.Sender
		sender.Name = cmp.Or(sender.Name, opts.Title)
		sender.Avatar = slices.Clone(sender.Avatar)
		opts.Sender = &sender
	}
	return &Notification{id: id, opts: opts, onClick: &host.Listeners[func()]{}}
}

// ID returns the notification's ID.
func (n *Notification) ID() string { return n.id }

// ErrNotificationsDenied is returned by Notification.Show when notifications are disallowed.
var ErrNotificationsDenied = driver.ErrNotificationsDenied

// Show displays the notification.
func (n *Notification) Show() error {
	return n.ShowContext(context.Background())
}

// ShowContext displays the notification with a cancellable authorization wait.
func (n *Notification) ShowContext(ctx context.Context) error {
	host.NeedsApp("Notification.Show")
	if err := ctx.Err(); err != nil {
		return err
	}
	// Store only a lightweight click-dispatch record (not *Notification), so
	// Image and Sender.Avatar buffers can be GC'd as soon as the caller drops n,
	// while n.Show() remains repeatable and OnClick listeners keep working.
	entry := &notificationEntry{id: n.id, onClick: n.clickListeners()}
	notifications.Lock()
	if notifications.byID == nil {
		notifications.byID = map[string]*notificationEntry{}
	}
	previous, shown := notifications.byID[n.id]
	notifications.byID[n.id] = entry
	if !shown {
		notifications.order = append(notifications.order, n.id)
		evictNotificationsLocked()
	}
	notifications.Unlock()
	ch := make(chan error, 1)
	var completeOnce sync.Once
	canceled := false
	complete := func(err error, fromContext bool) {
		completeOnce.Do(func() {
			canceled = fromContext
			host.Deliver(ch, err)
		})
	}
	stop := context.AfterFunc(ctx, func() { complete(ctx.Err(), true) })
	defer stop()
	show := func() {
		if ctx.Err() != nil {
			complete(ctx.Err(), true)
			return
		}
		note := &driver.Notification{
			ID:       n.id,
			Title:    n.opts.Title,
			Subtitle: n.opts.Subtitle,
			Body:     n.opts.Body,
			Silent:   n.opts.Silent,
			Group:    n.opts.Group,
			Image:    n.opts.Image,
		}
		if s := n.opts.Sender; s != nil {
			note.Sender = &driver.NotificationSender{ID: s.ID, Name: s.Name, Avatar: s.Avatar}
		}
		host.Backend().ShowNotification(note, func(err error) {
			complete(err, false)
			if canceled && err == nil {
				host.PostMain(func() {
					notifications.Lock()
					current := notifications.byID[n.id]
					if current == previous && shown {
						delete(notifications.byID, n.id)
					}
					notifications.Unlock()
					if current == nil || current == entry || (shown && current == previous) {
						host.Backend().RemoveNotification(n.id)
					}
				})
			}
		})
	}
	if host.IsMainThread() {
		show()
	} else if !host.PostMain(show) {
		complete(host.ErrLoopStopped, false)
	}
	err, ok := host.AwaitOK(ch)
	if !ok {
		err = host.ErrLoopStopped
	}
	if err != nil {
		notifications.Lock()
		if notifications.byID[n.id] == entry {
			if shown {
				notifications.byID[n.id] = previous
			} else {
				delete(notifications.byID, n.id)
			}
		}
		notifications.Unlock()
	}
	return err
}

// Close removes the notification.
func (n *Notification) Close() {
	if n == nil {
		return
	}
	if host.NeedsApp != nil {
		host.NeedsApp("Notification.Close")
	}
	notifications.Lock()
	delete(notifications.byID, n.id)
	notifications.Unlock()
	if host.Initialized == nil || !host.Initialized() || host.OnMain == nil || host.Backend == nil {
		return
	}
	host.OnMain(func() { host.Backend().RemoveNotification(n.id) })
}

// ClearNotifications removes the app's notifications.
func ClearNotifications() {
	if host.NeedsApp != nil {
		host.NeedsApp("ClearNotifications")
	}
	notifications.Lock()
	clear(notifications.byID)
	notifications.order = nil
	notifications.Unlock()
	if host.Initialized == nil || !host.Initialized() || host.OnMain == nil || host.Backend == nil {
		return
	}
	host.OnMain(func() { host.Backend().RemoveAllNotifications() })
}

// OnClick is called when the user clicks the notification.
func (n *Notification) OnClick(fn func()) (off func()) { return n.clickListeners().Add(fn, false) }

func notificationClicked(id string) {
	notifications.Lock()
	entry := notifications.byID[id]
	notifications.Unlock()
	if entry != nil && entry.onClick != nil {
		host.Fire(entry.onClick)
	}
	if host.FireNotificationClick != nil {
		host.FireNotificationClick(id)
	}
}

// Package shell provides OS-level desktop integrations for Etch apps
// (ekesti.dev/etch/sys/shell): system tray icons, global shortcuts,
// desktop notifications, shell helpers, power and network monitoring, keychain
// secrets, login items, deep-link URL registration, recent documents, and
// single-instance locking.
package shell

import (
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
)

func init() {
	host.PowerEvent = Power.event
	host.NetworkChanged = func(s driver.NetworkStatus) { Network.changed(networkStatus(s)) }
	host.HotkeyPressed = GlobalShortcut.pressed
	host.HotkeyBound = GlobalShortcut.bound
	host.NotificationClicked = notificationClicked
	host.HandlesScheme = handlesRegisteredScheme
	host.RecentMenuEntries = recentMenuEntries
	host.TrayMenus = activeTrayMenus
	host.RefreshTrayMenus = refreshTrayMenus
}

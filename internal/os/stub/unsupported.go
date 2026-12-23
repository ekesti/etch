// Package unsupported is the backend for platforms without a native
// implementation. Init fails, everything else is inert.
package stub

import (
	"runtime"
	"time"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/sys/transfer"
)

// Backend reports that the platform is not supported.
type Backend struct{}

// New returns the unsupported backend.
func New() *Backend { return &Backend{} }

var errUnsupported = driver.Unsupported("etch: " + runtime.GOOS + "/" + runtime.GOARCH + " is not supported yet")

func (*Backend) Name() string                                    { return "unsupported" }
func (*Backend) Init(driver.AppHandler, driver.AppOptions) error { return errUnsupported }
func (*Backend) Run() error                                      { return errUnsupported }
func (*Backend) Quit()                                           {}
func (*Backend) IsMainThread() bool                              { return true }
func (*Backend) Signal()                                         {}
func (*Backend) Step()                                           {}
func (*Backend) Wake()                                           {}
func (*Backend) NewWindow(*driver.WindowOptions, driver.WindowHandler) (driver.Window, error) {
	return nil, errUnsupported
}
func (*Backend) SetApplicationMenu(*driver.Menu)                      {}
func (*Backend) PopupMenu(*driver.Menu, driver.Window, *driver.Point) {}
func (*Backend) UpdateMenuItem(*driver.MenuItem)                      {}
func (*Backend) App() driver.AppController                            { return App{} }
func (*Backend) Dialogs() driver.Dialogs                              { return Dialogs{} }
func (*Backend) Clipboard() driver.Clipboard                          { return Clipboard{} }
func (*Backend) Shell() driver.Shell                                  { return Shell{} }
func (*Backend) Screen() driver.Screen                                { return Screen{} }
func (*Backend) Theme() driver.Theme                                  { return Theme{} }
func (*Backend) Power() driver.Power                                  { return Power{} }
func (*Backend) Network() driver.Network                              { return Network{} }
func (*Backend) Secrets() driver.Secrets                              { return Secrets{} }
func (*Backend) NewTray(string, driver.TrayHandler) (driver.Tray, error) {
	return nil, errUnsupported
}
func (*Backend) RegisterHotkey(int, string, string) error { return errUnsupported }
func (*Backend) UnregisterHotkey(int)                     {}
var (
	_ driver.CapabilityBackend = (*Backend)(nil)
	_ driver.StoppingBackend   = (*Backend)(nil)
)

func (*Backend) Stopping() bool                  { return true }
func (*Backend) Capabilities() driver.Capability { return 0 }
func (*Backend) NotificationsSupported() bool    { return false }
func (*Backend) RemoveNotification(string)                {}

func (*Backend) ShowNotification(_ *driver.Notification, done func(error)) {
	done(errUnsupported)
}

func (*Backend) RemoveAllNotifications() {}

// App does nothing, or reports that it cannot.
type App struct{}

func (App) SetActivationPolicy(string)                        {}
func (App) Activate()                                         {}
func (App) AllowForeground()                                  {}
func (App) WithActivationToken(_ string, fn func())           { fn() }
func (App) Hide()                                             {}
func (App) Unhide()                                           {}
func (App) IsHidden() bool                                    { return false }
func (App) IsActive() bool                                    { return false }
func (App) SetBadge(string)                                   {}
func (App) Badge() string                                     { return "" }
func (App) Bounce(bool) int                                   { return 0 }
func (App) CancelBounce(int)                                  {}
func (App) SetDockIcon([]byte) error                          { return errUnsupported }
func (App) ShowAboutPanel(driver.AboutPanelOptions)           {}
func (App) PreferredLanguages() []string                      { return []string{"en-US"} }
func (App) Region() driver.Region                             { return driver.Region{FirstWeekday: -1} }
func (App) SavedLocale() (string, bool)                       { return "", false }
func (App) SaveLocale(string) bool                            { return false }
func (App) SetLanguages([]string, bool)                       {}
func (App) Package() (driver.PackageInfo, bool)               { return driver.PackageInfo{}, false }
func (App) RegisterURLScheme(string, string, string) error    { return errUnsupported }
func (App) UnregisterURLScheme(string, string, string) error  { return errUnsupported }
func (App) IsURLSchemeRegistered(string, string, string) bool { return false }
func (App) SetOpenAtLogin(bool, string, string, string) error { return errUnsupported }
func (App) OpenAtLogin(string, string, string) bool           { return false }
func (App) OpenedAtLogin() bool                               { return false }
func (App) SetDockMenu(*driver.Menu)                          {}
func (App) AddRecentDocument(string) error                    { return errUnsupported }
func (App) ClearRecentDocuments() error                       { return errUnsupported }
func (App) SetJumpList(driver.JumpList) error                 { return errUnsupported }

// Dialogs does nothing, or reports that it cannot.
type Dialogs struct{}

func (Dialogs) ShowOpenDialog(_ driver.Window, _ *driver.OpenDialogOptions, cb func([]string, error)) {
	cb(nil, errUnsupported)
}
func (Dialogs) ShowSaveDialog(_ driver.Window, _ *driver.SaveDialogOptions, cb func(string, error)) {
	cb("", errUnsupported)
}
func (Dialogs) ShowMessageBox(_ driver.Window, _ *driver.MessageBoxOptions, cb func(driver.MessageBoxResult, error)) {
	cb(driver.MessageBoxResult{}, errUnsupported)
}

// Clipboard does nothing, or reports that it cannot.
type Clipboard struct{}

func (Clipboard) WatchChanges(func()) (func(), error) {
	return nil, driver.ErrUnsupported
}

func (Clipboard) ReadData([]transfer.Format) (transfer.Data, error) {
	return transfer.Data{}, errUnsupported
}
func (Clipboard) WriteData(transfer.Data, bool, func()) error { return errUnsupported }
func (Clipboard) Formats() []transfer.Format                  { return nil }
func (Clipboard) Flush() error                                { return errUnsupported }
func (Clipboard) Close()                                      {}

func (Clipboard) ReadText() string           { return "" }
func (Clipboard) WriteText(string)           {}
func (Clipboard) ReadHTML() string           { return "" }
func (Clipboard) WriteHTML(string)           {}
func (Clipboard) ReadImage() []byte          { return nil }
func (Clipboard) WriteImage([]byte) error    { return errUnsupported }
func (Clipboard) Clear()                     {}
func (Clipboard) AvailableFormats() []string { return nil }

// Shell does nothing, or reports that it cannot.
type Shell struct{}

func (Shell) OpenExternal(string) error              { return errUnsupported }
func (Shell) OpenPath(string) error                  { return errUnsupported }
func (Shell) ShowItemInFolder(string) error          { return errUnsupported }
func (Shell) TrashItem(string) error                 { return errUnsupported }
func (Shell) TrashItemResult(string) (string, error) { return "", driver.ErrUnsupported }
func (Shell) PreviewItem(string) error               { return errUnsupported }
func (Shell) Beep()                                  {}
func (Shell) FileIcon(string, int) ([]byte, error)   { return nil, errUnsupported }
func (Shell) TypeIcon(string, int) ([]byte, error)   { return nil, errUnsupported }
func (Shell) OpenApplication(string) error           { return errUnsupported }
func (Shell) DefaultApp(string) (driver.Application, error) {
	return driver.Application{}, errUnsupported
}

func (*Backend) Applications() ([]driver.Application, error) { return nil, errUnsupported }

// Screen does nothing, or reports that it cannot.
type Screen struct{}

func (Screen) Displays() []driver.Display { return nil }
func (Screen) CursorPoint() driver.Point  { return driver.Point{} }

// Theme does nothing, or reports that it cannot.
type Theme struct{}

func (Theme) IsDark() bool     { return false }
func (Theme) SetSource(string) {}
func (Theme) UIFont() string   { return "" }

func (Theme) FontRendering() driver.FontRendering { return driver.FontRendering{} }

func (Theme) Preferences() driver.Preferences { return driver.Preferences{} }

// Power does nothing, or reports that it cannot.
type Power struct{}

func (Power) Watch()                        {}
func (Power) KeepAwake(bool, string) func() { return func() {} }
func (Power) KeepRunning(string) func()     { return func() {} }
func (Power) OnBattery() bool               { return false }
func (Power) IdleTime() time.Duration       { return 0 }

// Network does nothing, or reports that it cannot.
type Network struct{}

func (Network) Watch()                       {}
func (Network) Status() driver.NetworkStatus { return driver.NetworkStatus{} }

// Secrets does nothing, or reports that it cannot.
type Secrets struct{}

func (Secrets) SetSecret(string, string, []byte) error { return driver.ErrUnsupported }
func (Secrets) Secret(string, string) ([]byte, error)  { return nil, driver.ErrUnsupported }
func (Secrets) DeleteSecret(string, string) error      { return driver.ErrUnsupported }

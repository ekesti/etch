+++
title = "System Services and i18n API Reference"
nav_title = "System and i18n"
description = "Symbol reference for all 13 portable sys/* packages and ekesti.dev/etch/i18n localization."
+++

# System Services and i18n API Reference

Symbol reference for all 13 portable system packages (`sys/*`) :badge[System]{variant="info"} and compiled localization (`i18n`) :badge[i18n]{variant="tip"}.

| Package | Tier | Key Symbols |
| :--- | :--- | :--- |
| [`sys/clipboard`](#sysclipboard) | System | `Read`, `Write`, `ReadText`, `WriteText`, `Watch`, `Options`, `ErrChanged` |
| [`sys/dialog`](#sysdialog) | System | `Open`, `Save`, `SaveCopy`, `Message`, `Error`, `FileFilter` |
| [`sys/input`](#sysinput) | System | `Key`, `KeyCode`, `Modifiers`, `ModPrimary`, `Cursor`, `TextInputClient`, `AccessRole` |
| [`sys/locale`](#syslocale) | System | `Locale`, `IsRTL`, `Languages`, `CurrentRegion`, `SetLocale`, `OnLocaleChanged` |
| [`sys/menu`](#sysmenu) | System | `Menu`, `MenuItem`, `MenuRole`, `SetAppMenu`, `SetWindowMenu`, `PopupAt` |
| [`sys/paths`](#syspaths) | System | `Name`, `Get`, `Set` |
| [`sys/proxy`](#sysproxy) | System | `Resolve`, `FromRequest`, `Transport` |
| [`sys/shell`](#sysshell) | System | `OpenExternal`, `Tray`, `Notification`, `GlobalShortcut`, `Power`, `Network`, `Secrets` |
| [`sys/spelling`](#sysspelling) | System | `Available`, `Check`, `Guesses`, `Correction`, `LearnWord`, `Predict` |
| [`sys/theme`](#systheme) | System | `Mode`, `IsDark`, `SetSource`, `Preferences`, `WindowButtons`, `OnUpdated` |
| [`sys/transfer`](#systransfer) | Leaf | `Format`, `Operation`, `Representation`, `Bytes`, `Lazy`, `Item`, `Data`, `DragOptions` |
| [`sys/updater`](#sysupdater) | System | `Default`, `New`, `Client`, `Options`, `Availability`, `CheckOptions`, `Update`, `Source` |
| [`sys/watch`](#syswatch) | System | `Open`, `Watcher`, `Event`, `Op`, `WithLatency`, `WithBufferSize`, `WithIgnore`, `ErrWatchLimit` |
| [`i18n`](#i18n) | Localization | `Locale`, `T`, `Text`, `Plural`, `FormatInt`, `FormatNumber`, `FormatDate`, `FormatRelativeTime` |

## `sys/clipboard`

`ekesti.dev/etch/sys/clipboard` · :badge[System]{variant="info"} :badge[Goroutine-Safe]{variant="tip"} · [Menus and Clipboard](../guides/platform-and-system/menus-dialogs-and-clipboard.md)

Multi-format OS clipboard read/write (eager or lazy `transfer.Data`), sensitive `Concealed` writes, and external change watching.

```go [sys_clipboard.go]
var ErrChanged, ErrPersistence, ErrReentrant error
type Options struct { OnRelease func(); Concealed bool }
func Clear(); func Flush() error; func Formats() []transfer.Format
func Read(formats ...transfer.Format) (transfer.Data, error); func ReadFormat(format transfer.Format) ([]byte, error)
func ReadText() string; func ReadHTML() string; func ReadImage() []byte; func ReadFiles() ([]string, error)
func Write(data transfer.Data, options ...Options) error
func WriteText(text string) error; func WriteHTML(markup string) error
func WriteImage(data []byte) error; func WriteFiles(paths ...string) error
func WatchSupported() bool; func Watch(fn func()) (off func())
```

## `sys/dialog`

`ekesti.dev/etch/sys/dialog` · :badge[System]{variant="info"} :badge[Goroutine-Safe]{variant="tip"} · [Menus and Clipboard](../guides/platform-and-system/menus-dialogs-and-clipboard.md)

Native OS file/directory open, save, save-copy, and modal alert/confirmation dialogs (sheet-attached when `Parent` is set).

```go [sys_dialog.go]
type FileFilter struct { Name string; Extensions, MIMETypes []string }
type OpenOptions struct {
	Parent *etch.Window; Title, DefaultPath, ButtonLabel, Message string; Filters []FileFilter
	Directory, Multiple, ShowHiddenFiles, CreateDirectories, TreatPackagesAsDirectories bool
}
type SaveOptions struct {
	Parent *etch.Window; Title, DefaultPath, ButtonLabel, Message, NameFieldLabel string; Filters []FileFilter
	ShowHiddenFiles, CreateDirectories, TreatPackagesAsDirectories bool
}
type SaveCopyOptions struct { Parent *etch.Window; Title string }
type ErrorOptions struct { Parent *etch.Window }
type MessageKind string // MessageNone, MessageInfo, MessageWarning, MessageError, MessageQuestion
type MessageOptions struct {
	Parent *etch.Window; Type MessageKind; Title, Message, Detail string
	Buttons []string; DefaultButton, CancelButton int; HasCancelButton bool
	DestructiveButtons []int; CheckboxLabel string; CheckboxChecked bool
}
type MessageResult struct { Button int; CheckboxChecked bool }
func Open(opts OpenOptions) ([]string, error); func Save(opts SaveOptions) (string, error)
func SaveCopy(path, name string, opts ...SaveCopyOptions) (string, error)
func Message(opts MessageOptions) (MessageResult, error); func Error(title, content string, opts ...ErrorOptions)
```

## `sys/input`

`ekesti.dev/etch/sys/input` · :badge[Frozen 1.x IME/A11y]{variant="info"} · [Input and Focus](../guides/core/input-focus-and-dnd.md)

Cross-platform keycodes, `ModPrimary`, cursors, frozen 1.x UTF-16 `TextInputClient` IME protocol, and 63-role WAI-ARIA accessibility taxonomy.

```go [sys_input.go]
const (ButtonPrimary = 0; ButtonSecondary = 1; ButtonMiddle = 2)
type Modifiers uint8 // ModShift, ModCtrl, ModAlt, ModSuper
const ModPrimary = ... // ModSuper on darwin, ModCtrl on windows/linux

type PointerKind uint8 // PointerMouse, PointerPen, PointerTouch
type ScrollPhase uint8 // ScrollPhaseNone, MayBegin, Began, Changed, Ended, Cancelled
type Cursor uint8 // CursorDefault, Pointer, Text, Move, Resize{EW,NS,NWSE,NESW,N,E,S,W,Column,Row},
                  // NotAllowed, Crosshair, Grab, Grabbing, VerticalText, Copy, Alias, ContextMenu,
                  // None, Progress, Wait, Help, Cell, ZoomIn, ZoomOut, AllScroll, NoDrop

type Key uint16 // KeyUnknown, Enter, Escape, Backspace, Tab, Space, Delete, Insert, Home, End,
                // PageUp, PageDown, Left, Right, Up, Down, F1..F12, Minus, Equal, Comma, Period,
                // Slash, Semicolon, Quote, BracketLeft, BracketRight, Backslash, Backquote,
                // ContextMenu, 0..9, A..Z, Back, Forward
func KeyForRune(r rune) Key; func KeyNamed(name string) (Key, bool); func (k Key) Name() (string, bool)

type KeyCode uint16 // Physical HID IDs: CodeUnknown, CodeKeyA..Z, CodeDigit0..9, CodeEnter/Escape/Backspace/Tab/Space,
                    // CodeF1..F24, CodeArrow{Left,Right,Up,Down}, CodeNumpad*, CodeControl/Shift/Alt/Super{Left,Right},
                    // CodeAudioVolume*, CodeIntl{Backslash,Ro,Yen}, CodeKanaMode, CodeConvert, CodeNonConvert, CodeLang1..4

type TextRange struct{ Start, End int }; func NormalizeTextRange(r TextRange) TextRange
type TextSelection struct{ Range TextRange; Reversed bool }; func (s TextSelection) Caret() int
type CompositionClause struct{ Start, End int; Selected bool }
type TextInputPurpose uint8 // TextPurposeNormal, Password, Email, URL, Number, Search, Multiline
type TextInputClient interface {
	TextForRange(TextRange) (string, TextRange); Selection() TextSelection
	MarkedRange() (TextRange, bool); ReplaceText(*TextRange, string)
	SetMarkedText(*TextRange, string, TextRange); UnmarkText()
	BoundsForRange(TextRange) (geom.RectF, TextRange, bool); IndexForPoint(x, y float64) (int, bool)
}
type TextInputState struct {
	Active bool; Purpose TextInputPurpose; Caret geom.RectF
	Text string; Start, End int; Client TextInputClient; NoInputMethod bool
}
func UTF16Len(s string) int; func RunesInUTF16(s string, units int) int; func UTF16ByteOffset(s string, offset int) int

type AccessRole uint8 // 63 roles: RoleGroup, Text, Button, Link, CheckBox, Radio, Switch, Slider, Progress,
                      // TextField, Image, List, Scroll, Dialog, Popup, Tooltip, PopUpButton, TabList, Tab,
                      // Splitter, Status, Table, Row, Cell, ColumnHeader, Tree, TreeItem, ListItem, MenuButton,
                      // Toolbar, RadioGroup, ToggleButton, ComboBox, Disclosure, Meter, Stepper, ColorWell,
                      // AlertDialog, Menu, MenuBar, MenuItem, MenuItemCheckBox, MenuItemRadio, Heading, Region,
                      // Log, Timer, Alert, Separator, RowHeader, Search, Article, Navigation, Grid, TreeGrid,
                      // Deletion, Insertion, TabPanel, Main, Banner, ContentInfo, Complementary, Form
// Tabular() bool; Ranged() bool; Live() (string, bool)
type AccessStates uint32 // AccessFocusable, Disabled, Checked, Mixed, Selected, Expanded, Multiline, Password,
                         // ReadOnly, Selectable, Offscreen, Multiselectable, Segment, Search, Invalid,
                         // SortAscending, SortDescending, Expandable, Vertical, Busy, SortOther, Horizontal
type AccessActions uint32   // ActionPress, Focus, Increment, Decrement, SetValue, ScrollIntoView, Expand, Collapse, ShowMenu
type AccessActionKind uint8 // AccessPress, Focus, Increment, Decrement, SetValue, ScrollIntoView, Expand, Collapse,
                            // SelectText, InsertText, ShowMenu
type AccessActionEvent struct{ Text string; From, To int }
type AccessPopup uint8        // PopupNone, Menu, ListBox, Tree, Grid, Dialog (+ String)
type AccessCurrent uint8      // CurrentNone, Item, Page, Step, Location, Date, Time (+ String)
type AccessAutoComplete uint8 // AutoCompleteNone, Inline, List, Both (+ String)
type AccessLineBox struct{ Line, Count int; Bounds geom.RectF }
type AccessTextRun struct {
	Family, Link string; Start, End, Weight, Heading int; Size float32
	Color, Background [4]uint8; Italic, Underline, Strikethrough bool
}
```

## `sys/locale`

`ekesti.dev/etch/sys/locale` · :badge[System]{variant="info"} :badge[Goroutine-Safe]{variant="tip"} · [i18n and Localization](../guides/platform-and-system/i18n-and-localization.md)

Active BCP 47 locale, preferred languages, RTL flag, regional weekday/hour-cycle settings, overrides, and change listeners.

```go [sys_locale.go]
type Region struct { Locale string; FirstWeekday time.Weekday; HourCycle int }
func Locale() string; func ChosenLocale() string; func IsRTL() bool
func Languages() []string; func PreferredLanguages() []string; func CurrentRegion() Region
func SetLanguages(tags ...string) error; func SetLocale(tag string) error
func OnLocaleChanged(fn func(locale string)) (off func()); func OnRegionChanged(fn func(Region)) (off func())
```

## `sys/menu`

`ekesti.dev/etch/sys/menu` · :badge[System]{variant="info"} :badge[Thread-Safe Mutation]{variant="tip"} · [Menus and Clipboard](../guides/platform-and-system/menus-dialogs-and-clipboard.md)

Declarative native OS app menus (macOS), window menus (Windows/Linux), and context menus with thread-safe live item mutators.

```go [sys_menu.go]
func AppMenuSupported() bool; func WindowMenuSupported() bool
func AppMenu() *Menu; func SetAppMenu(m *Menu); func WindowMenu(w *etch.Window) *Menu; func SetWindowMenu(w *etch.Window, m *Menu)

func NewMenu(items []*MenuItem) *Menu
// Items() []*MenuItem; ItemByID(string) *MenuItem; Append(...*MenuItem);
// Insert(int, *MenuItem); Remove(...string); Popup(*etch.Window); PopupAt(*etch.Window, x, y int)
func NewMenuIcon(data []byte, template bool) (*MenuIcon, error)
type MenuItemType string   // MenuItemNormal, MenuItemSeparator, MenuItemSubmenu, MenuItemCheckbox, MenuItemRadio
type BadgeAlignment string // BadgeAlignLeft, BadgeAlignCenter, BadgeAlignRight
type BadgeShape string     // BadgeShapeSquare, BadgeShapeRounded, BadgeShapePill
type MenuRole string       // RoleUndo, Redo, Cut, Copy, Paste, PasteAndMatchStyle, Delete, SelectAll,
                           // ToggleFullScreen, Minimize, Zoom, Close, OpenRecent, Quit, About, Hide, HideOthers,
                           // Unhide, Front, Services, StartSpeaking, StopSpeaking, Window, Help,
                           // AppMenu, FileMenu, EditMenu, ViewMenu, WindowMenu
type MenuItem struct {
	ID, Label string; Type MenuItemType; Role MenuRole; Accelerator string
	Disabled, Hidden, Checked, KeepOpen bool; ToolTip string; Icon *MenuIcon
	Subtitle, Badge string; BadgeAlign BadgeAlignment; BadgeShape BadgeShape
	BadgeColor, BadgeTextColor, Swatch string; Palette bool
	Submenu []*MenuItem; Click func(item *MenuItem, win *etch.Window)
}
func Separator() *MenuItem
// Thread-safe *MenuItem methods:
// GetLabel, SetLabel, GetSubtitle, SetSubtitle, GetBadge, SetBadge,
// SetBadgeAlign, SetBadgeShape, SetBadgeColor, SetBadgeTextColor,
// SetAccelerator, SetIcon, IsEnabled, SetEnabled, IsVisible, SetVisible, IsChecked, SetChecked
```

## `sys/paths`

`ekesti.dev/etch/sys/paths` · :badge[System]{variant="info"} :badge[Goroutine-Safe]{variant="tip"} · [Shell and Desktop](../guides/platform-and-system/shell-and-desktop.md)

Resolves and overrides OS-standard application and user directories.

```go [sys_paths.go]
type Name string // Home, AppData, UserData, Cache, Logs, Resources, Temp, Exe, Desktop, Documents, Downloads, Music, Pictures, Videos
func Get(name Name) (string, error)
func Set(name Name, path string)
```

## `sys/proxy`

`ekesti.dev/etch/sys/proxy` · :badge[System]{variant="info"} :badge[Goroutine-Safe]{variant="tip"} · [Shell and Desktop](../guides/platform-and-system/shell-and-desktop.md)

Zero-CGO HTTP, HTTPS, and SOCKS5 proxy resolver. Honors `NO_PROXY` / `no_proxy` and `HTTP_PROXY` / `HTTPS_PROXY` / `ALL_PROXY` environment variables first, then falls back to OS system proxy settings (macOS `CFNetworkCopySystemProxySettings`, Windows WinHTTP IE/WPAD/PAC and static per-scheme rules, Linux GNOME `gsettings` and KDE `kioslaverc`).

```go [sys_proxy.go]
func Resolve(ctx context.Context, target *url.URL) (*url.URL, error)
func FromRequest(req *http.Request) (*url.URL, error) // matches http.Transport.Proxy
func Transport() *http.Transport                      // http.DefaultTransport clone with Proxy: FromRequest
```

## `sys/shell`

`ekesti.dev/etch/sys/shell` · :badge[System]{variant="info"} · [Shell and Desktop](../guides/platform-and-system/shell-and-desktop.md)

OS desktop shell services: URL/file launch, Trash, icons, recent docs, login items, URL schemes, single-instance locks, tray, notifications, global shortcuts, power, network, and keychain (`Secrets`, max 2,560 bytes).

```go [sys_shell.go]
// Capability probes (all func() bool): TraySupported, NotificationsSupported, GlobalShortcutsSupported,
// LoginItemSupported, RecentDocumentsSupported, SecretsSupported, TrashSupported, PreviewItemSupported

func OpenExternal(url string) error; func OpenPath(path string) error; func ShowItemInFolder(path string) error
func TrashItem(path string) error; func TrashItemResult(path string) (string, error)
func PreviewItem(path string) error; func Beep()
func FileIcon(path string, size int) ([]byte, error); func TypeIcon(ext string, size int) ([]byte, error)
type InstalledApp struct{ Name, ID, Path string }
func InstalledApps() ([]InstalledApp, error); func DefaultApp(url string) (InstalledApp, error); func LaunchApp(InstalledApp) error
func AddRecentDocument(path string) error; func RecentDocuments() []string; func ClearRecentDocuments() error
func OpenAtLogin() bool; func SetOpenAtLogin(bool) error; func WasOpenedAtLogin() bool
func RegisterURLScheme(string) error; func UnregisterURLScheme(string) error; func IsURLSchemeRegistered(string) bool
func RequestSingleInstanceLock() (bool, error); func OnSecondInstance(func(args []string, workingDir string)) func()

type TrayOptions struct { ID string; Icon []byte; IconIsTemplate bool; Title string; MonospacedTitle bool; ToolTip string; Menu *menu.Menu }
func NewTray(opts TrayOptions) (*Tray, error)
// Destroy(); Anchor() *etch.TrayAnchor; Bounds() etch.Rectangle; Dark() bool;
// Menu() *menu.Menu; SetMenu(*menu.Menu); PopUpMenu(); SetIcon(png []byte, template bool) error;
// SetTitle(string); SetToolTip(string); OnClick(func()) func(); OnRightClick(func()) func(); OnAppearanceChange(func()) func()

var ErrNotificationsDenied error
type NotificationSender struct{ ID, Name string; Avatar []byte }
type NotificationOptions struct { ID, Title, Subtitle, Body string; Silent bool; Group string; Image []byte; Sender *NotificationSender }
func NewNotification(opts NotificationOptions) *Notification; func ClearNotifications()
// ID() string; Show() error; ShowContext(context.Context) error; Close(); OnClick(func()) func()

type GlobalShortcutOptions struct{ Description string; OnKeys func(keys string) }
var GlobalShortcut *GlobalShortcutModule // Register(acc, fn) error; RegisterWith(acc, opts, fn) error;
                                         // IsRegistered(acc) bool; Unregister(acc); UnregisterAll()
var Power *PowerModule // IsOnBattery() bool; IdleTime() time.Duration; KeepAwake(reason string, display bool) func();
                       // KeepRunning(reason string) func(); OnSuspend/OnResume/OnLockScreen/OnUnlockScreen(func()) func()
type NetworkStatus struct{ Online, Metered bool }
var Network *NetworkModule // Status() NetworkStatus; OnChanged(func(NetworkStatus)) func()
const MaxSecretSize = 2560; var ErrSecretNotFound error
var Secrets SecretsModule // Service(string) SecretsModule; Get(string) ([]byte, error); Set(string, []byte) error; Delete(string) error
```

## `sys/spelling`

`ekesti.dev/etch/sys/spelling` · :badge[macOS · No-Op Elsewhere]{variant="warning"} · [Shell and Desktop](../guides/platform-and-system/shell-and-desktop.md)

Native `NSSpellChecker` bindings on macOS; safe no-ops returning `Available() == false` on Windows and Linux.

```go [sys_spelling.go]
type Issue struct { From, To int; Grammar bool; Description string }
func Available() bool; func Check(text string, grammar bool) []Issue
func Guesses(text string, from, to int) []string; func Correction(text string, from, to int) string
func CorrectsAutomatically() bool; func LearnWord(string); func UnlearnWord(string); func HasLearnedWord(string) bool
func PredictsInline() bool; func Predict(text string, at int, cb func(string))
```

## `sys/theme`

`ekesti.dev/etch/sys/theme` · :badge[System]{variant="info"} :badge[Goroutine-Safe]{variant="tip"} · [Shell and Desktop](../guides/platform-and-system/shell-and-desktop.md)

Effective/OS appearance (`IsDark`/`SystemIsDark`), mode overrides, accent and accessibility `Prefs`, window button layout, and change observers.

```go [sys_theme.go]
type Mode string // System, Light, Dark
type Prefs struct { Accent color.NRGBA; ReduceMotion, ReduceTransparency, HighContrast bool; TextScale float64 }
type WindowButton string // WindowButtonClose, WindowButtonMinimize, WindowButtonMaximize
type ButtonLayout struct { Start, End []WindowButton } // Empty() bool; Has(WindowButton) bool
func IsDark() bool; func SystemIsDark() bool; func Source() Mode; func SetSource(Mode)
func Preferences() Prefs; func WindowButtons() ButtonLayout; func OnUpdated(func()) (off func())
```

## `sys/transfer`

`ekesti.dev/etch/sys/transfer` · :badge[Leaf]{variant="tip"} · [Menus and Clipboard](../guides/platform-and-system/menus-dialogs-and-clipboard.md)

Pure stdlib drag-and-drop and clipboard payload types (`Bytes`, panic-recovered `Lazy`, `Item`, `Data`, `DragOptions`, `Drop`, `Result`).

```go [sys_transfer.go]
var ErrFormat, ErrProviderPanic error
type Format string // Text, HTML, URIList, FileList, PNG, Markdown
func PreferredFormat(offered []Format, preferred ...Format) (Format, bool)
type Operation uint8 // None (0), Copy (1), Move (2); Allowed() Operation
func Negotiate(source, destination, suggested Operation) Operation

func Bytes(Format, []byte) Representation; func Lazy(Format, func() ([]byte, error)) Representation
func NewItem(...Representation) Item // Formats() []Format; Read(Format) ([]byte, error)
func New(...Item) Data; func TextData(string) Data; func URLData(string) (Data, error); func FileData(...string) (Data, error)
// Items() []Item; Formats() []Format; Preferred(...Format) (Format, bool);
// Read(Format) ([]byte, error); Files() ([]string, error); URLs() ([]string, error);
// Materialize([]Format) (Data, error); Snapshot() Data

type Offer struct { Formats []Format; Operations, Suggested Operation } // Preferred(...Format) (Format, bool)
type DragOptions struct { Operations Operation; Preview image.Image; Hotspot image.Point; Done func(Result) }
type DropOptions struct { Formats []Format; Operations Operation }
type Drop struct { Data Data; Operation Operation }
type Result struct { Operation Operation; Canceled, Escaped bool; Point image.Point; Err error }
```

## `sys/updater`

`ekesti.dev/etch/sys/updater` · :badge[System]{variant="info"} · [CLI Reference and Signed Releases](./cli.md#etch-keygen)

Ed25519 Envelope v2 auto-updater with persistent ETag caching, anti-rollback `Sequence` high-water marks, VCDIFF `.delta` downloads (with `.tar.zst` fallback and HTTP `Range` resume), and lazy macOS / atomic Windows and Linux swaps.

### Key Configuration Fields

#### `updater.Options`

::param-field
+++
name = "Feed / PublicKeys / Target"
type = "string"
+++
HTTPS update feed URL (or loopback HTTP for local testing), trusted Ed25519 public keys, and target triple. Injected automatically into `Default()` by `go tool etch build` when `etch.json` configures `"updates"`.
::

::param-field
+++
name = "DefaultChannel"
type = "string"
default = '"release"'
+++
`DefaultChannel` (`"release"`) or `PrereleaseChannel` (`"prerelease"`).
::

::param-field
+++
name = "CacheDir / InstallTarget / Source"
type = "string / Source"
+++
Persists ETags and `Sequence` state in `<CacheDir>/updates/state.json`. On Windows/Linux, `Availability()` requires `.app-files` next to the binary (`UnavailableNotInstalled` otherwise).
::

### Full API Surface

```go [sys_updater.go]
const (
	DefaultChannel    = "release"
	PrereleaseChannel = "prerelease"
)
var (
	ErrDisabled             error
	ErrManualUpdateRequired error
	ErrRollback             error
)

type Availability uint8 // String() string
const (
	Available Availability = iota
	UnavailableUnconfigured
	UnavailableDev
	UnavailableTranslocated
	UnavailableNotBundle
	UnavailableAppImage
	UnavailableNotInstalled
	UnavailableReadOnly
)

type ManifestQuery struct { Target, Channel, Current, Locale, ETag string }
type ManifestResult struct { Body io.ReadCloser; ETag string; NotModified bool }
type CheckOptions struct { Channel, Locale string }
type Source interface {
	Manifest(ctx context.Context, q ManifestQuery) (ManifestResult, error)
	Open(ctx context.Context, url string, offset int64) (body io.ReadCloser, partial bool, err error)
}
type Options struct {
	Feed, PublicKeys, Target, DefaultChannel string
	CurrentVersion, Identifier               string
	CacheDir, InstallTarget                  string
	HTTPClient                               *http.Client
	Source                                   Source
	IsDev                                    bool
}

func New(opts Options) *Client
func Default() *Client
// *Client: Availability() Availability; Enabled() bool; Target() string; CurrentVersion() string;
// Channel() string; DefaultChannel() string; SetChannel(string); SetSource(Source);
// Check(context.Context, CheckOptions) (*Update, error); HasPending() bool;
// ApplyPendingOnRelaunch([]string) bool; ApplyPendingOnQuit(); TakeLastInstallError() error; CleanLeftovers()

type Update struct {
	Version, Channel string; Sequence uint64; Notes string; Date time.Time
	RequiresManualUpdate bool; Sources []string
}
// NotesFor(locale string) string; Install(ctx context.Context, progress func(downloaded, total int64)) error
```

## `sys/watch`

`ekesti.dev/etch/sys/watch` · :badge[System]{variant="info"} :badge[Goroutine-Safe]{variant="tip"} · [Shell and Desktop](../guides/platform-and-system/shell-and-desktop.md)

Zero-CGO recursive OS filesystem watcher with zero idle wakeups: CoreServices FSEvents on macOS (single serial libdispatch queue), overlapped `ReadDirectoryChangesW` with `CancelIoEx` on Windows, and recursive `inotify` + `epoll` + `eventfd` on Linux.

```go [sys_watch.go]
var (
	ErrWatchLimit  error // OS watch or FD limit reached (e.g. ENOSPC / EMFILE)
	ErrUnsupported error // platform has no native backend
)

type Op uint32 // Has(Op) bool; String() string
const (
	OpCreate Op = 1 << iota
	OpWrite
	OpRemove
	OpRename
	OpChmod
	OpOverflow
)

type Event struct {
	Path     string // cleaned absolute path (or affected root/dir on Overflow)
	Op       Op
	IsDir    bool
	Overflow bool   // notifications dropped; rescan Path
}

type Option func(*config)
func WithLatency(d time.Duration) Option
func WithBufferSize(n int) Option
func WithIgnore(fn func(path string, isDir bool) bool) Option

func Open(ctx context.Context, roots []string, opts ...Option) (*Watcher, error)
// *Watcher methods: Events() <-chan Event; Err() error; Close() error
```

## `i18n`

`ekesti.dev/etch/i18n` · :badge[i18n]{variant="info"} · [i18n and Localization](../guides/platform-and-system/i18n-and-localization.md)

Pure-Go message catalog registration, BCP 47 locale matching, CLDR pluralization, number/date/relative-time formatting, and pseudo-localization.

```go [i18n.go]
type Dir uint8 // DirLTR, DirRTL (+ String)
type CatalogInfo struct { Name, Source string; Languages []string; Messages int }
func RegisterCatalog(name, source string, languages []string, messages int); func Catalogs() []CatalogInfo
func Locale() string; func Languages() []string; func Normalize(string) string; func Base(string) string
func Parent(string) string; func Autonym(string) string; func Direction(string) Dir; func IsRTL(string) bool
func Match(preferred, supported []string) string; func ResolveIndex(locale string, supported []string) int

func T(source string, comment ...string) string
type Text struct { /* unexported */ } // IsZero() bool; String() string; In(locale string) string
func Literal(string) Text; func Dynamic(func(locale string) string) Text
const (PseudoAccents = "en-XA"; PseudoBidi = "ar-XB")
func IsPseudo(string) bool; func Pseudo(locale, s string) string

type Plural uint8 // PluralOther, PluralZero, PluralOne, PluralTwo, PluralFew, PluralMany (+ String)
func ParsePlural(string) (Plural, bool); func PluralCategories(string) []Plural
func PluralCategory(string, float64) Plural; func PluralCategoryInt(string, int) Plural

type NumberOptions struct { MinFractionDigits, MaxFractionDigits int; HasMaxFractionDigits bool; UseGrouping *bool; Compact bool }
func FormatInt(locale string, n int64) string; func FormatNumber(locale string, v float64, opts NumberOptions) string
type DateStyle uint8 // StyleNone, StyleShort, StyleMedium, StyleLong, StyleFull
type DateOptions struct{ Date, Time DateStyle; Skeleton string; HourCycle int }
func FormatDate(locale string, t time.Time, opts DateOptions) string
type RelativeTimeUnit uint8  // RelativeSecond, Minute, Hour, Day, Week, Month, Year
type RelativeTimeStyle uint8 // RelativeLong, RelativeShort, RelativeNarrow
type RelativeTimeOptions struct{ Auto bool; Style RelativeTimeStyle }
func FormatRelativeTime(locale string, value float64, unit RelativeTimeUnit, opts RelativeTimeOptions) string
```

+++
title = "Native Platform Escape Hatches (native/*)"
nav_title = "Native Platform"
description = "Exhaustive API reference for ekesti.dev/etch/native/macos, native/windows, and native/linux — zero-build-tag OS escape hatches for vibrancy, Liquid Glass, Dock, JumpLists, ThumbBars, and Metal/D3D12/Vulkan GPU interop."
+++

# Native Platform Escape Hatches (`native/*`)

OS-scoped escape hatches :badge[native/*]{variant="warning"} :badge[CGO_ENABLED=0]{variant="accent"} for macOS, Windows, and Linux.

::callout
+++
type = "important"
title = "Universal compilation — zero //go:build tags required"
+++
All three `native/*` packages compile cleanly on **every** desktop target with zero build tags in application code. On non-target operating systems, every function degrades to a safe documented no-op or returns `0`, `false`, zero struct, or `etch.ErrUnsupported`.
::

For usage recipes and architectural context, see [Native Platform and Input Types Guide](/guides/platform-and-system/native-platform).

## Choosing `native/*` vs. Portable APIs

| Need | Use | Why |
| :--- | :--- | :--- |
| Cross-platform app badge count (`"3"` / `3`) | `etch.App.SetBadge` / `SetBadgeCount` ([App & Windows](/reference/core/app-and-windows)) | Portable across macOS Dock, Windows taskbar, and Linux launchers. |
| Cross-platform glass/blur material inside a `ui.Root` subtree | `ui.MaterialNativeGlass` / `ui.MaterialFrosted` ([Styling & Chrome](/reference/core/styling-and-chrome)) | Automatically falls back to GPU frosted blur when OS glass is unavailable. |
| macOS Dock bounce/menu/icon, `Accessory` menu-bar activation policy, macOS 26+ Liquid Glass tuning, `NSVisualEffectView` sub-materials, or Metal/`IOSurface` interop | [`native/macos`](#native-macos) | Direct AppKit & Metal interop; safe stubs on Windows/Linux. |
| Windows 11 DWM Mica/Acrylic/Tabbed backdrops, taskbar `JumpList`, thumbnail toolbar (`SetThumbBar`), or D3D12/DXGI shared textures | [`native/windows`](#native-windows) | Direct Win32/DWM/COM & D3D12 interop; safe stubs on macOS/Linux. |
| Linux shared Vulkan handles, DMA-BUF capability probe, and serialized `VkQueue` submission | [`native/linux`](#native-linux) | Direct Vulkan interop; safe stubs on macOS/Windows. |

| Package | Section | Import DAG Rule (`TestSemanticTierImportDAG`) | Key Symbols |
| :--- | :--- | :--- | :--- |
| `ekesti.dev/etch/native/macos` | [Native macOS](#native-macos) | May import `etch`, `gfx/*`, `sys/*` | `Dock`, `ActivationPolicy`, 17 `Vibrancy*`, `GlassOptions`, `GlassSupported`, `SetWindowGlass`, `SetWindowActiveAppearance`, `MetalDevice`, `CreateIOSurface*` |
| `ekesti.dev/etch/native/windows` | [Native Windows](#native-windows) | May import `etch`, `gfx/*`, `sys/*` | 4 `Vibrancy*`, `JumpList`, `JumpListTask`, `ThumbButton`, `SetThumbBar`, `D3D12Handles`, `SharedTexture`, `CreateSharedTexture*` |
| `ekesti.dev/etch/native/linux` | [Native Linux](#native-linux) | May import `gfx/*`, `sys/*` (**cannot** import root `etch`) | `VulkanContext`, `VulkanHandles`, `SupportsDMABuf`, `WithVulkanQueue` |

*(Note: L3 [`kit/*`](/reference/kit) packages are forbidden from importing `native/*`.)*

---

## Native macOS

`ekesti.dev/etch/native/macos` · :badge[macOS · Stubs Elsewhere]{variant="warning"} :badge[CGO_ENABLED=0]{variant="accent"}

AppKit Dock & activation-policy controls, 17 `NSVisualEffectView` / macOS 26+ Liquid Glass `Vibrancy` constants, window glass options, active-appearance override, and Metal / `IOSurfaceRef` zero-copy interop.

::callout
+++
type = "warning"
title = "Mac App Store restriction — private AppKit SPI"
+++
**`macos.SetWindowActiveAppearance` invokes AppKit's private SPI (`_setForceMainAppearance:`)**, which future macOS releases may remove and which is **rejected in Mac App Store submissions**. Use only in directly distributed apps.
::

### Full API Surface (`native/macos`)

```go [native_macos.go]
// Dock controller (SetMenu, Menu, Hide, Show are Pre-Run safe; Bounce, CancelBounce, SetIcon are NeedsApp-gated)
var Dock = &DockController{}
func (d *DockController) SetMenu(m *menu.Menu)      // nil removes; safe before App.Run
func (d *DockController) Menu() *menu.Menu
func (d *DockController) Bounce(critical bool) int  // critical=true repeats until activation
func (d *DockController) CancelBounce(id int)
func (d *DockController) SetIcon(png []byte) error  // nil restores bundle icon; preserved across policy changes
func (d *DockController) Hide()                     // shortcut for SetActivationPolicy(Accessory)
func (d *DockController) Show()                     // shortcut for SetActivationPolicy(Regular)

// Activation policy (Pre-Run safe)
type ActivationPolicy string
const (
	Regular    ActivationPolicy = "regular"    // standard Dock icon + menu bar
	Accessory  ActivationPolicy = "accessory"  // hides Dock icon; windows & tray still work
	Prohibited ActivationPolicy = "prohibited" // hides app entirely
)
func CurrentActivationPolicy() ActivationPolicy
func SetActivationPolicy(p ActivationPolicy)

// Private AppKit SPI — non-Mac-App-Store only (ignored on non-macOS or nil window)
func SetWindowActiveAppearance(w *etch.Window, active bool)

// Vibrancy & macOS 26+ Liquid Glass (17 constants)
type Vibrancy = etch.Vibrancy
type GlassOptions struct {
	Clear       bool   // NSGlassEffectViewStyleClear (VibrancyGlassClear) vs Regular (VibrancyGlass)
	Interactive bool   // NSGlassEffectView effectIsInteractive
	Tint        string // CSS color syntax (e.g. "#204060", "light-dark(...)"); "" clears tint
}
func GlassSupported() bool                                // Pre-Run safe; probes NSGlassEffectView class
func SetWindowGlass(w *etch.Window, opts GlassOptions) error // validates Tint before mutating vibrancy

// Zero-copy Metal & IOSurface interop (returns 0 / false / no-op on non-macOS)
func MetalDevice() uintptr                                // shared id<MTLDevice>
func MetalCommandQueue() uintptr                          // shared id<MTLCommandQueue>
func CreateIOSurfaceRGBA(width, height int) uintptr       // RGBA8 IOSurfaceRef
func CreateIOSurfaceBGRA(width, height int) uintptr       // BGRA8 IOSurfaceRef
func IOSurfaceInUse(surface uintptr) bool                 // check before reusing surface in producer ring
func ReleaseIOSurface(surface uintptr)                    // decrements CF retain count
```

### `macos.Vibrancy` Constants (17)

Pass to `etch.WindowOptions.Vibrancy`, `etch.FlyoutOptions.Vibrancy`, or `win.SetVibrancy(...)` on transparent windows (`Transparent: true`).

| Group | Constants | Notes |
| :--- | :--- | :--- |
| **Window Areas** (`NSVisualEffectView`, 8) | `VibrancyNone`, `VibrancyWindow`, `VibrancyContent`, `VibrancySidebar`, `VibrancyHeader`, `VibrancyTitlebar`, `VibrancyUnderWindow` (`"under-window"`), `VibrancyUnderPage` (`"under-page"`) | `VibrancyUnderWindow` and `VibrancyUnderPage` are macOS-specific beyond `etch.Vibrancy*`. |
| **Transient UI** (`NSVisualEffectView`, 7) | `VibrancyMenu`, `VibrancyPopover`, `VibrancyHUD`, `VibrancySheet`, `VibrancyTooltip` (`"tooltip"`), `VibrancySelection` (`"selection"`), `VibrancyFullScreenUI` (`"fullscreen-ui"`) | `VibrancyTooltip`, `VibrancySelection`, and `VibrancyFullScreenUI` are macOS-specific beyond `etch.Vibrancy*`. |
| **Liquid Glass** (`NSGlassEffectView`, macOS 26+, 2) | `VibrancyGlass`, `VibrancyGlassClear` | Frosted/edge-refracted glass under a lit rim (`VibrancyGlass` for bars/panels; `VibrancyGlassClear` over media). Probe with `macos.GlassSupported()`. |

### `macos.GlassOptions`

::param-field
+++
name = "Clear"
type = "bool"
lang = "go"
default = "false"
+++
Selects `NSGlassEffectViewStyleClear` (`VibrancyGlassClear`, minimal frost over media) instead of `NSGlassEffectViewStyleRegular` (`VibrancyGlass`).
::

::param-field
+++
name = "Interactive"
type = "bool"
lang = "go"
default = "false"
+++
Enables AppKit interactive Liquid Glass visual response (`effectIsInteractive`) where supported.
::

::param-field
+++
name = "Tint"
type = "string"
lang = "go"
default = '""'
+++
CSS color syntax (e.g. `"#204060"`, `"rgba(30, 30, 40, 0.15)"`, `"light-dark(...)"`); empty clears tint. Invalid syntax returns an error **without** mutating the window's vibrancy.
::

---

## Native Windows

`ekesti.dev/etch/native/windows` · :badge[Windows · Stubs Elsewhere]{variant="warning"} :badge[CGO_ENABLED=0]{variant="accent"}

Windows 11 DWM backdrop materials, taskbar `JumpList`, taskbar hover preview thumbnail toolbar (`SetThumbBar`), and zero-CGO Direct3D 12 / DXGI shared texture interop (GPU interop active on `windows && (amd64 || arm64)`).

### Full API Surface (`native/windows`)

```go [native_windows.go]
// Windows 11 22H2+ DWM system backdrops (4 constants)
type Vibrancy = etch.Vibrancy
const (
	VibrancyNone    Vibrancy = etch.VibrancyNone // "" (removes backdrop)
	VibrancyMica    Vibrancy = "mica"            // wallpaper-tinted Mica
	VibrancyAcrylic Vibrancy = "acrylic"         // translucent behind-window blur
	VibrancyTabbed  Vibrancy = "tabbed"          // tabbed-titlebar Mica variant
)

// Taskbar JumpList (Supported & SetTasks are NeedsApp-gated; Tasks is Pre-Run safe)
var JumpList = &JumpListController{}
func (j *JumpListController) Supported() bool
func (j *JumpListController) SetTasks(tasks []JumpListTask) error // rolls back Tasks() on OS error
func (j *JumpListController) Tasks() []JumpListTask

type JumpListTask struct {
	Title       string   // REQUIRED (non-empty)
	Description string
	Path        string
	Args        []string
	WorkingDir  string
	IconPath    string
	IconIndex   int
}

// Taskbar thumbnail toolbar (1..7 buttons; count fixed after first call)
type ThumbButton struct {
	Icon     []byte
	ToolTip  string
	Disabled bool
	Hidden   bool
	Click    func(b *ThumbButton, win *etch.Window) // main thread
}
func SetThumbBar(win *etch.Window, buttons []ThumbButton) error

// Zero-copy Direct3D 12 / DXGI shared texture interop (0 / false / zero struct off-Windows)
type D3D12Context struct {
	Device       uintptr // ID3D12Device*
	CommandQueue uintptr // ID3D12CommandQueue*
	Adapter      uintptr // IDXGIAdapter1*
	Factory      uintptr // IDXGIFactory4*
}
type SharedTexture struct {
	Resource     uintptr           // ID3D12Resource*
	SharedHandle uintptr           // NT HANDLE from ID3D12Device::CreateSharedHandle
	AuxHandle    uintptr           // stable non-zero UID for zero-churn SRV reuse
	Width        int               // pixels
	Height       int               // pixels
	Format       gpu.TextureFormat // gpu.TexFormatBGRA8Premul or gpu.TexFormatRGBA8Premul
}
func (t SharedTexture) Valid() bool
func (t SharedTexture) ExternalTextureDesc() gpu.ExternalTextureDesc
func D3D12Device() uintptr
func D3D12CommandQueue() uintptr
func D3D12Handles() (D3D12Context, bool)
func CreateSharedTextureBGRA(width, height int) SharedTexture
func CreateSharedTextureRGBA(width, height int) SharedTexture
func ReleaseSharedTexture(tex SharedTexture)
```

### `windows.JumpListTask` Fields

::param-field
+++
name = "Title"
type = "string"
lang = "go"
required = true
+++
Label displayed in the Windows taskbar JumpList Tasks category. Passing any task with an empty `Title` returns an error without mutating the JumpList.
::

::param-field
+++
name = "Description"
type = "string"
lang = "go"
default = '""'
+++
Tooltip text shown when hovering the JumpList task.
::

::param-field
+++
name = "Path"
type = "string"
lang = "go"
default = '""'
+++
Target executable path to launch (typically `paths.Get(paths.Exe)`).
::

::param-field
+++
name = "Args"
type = "[]string"
lang = "go"
default = "nil"
+++
Command-line arguments passed on launch (cloned defensively by `SetTasks` and `Tasks`).
::

::param-field
+++
name = "WorkingDir"
type = "string"
lang = "go"
default = '""'
+++
Working directory for the launched task process.
::

::param-field
+++
name = "IconPath / IconIndex"
type = "string / int"
lang = "go"
default = '"" / 0'
+++
Path to an `.exe`, `.dll`, or `.ico` file providing the task icon, and resource index within that file.
::

### `windows.ThumbButton` Fields & `SetThumbBar` Constraints

::callout
+++
type = "important"
title = "ITaskbarList3 hard constraints on SetThumbBar"
+++
- Requires **1 to 7 buttons** (0 or `> 7` returns an error).
- Returns `etch.ErrWindowClosed` if `win == nil || win.IsDestroyed()`.
- **Button count is permanently fixed after the first call** for that window (`ITaskbarList3` limitation). Subsequent calls must pass the exact same slice length to update labels, icons, `Disabled`, `Hidden`, or `Click` handlers in place.
::

::param-field
+++
name = "Icon"
type = "[]byte"
lang = "go"
default = "nil"
+++
PNG/icon image bytes. **Required on the first `SetThumbBar` call**; omitting (`nil`/empty) on subsequent update calls reuses the previous icon for that button slot.
::

::param-field
+++
name = "ToolTip"
type = "string"
lang = "go"
default = '""'
+++
Hover tooltip shown over the taskbar preview button.
::

::param-field
+++
name = "Disabled"
type = "bool"
lang = "go"
default = "false"
+++
Renders the thumbnail button inert when `true`.
::

::param-field
+++
name = "Hidden"
type = "bool"
lang = "go"
default = "false"
+++
Hides the button while preserving the fixed `ITaskbarList3` slot count.
::

::param-field
+++
name = "Click"
type = "func(b *ThumbButton, win *etch.Window)"
lang = "go"
default = "nil"
+++
Invoked on the **main thread** when the user clicks the taskbar preview button.
::

---

## Native Linux

`ekesti.dev/etch/native/linux` · :badge[Linux · Stubs Elsewhere]{variant="warning"} :badge[CGO_ENABLED=0]{variant="accent"}

Active on `linux && !android && (amd64 || arm64)`. Exposes Etch's shared Vulkan instance/device/queue handles, DMA-BUF capability probing, and host-synchronized queue locking.

### Full API Surface (`native/linux`)

```go [native_linux.go]
type VulkanContext struct {
	Instance       uintptr // VkInstance
	PhysicalDevice uintptr // VkPhysicalDevice
	Device         uintptr // VkDevice
	Queue          uintptr // graphics VkQueue
	QueueFamily    uint32  // graphics queue family index
}

func VulkanHandles() (VulkanContext, bool)  // (zero, false) off-Linux or when Vulkan unavailable
func SupportsDMABuf() bool                  // true iff VK_KHR_external_memory_fd + VK_EXT_external_memory_dma_buf enabled
func WithVulkanQueue(fn func()) error       // holds Etch's VkQueue mutex around fn; returns etch.ErrUnsupported off-Linux
```

::callout
+++
type = "warning"
title = "Vulkan queue host-synchronization requirement"
+++
Every external submission to `vk.Queue` returned by `linux.VulkanHandles()` **must** execute inside `linux.WithVulkanQueue(func() { ... })` so external work never races with Etch's internal Vulkan frame submissions.
::

---

## Invariants & Anti-Patterns

- **Never add `//go:build` tags just to import `native/*`:** All three packages are universal pure-Go stubs off-target; gate runtime behavior on `macos.GlassSupported()`, `windows.JumpList.Supported()`, `linux.SupportsDMABuf()`, or `ok` from `*Handles()` instead.
- **Check `c.Env().ShowsMaterial` before painting opaque backgrounds over vibrancy/Mica/Glass:** When a transparent window uses `macos.Vibrancy*` or `windows.Vibrancy*`, painting an opaque root `Node.Bg` hides the OS material; when `ShowsMaterial == false` (Linux, software, or Reduced Transparency), paint an opaque or frosted fallback.
- **Respect the 3-frame GPU retire ring before releasing native external textures:** Never call `macos.ReleaseIOSurface` or `windows.ReleaseSharedTexture` immediately after `DeleteTexture` — wait for `ExternalTextureDesc.OnRelease` (or check `macos.IOSurfaceInUse` for producer rings). See [External Textures & Backends](/reference/graphics/external-textures-and-backends).
- **On Linux DMA-BUF import, single-plane only and FD ownership transfers:** Etch accepts single-plane `RGBA8Premul` / `BGRA8Premul` DMA-BUF FDs (no `NV12`/`I420`), and importing transfers file-descriptor ownership to Etch.
- **Never ship `macos.SetWindowActiveAppearance` to the Mac App Store:** Private AppKit SPI (`_setForceMainAppearance:`) fails App Store review.
- **Never call `windows.SetThumbBar` with a different button count on updates:** Plan the full slot count (1–7) up front and toggle visibility with `ThumbButton.Hidden`.

## Verification Hooks (`etch ctl` & `ui/uitest`)

- **Inspecting live GPU surfaces & windows:** Run `go tool etch ctl windows` and `go tool etch ctl xray` to verify window geometry, active backend, and registered external textures. See [`etch ctl` Reference](/reference/tooling/ctl).
- **GPU validation env vars:** Enable `ETCH_D3D12_DEBUG=1` on Windows or `ETCH_VK_VALIDATION=1` on Linux when debugging `native/windows` D3D12 or `native/linux` Vulkan interop ([`etch` CLI Reference](/reference/tooling/cli)).
- **Headless CI parity:** Under `ui/uitest` (`BackendNoop` / `BackendSoftware`), `native/*` calls safely stub or degrade without failing `CGO_ENABLED=0 go test ./...`; test transparent/material fallback paths by verifying both `ShowsMaterial` states. See [`ui/uitest` Reference](/reference/tooling/uitest).

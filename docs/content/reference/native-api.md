+++
title = "Native Platform API Reference (native/*)"
nav_title = "Native Platform"
description = "Symbol reference for OS-scoped escape hatches in ekesti.dev/etch/native/{macos,windows,linux}. All packages compile on every OS with zero build tags."
+++

# Native Platform API Reference (`native/*`)

OS-scoped escape hatches :badge[native/*]{variant="warning"} :badge[CGO_ENABLED=0]{variant="accent"} for macOS, Windows, and Linux. Every package compiles on all desktop targets with zero build tags; unsupported APIs return safe no-ops or `ErrUnsupported`.

| Package | Key Symbols |
| :--- | :--- |
| [`native/macos`](#nativemacos) | `Dock`, `ActivationPolicy`, `Vibrancy*`, `GlassOptions`, `SetWindowGlass`, `GlassSupported`, `MetalDevice`, `CreateIOSurface*` |
| [`native/windows`](#nativewindows) | `VibrancyMica`, `VibrancyAcrylic`, `VibrancyTabbed`, `JumpList`, `SetThumbBar`, `D3D12Handles`, `CreateSharedTexture*` |
| [`native/linux`](#nativelinux) | `VulkanHandles`, `SupportsDMABuf`, `WithVulkanQueue` |

## `native/macos`

`ekesti.dev/etch/native/macos` · :badge[macOS · Stubs Elsewhere]{variant="warning"} · [Native Platform](../guides/platform-and-system/native-platform.md)

AppKit Dock/activation policy controls, macOS `Vibrancy` constants, and Metal/`IOSurfaceRef` interop (compiles as safe stubs on other OSes).

::callout
+++
type = "warning"
title = "Mac App Store restriction"
+++
**`SetWindowActiveAppearance` uses private AppKit SPI (`_setForceMainAppearance:`)** and is **not permitted** in Mac App Store submissions.
::

```go [native_macos.go]
var Dock = &DockController{} // Hide, Show, SetIcon(png) error, SetMenu(*menu.Menu), Menu() *menu.Menu, Bounce(critical) int, CancelBounce(id)
type ActivationPolicy string // Regular ("regular"), Accessory ("accessory"), Prohibited ("prohibited")
func CurrentActivationPolicy() ActivationPolicy; func SetActivationPolicy(ActivationPolicy)
func SetWindowActiveAppearance(w *etch.Window, active bool) // private AppKit SPI — non-App-Store
func MetalDevice() uintptr; func MetalCommandQueue() uintptr
func CreateIOSurfaceRGBA(w, h int) uintptr; func CreateIOSurfaceBGRA(w, h int) uintptr
func IOSurfaceInUse(surface uintptr) bool; func ReleaseIOSurface(surface uintptr)
type Vibrancy = etch.Vibrancy // VibrancyNone, Window, Content, Sidebar, Header, Titlebar, UnderWindow, UnderPage,
                              // Menu, Popover, HUD, Sheet, Tooltip, Selection, FullScreenUI, Glass, GlassClear
type GlassOptions struct { Clear, Interactive bool; Tint string }
func GlassSupported() bool
func SetWindowGlass(w *etch.Window, opts GlassOptions) error
```

## `native/windows`

`ekesti.dev/etch/native/windows` · :badge[Windows · Stubs Elsewhere]{variant="warning"} · [Native Platform](../guides/platform-and-system/native-platform.md)

Windows taskbar `JumpList`, thumbnail toolbar buttons (`SetThumbBar`), DWM Mica/Acrylic/Tabbed vibrancy constants, and zero-CGO Direct3D 12 / DXGI shared texture interop (safe stubs elsewhere).

```go [native_windows.go]
var JumpList = &JumpListController{} // Supported() bool, SetTasks([]JumpListTask) error, Tasks() []JumpListTask
type JumpListTask struct { Title, Description, Path string; Args []string; WorkingDir, IconPath string; IconIndex int }
type ThumbButton struct { Icon []byte; ToolTip string; Disabled, Hidden bool; Click func(*ThumbButton, *etch.Window) }
func SetThumbBar(win *etch.Window, buttons []ThumbButton) error
type Vibrancy = etch.Vibrancy // VibrancyNone, VibrancyMica ("mica"), VibrancyAcrylic ("acrylic"), VibrancyTabbed ("tabbed")

type D3D12Context struct { Device, CommandQueue, Adapter, Factory uintptr }
type SharedTexture struct {
	Resource, SharedHandle, AuxHandle uintptr
	Width, Height                     int
	Format                            gpu.TextureFormat
} // Valid() bool; ExternalTextureDesc() gpu.ExternalTextureDesc
func D3D12Device() uintptr; func D3D12CommandQueue() uintptr
func D3D12Handles() (D3D12Context, bool)
func CreateSharedTextureBGRA(width, height int) SharedTexture
func CreateSharedTextureRGBA(width, height int) SharedTexture
func ReleaseSharedTexture(tex SharedTexture)
```

## `native/linux`

`ekesti.dev/etch/native/linux` · :badge[Linux · Stubs Elsewhere]{variant="warning"} · [Native Platform](../guides/platform-and-system/native-platform.md)

Active Vulkan instance/device/queue handles, DMA-BUF capability probe, and serialized queue execution helper (safe stubs elsewhere).

```go [native_linux.go]
type VulkanContext struct { Instance, PhysicalDevice, Device, Queue uintptr; QueueFamily uint32 }
func VulkanHandles() (VulkanContext, bool)
func SupportsDMABuf() bool
func WithVulkanQueue(fn func()) error
```

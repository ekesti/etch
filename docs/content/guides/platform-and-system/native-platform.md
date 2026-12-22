+++
title = "Native Platform Escape Hatches and Input Types"
nav_title = "Native and Input Types"
description = "Platform-scoped escape hatches (native/macos, native/windows, native/linux) that compile on every OS, plus low-level sys/input keycodes, IME, and accessibility vocabulary."
+++

# Native Platform Escape Hatches and Input Types

Use `native/*` :badge[native/*]{variant="warning"} :badge[CGO_ENABLED=0]{variant="accent"} (`native/macos`, `native/windows`, `native/linux`) when cross-platform APIs do not cover OS-specific chrome or GPU interop, and `sys/input` for low-level keycodes, IME, and accessibility vocabulary.

::callout
+++
type = "important"
title = "Zero build tags required"
+++
All three `native/*` packages compile cleanly on macOS, Windows, and Linux without build tags in app code. On non-target OSes, functions act as documented no-ops or return `0`, `false`, or `ErrUnsupported`.
::

```lineform
@title "Portable sys/* vs. OS-Scoped native/* (No //go:build Tags Needed)"

@style os_hatch {
  fill=dots
}
@style native_rt {
  fill=solid
}

col gap=2.2 align=center {
  app: box "Your App" accent detail="Imports sys/* and native/* directly without //go:build tags"
  row gap=2.8 align=stretch {
    col gap=1.8 align=stretch {
      sys_zone: group "sys/* · Portable" badge="ALL OS" {
        col gap=1 align=stretch {
          sys_ui: box "menu · dialog · clipboard"
          sys_os: box "shell · theme · locale · input"
        }
      }
      b_all: box "All Desktop OSes" use=native_rt detail="Full portable implementation across macOS, Windows, and Linux"
    }
    col gap=1.8 align=stretch {
      nat_zone: group "native/* · OS-Scoped" badge="NO-OP OFF-TARGET" {
        row gap=1.4 align=stretch {
          mac: box "macos" use=os_hatch detail="Vibrancy, Liquid Glass, Dock, Metal/IOSurface"
          win: box "windows" use=os_hatch detail="Mica, Acrylic, JumpLists, D3D12/DXGI"
          lin: box "linux" use=os_hatch detail="Vulkan/DMA-BUF interop"
        }
      }
      row gap=1.4 align=stretch {
        b_mac: box "AppKit / Metal" use=native_rt
        b_win: box "DWM / Win32" use=native_rt
        b_lin: box "VkQueue / FD" use=native_rt
      }
    }
  }
}

app -> [sys_zone.sys_ui, sys_zone.sys_os] style=signal
app --> nat_zone
[sys_zone.sys_ui, sys_zone.sys_os] -> b_all
nat_zone.mac -> b_mac style=signal
nat_zone.win -> b_win style=signal
nat_zone.lin -> b_lin style=signal
```

## 1. macOS (`native/macos`)

### Vibrancy and Liquid Glass

`macos.Vibrancy` aliases `etch.Vibrancy`. Pass constants to `etch.WindowOptions.Vibrancy`, `etch.FlyoutOptions.Vibrancy`, or `win.SetVibrancy(...)` on transparent windows (with optional `VibrancyTint` / `win.SetVibrancyTint(...)`).

| Category | Constants | Notes |
| :--- | :--- | :--- |
| **Window Areas** (`NSVisualEffectView`) | `VibrancyNone`, `VibrancyWindow`, `VibrancyContent`, `VibrancySidebar`, `VibrancyHeader`, `VibrancyTitlebar`, `VibrancyUnderWindow`, `VibrancyUnderPage` | Translucent AppKit materials behind window regions. `VibrancyUnderWindow` and `VibrancyUnderPage` are macOS-specific. |
| **Transient UI** (`NSVisualEffectView`) | `VibrancyMenu`, `VibrancyPopover`, `VibrancyHUD`, `VibrancySheet`, `VibrancyTooltip`, `VibrancySelection`, `VibrancyFullScreenUI` | Floating panels, menus, tooltips, and fullscreen HUDs. |
| **Liquid Glass** (`NSGlassEffectView`, macOS 26+) | `VibrancyGlass`, `VibrancyGlassClear` | Frosted/edge-refracted glass with lit rim (`VibrancyGlass` for bars/panels; `VibrancyGlassClear` over media). Configure clarity, tint, and interactivity via `macos.SetWindowGlass(win, macos.GlassOptions{Clear, Interactive, Tint})` or `etch.WindowOptions.VibrancyInteractive` / `win.SetVibrancyInteractive(bool)`. Probe runtime availability with `macos.GlassSupported()`. |

```go [macos_vibrancy.go]
win, err := etch.NewWindow(etch.WindowOptions{
	Title:               "Inspector",
	Transparent:         true,
	Vibrancy:            macos.VibrancyGlass,
	VibrancyInteractive: true,
	VibrancyTint:        "rgba(30, 30, 40, 0.15)",
})

if macos.GlassSupported() {
	_ = macos.SetWindowGlass(win, macos.GlassOptions{
		Clear:       true,
		Interactive: true,
		Tint:        "#204060",
	})
}
```

### Dock Control and Activation Policy

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `macos.Dock.SetMenu` | `SetMenu(m *menu.Menu)` | Sets Dock right-click menu (safe before `etch.App.Run`). |
| `macos.Dock.Menu` | `Menu() *menu.Menu` | Returns the current Dock menu. |
| `macos.Dock.Bounce` | `Bounce(critical bool) int` | Bounces Dock icon; `critical=true` repeats until activation. |
| `macos.Dock.CancelBounce` | `CancelBounce(id int)` | Stops an active bounce request. |
| `macos.Dock.SetIcon` | `SetIcon(png []byte) error` | Replaces Dock icon with PNG bytes (`nil` restores bundle icon). |
| `macos.Dock.Hide` / `Show` | `Hide()`, `Show()` | Shortcuts for `SetActivationPolicy(Accessory)` / `Regular`. |
| `macos.SetActivationPolicy` | `SetActivationPolicy(p ActivationPolicy)` | Switches between `Regular`, `Accessory` (menu-bar app), and `Prohibited`. |
| `macos.CurrentActivationPolicy` | `CurrentActivationPolicy() ActivationPolicy` | Returns active policy. |

```go [macos_dock.go]
func configureMacOSDock(customPNG []byte) {
	dockMenu := menu.NewMenu([]*menu.MenuItem{
		{Label: "New Window", Click: func(*menu.MenuItem, *etch.Window) { openNewWindow() }},
	})
	macos.Dock.SetMenu(dockMenu)

	bounceID := macos.Dock.Bounce(false)
	macos.Dock.CancelBounce(bounceID)
	_ = macos.Dock.SetIcon(customPNG)

	macos.SetActivationPolicy(macos.Accessory) // tray-only
	macos.SetActivationPolicy(macos.Regular)   // restore Dock icon
}
```

::callout
+++
type = "tip"
title = "Cross-platform badges"
+++
App icon badges live on [`etch.App`](../core/app-and-windows.md): `etch.App.SetBadge("3")`, `etch.App.Badge()`, and `etch.App.SetBadgeCount(3)` (`0` or `""` clears).
::

### Active Window Appearance Override

```go [macos_appearance.go]
macos.SetWindowActiveAppearance(panelWin, true)
```

::callout
+++
type = "caution"
title = "Private AppKit SPI — no Mac App Store"
+++
`macos.SetWindowActiveAppearance` calls AppKit's private SPI (`_setForceMainAppearance:`). Future macOS releases may remove it, and **Mac App Store submissions reject private SPIs**. Use only in directly distributed apps. Ignored on non-macOS.
::

### Zero-Copy Metal and IOSurface Interop

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `macos.MetalDevice` | `MetalDevice() uintptr` | Shared `id<MTLDevice>` (`0` if unavailable). |
| `macos.MetalCommandQueue` | `MetalCommandQueue() uintptr` | Shared `id<MTLCommandQueue>`. |
| `macos.CreateIOSurfaceBGRA` | `CreateIOSurfaceBGRA(width, height int) uintptr` | Allocates shared BGRA8 `IOSurfaceRef`. |
| `macos.CreateIOSurfaceRGBA` | `CreateIOSurfaceRGBA(width, height int) uintptr` | Allocates shared RGBA8 `IOSurfaceRef`. |
| `macos.IOSurfaceInUse` | `IOSurfaceInUse(surface uintptr) bool` | Reports whether GPU still reads `surface` before ring reuse. |
| `macos.ReleaseIOSurface` | `ReleaseIOSurface(surface uintptr)` | Releases an allocated `IOSurfaceRef`. |

```go [macos_metal.go]
surf := macos.CreateIOSurfaceBGRA(1920, 1080)
defer macos.ReleaseIOSurface(surf)

if !macos.IOSurfaceInUse(surf) {
	// Write next frame, then import surf via gfx/gpu.ExternalTextureDesc.Handle
}
```

## 2. Windows (`native/windows`)

### Windows 11 DWM Backdrops

`windows.Vibrancy` aliases `etch.Vibrancy` for Windows 11 (22H2+) transparent windows:

| Constant | Value | Effect |
| :--- | :--- | :--- |
| `windows.VibrancyNone` | `""` | Removes system backdrop material. |
| `windows.VibrancyMica` | `"mica"` | Tints surface with desktop wallpaper. |
| `windows.VibrancyAcrylic` | `"acrylic"` | Translucent blur of content behind window. |
| `windows.VibrancyTabbed` | `"tabbed"` | Tabbed-titlebar variant of Mica. |

```go [windows_backdrop.go]
win, err := etch.NewWindow(etch.WindowOptions{
	Title:       "Notes",
	Transparent: true,
	Vibrancy:    windows.VibrancyMica,
})
win.SetVibrancy(windows.VibrancyTabbed)
```

### Taskbar JumpList

`windows.JumpList` exposes `Supported() bool`, `SetTasks([]JumpListTask) error`, and `Tasks() []JumpListTask`. Failed OS updates roll back `Tasks()`.

::param-field{name="Title" type="string" required="true"}
Task label shown in the JumpList (**must be non-empty**).
::
::param-field{name="Description" type="string" default=""}
Tooltip description.
::
::param-field{name="Path" type="string" default=""}
Executable path to launch.
::
::param-field{name="Args" type="[]string" default="nil"}
Command-line arguments passed on launch.
::
::param-field{name="WorkingDir" type="string" default=""}
Working directory for the launched process.
::
::param-field{name="IconPath" type="string" default=""}
Executable or `.ico` path providing the task icon.
::
::param-field{name="IconIndex" type="int" default="0"}
Icon resource index within `IconPath`.
::

```go [windows_jumplist.go]
if windows.JumpList.Supported() {
	exe, _ := paths.Get(paths.Exe)
	if err := windows.JumpList.SetTasks([]windows.JumpListTask{
		{Title: "New Note", Description: "Create a blank note", Path: exe, Args: []string{"--new-note"}, IconPath: exe},
	}); err != nil {
		log.Printf("jumplist error: %v", err)
	}
}
```

### Taskbar Thumbnail Toolbar

`windows.SetThumbBar(win *etch.Window, buttons []ThumbButton) error` installs interactive controls in the window's Taskbar hover preview.

::param-field{name="Icon" type="[]byte" default="nil"}
PNG/icon bytes (required on first call; omitting on updates reuses prior icon).
::
::param-field{name="ToolTip" type="string" default=""}
Hover tooltip label.
::
::param-field{name="Disabled" type="bool" default="false"}
Renders button inert when `true`.
::
::param-field{name="Hidden" type="bool" default="false"}
Hides button slot while preserving toolbar count.
::
::param-field{name="Click" type="func(b *ThumbButton, win *etch.Window)" default="nil"}
Main-thread click handler.
::

```go [windows_thumbbar.go]
err := windows.SetThumbBar(win, []windows.ThumbButton{
	{Icon: prevPNG, ToolTip: "Previous", Click: func(*windows.ThumbButton, *etch.Window) { player.Prev() }},
	{Icon: pausePNG, ToolTip: "Pause", Click: func(*windows.ThumbButton, *etch.Window) { player.Toggle() }},
	{Icon: nextPNG, ToolTip: "Next", Disabled: !player.HasNext(), Click: func(*windows.ThumbButton, *etch.Window) { player.Next() }},
})
```

::callout
+++
type = "important"
title = "ThumbBar constraints"
+++
- Requires **1 to 7 buttons**; returns `etch.ErrWindowClosed` if `win` is nil or destroyed.
- **Button count is fixed after the first call** (`ITaskbarList3` limit); later calls with the same slice length update items in place.
::

### Zero-Copy Direct3D 12 and DXGI Shared Texture Interop

Active on `windows && (amd64 || arm64)`; returns zero values / `false` elsewhere.

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `windows.D3D12Device` | `D3D12Device() uintptr` | Shared `ID3D12Device*` (`0` if unavailable). |
| `windows.D3D12CommandQueue` | `D3D12CommandQueue() uintptr` | Shared direct `ID3D12CommandQueue*`. |
| `windows.D3D12Handles` | `D3D12Handles() (D3D12Context, bool)` | Returns `Device`, `CommandQueue`, `Adapter` (`IDXGIAdapter1*`), and `Factory` (`IDXGIFactory4*`). |
| `windows.CreateSharedTextureBGRA` | `CreateSharedTextureBGRA(width, height int) SharedTexture` | Allocates a shared BGRA8 D3D12 Texture2D + NT DXGI shared `HANDLE` and stable `AuxHandle`. |
| `windows.CreateSharedTextureRGBA` | `CreateSharedTextureRGBA(width, height int) SharedTexture` | Allocates a shared RGBA8 D3D12 Texture2D + NT DXGI shared `HANDLE` and stable `AuxHandle`. |
| `windows.ReleaseSharedTexture` | `ReleaseSharedTexture(tex SharedTexture)` | Closes `SharedHandle` and releases the `ID3D12Resource` COM reference. |

```go [windows_d3d12.go]
if d3d, ok := windows.D3D12Handles(); ok {
	_ = d3d.Device // ID3D12Device*
	tex := windows.CreateSharedTextureBGRA(1920, 1080)
	defer windows.ReleaseSharedTexture(tex)
	if tex.Valid() {
		// Import via ui.Resources.RegisterTexture(tex.ExternalTextureDesc())
	}
}
```

## 3. Linux (`native/linux`)

Active on `linux && !android && (amd64 || arm64)`; returns `false` / `ErrUnsupported` elsewhere.

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `linux.VulkanHandles` | `VulkanHandles() (VulkanContext, bool)` | Returns shared `Instance`, `PhysicalDevice`, `Device`, `Queue` (`uintptr`), and `QueueFamily` (`uint32`). |
| `linux.SupportsDMABuf` | `SupportsDMABuf() bool` | Reports whether `VK_KHR_external_memory_fd` and `VK_EXT_external_memory_dma_buf` are enabled. |
| `linux.WithVulkanQueue` | `WithVulkanQueue(fn func()) error` | Runs `fn` while holding Etch's Vulkan queue mutex. |

```go [linux_vulkan.go]
if vk, ok := linux.VulkanHandles(); ok {
	if linux.SupportsDMABuf() {
		// Import DMA-BUF FDs via gfx/gpu.ExternalTextureDesc.
	}
	_ = linux.WithVulkanQueue(func() {
		submitExternalCommandBuffer(vk.Queue)
	})
}
```

::callout
+++
type = "warning"
title = "Synchronize shared VkQueue submissions"
+++
Always wrap external `vk.Queue` submissions inside `linux.WithVulkanQueue(...)` to satisfy Vulkan's host-synchronization requirement.
::

## 4. Input and Accessibility Vocabulary (`sys/input`)

Pure types shared by `etch`, `ui`, [`kit/*`](../kit/index.md), and OS backends.

### Layout-Aware `Key` vs. Physical `KeyCode`

| Type | Representation | When to Use |
| :--- | :--- | :--- |
| `input.Key` (`uint16`) | Layout-aware (`KeyA`–`KeyZ`, `Key0`–`Key9`, `KeyEnter`, `KeyEscape`, `KeyLeft`–`Down`, `KeyF1`–`KeyF12`, punctuation, `KeyContextMenu`, `KeyBack`, `KeyForward`). | Shortcuts, navigation, editing—follows QWERTY/AZERTY/Dvorak layouts. |
| `input.KeyCode` (`uint16`) | Physical USB HID usage ID (`0x07`, W3C `KeyboardEvent.code`: `CodeKeyA`, `CodeDigit1`, `CodeNumpad0`–`9`, `CodeControlLeft`/`Right`, `CodeIntlRo`, `CodeKanaMode`). | Position-based controls (WASD), left/right modifiers, or Numpad vs. top row. |

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `input.KeyForRune` | `KeyForRune(r rune) Key` | Maps ASCII chars to unshifted `Key` (else `KeyUnknown`). |
| `Key.Name` | `(k Key) Name() (string, bool)` | Canonical lowercase name (e.g. `"a"`, `"enter"`, `"f12"`). |
| `input.KeyNamed` | `KeyNamed(name string) (Key, bool)` | Case-insensitive parser with aliases (`"return"`, `"esc"`, `"del"`, `"page_up"`, etc.). |

### Modifiers and `ModPrimary`

`input.Modifiers` is a bitmask of `ModShift`, `ModCtrl`, `ModAlt`, and `ModSuper`. Use `input.ModPrimary` for portable shortcuts:

:::tabs{group="os" label="Platform"}
::tab{label="macOS / iOS" value="macos"}
`const ModPrimary = ModSuper` — Command :kbd[⌘].
::
::tab{label="Windows" value="windows"}
`const ModPrimary = ModCtrl` — :kbd[Ctrl].
::
::tab{label="Linux / Other" value="linux"}
`const ModPrimary = ModCtrl` — :kbd[Ctrl].
::
:::

```go [shortcuts.go]
if ev.Key == input.KeyS && ev.Mods == input.ModPrimary {
	saveDocument()
}
if ev.Key == input.KeyZ && ev.Mods == (input.ModPrimary|input.ModShift) {
	redo()
}
```

### Pointer, Scroll and Cursor Constants

- **Buttons**: `ButtonPrimary` (`0`), `ButtonSecondary` (`1`), `ButtonMiddle` (`2`).
- **Devices (`PointerKind`)**: `PointerMouse`, `PointerPen`, `PointerTouch`.
- **Scroll phases (`ScrollPhase`)**: `ScrollPhaseNone`, `ScrollPhaseMayBegin`, `ScrollPhaseBegan`, `ScrollPhaseChanged`, `ScrollPhaseEnded`, `ScrollPhaseCancelled`.
- **Cursors (`Cursor`)**: 31 standard shapes (`CursorDefault`, `CursorPointer`, `CursorText`, `CursorMove`, `CursorResizeEW`/`NS`/`NWSE`/`NESW`/`N`/`E`/`S`/`W`/`Column`/`Row`, `CursorNotAllowed`, `CursorCrosshair`, `CursorGrab`, `CursorGrabbing`, `CursorVerticalText`, `CursorCopy`, `CursorAlias`, `CursorContextMenu`, `CursorNone`, `CursorProgress`, `CursorWait`, `CursorHelp`, `CursorCell`, `CursorZoomIn`, `CursorZoomOut`, `CursorAllScroll`, `CursorNoDrop`).

### IME and Text Input Protocol

Supporting types: `TextInputPurpose` (`TextPurposeNormal`, `Password`, `Email`, `URL`, `Number`, `Search`, `Multiline`), `TextInputState` (`Active`, `Purpose`, `Caret`, `Text`, `Start`, `End`, `Client`, `NoInputMethod`), `CompositionClause` (`Start`, `End` rune offsets, `Selected`), and UTF-16 helpers (`UTF16Len`, `RunesInUTF16`, `UTF16ByteOffset`, `NormalizeTextRange`).

#### `input.TextInputClient` :badge[Frozen 1.x]{variant="accent"}

Synchronous main-thread callbacks using **UTF-16 code-unit offsets** (`TextRange{Start, End}`, `TextSelection{Range, Reversed}` with `Caret() int`):

::param-field{name="TextForRange" type="func(TextRange) (string, TextRange)"}
Returns text for the requested UTF-16 range plus the clamped actual range.
::
::param-field{name="Selection" type="func() TextSelection"}
Returns current selection range and direction (`Caret() int`).
::
::param-field{name="MarkedRange" type="func() (TextRange, bool)"}
Returns active IME composition range and whether composition is active.
::
::param-field{name="ReplaceText" type="func(*TextRange, string)"}
Replaces the range with committed text (`nil` replaces marked text, else selection).
::
::param-field{name="SetMarkedText" type="func(*TextRange, string, TextRange)"}
Updates in-progress IME composition text and its inner selection range.
::
::param-field{name="UnmarkText" type="func()"}
Commits and clears any active marked range.
::
::param-field{name="BoundsForRange" type="func(TextRange) (geom.RectF, TextRange, bool)"}
Returns window-space bounds for positioning IME candidate windows.
::
::param-field{name="IndexForPoint" type="func(x, y float64) (int, bool)"}
Maps a window-space point to the nearest UTF-16 character offset.
::

### Accessibility Vocabulary

Mapped to macOS NSAccessibility, Windows UI Automation, and Linux AT-SPI:

| Type | Key Members / Helpers | Behavior |
| :--- | :--- | :--- |
| `AccessRole` | 55+ roles (`RoleButton`, `RoleCheckBox`, `RoleDialog`, `RoleMenu*`, `RoleTab*`, `RoleTable*`, `RoleTree*`, `RoleHeading`, landmarks, live regions). | Helpers: `r.Tabular()`, `r.Ranged()`, `r.Live() (string, bool)`. |
| `AccessStates` | 22-bit mask (`AccessFocusable`, `Disabled`, `Checked`, `Mixed`, `Selected`, `Expanded`, `Expandable`, `Multiline`, `Password`, `ReadOnly`, `Invalid`, `Sort*`, `Busy`, etc.). | Element state flags. |
| `AccessPopup` | `PopupNone`, `Menu`, `ListBox`, `Tree`, `Grid`, `Dialog`. | `String()` matches `aria-haspopup`. |
| `AccessCurrent` | `CurrentNone`, `Item`, `Page`, `Step`, `Location`, `Date`, `Time`. | `String()` matches `aria-current`. |
| `AccessAutoComplete` | `AutoCompleteNone`, `Inline`, `List`, `Both`. | `String()` matches `aria-autocomplete`. |
| `AccessActions` / `AccessActionKind` | Advertised mask (`ActionPress`, `Focus`, `Increment`, `Decrement`, `SetValue`, `ScrollIntoView`, `Expand`, `Collapse`, `ShowMenu`) and dispatched kinds (+ `AccessSelectText`, `InsertText`). | Event payload: `AccessActionEvent{Text, From, To}`. |
| `AccessLineBox` / `AccessTextRun` | `{Line, Count, Bounds}` and `{Family, Link, Start, End, Weight, Heading, Size, Color, Background, Italic, Underline, Strikethrough}`. | Rich text geometry and run attributes for screen readers. |

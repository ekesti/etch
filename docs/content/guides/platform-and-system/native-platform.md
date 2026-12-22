+++
title = "Native Platform and Input Types"
nav_title = "Native and Input Types"
description = "Zero-build-tag OS escape hatches (native/macos, native/windows, native/linux) for vibrancy, Liquid Glass, Dock, JumpLists, ThumbBars, and GPU interop, plus sys/input layout vs. physical keys and UTF-16 IME mental models."
+++

# Native Platform and Input Types

When portable `sys/*` APIs do not cover an OS-specific chrome feature or zero-copy GPU handle, reach for `native/*` :badge[native/*]{variant="warning"} :badge[CGO_ENABLED=0]{variant="accent"} (`native/macos`, `native/windows`, `native/linux`). For low-level keyboard, cursor, IME, and screen-reader types shared across `etch`, `ui`, and `kit/*`, import `sys/input`.

For exhaustive symbol signatures, all 17 macOS `Vibrancy*` constants, `JumpListTask` / `ThumbButton` / `GlassOptions` fields, all 78 `Key` / 133 `KeyCode` / 31 `Cursor` / 63 `AccessRole` constants, and the frozen 1.x `TextInputClient` contract, see the [Native Platform Reference](/reference/platform/native) and [Input & Accessibility Reference](/reference/platform/input-and-a11y).

::callout
+++
type = "important"
title = "Zero //go:build tags required"
+++
All three `native/*` packages compile cleanly on macOS, Windows, and Linux without build tags in your app code. Off-target calls degrade to documented no-ops or return `0`, `false`, zero structs, or `etch.ErrUnsupported`. Note the import DAG: `native/macos` and `native/windows` may import root `etch`, whereas `native/linux` only imports `gfx/*` and `sys/*` (and `kit/*` cannot import `native/*`).
::

```lineform
@title "Portable sys/* vs OS-Scoped native/* (Zero Build Tags)"

col gap=1.8 align=center {
  app: box "Your App" accent sub="Zero //go:build tags" detail="Imports sys/* and native/* directly on every OS"
  row gap=1.6 align=stretch {
    sys_zone: group "sys/* · Portable" badge="ALL OS" {
      col gap=1.6 align=stretch {
        sys_ui: box "sys/*\n13 Packages" sub="menu · dialog · shell"
        b_all: box "All Desktop OSes" fill=solid sub="Full portable runtime"
      }
    }
    nat_zone: group "native/* · OS-Scoped" badge="NO-OP OFF-TARGET" {
      col gap=1.6 align=center {
        row gap=1.0 align=stretch {
          mac: box "macos" sub="Glass · Dock\nMetal" fill=dots detail="Imports etch, gfx/*, sys/*"
          win: box "windows" sub="Mica · Jump\nD3D12" fill=dots detail="Imports etch, gfx/*, sys/*"
          lin: box "linux" sub="Vulkan · DMA\n(no etch)" fill=dots detail="Imports gfx/*, sys/* only — cannot import root etch"
        }
        stubs: box "Target OS Active\nSafe Stubs Elsewhere" fill=solid sub="AppKit · Win32/D3D12 · Vulkan"
      }
    }
  }
}

app#s -> sys_zone.sys_ui#n style=signal
sys_zone.sys_ui#s -> sys_zone.b_all#n style=signal
app#s --> [nat_zone.mac#n, nat_zone.win#n, nat_zone.lin#n] style=dashed
[nat_zone.mac#s, nat_zone.win#s, nat_zone.lin#s] -> nat_zone.stubs#n style=signal
```

## 1. macOS Escape Hatches (`native/macos`)

`native/macos` covers AppKit window vibrancy and macOS 26+ Liquid Glass (`NSGlassEffectView`), Dock menu/icon/bounce and menu-bar `Accessory` activation policy, private active-appearance override, and zero-copy Metal/`IOSurfaceRef` allocation.

When enabling window vibrancy or Liquid Glass, set `Transparent: true` on `WindowOptions` and check **`c.Env().ShowsMaterial`** inside your `ui.Root`—paint `ui.Transparent()` when OS glass is active, and fall back to an opaque or frosted surface when `ShowsMaterial` is `false` (Linux, software, or Reduced Transparency).

::code-group

```go [macos_glass_and_dock.go]
// Transparent window with macOS 26+ Liquid Glass (gracefully degrades on older OSes):
win, err := etch.NewWindow(etch.WindowOptions{
	Title:               "Inspector",
	Transparent:         true,
	Vibrancy:            macos.VibrancyGlass,
	VibrancyInteractive: true,
	VibrancyTint:        "rgba(30, 30, 40, 0.15)",
})
if err == nil && macos.GlassSupported() {
	_ = macos.SetWindowGlass(win, macos.GlassOptions{
		Clear:       true, // NSGlassEffectViewStyleClear over media
		Interactive: true,
		Tint:        "#204060",
	})
}

// Dock menu (safe pre-Run) and tray-only Accessory policy:
macos.Dock.SetMenu(menu.NewMenu([]*menu.MenuItem{
	{Label: "New Window", Click: func(*menu.MenuItem, *etch.Window) { openNewWindow() }},
}))
bounceID := macos.Dock.Bounce(false)
macos.Dock.CancelBounce(bounceID)
macos.SetActivationPolicy(macos.Accessory) // hide Dock icon for menu-bar apps
```

```go [macos_metal_iosurface.go]
// Zero-copy Metal / IOSurface producer ring:
surf := macos.CreateIOSurfaceBGRA(1920, 1080)
defer macos.ReleaseIOSurface(surf) // release only after GPU frames retire!

if !macos.IOSurfaceInUse(surf) {
	// Write next video/canvas frame, then register via gfx/gpu.ExternalTextureDesc
}
```

::

::callout
+++
type = "caution"
title = "Private AppKit SPI — do not ship SetWindowActiveAppearance to the Mac App Store"
+++
`macos.SetWindowActiveAppearance(panelWin, true)` forces a floating panel to keep active Liquid Glass/control appearance via AppKit's private SPI (`_setForceMainAppearance:`). Future macOS updates may drop it, and **Mac App Store submissions reject private SPIs**. Use only in directly distributed apps. For portable app icon badges, use `etch.App.SetBadge` / `SetBadgeCount` ([App and Windows Guide](/guides/core/app-and-windows)).
::

See [Native macOS Reference](/reference/platform/native#native-macos) for all 17 `Vibrancy*` constants and full Metal/Dock signatures.

## 2. Windows Escape Hatches (`native/windows`)

`native/windows` exposes Windows 11 22H2+ DWM backdrops (`VibrancyMica`, `VibrancyAcrylic`, `VibrancyTabbed`), Taskbar `JumpList` tasks, Taskbar hover preview thumbnail toolbars (`SetThumbBar`), and zero-copy Direct3D 12 / DXGI shared textures.

- **Probe `windows.JumpList.Supported()`** inside `WhenReady`; every `JumpListTask` requires a non-empty `Title`, and failed OS updates roll back `JumpList.Tasks()` automatically.
- **Plan `SetThumbBar` button slots up front:** Windows `ITaskbarList3` supports **1 to 7 buttons** and **locks the button count permanently after the first call** on a window. Pass icons on the first call, then update labels, `Disabled`, or `Hidden` in place using the same slice length.

::code-group

```go [windows_backdrop_taskbar.go]
win, _ := etch.NewWindow(etch.WindowOptions{
	Title: "Notes", Transparent: true, Vibrancy: windows.VibrancyMica,
})
win.SetVibrancy(windows.VibrancyTabbed)

if windows.JumpList.Supported() {
	exe, _ := paths.Get(paths.Exe)
	_ = windows.JumpList.SetTasks([]windows.JumpListTask{
		{Title: "New Note", Description: "Create a blank note", Path: exe, Args: []string{"--new-note"}, IconPath: exe},
	})
}

_ = windows.SetThumbBar(win, []windows.ThumbButton{
	{Icon: prevPNG, ToolTip: "Previous", Click: func(*windows.ThumbButton, *etch.Window) { player.Prev() }},
	{Icon: pausePNG, ToolTip: "Pause", Click: func(*windows.ThumbButton, *etch.Window) { player.Toggle() }},
	{Icon: nextPNG, ToolTip: "Next", Disabled: !player.HasNext(), Click: func(*windows.ThumbButton, *etch.Window) { player.Next() }},
})
```

```go [windows_d3d12.go]
if d3d, ok := windows.D3D12Handles(); ok {
	_ = d3d.Device // ID3D12Device*
	tex := windows.CreateSharedTextureBGRA(1920, 1080)
	defer windows.ReleaseSharedTexture(tex) // wait for ExternalTextureDesc.OnRelease before freeing
	if tex.Valid() {
		// Import via c.Resources().RegisterTexture(tex.ExternalTextureDesc())
	}
}
```

::

See [Native Windows Reference](/reference/platform/native#native-windows) for all field definitions and [External Textures Guide](/guides/graphics-and-shaders/external-textures-gpu-io) for fence retirement rules.

## 3. Linux Escape Hatches (`native/linux`)

On `linux && !android && (amd64 || arm64)`, `native/linux` exposes Etch's shared Vulkan handles (`VulkanHandles`), probes DMA-BUF import support (`SupportsDMABuf`), and serializes external `VkQueue` work (`WithVulkanQueue`):

```go [linux_vulkan.go]
if vk, ok := linux.VulkanHandles(); ok {
	if linux.SupportsDMABuf() {
		// Import single-plane RGBA8Premul / BGRA8Premul DMA-BUF FDs (import transfers FD ownership)
	}
	_ = linux.WithVulkanQueue(func() {
		submitExternalCommandBuffer(vk.Queue) // required host synchronization for shared VkQueue
	})
}
```

Always wrap external submissions to `vk.Queue` inside `linux.WithVulkanQueue(...)` so they never race with Etch's internal Vulkan frames. See [Native Linux Reference](/reference/platform/native#native-linux).

## 4. Low-Level Input, IME, and Accessibility Mental Model (`sys/input`)

`sys/input` defines pure vocabulary types shared across the entire stack. Two mental models prevent the vast majority of cross-platform keyboard and text-editor bugs:

```lineform
@title "sys/input Layout Key vs Physical KeyCode & UTF-16 IME Projection"

col gap=1.6 align=stretch {
  kb: group "Keyboard Event Split" badge="LAYOUT VS HID" {
    row gap=1.6 align=stretch {
      k1: box "input.Key + ModPrimary" sub="Shortcuts · QWERTY/Dvorak" accent detail="ModPrimary = ModSuper (macOS) or ModCtrl (Win/Linux)"
      k2: box "input.KeyCode" sub="USB HID 0x07 · WASD / L-R" detail="Layout-independent physical position"
      k3: box "ev.Text / ReplaceText" sub="Typed & IME text" fill=dots detail="Never synthesize characters from Key + Shift"
    }
  }
  ime: group "UTF-16 IME Boundary (Frozen 1.x)" badge="MAIN THREAD" {
    row gap=1.6 align=center {
      buf: box "Go UTF-8 Buffer" sub="UTF-8 bytes & runes"
      proj: box "UTF16Len · ByteOffset" sub="Surrogate-safe bridge" fill=solid detail="Emoji = 2 UTF-16 units, 1 rune, 4 UTF-8 bytes"
      cli: box "TextInputClient" sub="UTF-16 code units" accent detail="Synchronous main-thread protocol for macOS NSTextInputClient, Win TSF, Wayland text-input-v3"
    }
  }
}

kb.k1#e -- kb.k2#w style=dashed
kb.k2#e -- kb.k3#w style=dashed
ime.buf#e <-> ime.proj#w <-> ime.cli#w style=signal
```

- **Use `input.Key` + `input.ModPrimary` for shortcuts**, so Command (:kbd[⌘]) works on macOS, :kbd[Ctrl] works on Windows/Linux, and Dvorak/AZERTY users press their logical `S` key to save. Use `input.KeyCode` only for layout-independent positions (WASD movement, left vs. right modifiers, Numpad vs. top row).
- **Prefer [`kit/edit`](/guides/kit/edit) (`TextInput`, `TextArea`, `TextBuffer`)** for standard text editing—it implements `TextInputClient`, UTF-16 projection, IME composition clauses, and undo automatically. If you build a custom editor implementing `input.TextInputClient`, keep unit boundaries strict: `TextInputClient` ranges are **UTF-16 code units** (project with `UTF16Len`, `UTF16ByteOffset`, `RunesInUTF16`), while `CompositionClause` and `AccessTextRun` use **rune offsets** and `sys/spelling.Issue` uses **UTF-8 byte offsets**.
- **Accessibility (`AccessRole`, `AccessStates`, `AccessActions`)** maps Etch's 63-role ARIA taxonomy to macOS NSAccessibility, Windows UI Automation, and Linux AT-SPI. See [Input & Accessibility Reference](/reference/platform/input-and-a11y) for the complete vocabulary and [Input, Focus, and DnD Guide](/guides/core/input-focus-and-dnd) for `Node.Access` wiring.

```go [portable_shortcuts.go]
if ev.Key == input.KeyS && ev.Mods == input.ModPrimary {
	saveDocument()
}
if ev.Key == input.KeyZ && ev.Mods == (input.ModPrimary|input.ModShift) {
	redo()
}
```

## Common Pitfalls

- **Wrapping `native/*` imports in `//go:build` files:** Unnecessary—every `native/*` package compiles cleanly on every desktop OS with safe off-target stubs.
- **Painting an opaque root background over `Vibrancy` / `Mica` / `Glass`:** Hides the OS backdrop material; gate your root background on `c.Env().ShowsMaterial`.
- **Releasing `IOSurface` or `SharedTexture` immediately after `DeleteTexture`:** Always wait for `ExternalTextureDesc.OnRelease` (3-frame GPU retire ring) before releasing native handles.
- **Changing `SetThumbBar` slice length on subsequent updates:** Fails after the first call; declare all 1–7 buttons initially and toggle `ThumbButton.Hidden`.
- **Mixing UTF-16, rune, and UTF-8 offsets in custom editors:** Always project through `input.UTF16Len`, `input.UTF16ByteOffset`, and `input.RunesInUTF16` at the `TextInputClient` boundary so emoji and CJK characters never corrupt carets.

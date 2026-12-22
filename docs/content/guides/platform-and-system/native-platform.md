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

`sys/input` defines pure vocabulary types shared across the entire stack. Because Go strings, text layout, and OS IME protocols index the same text in three different units, keeping UTF-8 byte, Go rune, and UTF-16 code-unit boundaries explicit prevents the vast majority of cross-platform text-editor bugs:

```lineform inspector
@title "Index Alignment for 'A🚀z' Across UTF-8, Go Runes & UTF-16 IME"

row gap=1.4 align=center {
  col gap=2.6 align=stretch {
    u8: packet "UTF-8 Bytes [0..5] · Go string & sys/spelling" {
      b0: 8 color=blue badge="0:'A'" detail="Byte 0: 0x41 ('A', U+0041)"
      b1: 8 color=magenta badge="1" detail="Byte 1: 0xF0 (UTF-8 lead byte of U+1F680)"
      b2: 8 color=magenta badge="2" detail="Byte 2: 0x9F (UTF-8 cont byte)"
      b3: 8 color=magenta badge="3" detail="Byte 3: 0x9A (UTF-8 cont byte)"
      b4: 8 color=magenta badge="4" detail="Byte 4: 0x80 (UTF-8 cont byte)"
      b5: 8 color=green badge="5:'z'" detail="Byte 5: 0x7A ('z', U+007A)"
    }
    rn: packet "Go Runes [0..2] · CompositionClause & AccessTextRun" {
      r0: 32 color=blue badge="0:'A'" detail="Rune 0: U+0041 'A' (int32, 1 UTF-8 byte)"
      r1: 32 color=magenta badge="1:U+1F680" detail="Rune 1: U+1F680 rocket (int32, 4 UTF-8 bytes)"
      r2: 32 color=green badge="2:'z'" detail="Rune 2: U+007A 'z' (int32, 1 UTF-8 byte)"
    }
    u16: packet "UTF-16 Code Units [0..3] · input.TextInputClient" {
      u0: 16 color=blue badge="0:'A'" detail="Unit 0: 0x0041 'A' (uint16)"
      hi: 16 color=magenta badge="1:D83D" detail="Unit 1: high surrogate of U+1F680 (uint16)"
      lo: 16 color=magenta badge="2:DE80" detail="Unit 2: low surrogate (surrogate pair = 2 units)"
      u3: 16 color=green badge="3:'z'" detail="Unit 3: 0x007A 'z' (shifted +1 vs rune index)"
    }
  }
  api: record "sys/input Bridge" color=cyan detail="Convert at the TextInputClient boundary so emoji & CJK never corrupt carets" {
    f1: "UTF16ByteOffset(s,3) = 5"
    f2: "RunesInUTF16(s,3) = 2"
    f3: "UTF16Len('A🚀z') = 4"
    f4: "macOS · Win TSF · Wayland"
  }
}

u8#e -> api.f1 style=dashed color=blue
rn#e -> api.f2 style=dashed color=magenta
u16#e -> api.f3 style=signal accent

note u8 "Surrogate pair (2×16b) shifts 'z' to UTF-16 unit 3" side=n n=1
note api "kit/edit handles this automatically" side=s n=2

@step "1. UTF-8 bytes [0..5] (sys/spelling)" focus=[u8, api] wires=[u8->api.f1] caption="Go strings and sys/spelling.Issue index UTF-8 bytes: U+1F680 takes bytes 1..4, so 'z' starts at byte 5."
@step "2. Go runes [0..2] (gfx/text & a11y)" focus=[rn, api] wires=[rn->api.f2] caption="CompositionClause and AccessTextRun count 32-bit runes: U+1F680 is 1 rune, so 'z' is rune 2."
@step "3. UTF-16 units [0..3] (TextInputClient)" focus=[u16, api] wires=[u16->api.f3] caption="OS IMEs require 16-bit UTF-16 code units: U+1F680 splits into D83D + DE80, shifting 'z' to unit 3."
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

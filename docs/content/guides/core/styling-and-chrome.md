+++
title = "Styling and Chrome"
nav_title = "Styling and Chrome"
description = "Mental models and recipes for styling Etch nodes: extended-sRGB/P3/Oklch colors, paint order, squircle corners, shadows, layer isolation and static caching, adaptive glass materials, Light/Dark theming, subtree cascades, and zero-alloc Node.Apply decorators."
+++

# Styling and Chrome

Allocation-free styling modifiers on `ui.Node` :badge[L2]{variant="info"}. Reusable styles are plain Go decorators (`func(ui.Node) ui.Node`) composed left-to-right with `Node.Apply`, while reactive colors, hover transitions, backdrop blurs, and WGSL materials execute directly on L1/L0 GPU passes.

For complete constructor tables, all 21 `BlendMode`s, `Border`/`Filter`/`Material` structs, and all 19 `ui.Env` properties, see the [Styling and Chrome Reference](/reference/core/styling-and-chrome).

## Color Model: Extended-sRGB, Wide Gamut, and Oklab `ui.Mix`

`ui.Color` is a pointer-free 20-byte value storing **premultiplied extended-sRGB** `[r, g, b, a]` channels alongside a `ColorSpace` tag, an explicit flag (so `ui.Transparent()` is distinct from unset `ui.Color{}`), and an optional handle for reactive color expressions:

- **Multiple input spaces, one GPU representation:** Construct colors in sRGB (`ui.Hex`, `ui.RGBA`, `ui.ParseHex`), wide-gamut Display P3 (`ui.DisplayP3` — channels can exceed `[0, 1]` on P3 displays where `c.Env().WideGamut == true`), or perceptually uniform Oklch (`ui.Oklch(l, c, h, a)`). All convert into premultiplied extended-sRGB ready for GPU uniforms (`col.Premul()`).
- **Explicit transparency vs unset zero:** Zero `ui.Color{}` means "unset / inherit." Always pass `ui.Transparent()` when you want to explicitly clear an inherited foreground or default glass tint.
- **Static vs reactive blending (`MixOklab` default):** `a.Mix(b, t)` evaluates during build; **`ui.Mix(c, a, b, tChannel)`** binds an L1 `ui.Channel` directly onto `Bg`, `Fg`, `Border.Color`, or `Shadow.Color` so color transitions run at display refresh rate with **zero L2 rebuilds**. Both default to **`ui.MixOklab`** for mud-free perceptual interpolation (pass `ui.MixSRGB` when you specifically want linear-channel sRGB).

```lineform inspector
@title "20-Byte ui.Color ABI: Input Spaces -> Premul Extended-sRGB & L1 Mix"

@style flow { color=cyan style=signal }
@style l1 { color=green style=signal }

col gap=1.5 align=center {
  row gap=1.4 align=center {
    srgb: chip "sRGB · Hex / RGBA" color=blue detail="Straight-alpha sRGB constructors premultiply automatically on construction"
    p3: chip "DisplayP3 · WideGamut" color=cyan detail="Linearized Display P3 -> extended-sRGB; channels may exceed [0, 1] on P3 displays"
    oklch: chip "Oklch(L, C, H, A)" color=magenta detail="Perceptually uniform polar space converted into premultiplied extended-sRGB"
  }
  pkt: packet "ui.Color (20 Bytes · 160 Bits · Pointer-Free)" accent badge="0 ALLOCS" detail="Premultiplied extended-sRGB [r,g,b,a] float32 + 32-bit meta word (ui/color.go)" {
    r: 32 color=red detail="Premultiplied extended-sRGB R float32 (may exceed [0,1] on P3)"
    g: 32 color=green detail="Premultiplied extended-sRGB G float32"
    b: 32 color=blue detail="Premultiplied extended-sRGB B float32"
    a: 32 color=cyan detail="Clamped alpha float32 [0,1]"
    meta: 32 color=yellow badge="meta" detail="meta[31:30] ColorSpace | meta[28] explicit bit | meta[27:0] 28-bit colorExpr handle"
  }
  row gap=2.4 align=center {
    meta_rec: record "meta uint32 Bitfields (ui/color.go)" color=yellow detail="Separates Transparent() from unset Color{} and carries 28-bit reactive handles" {
      space: "[31:30] 2b ColorSpace" color=blue
      explicit: "[28] 1b Transparent vs Zero" color=yellow
      expr: "[27:0] 20b Slot + 8b Gen" color=green badge="L1 EXPR"
    }
    col gap=1.2 align=stretch {
      stat: box "Static col.Premul()" fill=dots sub="Bg · Fg · Brush stops" detail="Zero-conversion GPU uniform upload; col.RGBA() un-premultiplies"
      reac: box "L1 ui.Mix(c, a, b, ch)" color=green sub="MixOklab (default) · 0 L2 rebuilds" detail="Evaluates per frame in L1 ChannelBank via 1,048,575-slot colorExpr pool"
    }
  }
}

srgb#s -> pkt#n:0.18 id=w_srgb use=flow
p3#s -> pkt#n:0.5 id=w_p3 use=flow
oklch#s -> pkt#n:0.82 id=w_oklch use=flow
pkt#s -> meta_rec#n "meta[31:0]" id=w_meta color=yellow style=dashed
meta_rec.space#e -> stat#w "static" id=w_stat use=flow
meta_rec.expr#e -> reac#w "L1 handle" id=w_reac use=l1

@step "1. Premul Extended-sRGB Packing" focus=[srgb, p3, oklch, pkt] wires=[w_srgb, w_p3, w_oklch] caption="sRGB, DisplayP3, and Oklch premultiply on construction into one pointer-free 20-byte extended-sRGB value."
@step "2. Static Uniform vs L1 Oklab Mix" focus=[pkt, meta_rec, stat, reac] wires=[w_meta, w_stat, w_reac] caption="meta[28] separates Transparent() from unset Color{}; meta[27:0] indexes the 1,048,575-slot pool for zero-rebuild L1 ui.MixOklab."
```

Gradient fills use `ui.Brush` (`LinearGradient`, `RadialGradient`, `ConicGradient`) in normalized `[0, 1]` box coordinates with up to 2 stops stored inline with zero heap allocations:

```go [gradient.go]
heroBrush := ui.LinearGradient(135,
	ui.ColorStop(0.0, ui.Oklch(0.62, 0.22, 265, 1)),
	ui.ColorStop(0.5, ui.Oklch(0.65, 0.20, 310, 1)),
	ui.ColorStop(1.0, ui.Oklch(0.70, 0.18, 25, 1)),
).WithSpace(ui.MixOklab)

ui.Box(c).Size(ui.Fill, ui.Px(160)).Radius(16).BgBrush(heroBrush)
```

## Node Visual Paint Order, Borders, Shadows, and Caching

Understanding the exact order `ui/emit_node.go` emits a node's visual primitives makes clipping, `BorderOverlay`, filters, and layer caching completely predictable:

```lineform inspector
@title "Node Visual Paint Order (ui/emit_node.go)"
@projection iso
@origin [12, 16]

stack dz=2.4 {
  s1: box "1. Transform & Backdrop" size=[11, 5.2] color=cyan detail="Pushes sticky/2D/3D transforms, optional offscreen Isolate/Cache layer, and coalesced BackdropFilters / Frosted ROI blur"
  s2: box "2. Outer Drop Shadows" size=[11, 5.2] fill=dots detail="Analytic GPU drop shadows (Shadow{Inset: false}); supports zero-blur Spread focus rings and ui.Mix"
  s3: box "3. Material, Bg & Border" size=[11, 5.2] accent fill=solid detail="Paints Material, Bg/BgBrush, and non-overlay Border (Inside / Center / Outside)"
  s4: box "4. Clip Push" size=[11, 5.2] color=yellow detail="Pushes ClipRect or ClipRounded (implicit ClipRect on .Scroll()); inset by inward border"
  s5: box "5. Content & Children" size=[11, 5.2] color=blue fill=grid detail="Paints inset shadows, Text/SVG/Canvas Draw, scroll XF, ZOrder children, and DrawOver"
  s6: box "6. Clip Pop + BorderOverlay" size=[11, 5.2] accent fill=hatch detail="Pops descendant clip, then strokes BorderOverlay inward over children with zero layout shift"
  s7: box "7. Layer Pop & Cache Blit" size=[11, 5.2] color=green detail="Applies element Filters / 21 BlendModes or stores/blits persistent CacheLayer / CacheScaled bitmap"
}

s1 -> s2 at=[2.2, 4.4] id=w1 style=signal
s2 -> s3 at=[4.0, 4.4] id=w2 style=signal
s3 -> s4 at=[5.8, 4.4] id=w3 style=signal
s4 -> s5 at=[7.6, 4.4] id=w4 style=signal
s5 -> s6 at=[9.2, 4.4] id=w5 style=signal
s6 -> s7 at=[9.2, 2.2] id=w6 style=signal

note s1 "XF push + BackdropFilters ROI blur" side=e
note s2 "Shadow{Inset: false} & Spread rings" side=e
note s3 "Material · BgBrush · non-overlay Border" side=e
note s4 "ClipRect / ClipRounded (.Scroll implicit)" side=e
note s5 "Inset shadow · Text/SVG · Kids · DrawOver" side=e
note s6 "Pops clip, strokes BorderOverlay on top" side=e
note s7 "Filters · BlendMode · CacheScaled blit" side=e

dim s1#w .. s7#w "paint order (back -> front)" offset=0

@step "1. Pre-Surface: Backdrop & Outer Shadow" focus=[s1, s2] wires=[w1] caption="Pushes transforms/layers, blurs pixels behind the node (BackdropFilters), and renders outer drop shadows."
@step "2. Surface: Material, Bg & Border" focus=[s2, s3] wires=[w2] caption="Paints Material, Bg/BgBrush, and BorderInside / BorderCenter / BorderOutside before clipping children."
@step "3. Clipped Interior: Content & Children" focus=[s3, s4, s5] wires=[w3, w4] caption="Pushes ClipRect/ClipRounded, then renders inset shadows, Text/SVG/Canvas, scroll transforms, children, and DrawOver."
@step "4. Overlays & Teardown: BorderOverlay + Cache" focus=[s5, s6, s7] wires=[w5, w6] caption="Pops clip so BorderOverlay strokes cleanly over children without relayout, then composites Filters/BlendMode or blits Cache."
```

Key visual mechanics to pair with that pipeline:

- **Borders & `BorderOverlay`:** `.Border(ui.Stroke(1, col))` or `ui.Border{...}` supports solid, dashed, dotted, and gradient (`Brush`) strokes, plus reactive `ui.Mix` colors. While `BorderInside` (`100%` inset) and `BorderCenter` (`50%`) shrink the child content box, **`BorderOverlay`** paints after the clip pops—over children with **zero layout shift** when animated.
- **Analytic GPU Shadows (`ui.Shadow`):** Outer and `Inset: true` shadows render whenever color is visible/reactive and any of `Blur`, `Spread`, `OffsetX`, or `OffsetY` is non-zero—making zero-blur `Spread`-only shadows ideal for crisp focus rings that never shift layout.
- **Explicit Clipping (`.Clip`):** `.Radius(...)` and `.Corners(...)` shape only the node's own background, border, and shadow; add `.Clip(ui.ClipRounded)` whenever child images or backgrounds must clip to the rounded or squircle contour.
- **Filters & `Isolate`:** `.Filters(...)` applies Gaussian blur or color adjustments (`Saturate`, `Brightness`, `Contrast`, `Grayscale`) to the node's own isolated layer, while `.BackdropFilters(...)` filters pixels *behind* the node (including `ui.FilterProgressiveBlur` for macOS/iOS scroll-under-header fades). `.Isolate(blend)` composites a subtree with any of 21 blend modes.
- **Zero-Idle-Cost Hover/Press/Focus (`Node.Interactive`):** Prefer `.Interactive(ui.Interactive{Hover, Press, Focus, Spring})` over `OnHover` + `ui.State`—L1 leases GPU channels only while active or settling (0 L2 rebuilds, 0 idle cost; see [Motion](../motion/motion.md) and [Motion Reference](/reference/motion/specs-and-channels)).
- **Opt-In Static Layer Caching (`Node.Cache`):** For visually heavy static cards/panels that translate, fade, or zoom on L1, call `.Cache()` (`ui.CacheLayer`) to rasterize the subtree once into a persistent GPU texture, or **`.Cache(ui.CacheScaled)`** to reuse that cached bitmap with bilinear resampling across smooth scale animations while pixel dimensions stay within **`[0.5x, 2.0x]`** (preserving crisp native bitmap glyphs instead of snapping to vector curves). Rotation, nested backdrop filters, or sizes `> 4096×4096` px auto-bypass the cache (64-entry LRU per renderer). See [External Textures and Backends Reference](/reference/graphics/external-textures-and-backends) for invalidation rules and `CachedLayerHits`/`CachedLayerMisses` counters.

```go [chrome_example.go]
// Progressive scroll-under header + elevated card with inset highlight:
ui.Box(c).W(ui.Fill).H(ui.Px(64)).
	BackdropFilters(ui.FilterProgressiveBlur(20, 0, -1, 0.15), ui.FilterSaturate(1.2)).
	Bg(ui.RGBA(0.08, 0.10, 0.14, 0.55))

ui.Box(c).Radius(12).Bg(ui.Hex(0x1E293B)).Shadow(
	ui.Shadow{Color: ui.RGBA(0, 0, 0, 0.35), Blur: 24, OffsetY: 10},
	ui.Shadow{Color: ui.RGBA(1, 1, 1, 0.08), Spread: 1, Inset: true},
)
```

## Rounded Corners and `CornerStyle` (Continuous Squircle Default)

Every rounded node resolves its corner contour through `.CornerStyle(...)` (defaulting via `CornerAuto` to `RootOpts.CornerStyle`, which defaults to **`ui.CornerContinuous`**). Backgrounds, borders, shadows, and `ClipRounded` all honor the exact same corner curve across every GPU and software backend:

- **`ui.CornerBevel` (G0):** Flat 45° chamfered corner cut with a sharp slope break.
- **`ui.CornerCircular` (G1):** Standard CSS `border-radius` tangent-continuous circular arc.
- **`ui.CornerContinuous` (G2, default):** Apple/macOS-style superellipse squircle with smooth curvature continuity and an expanded tangent run-in.

For concentric inner cards that nest visually inside a macOS window, derive the inner radius from `c.Env().ContentCorners`:

```go [squircle.go]
r := max(float32(c.Env().ContentCorners)-12, 12)
ui.Box(c).Radius(r).CornerStyle(ui.CornerContinuous).Clip(ui.ClipRounded).Bg(surface)
```

## Adaptive Surface Materials (`ui.Material`)

`.Material(m ui.Material)` attaches a 268-byte pointer-free, zero-allocation material struct to any node:

- **`ui.MaterialNativeGlass(tint...)`:** Adapts automatically to the platform. When `c.Env().ShowsMaterial == true` (macOS vibrancy/Liquid Glass or Windows 11 Mica/Acrylic), it emits a native OS compositor glass layer carrying `.WithClarity(GlassClarityRegular|Clear)` and `.WithInteractive(true)` (macOS 26+ `NSGlassEffectView`) and paints only the optional tint. When `ShowsMaterial == false` (Linux, software, or `ReduceTransparency`), it falls back automatically to an in-surface GPU backdrop blur plus an adaptive light/dark translucent tint.
- **`ui.MaterialFrosted(blur, tint)`:** Always renders an in-surface GPU frosted backdrop blur on every platform.
- **`ui.MaterialShader(shader, opts...)`** (or `ui.Shader(c, shader, opts...)`): Renders an AOT-compiled `gpu.ShaderAsset` generated by [`go tool etch shaders`](/reference/tooling/cli#etch-shaders) (auto-registered lazily on `ui.Root` with zero manual teardown) or a dynamic `gpu.MaterialHandle`, with static `Uniforms`, L1 `UniformChannels`, `Tex0..Tex3`, and optional `BackdropBlur`. See [WGSL Shaders and AOT Pipeline](../graphics-and-shaders/shaders-wgsl-aot.md) and [WGSL Shaders Reference](/reference/graphics/shaders-wgsl).

```go [materials.go]
// Adaptive Liquid Glass sidebar (clear + interactive on macOS 26+, GPU frosted elsewhere):
ui.Col(c).W(ui.Px(240)).H(ui.Fill).
	Material(ui.MaterialNativeGlass().WithClarity(ui.GlassClarityClear).WithInteractive(true)).
	PadAll(12).Body(func() {
		SidebarNav(c)
	})
```

## Desktop Environment, Theming, and Subtree Cascades

Etch separates **OS/window reactive state** (`c.Env()`) from **subtree-inherited UI defaults** (`env_cascade` and custom `ui.EnvKey[T]`):

- **Reactive `c.Env()` (19 properties):** Calling `c.Env()`, `c.TextScale()`, or `c.HighContrast()` automatically subscribes the active scope—including clean child `ui.Memo` and `ui.For` scopes—to OS changes (`Dark`, `RightToLeft`, `Scale`, `WideGamut`, `Active`/`Focused`, `ShowsMaterial`, `TitleBar`, `ContentCorners`, accessibility preferences, etc.; full 19-field table in [Styling and Chrome Reference](/reference/core/styling-and-chrome)).
- **Built-in cascades (`env_cascade`):** `ui.WithDisabled`, `ui.WithFg`, and `ui.WithTextStyle` flow defaults down any subtree across `ui.Scope` boundaries without threading props through every helper. Note that `ui.WithTextStyle` merges only non-zero fields (so `Italic: false` cannot unset an inherited `Italic: true`—use `ui.Provide(c, ui.EnvTextStyle(), explicitStyle, body)` to reset it).

### Light/Dark Theme Switching and Custom Design Tokens

Combine `WindowOptions.BackgroundColor: "light-dark(...)"` (prevents first-frame flash), a comparable `Tokens` struct provided via `ui.Provide`, ambient `ui.WithFg`/`ui.WithTextStyle`, and `sys/theme.SetSource(...)` for flicker-free Light, Dark, and System theme switching across the whole tree—including deeply nested `ui.Memo` subtrees:

```go [theming.go]
type Tokens struct {
	Bg, Surface, Border, Text, Muted, Accent ui.Color
}

var TokensEnv = ui.NewEnvKey(tokensFor(false))

func tokensFor(dark bool) Tokens {
	if dark {
		return Tokens{
			Bg: ui.Hex(0x0F172A), Surface: ui.Hex(0x1E293B), Border: ui.Hex(0x334155),
			Text: ui.Hex(0xF8FAFC), Muted: ui.Hex(0x94A3B8), Accent: ui.Hex(0x818CF8),
		}
	}
	return Tokens{
		Bg: ui.Hex(0xF8FAFC), Surface: ui.Hex(0xFFFFFF), Border: ui.Hex(0xE2E8F0),
		Text: ui.Hex(0x0F172A), Muted: ui.Hex(0x64748B), Accent: ui.Hex(0x4F46E5),
	}
}

// Root builder reads c.Env().Dark once and pushes tokens + ambient cascades:
func AppRoot(c *ui.Ctx) {
	tok := tokensFor(c.Env().Dark)
	ui.Provide(c, TokensEnv, tok, func() {
		ui.WithFg(c, tok.Text, func() {
			ui.WithTextStyle(c, ui.TextStyle{Size: 14, LineHeight: 1.45}, func() {
				ui.Col(c).Fill().Bg(tok.Bg).PadAll(20).Gap(16).Body(func() {
					ThemeSwitcher(c)
					ui.Memo(c, "Re-themes automatically inside ui.Memo", MainCard)
				})
			})
		})
	})
}

func MainCard(c *ui.Ctx, label string) {
	tok := TokensEnv.Get(c) // Subscribes this clean ui.Memo to token changes
	ui.Col(c).Bg(tok.Surface).Border(ui.Stroke(1, tok.Border)).Radius(12).PadAll(16).Body(func() {
		ui.Text(c, label)
	})
}
```

::callout{type="tip" title="Why ui.Provide works cleanly with ui.Memo"}
When `theme.SetSource(...)` or the OS toggles dark mode, `c.Env().Dark` invalidates the root scope and `ui.Provide` compares the new comparable `Tokens` value against the previous frame—invalidating every clean descendant `ui.Memo` / `ui.For` scope that called `TokensEnv.Get(c)` while leaving unrelated memoized subtrees untouched.
::

## Reusable Styling Pattern: `Node.Apply` and Go Decorators

Because `ui.Node` is a 16-byte value type, compose reusable design-system styles as plain Go `func(ui.Node) ui.Node` modifiers and apply them left-to-right with **`h.Apply(fns...)`**—no inside-out wrapper nesting and no separate style DSL. Nil functions are safely skipped for conditional modifiers:

```go [decorators.go]
func cardSurface(h ui.Node) ui.Node {
	return h.Radius(12).CornerStyle(ui.CornerContinuous).PadAll(16)
}

func cardElevated(h ui.Node) ui.Node {
	return h.Shadow(ui.Shadow{Color: ui.RGBA(0, 0, 0, 0.12), Blur: 16, OffsetY: 4})
}

func cardColors(tok Tokens) func(ui.Node) ui.Node {
	return func(h ui.Node) ui.Node {
		return h.Bg(tok.Surface).Border(ui.Stroke(1, tok.Border))
	}
}

var shadow func(ui.Node) ui.Node
if raised {
	shadow = cardElevated
}
ui.Col(c).Gap(8).Apply(cardSurface, shadow, cardColors(tok)).Body(func() {
	ui.Text(c, "Card content")
})
```

::callout{type="tip" title="Zero-alloc Apply in hot loops"}
Passing package-level or non-capturing `func(ui.Node) ui.Node` functions to `h.Apply(...)` stays on the stack with **0 heap allocations**. Inside tight 1000-row `ui.For`/`ui.ForN` loops, avoid allocating freshly captured closures like `cardColors(tok)` per row—call a direct helper (`rowChrome(h, tok)`) or pass non-capturing decorators instead.
::

## Common Pitfalls

1. **Passing `ui.Color{}` instead of `ui.Transparent()`:** Zero `ui.Color{}` means "unset / inherit" and does not override default tints or inherited foregrounds.
2. **Expecting `.Radius(...)` or `.Corners(...)` to clip children:** Rounding shapes only the node's own chrome; add `.Clip(ui.ClipRounded)` to clip child images or backgrounds to the squircle contour.
3. **Using `OnHover` + `ui.State[bool]` for hover/press/focus styling:** Triggers L2 Go rebuilds on every mouse enter/leave. Use `.Interactive(ui.Interactive{Hover: ui.Visual{}.Bg(...)})` (and always assign immutable `ui.Visual` returns!).
4. **Painting an opaque `.Bg(...)` over `MaterialNativeGlass` / `MaterialFrosted`:** Hides the blurred glass behind it; pass a translucent tint to the material constructor instead.
5. **Forgetting `c.Env().TitleBar` insets with `TitleBarHidden`:** Pad custom title bars by `TitleBar.Left`/`Right` and size height to at least `TitleBar.Height` so controls never collide with macOS traffic lights or Windows/Linux window buttons.
6. **Using `h.Cache()` on animated interiors or rotated/backdrop subtrees:** Mutating children inside a cached layer every frame thrashes the bitmap cache (`CachedLayerMisses`), while rotation or nested `BackdropFilters` auto-bypass caching.
7. **Trying to clear `Italic: true` with `ui.WithTextStyle`:** `WithTextStyle` only merges truthy `Italic`; use `ui.Provide(c, ui.EnvTextStyle(), explicitStyle, body)` to reset it back to upright.

+++
title = "Styling and Chrome"
nav_title = "Styling and Chrome"
description = "Style Etch nodes with extended-sRGB/P3/Oklch colors, gradient brushes, borders, squircle corners, shadows, filters, GPU materials, c.Env(), Light/Dark theme tokens, and subtree cascades."
+++

# Styling and Chrome

Allocation-free styling modifiers on `ui.Node` :badge[L2]{variant="info"}. Reusable styles are plain Go decorators (`func(ui.Node) ui.Node`) composed left-to-right with `Node.Apply`; reactive colors, hover states, backdrop blurs, and WGSL materials compile directly to L1/L0 GPU passes.

## Color (`ui.Color`) and Wide-Gamut / Linear Handling

`ui.Color` is a pointer-free 20-byte value storing **premultiplied extended-sRGB** `[r, g, b, a]` channels alongside a `ColorSpace` tag (`ColorSpaceSRGB`, `ColorSpaceDisplayP3`, `ColorSpaceOklab`), an explicit bit (so `ui.Transparent()` is distinct from an unset zero `ui.Color{}`), and an optional handle for reactive color expressions.

### Static Color Constructors

| Constructor | Color Space | Notes |
| :--- | :--- | :--- |
| `ui.Hex(0x4F46E5)` | sRGB | Opaque 24-bit `0xRRGGBB`. |
| `ui.HexA(0x4F46E5CC)` | sRGB | 32-bit `0xRRGGBBAA` (automatically premultiplied). |
| `ui.ParseHex("#4f46e5")` | sRGB | Parses `#RGB`, `#RRGGBB`, or `#RRGGBBAA` (`#` optional); returns `(Color, bool)`. |
| `ui.RGBA(r, g, b, a)` | sRGB | Straight channels in `[0, 1]`; converts to premultiplied internally. |
| `ui.PremulRGBA(r, g, b, a)` | sRGB | Already-premultiplied channels (useful for extended-range values). |
| `ui.Transparent()` | sRGB | Explicit zero-alpha color (`IsZero() == false`), distinct from zero `ui.Color{}`. |
| `ui.DisplayP3(r, g, b, a)` | Display P3 | Linearizes P3 components, transforms via the P3->linear-sRGB matrix, and encodes as extended-sRGB (values can exceed `[0, 1]` on wide-gamut displays where `c.Env().WideGamut == true`). |
| `ui.Oklch(l, c, h, a)` | Oklab | Perceptual lightness `l ∈ [0, 1]`, chroma `c ≥ 0`, hue `h` in degrees, alpha `a ∈ [0, 1]`; converts through linear sRGB into extended-sRGB. |

### Color Manipulation: Static vs. Reactive

Static methods evaluate immediately during build; `ui.Mix` blends colors along an L1 `ui.Channel` channel without rebuilding your Go closure:

| Operation | Static (Literal) | Reactive (L1 Channel / Zero-Rebuild) |
| :--- | :--- | :--- |
| Blend two colors | `a.Mix(b, t, space...)` | `ui.Mix(c, a, b, tFloat, space...)` |
| Replace alpha | `col.WithAlpha(a)` | `ui.Mix(c, col.WithAlpha(0), col, aFloat)` |
| Scale existing alpha | `col.ScaleAlpha(f)` | `h.Bind().Opacity(fFloat)` |

For live `*ui.State[ui.Color]` updates, read `st.Get(c)` inside a narrow `ui.Scope` (or animate color changes automatically on L1 with `h.Animate(ui.Anim{Spring: ui.SpringSnappy()})`). Both `Color.Mix` and `ui.Mix` default to **`ui.MixOklab`** (perceptually uniform, mud-free transitions) and accept an optional `ui.MixSRGB` argument for straight premultiplied sRGB interpolation.

::callout
+++
type = "note"
title = "Premultiplication and Wide Gamut"
+++
Because `ui.Color` stores premultiplied extended-sRGB internally, `col.Premul()` returns `[4]float32` ready for GPU uniforms, while `col.RGBA()` un-premultiplies back to straight RGBA. Always use `ui.Transparent()` (not `ui.Color{}`) when you want to explicitly override an inherited background or tint with transparency.
::

## Backgrounds and Gradient Brushes (`ui.Brush`)

Apply a solid fill with `.Bg(col)` or a gradient fill with `.BgBrush(brush)` (and text/foreground color with `.Fg(col)`).

`ui.Brush` supports **linear**, **radial**, and **conic** gradients in normalized box coordinates (`[0, 1]`). Up to 2 stops live inline with zero heap allocations.

| Constructor | Parameters |
| :--- | :--- |
| `ui.LinearGradient(angleDeg, stops...)` | CSS angle convention: `0°` bottom->top, `90°` left->right, `180°` top->bottom, `135°` top-left->bottom-right. |
| `ui.LinearGradientPoints(x0, y0, x1, y1, stops...)` | Explicit normalized start/end points in `[0, 1]`. |
| `ui.RadialGradient(cx, cy, innerFrac, outerFrac, stops...)` | Centered at `(cx, cy)` with inner/outer radii relative to `max(w, h)`. |
| `ui.ConicGradient(cx, cy, startRad, sweepRad, stops...)` | Angular sweep centered at `(cx, cy)` in radians. |

Chain `.WithSpread(ui.SpreadPad | ui.SpreadRepeat | ui.SpreadReflect)` and `.WithSpace(ui.MixOklab | ui.MixSRGB)` on any `Brush`:

```go [gradient.go]
heroBrush := ui.LinearGradient(135,
	ui.ColorStop(0.0, ui.Oklch(0.62, 0.22, 265, 1)),
	ui.ColorStop(0.5, ui.Oklch(0.65, 0.20, 310, 1)),
	ui.ColorStop(1.0, ui.Oklch(0.70, 0.18, 25, 1)),
).WithSpace(ui.MixOklab)

ui.Box(c).Size(ui.Fill, ui.Px(160)).Radius(16).BgBrush(heroBrush)
```

## Borders and Strokes (`ui.Border`)

Attach with `.Border(ui.Border{...})` or shorthand `ui.Stroke(width, color)` / `ui.StrokeSides(t, r, b, l, color)`:

::param-field{name="Width" type="float32" default="0"}
Uniform stroke width in DIPs.
::
::param-field{name="Sides" type="[4]float32"}
Per-side `[Top, Right, Bottom, Left]` overrides when non-zero.
::
::param-field{name="Color" type="ui.Color"}
Solid stroke color. Supports reactive `ui.Mix(c, from, to, t)` colors (via `Border{Color: ui.Mix(...)}`, `ui.Stroke(w, ui.Mix(...))`, and `ui.StrokeSides(..., ui.Mix(...))`), interpolating in `MixOklab` / `MixSRGB` directly in L1 with zero L2 rebuilds while composing cleanly with `Bind().BorderOpacity(...)`, `Node.Interactive` (`Visual.Border`), and `Node.Animate`.
::
::param-field{name="Brush" type="ui.Brush"}
Gradient stroke (overrides `Color` when active).
::
::param-field{name="Style" type="ui.BorderStyle" default="BorderSolid"}
`BorderSolid`, `BorderDashed`, or `BorderDotted`.
::
::param-field{name="Position" type="ui.BorderPosition" default="BorderInside"}
`BorderInside` (`1.0×` inset), `BorderCenter` (`0.5×`), or `BorderOutside` (`0×`).
::
::param-field{name="DashPeriod, DashLen, DashPhase" type="float32"}
Custom dash rhythm and animated phase offset in DIPs.
::

```go [border.go]
ui.Box(c).Radius(12).Border(ui.Border{
	Width:      2,
	Brush:      heroBrush,
	Style:      ui.BorderDashed,
	Position:   ui.BorderInside,
	DashPeriod: 10,
	DashLen:    6,
})
```

## Rounded Corners and `CornerStyle`

- **Uniform radius:** `.Radius(r float32)` sets all four corners to `r` DIPs.
- **Per-corner radii:** `.Corners(tl, tr, br, bl float32)` sets top-left, top-right, bottom-right, and bottom-left independently.
- **Corner continuity (`.CornerStyle`):**
  - **`ui.CornerAuto`** (zero value) — Inherits `RootOpts.CornerStyle` (which defaults to `ui.CornerContinuous`).
  - **`ui.CornerContinuous`** (default) — G2 continuous-curvature corners (Apple/macOS-style superellipse with expanded tangent run-in and circular pill/circle relaxation). Honored across backgrounds, borders, shadows, and `ClipRounded` on all backends.
  - **`ui.CornerCircular`** — Standard G1 circular-arc rounded corners.
  - **`ui.CornerBevel`** — G0 straight chamfered corners.

```go [squircle.go]
// Concentric squircle card matching the macOS window corner radius:
r := max(float32(c.Env().ContentCorners)-12, 12)
ui.Box(c).Radius(r).CornerStyle(ui.CornerContinuous).Clip(ui.ClipRounded).Bg(surface)
```

## Box Shadows (`ui.Shadow`)

`.Shadow(shadows ...ui.Shadow)` attaches one or more analytic GPU box shadows (outer or inner). Passing zero arguments clears shadows.

```go [shadow.go]
type Shadow struct {
	Color            Color
	Blur, Spread     float32
	OffsetX, OffsetY float32
	Inset            bool // false = outer drop shadow; true = inner shadow
}
```

A shadow renders whenever its color is visible (or reactive) and any of `Blur > 0`, `Spread != 0`, `OffsetX != 0`, or `OffsetY != 0` holds—so zero-blur `Spread`-only shadows work cleanly for crisp focus rings that don't shift layout. Both outer and inset shadows support zero-rebuild L1 color animation via `ui.Shadow{Color: ui.Mix(c, a, b, t)}` and opacity scaling via `h.Bind().ShadowOpacity(ch)`.

```go [shadow_example.go]
ui.Box(c).Radius(12).Bg(ui.Hex(0x1E293B)).Shadow(
	ui.Shadow{Color: ui.RGBA(0, 0, 0, 0.35), Blur: 24, OffsetY: 10},
	ui.Shadow{Color: ui.RGBA(1, 1, 1, 0.08), Spread: 1, Inset: true},
)
```

## Opacity, Layer Isolation, Blend Modes, and Clipping

### Opacity and Transforms

- **`.Opacity(alpha float32)`** / **`.Bind().Opacity(alpha ui.Channel)`** — Multiplies subtree opacity in `[0, 1]`. Use `.Bind().Opacity(...)` with [`ui.Spring`](../motion/motion.md)/`ui.Transition` (or implicit `.Animate(ui.Anim{...})`) for zero-rebuild fades.
- **Transforms:** `.Translate(x, y)`, `.TranslateX(x)`, `.TranslateY(y)`, `.Scale(s)`, `.ScaleXY(sx, sy)`, `.Rotate(rad)`, `.TransformOrigin(ox, oy)` (normalized `[0, 1]`), `.Transform3D([16]float32)`, and their zero-rebuild `.Bind().TranslateX/Y / Scale/ScaleX/ScaleY / Rotate` counterparts.
- **Stacking order:** `.ZOrder(z int32)` reorders a node relative to its siblings (supports both positive and negative values).

### Layer Isolation and Blend Modes (`Node.Isolate`)

`.Isolate(blend ui.BlendMode)` forces an isolated offscreen render pass for the subtree and composites it using `blend`:

- **Standard / Separable:** `BlendNormal`, `BlendMultiply`, `BlendScreen`, `BlendOverlay`, `BlendDarken`, `BlendLighten`, `BlendColorDodge`, `BlendColorBurn`, `BlendHardLight`, `BlendSoftLight`, `BlendDifference`, `BlendExclusion`.
- **Non-separable HSL:** `BlendHue`, `BlendSaturation`, `BlendColor`, `BlendLuminosity`.
- **Porter-Duff / Additive:** `BlendPlus`, `BlendPlusLighter`, `BlendSrcIn`, `BlendDstIn`, `BlendSrcOut`.

### Static Layer Caching (`Node.Cache`)

`.Cache(mode ...ui.CacheMode)` opts a visually rich static subtree (e.g. a card containing shadows, gradients, or dozens of child nodes that animates across the screen via L1 `Translate`, `Opacity`, or `Scale`) into **L0 offscreen bitmap caching**:

- **`h.Cache()`** (or `h.Cache(ui.CacheLayer)`) — Rasterizes the subtree once into an offscreen GPU texture and composites it as a single quad across L1 translates and fades; re-rasterizes automatically whenever content, layout size, or scale changes.
- **`h.Cache(ui.CacheScaled)`** — Retains the cached bitmap across smooth L1 scale animations without re-rasterizing every frame.
- **`h.Cache(ui.CacheNone)`** — Disables static caching (default).

See [GPU Backends and Performance](../graphics-and-shaders/backends-and-performance.md#opt-in-l0-static-layer-caching-nodecache) for invalidation rules and `CachedLayerHits` / `CachedLayerMisses` counters.

### Clipping (`Node.Clip`)

- **`ui.ClipNone`** (default) — Children may paint outside the node's bounds.
- **`ui.ClipRect`** — Clips descendants to the node's rectangular bounds.
- **`ui.ClipRounded`** — Clips descendants to the node's rounded `Radii`/`Corners` contour, honoring `CornerContinuous` squircles.

## Filters, Backdrop Blur, and Progressive Blur

Etch supports GPU-accelerated **element filters** (applied to the node's own isolated layer) and **backdrop filters** (applied to what sits strictly *behind* the node via coalesced RDG ROI passes):

| Constructor | Effect |
| :--- | :--- |
| `ui.FilterBlur(radiusDP)` | Gaussian blur with radius in DIPs. |
| `ui.FilterProgressiveBlur(radiusDP, dirX, dirY, startFrac)` | Directional progressive Gaussian blur ramping up to `radiusDP` along `(dirX, dirY)` starting at normalized fraction `startFrac ∈ [0, 1]`. Zero direction defaults to `(0, -1)` (top-to-bottom fade). |
| `ui.FilterSaturate(factor)` | Saturation multiplier (`1` = unchanged, `0` = desaturated, `>1` = boosted). |
| `ui.FilterBrightness(factor)` | Linear brightness multiplier (`1` = unchanged, `0` = black). |
| `ui.FilterContrast(factor)` | Contrast multiplier (`1` = unchanged). |
| `ui.FilterGrayscale(amount)` | Grayscale blend in `[0, 1]`. |

Attach them via:

- **`.Filters(filters ...ui.Filter)`** — Applies filters to the node and its subtree (automatically enables layer isolation).
- **`.BackdropFilters(filters ...ui.Filter)`** — Samples and filters content behind the node (for uniform backdrop blur, pass `ui.FilterBlur(radius)`).

```go [progressive_blur.go]
// Progressive top-bar backdrop blur (macOS/iOS scroll-under-header look):
ui.Box(c).W(ui.Fill).H(ui.Px(64)).
	BackdropFilters(
		ui.FilterProgressiveBlur(20, 0, -1, 0.15),
		ui.FilterSaturate(1.2),
	).
	Bg(ui.RGBA(0.08, 0.10, 0.14, 0.55))
```

## Zero-Idle-Cost Interactive Styling (`Node.Interactive`)

For hover, press, and keyboard focus-visible transitions across backgrounds, foregrounds, borders, opacity, scale, and translation, prefer **`.Interactive(ui.Interactive{Hover: ..., Press: ..., Focus: ..., Spring: ...})`** over `OnHover` + [`ui.State`](./roots-scopes-and-state.md). L1 Transient Interactive Leasing allocates GPU channels *only while the node is hovered, pressed, focused, or settling*—running at display refresh rate with zero L2 Go rebuilds and zero idle channels. (`ui.Visual` captures build-time RGBA values; for multi-property reusable styling, write a Go decorator function taking and returning `ui.Node`.)

See [Motion](../motion/motion.md) for full `ui.Interactive` / `ui.Visual` options, spring presets, implicit `Node.Animate`, and examples.

## Surface Materials (`ui.Material`)

`.Material(m ui.Material)` attaches a high-level surface material to any node (88-byte pointer-free struct, zero allocations):

::param-field
+++
name = "ui.MaterialNativeGlass"
type = 'func(tint ...ui.Color) ui.Material'
+++
Adapts automatically to the OS surface: when `c.Env().ShowsMaterial == true` (macOS vibrancy/Liquid Glass or Windows 11 Mica/Acrylic), emits a compositor vibrancy layer (carrying `Clarity()` and `Interactive()` for macOS 26+ `NSGlassEffectView`) and paints only the optional `tint` so real OS glass shines through; when `ShowsMaterial == false` (Linux, software, reduced transparency), automatically falls back to a GPU backdrop blur (`radius 20`, `1.25×` saturation for `GlassClarityRegular`; `radius 8`, `1.10×` saturation for `GlassClarityClear`) and an adaptive light/dark translucent tint. Chain `.WithClarity(ui.GlassClarityClear)`, `.WithInteractive(true)`, and `.WithTint(c)` cleanly by value (88-byte struct, 0 allocs).
::

::param-field
+++
name = "ui.MaterialFrosted"
type = 'func(blur float32, tint ui.Color) ui.Material'
+++
Always renders an in-surface GPU frosted glass backdrop blur of `blur` DIPs with `tint` (plus optional `Saturation` if set directly on `ui.Material`).
::

::param-field
+++
name = "ui.MaterialShader"
type = 'func(shader gpu.ShaderSource, opts ...ui.ShaderOpts) ui.Material'
+++
Zero-allocation L1 shader engine rendering a custom fragment shader directly as the node's surface (with `ui.Shader(c, shader, opts...)` as thin zero-alloc sugar over `ui.Box(c).Material(ui.MaterialShader(...))`). Accepts either an AOT-compiled `gpu.ShaderAsset` (generated by [`go tool etch shaders`](../../reference/cli.md) from `.etch.wgsl`) or a dynamic `gpu.MaterialHandle`—**auto-registering `gpu.ShaderAsset` lazily on `ui.Root` with zero manual registration or cleanup boilerplate**. Supports static `Uniforms`, L1 `UniformChannels`, `Tex0..Tex3`, `BackdropBlur` (or `.WithBackdropBlur(...)`), `FilterNearest`, `Tint`, and the host node's `Radius`/`Corners`/`CornerStyle`.
::

```go [materials.go]
// 1. Adaptive Liquid Glass toolbar (clear + interactive on macOS 26+, GPU frosted fallback elsewhere):
ui.Col(c).W(ui.Px(240)).H(ui.Fill).
	Material(ui.MaterialNativeGlass().WithClarity(ui.GlassClarityClear).WithInteractive(true)).
	PadAll(12).Body(func() {
		SidebarNav(c)
	})

// 2. Custom AOT WGSL shader material (generated from brand_glow.etch.wgsl):
mat := ui.MaterialShader(shaders.BrandGlow, ui.ShaderOpts{
	Uniforms: [3][4]float32{
		{elapsed, 0.8, 0, 0},
	},
})
ui.Box(c).Size(ui.Px(200), ui.Px(120)).Radius(16).Material(mat)
```

For authoring `.etch.wgsl` shaders, typed `Params` structs, and `ui.Shader` widgets, see [WGSL Shaders and AOT Pipeline](../graphics-and-shaders/shaders-wgsl-aot.md).

## Desktop Environment (`c.Env()`) and Subtree Cascade (`env_cascade.go`)

Etch separates **OS/window reactive environment** (`c.Env()`) from **subtree-inherited UI defaults** (`env_cascade.go`).

### Window and OS Environment (`c.Env()`)

Calling `c.Env()` returns a `ui.Env` snapshot reflecting live desktop state. Calling `c.Env()`, `c.TextScale()`, or `c.HighContrast()` automatically subscribes the active scope (including clean child `ui.Memo` and `ui.For` scopes), so subscribed subtrees automatically invalidate whenever matching OS properties change (dark mode, locale/RTL, display scale, active/focused state, material visibility, or accessibility preferences). For shared design tokens derived from `c.Env().Dark`, pushing a comparable `Tokens` struct (or `*ui.State[Tokens]`) via `ui.Provide` remains a clean way to distribute palettes across a component tree.

| Field | Type | Meaning |
| :--- | :--- | :--- |
| `Dark` | `bool` | Active dark-mode state (follows OS or `sys/theme.SetSource`). |
| `RightToLeft` | `bool` | Active RTL layout direction from OS / [`i18n`](../platform-and-system/i18n-and-localization.md) locale. |
| `Locale` | `string` | Active BCP-47 locale tag (e.g., `"en-US"`, `"ar-SA"`). |
| `Scale` | `float64` | Backing display DPI scale factor (`1.0`, `2.0`, etc.). |
| `WideGamut` | `bool` | Whether the backing surface supports Display P3 / wide-gamut output. |
| `Preferences.ReduceMotion` | `bool` | User prefers reduced motion animations. |
| `Preferences.ReduceTransparency` | `bool` | User prefers opaque surfaces over translucency. |
| `Preferences.HighContrast` | `bool` | OS high-contrast mode is enabled. |
| `Preferences.TextScale` | `float64` | OS accessibility font scaling factor. |
| `UIFont` | `string` | Platform system UI font family name. |
| `Active` / `Focused` / `Occluded` | `bool` | Window active appearance, keyboard focus, and occlusion state. |
| `AccessibilityOn` | `bool` | Whether an assistive screen reader / accessibility client is active. |
| `ShowsMaterial` | `bool` | Whether native OS vibrancy/glass material is currently visible behind this surface. |
| `TitleBar` | `ui.TitleBar` | `{Height, Left, Right, Bottom}` control insets in DIPs for `TitleBarHidden`/`TitleBarHiddenInset` windows. |
| `HideWindowButtons` | `bool` | Mirrors `WindowOptions.HideWindowButtons`. |
| `ContentCorners` | `float64` | Window corner radius in DIPs for concentric inner corner styling. |
| `RefreshPeriod` | `time.Duration` | Display frame interval (e.g., `8.33ms` on 120 Hz ProMotion). |

### Subtree Environment Cascade (`env_cascade.go`)

Built on top of `ui.EnvKey`, three built-in environment keys cascade defaults down any subtree and merge cleanly across `ui.Scope` boundaries:

| Environment Key / Helper | Value Type | Effect |
| :--- | :--- | :--- |
| `ui.WithDisabled(c, true, body)` (`ui.EnvDisabled()`) | `EnvKey[bool]` | Disables descendant interactive controls / kits without threading `disabled` through every call. |
| `ui.WithFg(c, color, body)` (`ui.EnvFg()`) | `EnvKey[Color]` | Sets default foreground color for descendant `Text`, `Textf`, `TextSource`, `RichText`, and `SVG` (unless overridden by `.Fg(...)` or explicit `SVGOpts` color). |
| `ui.WithTextStyle(c, style, body)` (`ui.EnvTextStyle()`) | `EnvKey[TextStyle]` | Merges non-zero `ui.TextStyle` fields (`Family`, `Size`, `Weight`, `Italic`, `LineHeight`, `LetterSpacing`, `Features`, `Lang`, `TabSize`) over the inherited `EnvTextStyle`. |

```go [cascade.go]
ui.WithFg(c, ui.Hex(0xE2E8F0), func() {
	ui.WithTextStyle(c, ui.TextStyle{Family: "Inter", Size: 14, LineHeight: 1.45}, func() {
		// All Text and Textf nodes inside inherit Inter 14px #E2E8F0 unless overridden:
		ui.Text(c, "Body paragraph")
		ui.Text(c, "Heading").FontSize(20).Weight(600)
		ui.Textf(c, "Items: %d", count.Get(c)) // explicit State.Get(c); use control.ObservedText for live L1 Channel text
	})
})
```

### Light/Dark Theme Switching and Custom Design Tokens

Combine `WindowOptions.BackgroundColor: "light-dark(...)"`, a comparable `Tokens` struct provided via `ui.Provide`, ambient `ui.EnvFg()`/`ui.WithTextStyle`, and `sys/theme.SetSource(...)` for flicker-free Light, Dark, and System theme switching across an entire app—including deeply nested `ui.Memo` subtrees:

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

// 1. Prevent first-frame flash by setting BackgroundColor on WindowOptions:
//    etch.WindowOptions{BackgroundColor: "light-dark(#f8fafc, #0f172a)", Content: root.Content()}

// 2. At the root builder, read c.Env().Dark once and push tokens via ui.Provide:
func AppRoot(c *ui.Ctx) {
	tok := tokensFor(c.Env().Dark)
	ui.Provide(c, TokensEnv, tok, func() {
		ui.Provide(c, ui.EnvFg(), tok.Text, func() {
			ui.WithTextStyle(c, ui.TextStyle{Size: 14, LineHeight: 1.45}, func() {
				ui.Col(c).Fill().Bg(tok.Bg).PadAll(20).Gap(16).Body(func() {
					ThemeSwitcher(c)
					ui.Memo(c, "Automatically re-themes inside ui.Memo", MainCard) // Clean Memo subtree still updates when Dark toggles!
				})
			})
		})
	})
}

func ThemeSwitcher(c *ui.Ctx) {
	tok := TokensEnv.Get(c)
	mode := ui.UseState(c, theme.Source())
	ui.Row(c).Gap(8).Body(func() {
		for _, m := range []theme.Mode{theme.System, theme.Light, theme.Dark} {
			active := mode.Get(c) == m
			bg := tok.Surface
			if active {
				bg = tok.Accent
			}
			ui.Box(c).PadXY(12, 6).Radius(6).Bg(bg).Border(ui.Stroke(1, tok.Border)).
				OnClick(func(*ui.InputEvent) {
					mode.Set(m)
					theme.SetSource(m) // Updates OS window chrome, BackgroundColor, and c.Env().Dark
				}).
				Body(func() { ui.Text(c, string(m)) })
		}
	})
}

func MainCard(c *ui.Ctx, label string) {
	tok := TokensEnv.Get(c) // Subscribes this child ui.Memo to token changes!
	ui.Col(c).Bg(tok.Surface).Border(ui.Stroke(1, tok.Border)).Radius(12).PadAll(16).Body(func() {
		ui.Text(c, label)
	})
}
```

::callout
+++
type = "tip"
title = "Why ui.Provide works cleanly with ui.Memo"
+++
When `theme.SetSource(...)` or the OS toggles dark mode, `c.Env().Dark` invalidates the root scope and `ui.Provide` compares the new `Tokens` value against the previous frame (`Tokens` is a comparable struct of `ui.Color` values), automatically invalidating **every clean descendant `ui.Memo` / `ui.For` scope** that called `TokensCtx.Get(c)` while leaving unrelated memoized subtrees untouched.
::

### Reusable Styling Pattern: `Node.Apply` and Go Decorators

Because `ui.Node` is a 16-byte value type, compose reusable design-system styles as plain Go `func(ui.Node) ui.Node` modifiers and apply them left-to-right with **`(h ui.Node) Apply(fns ...func(ui.Node) ui.Node) ui.Node`** — no inside-out wrapper nesting (`Card(Elevated(ui.Col(c)))`) and no separate style DSL. Nil functions in `fns` are safely skipped, so conditional modifiers compose cleanly:

```go [decorators.go]
func cardSurface(h ui.Node) ui.Node {
	return h.Radius(12).
		CornerStyle(ui.CornerContinuous).
		PadAll(16)
}

func cardElevated(h ui.Node) ui.Node {
	return h.Shadow(ui.Shadow{Color: ui.RGBA(0, 0, 0, 0.12), Blur: 16, OffsetY: 4})
}

func cardColors(tok Tokens) func(ui.Node) ui.Node {
	return func(h ui.Node) ui.Node {
		return h.Bg(tok.Surface).Border(ui.Stroke(1, tok.Border))
	}
}

// Left-to-right composition (nil entries are skipped):
var shadow func(ui.Node) ui.Node
if raised {
	shadow = cardElevated
}
ui.Col(c).Gap(8).Apply(cardSurface, shadow, cardColors(tok)).Body(func() {
	ui.Text(c, "Card content")
})
```

::callout
+++
type = "tip"
title = "Zero-alloc Apply in hot loops"
+++
Passing package-level or non-capturing `func(ui.Node) ui.Node` functions to `h.Apply(...)` inlines cleanly with **0 heap allocations** (the variadic slice stays on the stack). Avoid allocating heavy capturing closures inside tight 1000-row `ui.For`/`ui.ForN` loops — reserve closure-returning helpers like `cardColors(tok)` for low-frequency chrome outside hot loops, and use package-level functions or direct helper calls (`rowChrome(h, tok)`) inside dense list rows.
::

## Common Pitfalls

1. **Passing `ui.Color{}` instead of `ui.Transparent()`:** Zero `ui.Color{}` means "unset" (`IsZero() == true`), which does not override a default tint in `MaterialNativeGlass` or clear an inherited foreground. Use `ui.Transparent()`.
2. **Expecting `.Corners(...)` or `.Radius(...)` to clip children automatically:** Rounding a node only shapes its own background, border, and shadow. Add `.Clip(ui.ClipRounded)` whenever child images or backgrounds must be clipped to the rounded/squircle contour.
3. **Using `OnHover` + `ui.State[bool]` for simple hover/press/focus styling:** That triggers L2 Go rebuilds on every mouse enter/leave. Use `.Interactive(ui.Interactive{Hover: ui.Visual{}.Bg(...)})` for zero-rebuild GPU transitions.
4. **Painting an opaque `.Bg(...)` on top of `MaterialNativeGlass` or `MaterialFrosted`:** An opaque fill hides the blurred glass behind it; pass a translucent tint to the material constructor instead.
5. **Forgetting `c.Env().TitleBar` insets with `TitleBarHidden`:** When drawing a custom title bar, pad the leading/trailing edges by `c.Env().TitleBar.Left` and `c.Env().TitleBar.Right` and size the header to at least `c.Env().TitleBar.Height` so your buttons never collide with macOS traffic lights or Windows/Linux window controls.
6. **Allocating capturing closures inside `Node.Apply` in tight list loops:** Passing freshly captured closures to `h.Apply(...)` on every row of a 1000-row list allocates per row. Pass package-level or non-capturing `func(ui.Node) ui.Node` functions to `Apply` in hot loops (or call a direct helper taking `(h, tok)`).

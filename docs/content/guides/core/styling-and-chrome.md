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

```lineform
@title "Color Spaces → Premultiplied Extended-sRGB & L1 Oklab Mix"

row gap=1.8 align=center {
  inputs: group "Input Color Spaces" {
    col gap=1.2 align=stretch {
      srgb: box "sRGB · Hex / RGBA" sub="[0, 1] straight" detail="Hex, HexA, ParseHex, RGBA premultiply on construction"
      p3: box "DisplayP3" color=cyan sub="Wide gamut · extended" detail="Linearized P3 -> extended-sRGB; channels may exceed [0, 1] when WideGamut"
      oklch: box "Oklch (L, C, H, A)" color=magenta sub="Perceptual polar" detail="Uniform lightness and chroma converted into extended-sRGB"
    }
  }
  col_val: box "ui.Color\n(20 B · 0 allocs)" accent fill=solid sub="Premul Extended-sRGB\nSpace · Explicit bit" detail="ui.Transparent() sets explicit bit (IsZero() == false); Color{} is unset"
  out: group "GPU & L1 Consumers" {
    col gap=1.4 align=stretch {
      stat: box "Static Uniform\ncol.Premul()" fill=dots sub="Bg · Fg · Brush stops" detail="Zero-conversion GPU upload; col.RGBA() un-premultiplies"
      reac: box "Reactive ui.Mix(c, a, b, ch)" color=green sub="MixOklab (default)\n0 L2 rebuilds" detail="Evaluates per frame on L1 ChannelBank for Bg, Fg, Border, and Shadow"
    }
  }
}

[inputs.srgb#e, inputs.p3#e, inputs.oklch#e] -> col_val#w style=signal
col_val#e -> [out.stat#w, out.reac#w] style=signal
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

```lineform
@title "Node Visual Paint Order (ui/emit_node.go)"

col gap=1.6 align=stretch {
  outer: group "Outer Pass & Surface (Steps 1–4)" badge="PRE-CHILD" dir=lr gap=1.3 align=stretch {
    p1: box "1. Transform &\nLayer Push" sub="Isolate · Filters · Cache" detail="Pushes sticky/2D/3D transforms and optional offscreen effect or CacheLayer pass"
    p2: box "2. Backdrop\nBlur / Glass" color=cyan sub="BackdropFilters / Frosted" detail="Samples and blurs content behind the node via coalesced RDG ROI pass"
    p3: box "3. Outer Drop\nShadows" sub="Shadow{Inset: false}" detail="Analytic GPU drop shadows (supports zero-blur Spread focus rings & ui.Mix)"
    p4: box "4. Material,\nBg & Border" accent fill=solid sub="Inside / Center / Outside" detail="Paints Material, Bg/BgBrush, and non-overlay borders"
  }
  inner: group "Clip, Children & Teardown (Steps 5–8)" badge="POST-SURFACE" dir=lr gap=1.3 align=stretch {
    p8: box "8. Layer Pop &\nCache Blit" color=green fill=dots sub="BlendMode · CacheScaled" detail="Applies element Filters/BlendMode or stores/blits cached GPU bitmap"
    p7: box "7. Clip Pop +\nBorderOverlay" accent fill=hatch sub="Over kids · 0 relayout" detail="Pops descendant clip, then strokes BorderOverlay inward over children"
    p6: box "6. Content &\nChildren" sub="Inset · ZOrder · DrawOver" detail="Paints inset shadows, Text/SVG/Draw, scroll XF, ZOrder children, DrawOver"
    p5: box "5. Clip Push" color=yellow sub="ClipRect / ClipRounded" detail="Clips descendants (implicit ClipRect on .Scroll()); inset by inward border"
  }
}

outer.p1#e -> outer.p2#w style=signal
outer.p2#e -> outer.p3#w style=signal
outer.p3#e -> outer.p4#w style=signal
outer.p4#s -> inner.p5#n style=signal
inner.p5#w -> inner.p6#e style=signal
inner.p6#w -> inner.p7#e style=signal
inner.p7#w -> inner.p8#e style=signal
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

Every rounded node resolves its corner contour through `.CornerStyle(...)` (defaulting via `CornerAuto` to `RootOpts.CornerStyle`, which defaults to **`ui.CornerContinuous`**). Backgrounds, borders, shadows, and `ClipRounded` all honor the exact same corner curve across every GPU and software backend.

```lineform
@title "CornerStyle: G0 Bevel, G1 Circular & G2 Continuous Squircle"

row gap=2.6 align=center {
  root: box "CornerAuto\n(RootOpts.CornerStyle)" sub="Bg · Border · Shadow\n& ClipRounded" detail="Every backend honors CornerStyle across fills, borders, shadows, and ClipRounded"
  styles: group "Resolved Contour Modes" badge="ALL BACKENDS" gap=1.1 {
    g0: box "G0 · CornerBevel" sub="Straight chamfer · slope break" detail="Flat 45° chamfered corner cut"
    g1: box "G1 · CornerCircular" fill=dots sub="Circular arc · curvature jump" detail="Standard CSS border-radius tangent-continuous circular arc"
    g2: box "G2 · CornerContinuous (Default)" accent fill=solid sub="Superellipse squircle · smooth curvature" detail="Apple/macOS-style continuous curvature with expanded tangent run-in"
  }
}

root#e -> [styles.g0#w, styles.g1#w, styles.g2#w] style=signal
```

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

```lineform
@title "MaterialNativeGlass: Adaptive OS Vibrancy vs GPU Frosted Fallback"

row gap=2.2 align=center {
  col gap=1.4 align=center {
    mat: box "Node.Material(\nMaterialNativeGlass())" accent sub="268 B · Clarity · Interactive" detail="Zero-allocation value struct; chain .WithClarity, .WithInteractive, .WithTint"
    chk: diamond "c.Env()\nShowsMaterial?" detail="True on macOS vibrancy/Liquid Glass & Win 11 Mica/Acrylic; false on Linux/software/ReduceTransparency"
  }
  col gap=1.4 align=stretch {
    os: group "OS Native Glass Path" badge="TRUE" dir=lr gap=1.5 align=stretch {
      o1: box "Compositor Vibrancy" color=green fill=solid sub="NSGlassEffectView / Mica" detail="Carries GlassClarity and Interactive flag to OS compositor"
      o2: box "Optional Tint Only" sub="Skip opaque .Bg()!" detail="Painting an opaque Bg hides the native OS glass behind it"
    }
    fb: group "GPU Frosted Fallback" badge="FALSE" dir=lr gap=1.5 align=stretch {
      f1: box "RDG Backdrop Blur" color=cyan fill=dots sub="Regular: 20dp · 1.25× sat\nClear: 8dp · 1.10× sat" detail="Automatically adjusts blur and saturation from GlassClarity"
      f2: box "Adaptive Tint" sub="Light / Dark translucent" detail="Falls back cleanly on Linux, software, and ReduceTransparency"
    }
  }
}

mat#s -> chk#n style=signal
chk#e -> os.o1#w "true" style=signal color=green
chk#e -> fb.f1#w "false" style=signal color=cyan
os.o1#e -> os.o2#w style=signal
fb.f1#e -> fb.f2#w style=signal
```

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

```lineform
@title "c.Env(), ui.Provide(TokensEnv) & env_cascade Theme Propagation"

col gap=1.6 align=center {
  src: box "OS Appearance / sys/theme.SetSource" fill=solid sub="Updates chrome + c.Env().Dark" detail="Triggers root scope subscription on dark-mode toggle"
  row gap=1.8 align=stretch {
    g_prov: group "EnvKey Propagation" badge="PROVIDE" gap=1.3 {
      prov: box "ui.Provide(TokensEnv, tok)" accent sub="Comparable struct diff" detail="Compares new Tokens value against previous frame"
      row gap=1.4 align=stretch {
        m_hit: box "Memo Reading\nTokensEnv.Get(c)" color=green sub="Invalidates & re-themes" detail="Clean child ui.Memo subscribed to TokensEnv updates automatically"
        m_skip: box "Unrelated\nui.Memo" border=dashed sub="Skipped in O(1)" detail="Subtrees not reading TokensEnv or Env keys stay clean"
      }
    }
    g_casc: group "Ambient Cascade" badge="CASCADE" gap=1.3 {
      casc: box "ui.WithFg / WithTextStyle" color=cyan sub="env_cascade defaults" detail="Flows default text/SVG color and typography across Scope boundaries"
      leaf: box "Text / Textf / SVG" fill=dots sub="Inherits Fg & TextStyle" detail="Applies ambient foreground and merged TextStyle unless overridden"
    }
  }
}

src#s -> [g_prov.prov#n, g_casc.casc#n] style=signal
g_prov.prov#s -> [g_prov.m_hit#n, g_prov.m_skip#n] style=signal
g_casc.casc#s -> g_casc.leaf#n style=signal
```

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

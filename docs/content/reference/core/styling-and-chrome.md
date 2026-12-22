+++
title = "Styling and Chrome Reference"
nav_title = "Styling and Chrome"
description = "Complete API reference for ui.Color, Brush, Border, CornerStyle, Shadow, transforms, Isolate/BlendMode, Node.Cache, Clip, Filters, Material, all 19 ui.Env properties, env_cascade, and Node.Apply."
+++

# Styling and Chrome Reference

`import "ekesti.dev/etch/ui"` · :badge[L2]{variant="info"} :badge[UI thread only]{variant="warning"}

Allocation-free visual modifiers on `ui.Node`: extended-sRGB/Display P3/Oklch colors, gradient brushes, borders, G2 squircle corners, analytic GPU shadows, transforms, layer isolation and blend modes, opt-in L0 static layer caching (`CacheLayer`/`CacheScaled`), element/backdrop filters, surface materials (`MaterialNativeGlass`/`Frosted`/`Shader`), desktop `ui.Env`, subtree cascades (`env_cascade`), and `Node.Apply` decorators. For theming recipes and visual walkthroughs, see [Styling and Chrome Guide](/guides/core/styling-and-chrome).

## When to Choose Visual & Caching Primitives

### Surface Fill & Backdrop Chooser

| Need | API | GPU Cost / Notes |
| :--- | :--- | :--- |
| Flat solid fill | `h.Bg(col)` | Single SDF quad; supports `ui.Mix` (L1), `Interactive`, and `Animate`. |
| Linear / radial / conic gradient | `h.BgBrush(brush)` | Inline zero-alloc for `<= 2` stops; supports `MixOklab` / `MixSRGB`. |
| Adaptive OS glass / vibrancy with GPU fallback | `h.Material(ui.MaterialNativeGlass(...))` | Emits native compositor vibrancy when `c.Env().ShowsMaterial == true` (macOS/Win 11); falls back to GPU frosted blur otherwise. |
| Always-on in-surface frosted glass | `h.Material(ui.MaterialFrosted(blur, tint))` | Coalesced RDG ROI backdrop blur on all platforms (incl. Linux/software). |
| Custom backdrop / progressive blur | `h.BackdropFilters(ui.FilterProgressiveBlur(...))` | Coalesced RDG ROI blur + color filters over content behind node. |
| Custom WGSL fragment effect | `h.Material(ui.MaterialShader(asset, opts...))` / `ui.Shader(...)` | Auto-registers AOT `gpu.ShaderAsset`; supports L1 `UniformChannels`. See [WGSL Shaders Reference](/reference/graphics/shaders-wgsl). |

### Static Layer Caching Chooser (`Node.Cache`)

| Mode | Best For | Reuse / Invalidation | Auto-Bypass Conditions |
| :--- | :--- | :--- | :--- |
| Uncached (`CacheNone`, default) | Simple 1–5 node elements, interior animates every frame, live text editors | Standard retained segments + `DirtyGrid` partial rects | N/A |
| `h.Cache()` (`ui.CacheLayer`) | Complex static cards/panels translating, fading, or scrolling in bulk | Reused on pure translation, outer opacity/blend/color-filter, and non-clipping scroll clips; exact physical pixel match required; preserves bitmap glyphs | Zero bounds, rotation/shear/perspective, nested `BackdropFilters`/backdrop shader, or `> 4096×4096` physical px |
| `h.Cache(ui.CacheScaled)` | Complex static subtrees that also smoothly scale (zoom / spring reveal) | Reuses cached bitmap with bilinear resampling while pixel dims stay within **`[0.5x, 2.0x]`** (`CacheDimsMatch`); preserves bitmap glyphs (no vector snap) | Same bypasses as `CacheLayer`; **64-entry LRU cap** per renderer |

### Style Reuse & State Styling Chooser

| Need | API | Allocations / L2 Rebuilds |
| :--- | :--- | :--- |
| Reusable static design-system card/pill modifiers | `h.Apply(cardSurface, cardBorder)` (package-level `func(Node) Node`) | **0 allocs** when non-capturing; runs in build pass |
| Hover, press, or keyboard focus-visible visual transitions | `h.Interactive(ui.Interactive{Hover, Press, Focus})` | **0 L2 rebuilds**, **0 idle channels** (see [Motion Reference](/reference/motion/specs-and-channels)) |
| Subtree theme / palette / disabled / typography cascade | `ui.Provide(c, TokensEnv, tok, body)` / `ui.WithFg` / `ui.WithTextStyle` / `ui.WithDisabled` | Invalidates only clean `Memo`/`For` scopes reading the key |

## Color (`ui.Color`)

`ui.Color` is a pointer-free **20-byte** value storing premultiplied extended-sRGB `[r, g, b, a]` channels, a 2-bit `ColorSpace` tag (`meta[31:30]`), a 1-bit explicit flag (`meta[28]`, distinguishing `Transparent()` from unset `Color{}`), and a 28-bit reactive expression handle (`meta[27:0]`).

```go [ui_color.go]
type ColorSpace uint8
const (
	ColorSpaceSRGB ColorSpace = iota
	ColorSpaceDisplayP3
	ColorSpaceOklab
)

type MixSpace uint8
const (
	MixOklab MixSpace = iota // Default: perceptually uniform, mud-free transitions
	MixSRGB                  // Straight premultiplied sRGB interpolation
)

// Static constructors (straight inputs premultiply automatically):
func RGBA(r, g, b, a float32) Color       // sRGB straight channels in [0, 1]
func PremulRGBA(r, g, b, a float32) Color // Already-premultiplied (supports extended range)
func Hex(rgb uint32) Color                // Opaque 0xRRGGBB
func HexA(rgba uint32) Color              // 0xRRGGBBAA
func ParseHex(s string) (Color, bool)     // #RGB, #RRGGBB, or #RRGGBBAA ('#' optional)
func DisplayP3(r, g, b, a float32) Color  // Extended-sRGB encoded P3 (wide gamut when Env.WideGamut)
func Oklch(l, c, h, a float32) Color      // l ∈ [0,1], c ≥ 0, h degrees, a ∈ [0,1]
func Transparent() Color                  // Explicit zero-alpha (IsZero() == false); Color{} is unset

// Reactive L1 color interpolation (0 L2 rebuilds; Bg, Fg, Border.Color, Shadow.Color):
func Mix(c *Ctx, a, b Color, t Channel, spaceOpt ...MixSpace) Color

// Methods on Color:
func (c Color) IsZero() bool
func (c Color) Space() ColorSpace
func (c Color) RGBA() (r, g, b, a float32) // Un-premultiplies to straight RGBA
func (c Color) Premul() [4]float32         // GPU-uniform-ready premultiplied [r, g, b, a]
func (c Color) Mix(other Color, t float32, space ...MixSpace) Color
func (c Color) WithAlpha(a float32) Color
func (c Color) ScaleAlpha(factor float32) Color
```

- **Pool capacity:** Reactive `ui.Mix` expressions use a root-wide deduplicated generational pool (`colorExprSlotBits = 20`, up to **1,048,575 slots**, auto-swept when channels release).

## Gradient Brushes (`ui.Brush`)

Normalized box coordinates `[0, 1]`; up to 2 stops remain completely pointer-free inline.

```go [ui_brush.go]
type BrushKind uint8
const (
	BrushNone BrushKind = iota
	BrushLinear
	BrushRadial
	BrushConic
)

type GradientSpread uint8
const (
	SpreadPad GradientSpread = iota
	SpreadRepeat
	SpreadReflect
)

type GradientStop struct { Offset float32; Color Color }
func ColorStop(offset float32, col Color) GradientStop

type Brush struct {
	Kind   BrushKind
	Spread GradientSpread
	Space  MixSpace
	P0     [2]float32 // Linear start or Radial/Conic center
	P1     [2]float32 // Linear end, Radial (innerFrac, outerFrac), or Conic (startRad, sweepRad)
}

func LinearGradient(angleDeg float32, stops ...GradientStop) Brush // CSS angles: 0° up, 90° right, 180° down
func LinearGradientPoints(x0, y0, x1, y1 float32, stops ...GradientStop) Brush
func RadialGradient(cx, cy, innerFrac, outerFrac float32, stops ...GradientStop) Brush
func ConicGradient(cx, cy, startRad, sweepRad float32, stops ...GradientStop) Brush

func (b Brush) Active() bool
func (b Brush) StopCount() int
func (b Brush) StopAt(i int) GradientStop
func (b Brush) WithSpread(s GradientSpread) Brush
func (b Brush) WithSpace(sp MixSpace) Brush
```

## Borders (`ui.Border`), Corners & Shadows (`ui.Shadow`)

### `ui.Border`

```go [ui_border.go]
type BorderStyle uint8    // BorderSolid, BorderDashed, BorderDotted
type BorderPosition uint8 // BorderInside (1.0x inset), BorderCenter (0.5x), BorderOutside (0x), BorderOverlay (0x, over children)

type Border struct {
	Width      float32
	Sides      [4]float32 // Top, Right, Bottom, Left overrides when non-zero
	Color      Color      // Supports reactive ui.Mix(c, a, b, t)
	Brush      Brush      // Gradient stroke (overrides Color when Active())
	Style      BorderStyle
	Position   BorderPosition
	DashPeriod float32
	DashLen    float32
	DashPhase  float32
}

func Stroke(width float32, col Color) Border
func StrokeSides(top, right, bottom, left float32, col Color) Border
```

::param-field
+++
name = "Border.Position"
type = "ui.BorderPosition"
default = "ui.BorderInside"
lang = "go"
+++
`BorderInside` insets content by `100%` of width; `BorderCenter` by `50%`; `BorderOutside` by `0%` (outside edge); `BorderOverlay` by `0%` and strokes inward **over** children without triggering relayout on width change.
::

::param-field
+++
name = "Border.Color / Brush"
type = "ui.Color / ui.Brush"
lang = "go"
+++
`Color` accepts static colors or reactive `ui.Mix(c, from, to, t)` (composes with `Bind().BorderOpacity`, `Bind().BorderWidth`, `Interactive`, and `Animate`). Active `Brush` overrides `Color`.
::

### `CornerStyle` & `Shadow`

```go [ui_corners_shadow.go]
type CornerStyle uint8
const (
	CornerAuto       CornerStyle = iota // Inherits RootOpts.CornerStyle (defaults to CornerContinuous)
	CornerContinuous                    // G2 continuous-curvature superellipse squircle
	CornerCircular                      // G1 circular arc
	CornerBevel                         // G0 straight chamfer
)

type Shadow struct {
	Color            Color   // Supports reactive ui.Mix(c, a, b, t)
	Blur, Spread     float32 // Active whenever Color visible/reactive and (Blur>0 || Spread!=0 || OffsetX!=0 || OffsetY!=0)
	OffsetX, OffsetY float32
	Inset            bool    // false = outer drop shadow; true = inner shadow
}
```

- Zero-blur `Spread`-only shadows render crisp focus rings without shifting layout. Scale all shadow alphas on L1 via `h.Bind().ShadowOpacity(ch)`.

## Transforms, Isolation, Caching, Clipping & Filters

```go [ui_layers_filters.go]
type ClipMode uint8  // ClipNone, ClipRect, ClipRounded (honors CornerStyle)
type CacheMode uint8 // CacheNone, CacheLayer, CacheScaled
type MaskMode uint8  // MaskNone, MaskAlpha, MaskLuminance, MaskInvertedAlpha

type BlendMode uint8
const (
	BlendNormal BlendMode = iota
	BlendMultiply
	BlendScreen
	BlendOverlay
	BlendDarken
	BlendLighten
	BlendColorDodge
	BlendColorBurn
	BlendHardLight
	BlendSoftLight
	BlendDifference
	BlendExclusion
	BlendHue
	BlendSaturation
	BlendColor
	BlendLuminosity
	BlendPlus
	BlendSrcIn
	BlendDstIn
	BlendSrcOut
	BlendPlusLighter
)

type FilterKind uint8
const (
	FilterKindNone FilterKind = iota
	FilterKindBlur
	FilterKindProgressiveBlur
	FilterKindSaturate
	FilterKindBrightness
	FilterKindContrast
	FilterKindGrayscale
)

type Filter struct { Kind FilterKind; Value, DirX, DirY, StartFrac float32 }
func FilterBlur(radiusDP float32) Filter
func FilterProgressiveBlur(radiusDP, dirX, dirY, startFrac float32) Filter // Zero dir defaults to (0, -1)
func FilterSaturate(factor float32) Filter                                 // 1 = unchanged, 0 = desaturated
func FilterBrightness(factor float32) Filter                               // 1 = unchanged, 0 = black
func FilterContrast(factor float32) Filter                                 // 1 = unchanged
func FilterGrayscale(amount float32) Filter                                // [0, 1]
```

### `Node` Styling, Transform & Compositing Modifiers

| Modifier | Signature | Behavior |
| :--- | :--- | :--- |
| `Bg` / `BgBrush` / `Fg` | `Bg(Color)`, `BgBrush(Brush)`, `Fg(Color)` | Solid background, gradient background, and foreground/text/SVG color. |
| `Border` / `Radius` / `Corners` / `CornerStyle` | `Border(Border)`, `Radius(float32)`, `Corners(tl, tr, br, bl float32)`, `CornerStyle(CornerStyle)` | Stroke and per-corner radii in DIPs. |
| `Shadow` | `Shadow(shadows ...Shadow)` | Attaches one or more analytic shadows (zero args clears shadows). |
| `Opacity` / `Isolate` / `Clip` | `Opacity(float32)`, `Isolate(BlendMode)`, `Clip(ClipMode)` | Subtree opacity `[0, 1]`, isolated blend pass, and descendant clipping. |
| `Cache` | `Cache(mode ...CacheMode)` | Opts subtree into L0 offscreen bitmap caching (`Cache()` = `CacheLayer`; `Cache(CacheScaled)` for `[0.5x, 2.0x]` scaling; `Cache(CacheNone)` disables). See [External Textures and Backends](/reference/graphics/external-textures-and-backends) for RDG cache internals. |
| `Filters` / `BackdropFilters` | `Filters(...Filter)`, `BackdropFilters(...Filter)` | Element filters (auto-isolates subtree) and backdrop filters (RDG ROI pass). |
| `Material` | `Material(Material)` | Attaches `MaterialNativeGlass`, `MaterialFrosted`, or `MaterialShader`. |
| `Translate` / `TranslateX` / `TranslateY` | `Translate(x, y float32)`, `TranslateX(float32)`, `TranslateY(float32)` | 2D DIP translation. |
| `Scale` / `ScaleXY` / `Rotate` | `Scale(float32)`, `ScaleXY(sx, sy float32)`, `Rotate(rad float32)` | 2D scale and radian rotation. Bounded `0 <= scale <= 1.5` stays on native bitmap glyphs; rotation, negative scale, or `> 1.5x` magnification switches descendants to Slug vector curves. |
| `TransformOrigin` / `Transform3D` | `TransformOrigin(ox, oy float32)`, `Transform3D([16]float32)` | Normalized `[0, 1]` transform pivot (default center `0.5, 0.5`) and 4×4 column-major matrix. |
| `ZOrder` | `ZOrder(int32)` | Sibling paint/hit stacking order. |
| `Apply` | `Apply(fns ...func(Node) Node)` | Invokes each non-nil function left-to-right on `h`. Zero heap allocations when passing package-level or non-capturing functions. |
| `Interactive` / `Animate` / `Bind` | See [Motion Reference](/reference/motion/specs-and-channels) | L1 interactive leases, implicit/FLIP animations, and `Channel` bindings. |

## Surface Materials (`ui.Material`)

`ui.Material` is a **268-byte** pointer-free, interface-free value struct (0 heap allocs).

```go [ui_material.go]
type MaterialKind uint8
const (
	MaterialKindNone MaterialKind = iota
	MaterialKindNativeGlass
	MaterialKindFrosted
	MaterialKindShader
)

type GlassClarity uint8
const (
	GlassClarityRegular GlassClarity = iota // Fallback: blur 20 DIP, saturation 1.25x
	GlassClarityClear                       // Fallback: blur 8 DIP, saturation 1.10x
)

type Material struct {
	Kind            MaterialKind
	Tint            Color
	BlurRadius      float32
	Saturation      float32
	BackdropBlur    float32
	Shader          gpu.MaterialHandle
	Tex             [4]gpu.TextureHandle
	Uniforms        [3][4]float32
	UniformChannels [3][4]Channel
}

func MaterialNativeGlass(tint ...Color) Material
func MaterialFrosted(blur float32, tint Color) Material
func MaterialShader(shader gpu.ShaderSource, opts ...ShaderOpts) Material

// Value methods on Material (11 methods):
func (m Material) Clarity() GlassClarity
func (m Material) Interactive() bool
func (m Material) FilterNearest() bool
func (m Material) WithClarity(c GlassClarity) Material         // Auto-updates default BlurRadius/Saturation
func (m Material) WithInteractive(v bool) Material             // macOS 26+ NSGlassEffectView effectIsInteractive
func (m Material) WithTint(c Color) Material
func (m Material) WithBackdropBlur(radius float32) Material
func (m Material) WithFilterNearest(nearest bool) Material
func (m Material) WithTextures(t0, t1, t2, t3 gpu.TextureHandle) Material
func (m Material) WithUniforms(u [3][4]float32) Material
func (m Material) WithUniformChannels(ch [3][4]Channel) Material
```

::param-field
+++
name = "MaterialNativeGlass"
type = "func(tint ...ui.Color) ui.Material"
lang = "go"
+++
When `c.Env().ShowsMaterial == true` (macOS vibrancy/Liquid Glass or Windows 11 Mica/Acrylic), emits a native compositor vibrancy layer carrying `Clarity()` and `Interactive()` and paints only optional `tint`. When `ShowsMaterial == false` (Linux, software, reduced transparency), falls back to GPU backdrop blur (`20 DIP` / `1.25×` sat for `GlassClarityRegular`; `8 DIP` / `1.10×` sat for `GlassClarityClear`) plus an adaptive light/dark translucent tint.
::

::param-field
+++
name = "MaterialShader"
type = "func(shader gpu.ShaderSource, opts ...ui.ShaderOpts) ui.Material"
lang = "go"
+++
Renders an AOT-compiled `gpu.ShaderAsset` (auto-registered lazily on `ui.Root`, cleaned up on `Detach`) or dynamic `gpu.MaterialHandle` as the node's surface, honoring `Radius`/`Corners`/`CornerStyle`. `ui.Shader(c, shader, opts...)` is zero-alloc sugar over `ui.Box(c).Material(ui.MaterialShader(shader, opts...))`.
::

## Desktop Environment (`ui.Env` — All 19 Properties) & `env_cascade`

### `ui.Env`, `EnvPreferences` & `TitleBar`

Calling `c.Env()` returns a `ui.Env` snapshot and automatically subscribes the active `Scope`/`Memo`/`For` scope.

```go [ui_env.go]
type TitleBar struct { Height, Left, Right, Bottom int }

type EnvPreferences struct {
	ReduceMotion       bool
	ReduceTransparency bool
	HighContrast       bool
	TextScale          float64
}

type Env struct {
	Dark              bool
	Preferences       EnvPreferences
	Locale            string
	RightToLeft       bool
	UIFont            string
	Active            bool
	Focused           bool
	Occluded          bool
	AccessibilityOn   bool
	HideWindowButtons bool
	WideGamut         bool
	Scale             float64
	RefreshPeriod     time.Duration
	ContentCorners    float64
	ShowsMaterial     bool
	TitleBar          TitleBar
}
```

| # | Property | Type | Meaning |
| :-: | :--- | :--- | :--- |
| 1 | `Dark` | `bool` | Active dark-mode state (OS or `sys/theme.SetSource`). |
| 2 | `Preferences.ReduceMotion` | `bool` | OS reduced-motion accessibility setting (overridable via `RootOpts.ReducedMotion`). |
| 3 | `Preferences.ReduceTransparency` | `bool` | OS reduced-transparency setting. |
| 4 | `Preferences.HighContrast` | `bool` | OS high-contrast mode flag (also readable via `c.HighContrast()`). |
| 5 | `Preferences.TextScale` | `float64` | OS accessibility text scale factor (also readable via `c.TextScale()`). |
| 6 | `Locale` | `string` | Active BCP-47 locale tag (e.g. `"en-US"`, `"ar-SA"`). |
| 7 | `RightToLeft` | `bool` | Active RTL direction from OS / `i18n` locale. |
| 8 | `UIFont` | `string` | Platform system UI font family name. |
| 9 | `Active` | `bool` | Native active window appearance (stays `true` while a child flyout holds focus). |
| 10 | `Focused` | `bool` | Whether this surface currently receives keyboard input. |
| 11 | `Occluded` | `bool` | Whether the window is completely occluded by other windows. |
| 12 | `AccessibilityOn` | `bool` | Whether a screen reader or assistive client is attached. |
| 13 | `HideWindowButtons` | `bool` | Mirrors `WindowOptions.HideWindowButtons`. |
| 14 | `WideGamut` | `bool` | Whether backing surface supports Display P3 / wide-gamut output. |
| 15 | `Scale` | `float64` | Backing display DPI scale factor (`1.0`, `2.0`, etc.). |
| 16 | `RefreshPeriod` | `time.Duration` | Display frame interval (e.g., `8.33ms` on 120 Hz ProMotion). |
| 17 | `ContentCorners` | `float64` | Window corner radius in DIPs for concentric inner rounding (`max(r - inset, minR)`). |
| 18 | `ShowsMaterial` | `bool` | Whether native OS vibrancy/glass is visible behind this surface. |
| 19 | `TitleBar` | `TitleBar` | `{Height, Left, Right, Bottom}` control insets in DIPs for `TitleBarHidden` / `TitleBarHiddenInset`. |

### Subtree Environment Cascade (`env_cascade`)

| Helper / Key | Type | Cascade Behavior |
| :--- | :--- | :--- |
| `ui.WithDisabled(c, disabled, body)` / `ui.EnvDisabled()` | `EnvKey[bool]` | Disables descendant interactive nodes and `kit/*` controls (`h.IsDisabled()` checks both explicit `.Disabled` and `EnvDisabled`). |
| `ui.WithFg(c, col, body)` / `ui.EnvFg()` | `EnvKey[Color]` | Default foreground color for descendant `Text`, `Textf`, `TextSource`, `RichText`, and `SVG`. |
| `ui.WithTextStyle(c, style, body)` / `ui.EnvTextStyle()` | `EnvKey[TextStyle]` | Merges non-zero `TextStyle` fields (`Family`, `Size`, `Weight`, `Italic`, `LineHeight`, `LetterSpacing`, `Features`, `Lang`, `TabSize`) over inherited `EnvTextStyle`. |

## Invariants & Anti-Patterns

::callout
+++
type = "warning"
title = "Styling, caching, and cascade sharp corners"
+++
1. **`ui.Color{}` is unset/inherit; use `ui.Transparent()` to clear:** Passing `ui.Color{}` (`IsZero() == true`) leaves default tints or inherited colors intact.
2. **`.Radius()` / `.Corners()` do NOT clip children:** Add `.Clip(ui.ClipRounded)` whenever child images or fills must clip to the rounded or squircle contour.
3. **Never paint an opaque `.Bg(...)` over `MaterialNativeGlass` / `MaterialFrosted`:** Check `c.Env().ShowsMaterial` and pass a translucent tint to the material constructor instead.
4. **`WithTextStyle` cannot unset `Italic: true`:** Because `mergeTextStyleOver` only merges truthy `over.Italic`, a nested `WithTextStyle(c, TextStyle{Italic: false}, ...)` leaves inherited `Italic == true` untouched. Use `ui.Provide(c, ui.EnvTextStyle(), explicitStyle, body)` or `text.Span{FontStyle: text.StyleNormal}` to force upright text inside an italic subtree.
5. **Respect `c.Env().TitleBar` insets on hidden title bars:** Pad custom title bars by `TitleBar.Left`/`Right` and size height to at least `TitleBar.Height` so interactive buttons never overlap OS traffic lights or window controls.
6. **Avoid capturing closures inside `Node.Apply` in hot loops:** Pass package-level or non-capturing `func(ui.Node) ui.Node` functions to `h.Apply(...)` inside `ui.For`/`ui.ForN` rows for `0 allocs/op`.
7. **Always assign `ui.Visual` returns:** `ui.Visual` is an immutable value type (`v = v.Bg(...)`), unlike `ui.Node`.
8. **Avoid `h.Cache()` on animated interiors or rotated/backdrop subtrees:** Rotation, nested `BackdropFilters`, or `> 4096×4096` px auto-bypass the cache; mutating interior content every frame causes cache thrashing (watch `CachedLayerMisses`).
::

## Debugging & Verification Hooks

- **Live `etch ctl` probes:** Sample rendered colors and owning nodes with `go tool etch ctl pixel <x> <y>` and `go tool etch ctl xray`, check layer cache hits/misses and RDG passes via `go tool etch ctl perf`, and capture visual output with `go tool etch ctl screenshot --out /tmp/check.png`. See [CTL Reference](/reference/tooling/ctl).
- **Headless `uitest` verification:** Toggle appearance and accessibility overrides via `tv.SetDark(true)`, `tv.SetHighContrast(true)`, `tv.OverrideEnv(uitest.EnvOverride{...})`, and verify rendering parity via `tv.AssertGolden(...)` (`ETCH_UPDATE_GOLDENS=1`). See [UITest Reference](/reference/tooling/uitest).
- **L0 backend & caching internals:** See [External Textures and Backends Reference](/reference/graphics/external-textures-and-backends).

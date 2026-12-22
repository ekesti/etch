+++
title = "Pure-Go SVG Reference (gfx/svg & ui.SVG)"
nav_title = "SVG (gfx/svg)"
description = "Exhaustive API reference for ekesti.dev/etch/gfx/svg (Parse, ParseBasic, NewDoc, Path, StrokeStyle, ExpandStroke cache, Paint, Align) and ui.SVG (SVGOpts, EnvFg/Interactive color cascade, zero-opacity culling)."
+++

# Pure-Go SVG Reference (`gfx/svg` & `ui.SVG`)

`ekesti.dev/etch/gfx/svg` :badge[L0]{variant="important"} :badge[CGO_ENABLED=0]{variant="accent"} :badge[Goroutine-safe]{variant="tip"} · `ekesti.dev/etch/ui` :badge[L2]{variant="info"} · [Canvas, Images, and SVG Guide](/guides/graphics-and-shaders/canvas-images-and-svg)

Zero-dependency pure-Go SVG parser, CSS cascade, programmatic vector document builder, and GPU curve emitter. Compiled `*svg.Doc` values are immutable and safe to share across windows, sizes, themes, and goroutines.

## Decision Matrix

| Need | API | Overhead / Behavior |
| :--- | :--- | :--- |
| Full SVG assets with `<style>`, `@media (prefers-color-scheme: dark)`, `<text>`, `<marker>`, `<use>`, `<clipPath>`, gradients | `svg.Parse` / `svg.MustParse` | Runs full XML DOM + CSS selector cascade; compiles light and optional dark IR op streams. |
| UI icon packs (presentation attrs + inline `style=""`, no `<style>`/`<text>`/`<marker>`) | `svg.ParseBasic` / `svg.MustParseBasic` | Skips stylesheet/text/marker evaluation for faster startup parsing. |
| Code-generated icon sets or procedural vectors (zero XML) | `svg.NewDoc` / `svg.NewDocWith` | Compiles `DocOp` slices directly into `*svg.Doc` with zero XML parsing; supports `DarkOps` and `CurrentColorPaint`. |
| Displaying an icon/illustration in a UI tree | `ui.SVG(c, doc, opts...)` | Zero steady-state allocs; auto-inherits `ui.EnvFg()` / `.Fg()`, supports L1 `Mix`/`Interactive`/`Animate` color binding, and auto-attaches `text.System`. |
| Drawing an SVG or raw paths inside custom 2D graphics | `cv.DrawSVG(doc, dst, opts...)` / `cv.FillPath` / `cv.StrokePath` | Emits directly into a retained `*ui.Canvas` segment; see [Geometry, Canvas, and Images](/reference/graphics/geom-and-canvas). |

---

## `gfx/svg` — Document Parsing and Programmatic Construction

### Parsing and Construction

```go [gfx_svg_doc.go]
type Doc struct { /* unexported; immutable & goroutine-safe */ }

// XML parsing (parse once at init or in background, share everywhere):
func Parse(data []byte) (*Doc, error)
func MustParse(data []byte) *Doc       // panics on error
func ParseBasic(data []byte) (*Doc, error)
func MustParseBasic(data []byte) *Doc  // panics on error

// Programmatic *Doc construction (zero XML parsing):
func NewDoc(w, h float32, ops ...DocOp) *Doc // viewBox (0,0,w,h), AlignXMidYMid, AspectMeet
func NewDocWith(cfg DocConfig, ops ...DocOp) *Doc

type DocConfig struct {
	ViewBox     geom.RectF  // defaults to (0, 0, Width, Height) when W <= 0 || H <= 0
	Width       float32     // defaults to ViewBox.W when <= 0
	Height      float32     // defaults to ViewBox.H when <= 0
	Align       Align       // zero value = AlignXMidYMid
	MeetOrSlice MeetOrSlice // zero value = AspectMeet
	DarkOps     []DocOp     // optional @media (prefers-color-scheme: dark) op stream
}

// Inspection & emission methods on *Doc:
func (d *Doc) Size() (w, h float32)
func (d *Doc) ViewBox() geom.RectF
func (d *Doc) OpCount() int
func (d *Doc) PathCount() int
func (d *Doc) HasText() bool
func (d *Doc) UsesColorScheme() bool
func (d *Doc) UsesCurrentColor() bool
func (d *Doc) Unsupported() []string // sorted, deduplicated unsupported constructs
func (d *Doc) FitTransform(bounds geom.RectF, opts DrawOptions) geom.Transform2D
func (d *Doc) Emit(dst geom.RectF, opts DrawOptions, fn func(op *Op))
func (d *Doc) EmitWith(m geom.Transform2D, opts DrawOptions, fn func(op *Op))
```

### Programmatic Ops and Paints (`DocOp`, `DocPaint`)

```go [gfx_svg_build.go]
type DocPaint struct {
	Color        [4]float32 // premultiplied RGBA when CurrentColor == false
	CurrentColor bool       // resolves from DrawOptions.CurrentColor at emit time
	Opacity      float32    // [0, 1]; zero defaults to 1 unless HasOpacity == true
	HasOpacity   bool
}

func CurrentColorPaint() DocPaint
func CurrentColorPaintAlpha(alpha float32) DocPaint
func SolidPaint(premulRGBA [4]float32) DocPaint

type DocOp struct {
	Kind       OpKind
	Path       Path
	FillRule   FillRule
	Stroke     StrokeStyle
	NonScaling bool // SVG vector-effect="non-scaling-stroke"
	Paint      DocPaint
	Transform  geom.Transform2D
	Rect       geom.RectF
	Radii      [4]float32
	Opacity    float32
}

func FillOp(path Path, paint DocPaint, rule ...FillRule) DocOp // defaults to FillNonZero
func StrokeOp(path Path, style StrokeStyle, paint DocPaint) DocOp
func TransformOp(m geom.Transform2D) DocOp
func PopTransformOp() DocOp
func OpacityOp(opacity float32) DocOp
func PopOpacityOp() DocOp
func ClipRectOp(rect geom.RectF, radii ...[4]float32) DocOp
func PopClipOp() DocOp
```

---

## Emission, Text Shaping, and Cached Stroke Expansion

```go [gfx_svg_emit.go]
type FitMode uint8

const (
	FitContain FitMode = iota
	FitCover
	FitFill
	FitNone
	FitScaleDown
)

type TextStyle struct {
	Family        string
	Size          float32
	Weight        int
	Italic        bool
	LetterSpacing float32
}

type TextShaper interface {
	Layout(content string, style TextStyle) *text.Layout
}

func NewTextSystemShaper(sys *text.System) TextShaper // nil if sys == nil

type DrawOptions struct {
	CurrentColor         [4]float32 // premultiplied RGBA (defaults to opaque black if zero & !HasCurrentColor)
	HasCurrentColor      bool
	OverrideColor        [4]float32 // monochrome tint replacing all paints (preserving relative alpha)
	HasOverride          bool
	Dark                 bool       // select compiled dark-scheme IR when present
	Fit                  FitMode    // default FitContain
	AlignX, AlignY       float32    // placement in [0, 1] when HasAlign == true (default 0.5)
	HasAlign             bool
	StrokeWidth          float32    // when > 0, overrides stroked op widths in viewBox/document units
	PreserveDynamicPaint bool       // keeps alpha-0 currentColor (or overridden) solid ops for L1 animation
	TextShaper           TextShaper // nil skips <text> while still emitting all vector paths
}

type OpKind uint8

const (
	OpPushTransform OpKind = iota
	OpPopTransform
	OpPushClip
	OpPopClip
	OpPushOpacity
	OpPopOpacity
	OpFillPath
	OpStrokePath
	OpDrawText
)

// *Op is pooled and reused across Emit / EmitWith callback invocations — never retain it.
type Op struct {
	Kind       OpKind
	Transform  geom.Transform2D
	Rect       geom.RectF
	Radii      [4]float32
	Opacity    float32
	Path       Path
	FillRule   FillRule
	Stroke     StrokeStyle
	Paint      Paint
	TextX      float32
	TextY      float32
	TextLayout *text.Layout
}

// ExpandStroke expands an OpStrokePath into a filled contour Path.
// When emitted from a *Doc, results are cached per op and float32 width bits
// on the owning *Doc: lock-free atomic read on hit (0 allocs across all dest sizes),
// bounded at 8 distinct widths/op with round-robin eviction.
func (op *Op) ExpandStroke() Path
```

---

## Paths, Primitives, and Strokes

```go [gfx_svg_path_stroke.go]
type PathOp uint8

const (
	PathMove PathOp = iota
	PathLine
	PathQuad
	PathCubic
	PathClose
)

type FillRule uint8

const (
	FillNonZero FillRule = iota
	FillEvenOdd
)

type PathCmd struct {
	Op     PathOp
	X0, Y0 float32
	X1, Y1 float32
	X2, Y2 float32
}

// Path stores immutable compiled commands, tight local bounds, and a 64-bit FNV-1a geometric hash.
type Path struct { /* unexported */ }

func WrapPath(cmds []PathCmd) Path
func (p Path) Empty() bool
func (p Path) Len() int
func (p Path) At(i int) PathCmd
func (p Path) Bounds() geom.RectF
func (p Path) Hash() uint64
func (p Path) ExpandStroke(st StrokeStyle) Path

type PathBuilder struct { /* unexported */ }

func (b *PathBuilder) MoveTo(x, y float32)
func (b *PathBuilder) LineTo(x, y float32)
func (b *PathBuilder) QuadTo(cx, cy, x, y float32)
func (b *PathBuilder) CubicTo(c1x, c1y, c2x, c2y, x, y float32)
func (b *PathBuilder) Close()
func (b *PathBuilder) Rect(x, y, w, h float32)
func (b *PathBuilder) Circle(cx, cy, r float32)
func (b *PathBuilder) Commands() []PathCmd
func (b *PathBuilder) Build() Path // equivalent to WrapPath(b.Commands())

// SVG 1.1 path data & shape constructors:
func ParsePath(d string) ([]PathCmd, error) // supports M/m, L/l, H/h, V/v, C/c, S/s, Q/q, T/t, A/a, Z/z
func MustParsePath(d string) []PathCmd
func RectPath(x, y, w, h, rx, ry float32) []PathCmd
func CirclePath(cx, cy, r float32) []PathCmd
func EllipsePath(cx, cy, rx, ry float32) []PathCmd
func LinePath(x1, y1, x2, y2 float32) []PathCmd
func PolyPath(points string, closed bool) ([]PathCmd, error)
func PathBounds(cmds []PathCmd) geom.RectF

// Stroke geometry expansion:
type LineCap uint8  // CapButt (0), CapRound, CapSquare
type LineJoin uint8 // JoinMiter (0), JoinRound, JoinBevel

type StrokeStyle struct {
	Width      float32
	MiterLimit float32 // values < 1 default to 4
	Cap        LineCap
	Join       LineJoin
	DashArray  []float32
	DashOffset float32
}

// NeedsStrokeExpansion reports true when Width > 0 and either DashArray is active
// or Cap != CapRound || Join != JoinRound.
func NeedsStrokeExpansion(st StrokeStyle) bool
func ExpandStroke(cmds []PathCmd, st StrokeStyle) []PathCmd
```

---

## Paints, Gradients, Aspect Ratio, and Transforms

```go [gfx_svg_paint_transform.go]
type PaintKind uint8      // PaintSolid, PaintLinearGradient, PaintRadialGradient
type GradientSpread uint8 // SpreadPad, SpreadRepeat, SpreadReflect
type GradientInterp uint8 // InterpSRGB, InterpLinearRGB

type PaintStop struct {
	Offset float32
	Color  [4]float32 // premultiplied RGBA
}

// Paint holds up to 8 resolved stops inline (0 allocs on currentColor gradient resolution).
type Paint struct {
	Kind         PaintKind
	Color        [4]float32 // premultiplied RGBA
	CurrentColor bool       // true when resolved from SVG currentColor
	AlphaScale   float32    // relative element/paint opacity weight in [0, 1]
	Spread       GradientSpread
	Interp       GradientInterp
	P0, P1       [2]float32
	InnerRadius  float32
	Radius       float32
	Transform    geom.Transform2D
}

func (p Paint) StopCount() int
func (p Paint) StopAt(i int) PaintStop
func (p Paint) LinearEndpoints() (p0, p1 [2]float32)                 // shape-local DIPs, preserves perpendicularity
func (p Paint) RadialCircle() (center [2]float32, innerR, outerR float32)

// Aspect ratio & transform helpers:
type Align uint8

const (
	AlignXMidYMid Align = iota
	AlignNone
	AlignXMinYMin
	AlignXMidYMin
	AlignXMaxYMin
	AlignXMinYMid
	AlignXMaxYMid
	AlignXMinYMax
	AlignXMidYMax
	AlignXMaxYMax
)

type MeetOrSlice uint8 // AspectMeet (0), AspectSlice

func ParsePreserveAspectRatio(s string) (Align, MeetOrSlice, bool)
func ViewBoxTransform(vb, dst geom.RectF, align Align, mos MeetOrSlice) geom.Transform2D
func ParseTransform(s string) (geom.Transform2D, error) // matrix, translate, scale, rotate(deg [cx cy]), skewX, skewY
```

### Supported vs Omitted SVG Constructs (`Doc.Unsupported()`)

`Doc.Unsupported()` returns a sorted, deduplicated list of constructs found in the XML/CSS input that `gfx/svg` intentionally omits during `Emit`:

- **Omitted elements:** `<filter>`, `<mask>`, `<pattern>`, `<foreignobject>`, `<image>`, `<textpath>`, `<switch>`.
- **Skipped in `ParseBasic`:** `<style>`, `<text>`, and `<marker>` (use `svg.Parse` when these are present).
- **CSS constructs:** `var()` custom properties and unsupported CSS selectors/at-rules are recorded in `Doc.Unsupported()` rather than failing parse.

---

## `ui.SVG`, `ui.SVGOpts`, Color Cascade, and Zero-Opacity Culling

`ekesti.dev/etch/ui` :badge[L2]{variant="info"} :badge[UI thread only]{variant="warning"}

```go [ui_svg.go]
func SVG(c *Ctx, doc *svg.Doc, opts ...SVGOpts) Node

type SVGOpts struct {
	Width, Height      float32
	CurrentColor, Tint Color
	StrokeWidth        float32
	Dark               bool
	Fit                svg.FitMode
	Alt, TestID        string
}
```

### `ui.SVGOpts` Fields

::param-field
+++
name = "Width / Height"
type = "float32"
lang = "go"
default = "doc.Size()"
+++
Target box dimensions in DIPs. Setting only `Width` or only `Height` preserves `doc.Size()`'s aspect ratio (falling back to square when `doc` has no natural aspect ratio); setting neither uses `doc.Size()` directly.
::

::param-field
+++
name = "CurrentColor / Tint"
type = "ui.Color"
lang = "go"
default = "ui.Color{} (unset)"
+++
`CurrentColor` resolves SVG `currentColor` paints (leaving explicit multi-color paints and non-`currentColor` gradient stops intact). Non-zero `Tint` overrides **all** paints in the SVG to a monochrome color while preserving per-shape relative alpha.
::

::param-field
+++
name = "StrokeWidth"
type = "float32"
lang = "go"
default = "0 (compiled widths)"
+++
When `> 0`, overrides stroked op widths in viewBox/document units without mutating `*svg.Doc` (cached per op on `*svg.Doc` via `(*svg.Op).ExpandStroke()`, up to 8 widths/op).
::

::param-field
+++
name = "Dark"
type = "bool"
lang = "go"
default = "false"
+++
Selects the compiled `@media (prefers-color-scheme: dark)` IR (or `DocConfig.DarkOps`) when `doc.UsesColorScheme()` is true. Typically pass `c.Env().Dark`.
::

::param-field
+++
name = "Fit"
type = "svg.FitMode"
lang = "go"
default = "svg.FitContain"
+++
Controls aspect-ratio fitting (`FitContain`, `FitCover`, `FitFill`, `FitNone`, `FitScaleDown`). `FitCover` and `AspectSlice` automatically push/pop a destination clip.
::

::param-field
+++
name = "Alt / TestID"
type = "string"
lang = "go"
default = '""'
+++
When either is non-empty, attaches `ui.Access{Role: input.RoleImage, Label: Alt, TestID: TestID}`.
::

### Color Precedence and L1 GPU Color Binding

`ui.SVG` diffs `(doc, opts)` in place with zero steady-state allocations and resolves colors in strict precedence order:

1. **`opts.Tint`** (monochrome override across every shape, preserving relative alpha)
2. **`opts.CurrentColor`** (resolves `currentColor` paints only)
3. **`.Fg(col)` or inherited ambient `ui.EnvFg()`** (automatically copied onto the node when both `opts.Tint` and `opts.CurrentColor` are zero; resolves `currentColor` paints)
4. **Opaque black** (`[0, 0, 0, 1]`)

**L1 zero-rebuild color animation (`ui/emit_node.go` + `internal/rt/svg_raster.go`):**

- Dynamic `ui.Mix` colors on `opts.Tint`, `opts.CurrentColor`, `.Fg()`, or ambient `ui.EnvFg()` bind directly to contiguous `ParamEntry` slots in L1 (deduplicated per distinct `paintAlpha * curOp` bucket within `1e-4`), updating at display refresh rate with **zero L2 rebuilds**.
- `.Interactive(ui.Interactive{Hover/Press/Focus: ui.Visual{}.Fg(...)})` binds an L1 interactive color lease automatically whenever neither `opts.Tint` nor `opts.CurrentColor` already carries an explicit dynamic `ui.Mix`.
- `.Animate(ui.Anim{Props: ui.AnimFg | ...})` animates SVG foreground transitions on L1 when no explicit `ui.Mix` expression is bound.
- Explicit non-`currentColor` shapes and gradients stay static unless `opts.Tint` is set.

### Zero-Opacity Culling Contract

| Stage | Condition | Behavior |
| :--- | :--- | :--- |
| Compile-time (`svg.Parse` / `NewDoc`) | `display="none"`, `opacity <= 0`, `visibility="hidden" \| "collapse"` on shapes, or `DocPaint` with `Opacity <= 0` / zero premul `Color` | Entire element or op is omitted from the compiled `*svg.Doc` IR (0 emitted ops). |
| Static emit (`Doc.Emit` / `Canvas.DrawSVG`) | Resolved solid RGBA is `[0, 0, 0, 0]` or effective `curOp <= 0` and `PreserveDynamicPaint == false` | Operation is culled; 0 GPU curve items emitted. |
| Dynamic L1 emit (`ui.SVG` with `Mix`, `Interactive.Fg`, or `Animate` `AnimFg`) | Initial resolved color has alpha `0`, `AlphaScale > 0`, and paint is `currentColor` (or any solid op under `Tint`) | `ui.SVG` sets `DrawOptions.PreserveDynamicPaint = true` so the GPU item and `ParamEntry` slot are preserved — allowing smooth L1 fade-ins from `alpha = 0` with **zero L2 rebuilds**. |

---

## Hard Invariants and Anti-Patterns

::callout
+++
type = "warning"
title = "SVG parsing, emission, and tinting traps"
+++
- **Parse once, never per build:** Call `svg.MustParse` / `svg.MustParseBasic` / `svg.NewDoc` in package `var` init or a cached asset map — never inside a `func(*ui.Ctx)` builder.
- **Never retain `*svg.Op`:** `Doc.Emit` and `Doc.EmitWith` pool and reuse the same `*svg.Op` pointer across visitor callbacks. Copy any fields you need before returning.
- **`opts.Tint` beats `.Interactive{Hover: Visual{}.Fg(...)}`:** If `opts.Tint` carries a `ui.Mix` (or static tint), it overrides `currentColor`/`.Fg()`. For hover-colorable monochrome icons, author the SVG with `fill="currentColor"` / `stroke="currentColor"` and style with `.Fg(...)` + `.Interactive(...)` instead of `opts.Tint`.
- **`StrokeWidth` is in viewBox/document units:** `SVGOpts.StrokeWidth` overrides stroke widths before viewBox scaling (matching `svg.DrawOptions.StrokeWidth`). Non-scaling strokes (`vector-effect="non-scaling-stroke"` or `DocOp.NonScaling`) divide by the active transform scale.
- **Check `doc.Unsupported()` in tests for designer assets:** Unsupported elements (`<filter>`, `<mask>`, `<pattern>`, `<image>`) are silently omitted at render time rather than failing `Parse`; assert `len(doc.Unsupported()) == 0` in unit tests for critical icons.
::

## Debugging and Verification Hooks

- **Inspect vector curve counts and colors:** `go tool etch ctl xray` reports active `CurveTable` shapes/segments; `go tool etch ctl pixel <x> <y>` identifies `KindCurve` hits and sampled premultiplied RGBA.
- **Test dark-scheme SVGs live:** `go tool etch ctl env dark on` / `off` switches `c.Env().Dark` at runtime (ensure `SVGOpts{Dark: c.Env().Dark}` is wired).
- **Headless SVG parity & query tests (`ui/uitest`):** Set `SVGOpts{TestID: "icon-star", Alt: "Star"}` to query via `tv.FindByTestID("icon-star")` or `tv.FindByRole(input.RoleImage)` and pixel-check via `uitest.BackendSoftware` + `tv.AssertGolden(t, "icon_star")`.

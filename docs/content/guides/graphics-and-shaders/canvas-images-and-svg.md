+++
title = "Canvas, Images, and SVG"
nav_title = "Canvas, Images, and SVG"
description = "Retained 2D ui.Canvas drawing, 128 MiB LRU GPU image cache with UploadImage and ui.Task + ui.Image, pure-Go gfx/svg vector compilation, and gfx/geom primitives."
+++

# Canvas, Images, and SVG

Three graphics workflows :badge[L0]{variant="important"} :badge[L2]{variant="info"} alongside declarative `ui.Node` nodes, all sharing DIP-space primitives from `ekesti.dev/etch/gfx/geom`:
- **`ui.Canvas`** (retained 2D) — encodes GPU primitives into a per-node retained scene segment (`Node.Draw`, `Node.DrawOver`).
- **`ui.Image`** (128 MiB LRU) — decoded raster bitmaps managed by Etch's per-surface `ImageCache` (pair with `ui.Task` + `c.Resources().UploadImage` for async decoding).
- **`ui.SVG` / `gfx/svg`** (pure Go) — zero-dependency SVG parser, CSS cascade, and GPU curve emitter.

## Geometry (`gfx/geom`)

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `geom.Point` | `struct { X, Y float64 }` | 2D point in DIPs. |
| `geom.Size` | `struct { W, H float64 }` | 2D extent in DIPs. |
| `geom.Insets` | `struct { Top, Right, Bottom, Left float64 }` | Edge insets in DIPs. |
| `geom.RectF` | `struct { X, Y, W, H float64 }` | Fractional rectangle in DIPs. |
| `geom.Transform2D` | `[6]float32` (`[a, b, c, d, tx, ty]`) | 2D affine matrix `(x, y) → (ax+cy+tx, bx+dy+ty)`. |

### `RectF` and `Transform2D` Methods

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `RectF.Contains` | `(x, y float64) bool` | Half-open `[X, X+W) × [Y, Y+H)`. |
| `RectF.Empty` | `() bool` | `true` when `W <= 0 \|\| H <= 0`. |
| `RectF.Center` | `() geom.Point` | `(X + W*0.5, Y + H*0.5)`. |
| `RectF.Inset` | `(in geom.Insets) geom.RectF` | Shrinks by `in`, clamping `W`/`H` at `0`. |
| `RectF.Intersect` | `(other geom.RectF) geom.RectF` | Overlap, or zero `RectF{}` if disjoint. |
| `RectF.Union` | `(other geom.RectF) geom.RectF` | Bounding rect ignoring empty inputs. |
| `RectF.Offset` | `(dx, dy float64) geom.RectF` | Translates by `(dx, dy)`. |
| `Identity` / `Translate` / `Scale` / `Rotate` | `(args) geom.Transform2D` | Constructors (`Rotate` takes radians). |
| `Transform2D.Mul` / `Invert` | `(other)` / `() (Transform2D, bool)` | Matrix composition and inverse. |
| `Transform2D.Apply` / `TransformRect` | `(x, y float32)` / `(r RectF) RectF` | Point mapping and tight axis-aligned AABB. |
| `IsAxisAligned` / `IsUnitTranslation` | `() bool` | Fast-path predicates. |

## Retained Drawing (`ui.Canvas`)

Unchanged nodes reuse their retained scene segment with zero callback invocations. Passing `nil` detaches the callback and frees its segment.

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `Node.Draw` | `(fn func(*ui.Canvas, geom.RectF)) ui.Node` | Renders **before** children (after node bg/border). Use `ui.Box(c).Draw(fn)` for a standalone canvas box. |
| `Node.DrawOver` | `(fn func(*ui.Canvas, geom.RectF)) ui.Node` | Renders **after** children inside node clip/layer. |

### Zero-Layout Redraws (`Ref.RequestDraw`)

For live waveforms, charts, or crosshairs whose bounds don't change, bind a `ui.Ref` and call `ref.RequestDraw()` (goroutine-safe; skips builder and layout):

```go [waveform.go]
func WaveformPanel(c *ui.Ctx, samples *AtomicSamples) ui.Node {
	canvasRef := ui.Use[ui.Ref](c)

	return ui.Box(c).Draw(func(cv *ui.Canvas, r geom.RectF) {
		cv.PushClip(r)
		defer cv.PopClip()

		cv.FillRoundedRect(r, [4]float32{8, 8, 8, 8}, ui.RGBA(0.08, 0.09, 0.12, 1))

		var pb svg.PathBuilder
		pts := samples.Snapshot()
		for i, v := range pts {
			x := float32(r.X) + float32(i)/float32(max(len(pts)-1, 1))*float32(r.W)
			y := float32(r.Y+r.H*0.5) - v*float32(r.H*0.4)
			if i == 0 {
				pb.MoveTo(x, y)
			} else {
				pb.LineTo(x, y)
			}
		}
		cv.StrokePath(pb.Build(), svg.StrokeStyle{
			Width: 2,
			Cap:   svg.CapRound,
			Join:  svg.JoinRound,
		}, ui.RGBA(0.35, 0.78, 1.0, 1))
	}).Ref(canvasRef).Size(ui.Fill, ui.Px(140))
}
```

### `ui.Canvas` Reference

Frame state: `cv.Now() time.Duration` (monotonic timestamp), `cv.Scale() float32` (display scale factor). Always balance every `Push*` with `defer cv.Pop*()`.

#### State Stacks

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `PushTranslate` / `PushScale` / `PushRotate` | `(dx, dy)` / `(sx, sy)` / `(rad float32)` | Push transform; balance with `PopTransform()`. |
| `PushTransform` / `PopTransform` | `(m geom.Transform2D)` / `()` | Push/pop arbitrary affine matrix. |
| `PushClip` / `PopClip` | `(r geom.RectF)` / `()` | Axis-aligned rectangular clip. |
| `PushRoundedClip` | `(r geom.RectF, radii [4]float32)` | Per-corner `[TL, TR, BR, BL]` clip (uniform radii use fast SDF). |
| `PushOpacity` / `PopOpacity` | `(opacity float32)` / `()` | Multiplies per-draw alpha inline (zero offscreen layer). |
| `PushLayer` / `PopLayer` | `(opacity float32, blend ui.BlendMode)` / `()` | Isolated compositing layer (TBDR tile SRAM or IMR L2 scratch). |
| `PunchHole` | `(dst geom.RectF, radii [4]float32)` | Clears `dst` to transparent via `BlendDstIn` to reveal OS vibrancy/native views. |

Supported `ui.BlendMode` values: `BlendNormal`, `BlendMultiply`, `BlendScreen`, `BlendOverlay`, `BlendDarken`, `BlendLighten`, `BlendColorDodge`, `BlendColorBurn`, `BlendHardLight`, `BlendSoftLight`, `BlendDifference`, `BlendExclusion`, `BlendHue`, `BlendSaturation`, `BlendColor`, `BlendLuminosity`, `BlendPlus`, `BlendSrcIn`, `BlendDstIn`, `BlendSrcOut`, `BlendPlusLighter`.

::callout{type="tip" title="PushOpacity vs. PushLayer"}
Use `PushOpacity` whenever shapes don't overlap — zero offscreen render target. Use `PushLayer` only when overlapping shapes must flatten before blending.
::

#### Primitives, Vectors, Text and Textures

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `FillRect` | `(r geom.RectF, col ui.Color)` | Solid (optionally transformed) rectangle. |
| `FillRoundedRect` | `(r geom.RectF, radii [4]float32, col ui.Color)` | Analytic circular SDF rounded rectangle. |
| `FillCircle` | `(cx, cy, radius float32, col ui.Color)` | Analytic circle. |
| `FillBrush` | `(r geom.RectF, radii [4]float32, br ui.Brush)` | Linear, radial, or conic gradient (`SpreadPad`/`Repeat`/`Reflect`, `MixOklab`/`SRGB`). |
| `Border` | `(r geom.RectF, radii [4]float32, width float32, col ui.Color)` | Uniform analytic rounded stroke. |
| `Shadow` | `(r geom.RectF, radii [4]float32, sh ui.Shadow)` | Outer or inner (`Inset: true`) analytic shadow. |
| `Line` | `(p0, p1 [2]float32, width float32, col ui.Color)` | Straight segment (diagonal uses rotated rect). |
| `FillPath` | `(p svg.Path, rule svg.FillRule, col ui.Color)` | GPU curve fill (`FillNonZero` / `FillEvenOdd`); interned by 64-bit `p.Hash()`. |
| `FillPathBrush` | `(p svg.Path, rule svg.FillRule, br ui.Brush)` | Gradient-filled vector path via curve alpha mask. |
| `StrokePath` | `(p svg.Path, st svg.StrokeStyle, col ui.Color)` | Expands stroke (`p.ExpandStroke`) and fills contour on GPU. |
| `DrawSVG` | `(doc *svg.Doc, dst geom.RectF, opts ...svg.DrawOptions)` | Emits compiled `*svg.Doc` (auto-attaches root's `text.System` shaper). |
| `DrawText` | `(x, y float32, layout *text.Layout, col ui.Color)` | Draws shaped layout (atlas for body sizes, outlines for large display). |
| `DrawTextColored` | `(x, y float32, l *text.Layout, def ui.Color, spans []ui.TextColorSpan)` | Per-rune foreground spans (O(log N) binary search when sorted/disjoint). |
| `DrawImage` | `(dst geom.RectF, img gpu.ImageHandle, uv geom.RectF, tint ui.Color, radius float32)` | Zero `uv` = full `{0,0,1,1}`; zero `tint` = white. |
| `DrawTexture` | `(dst geom.RectF, tex gpu.TextureHandle, uv geom.RectF, tint ui.Color, radius float32, filterNearest bool)` | Draws external texture with linear or nearest filtering. |
| `DrawShader` | `(dst geom.RectF, shader gpu.ShaderSource, opts ...ui.ShaderOpts)` | Draws AOT `ShaderAsset` or `MaterialHandle` with uniforms and `Tex0..Tex3`. |

::callout{type="note" title="Squircle and bevel corners inside Canvas"}
`FillRoundedRect` and `PushRoundedClip` use circular SDF arcs. For `CornerContinuous` (squircle) or `CornerBevel`, apply `CornerStyle` + `Clip(ui.ClipRounded)` on the host `ui.Node`, or draw an `svg.Path`.
::

## Images and 128 MiB LRU Cache

Every surface owns an `ImageCache` capped at **128 MiB** (`DefaultImageCacheBudget`) and **65,535** `uint16` slots. Both `c.Resources()` (safe across frames) and `*ui.Root` expose:

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `UploadImage` | `(img image.Image) (gpu.ImageHandle, error)` | Converts to premultiplied RGBA8 (zero-copy fast path for packed `*image.RGBA` at `(0,0)`). |
| `UploadImageBytes` | `(w, h int, data []byte, fmt gpu.TextureFormat) (gpu.ImageHandle, error)` | Tightly packed `RGBA8Premul`/`BGRA8Premul` (`len(data) == w*h*4`). |
| `UpdateImage` | `(h gpu.ImageHandle, img image.Image) error` | Replaces pixels of an existing handle in place (same dimensions & RGBA8Premul) with zero GPU texture reallocation or L2 rebuilds; marks the surface dirty and wakes rendering. |
| `UpdateImageBytes` | `(h gpu.ImageHandle, w, hgt int, data []byte, fmt gpu.TextureFormat) error` | Replaces tightly packed pixel bytes of an existing handle in place (same dimensions & format) across Metal, Vulkan, D3D12, and Software without changing `h`. |
| `DeleteImage` | `(h gpu.ImageHandle) bool` | Frees handle slot from `ImageCache`. |

::callout{type="warning" title="Two UploadImage lifecycle traps"}
1. Calling `root.UploadImage` before `etch.NewWindow` attaches `root.Content()` fails with `errViewNotAttached`.
2. Never retain `*ui.Ctx` across frames — capture `res := c.Resources()` for `ui.Use` disposers. Never call `UploadImage` unconditionally inside a builder.
::

### Embedded Assets (`//go:embed`) and Async Loading

Blank-import `_ "image/png"` / `_ "image/jpeg"` for `image.Decode`.

:::tabs{group="embed-image" label="Embedded image loading strategy"}
::tab{label="ui.Task + ui.Image (Recommended)" value="async" badge="Auto Cleanup"}
Decode off the UI thread with `ui.Task`, upload via goroutine-safe `c.Resources().UploadImage`, and release the `ImageCache` handle deterministically in a `ui.Use[T]` `Dispose()` hook on unmount:

```go [assets/logo.go]
//go:embed logo.png
var logoPNG []byte

type asyncLogo struct {
	res    ui.Resources
	handle ui.State[gpu.ImageHandle]
	failed ui.State[bool]
}

func (a *asyncLogo) Dispose() {
	if h := a.handle.Peek(); h.Valid() && a.res != nil {
		a.res.DeleteImage(h)
	}
}

func AppLogo(c *ui.Ctx) ui.Node {
	res := c.Resources()
	st := ui.Use[asyncLogo](c)
	st.res = res

	ui.Task(c, "embed:logo", func(ctx context.Context) {
		img, _, err := image.Decode(bytes.NewReader(logoPNG))
		if err != nil || ctx.Err() != nil {
			st.failed.Set(true)
			return
		}
		h, err := res.UploadImage(img)
		if err != nil {
			st.failed.Set(true)
			return
		}
		if ctx.Err() != nil {
			res.DeleteImage(h)
			return
		}
		if prev := st.handle.Peek(); prev.Valid() {
			res.DeleteImage(prev)
		}
		st.handle.Set(h)
	})

	return ui.Box(c).Size(ui.Px(96), ui.Px(96)).Body(func() {
		ui.Scope(c, func(c *ui.Ctx) {
			if h := st.handle.Get(c); h.Valid() {
				ui.Image(c, h, ui.ImageOpts{
					Width:  96,
					Height: 96,
					Fit:    ui.ImageFitContain,
					Alt:    "Application logo",
				})
				return
			}
			if st.failed.Get(c) {
				ui.Box(c).Fill().Center().Body(func() { ui.Text(c, "Failed") })
				return
			}
			ui.Box(c).Fill().Radius(10).Bg(ui.RGBA(1, 1, 1, 0.06))
		})
	})
}
```
::
::tab{label="Preload After NewWindow" value="preload" badge="Frame 1"}
```go [main.go]
//go:embed hero.png
var heroPNG []byte

func openMainWindow() {
	heroHandle := ui.NewState[gpu.ImageHandle](gpu.ImageHandle{})
	root := ui.New(func(c *ui.Ctx) {
		if h := heroHandle.Get(c); h.Valid() {
			ui.Image(c, h, ui.ImageOpts{Width: 320, Height: 180, Fit: ui.ImageFitCover})
		}
	})

	win, err := etch.NewWindow(etch.WindowOptions{
		Title: "Gallery", Width: 800, Height: 600, Content: root.Content(),
	})
	if err != nil {
		log.Fatal(err)
	}

	if img, _, err := image.Decode(bytes.NewReader(heroPNG)); err == nil {
		if h, uerr := root.UploadImage(img); uerr == nil {
			heroHandle.Set(h)
			win.OnClosed(func() { root.DeleteImage(h) })
		}
	}
}
```
::
:::

### `ui.ImageOpts` and `ui.ImageFit`

::param-field{name="Width / Height" type="float32" default="0"}
Target box size in DIPs.
::

::param-field{name="Fit" type="ui.ImageFit" default="ui.ImageFitContain"}
`ImageFitContain`, `ImageFitCover` (crops via UV), `ImageFitFill`, `ImageFitNone`, or `ImageFitScaleDown`.
::

::param-field{name="Radius" type="float32" default="0"}
Uniform corner radius in DIPs.
::

::param-field{name="Tint" type="ui.Color" default="zero"}
Zero leaves pixels untinted.
::

::param-field{name="Alt" type="string" default="\"\""}
Attaches `ui.Access{Role: input.RoleImage, Label: Alt}`.
::

## Pure-Go SVG (`gfx/svg` and `ui.SVG`)

`ekesti.dev/etch/gfx/svg` compiles SVG XML — or programmatic Go vector ops (`svg.NewDoc` / `svg.NewDocWith`) — into a flat, immutable, goroutine-safe `*svg.Doc` for zero-alloc emission onto the GPU curve pipeline:

```lineform
title "Pure-Go gfx/svg Compilation & GPU Curve Emission"

row gap=2 align=center {
  xml: box "SVG XML" detail="Embedded via //go:embed bytes"
  dom: box "DOM Parser" detail="Zero-dependency pure-Go XML DOM parser"
  css: box "CSS Cascade" detail="Full Parse runs cascade; ParseBasic skips <style>, <text>, <marker>"
  doc: box "*svg.Doc IR" accent detail="Flat, immutable, goroutine-safe IR; parse once at init and share across windows"
  gpu: store "CurveTable" fill=solid detail="Zero-alloc curve command emission onto the GPU pipeline"
}

xml -> dom style=signal
dom -> css style=signal
css -> doc style=signal
doc -> gpu style=signal
```

```go [icon_button.go]
//go:embed icons/sparkle.svg
var sparkleSVGBytes []byte

var sparkleIcon = svg.MustParseBasic(sparkleSVGBytes)

func IconButton(c *ui.Ctx, accent ui.Color) ui.Node {
	return ui.Box(c).PadAll(8).Body(func() {
		// Inherits ambient ui.EnvFg() automatically; override with .Fg(), .Interactive(), or .Animate().
		ui.SVG(c, sparkleIcon, ui.SVGOpts{
			Width: 20, Height: 20, StrokeWidth: 1.75, Fit: svg.FitContain, Alt: "Enhance",
		}).Fg(accent).Interactive(ui.Interactive{
			Hover: ui.Visual{}.Fg(ui.Hex(0xFFFFFF)),
		})
	})
}
```

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `svg.Parse` / `MustParse` | `(data []byte) (*svg.Doc, error)` | Full SVG: `<style>`, `@media (prefers-color-scheme: dark)`, `<text>`, `<marker>`, `<use>`, `<clipPath>`, gradients. |
| `svg.ParseBasic` / `MustParseBasic` | `(data []byte) (*svg.Doc, error)` | Fast icon path: presentation attributes + inline `style=""` only. |
| `svg.NewDoc` / `NewDocWith` | `(w, h float32, ops ...DocOp) *Doc` | Programmatic `*svg.Doc` builder (zero XML parsing) from `FillOp`, `StrokeOp`, `TransformOp`, `OpacityOp`, `ClipRectOp`, and `DocConfig` (optional `ViewBox`, `Align`, `DarkOps`). |
| `Doc.Size` / `ViewBox` | `() (w, h float32)` / `() geom.RectF` | Intrinsic dimensions and resolved `viewBox`. |
| `Doc.UsesCurrentColor` / `UsesColorScheme` / `HasText` | `() bool` | Feature flags for tinting, dark IR, and text shaping. |
| `Doc.OpCount` / `PathCount` | `() int` | Compiled IR stats. |
| `Doc.Unsupported` | `() []string` | Sorted list of omitted constructs (`<filter>`, `<mask>`, `<pattern>`, `<foreignobject>`, `<image>`, `<textpath>`, `<switch>`, `var()`). |
| `(*svg.Op).ExpandStroke` | `() svg.Path` | Concurrency-safe, bounded (8 widths/op) cached stroke expansion on the owning `*svg.Doc` (0 allocs on hit across all dest sizes; used automatically by `ui.SVG` and `Canvas.DrawSVG`). |

### `ui.SVGOpts` and Color Cascade

`ui.SVG` diffs `doc` and `opts` in place with zero steady-state allocations. Color precedence is `opts.Tint` > `opts.CurrentColor` > `.Fg()` / ambient `ui.EnvFg()` > opaque black:
- **Ambient `ui.EnvFg()` and `.Fg()`:** When `opts.Tint` and `opts.CurrentColor` are unset (`Color{}`), `ui.SVG` inherits `ui.EnvFg()` (overridable via `.Fg(col)`). Both map to `DrawOptions.CurrentColor`, so multi-color SVGs keep explicit paints intact.
- **L1 GPU color binding:** Dynamic `ui.Mix` colors (on `Tint`, `CurrentColor`, `.Fg()`, or `EnvFg()`), `.Interactive(ui.Interactive{Hover/Press/Focus: ui.Visual{}.Fg(...)})`, and `.Animate(ui.Anim{...})` `Fg` transitions animate directly on the GPU with zero L2 rebuilds.

::param-field{name="Width / Height" type="float32" default="doc.Size()"}
Setting one preserves aspect ratio; setting neither uses `doc.Size()` (default `300×150` if unspecified).
::

::param-field{name="CurrentColor / Tint" type="ui.Color" default="zero"}
`CurrentColor` resolves CSS `currentColor` (overrides `.Fg()` / `ui.EnvFg()`); non-zero `Tint` overrides all paints preserving alpha.
::

::param-field{name="StrokeWidth" type="float32" default="0"}
When `> 0`, overrides stroked op widths in viewBox/document units without mutating `*svg.Doc` (forwarded to `svg.DrawOptions.StrokeWidth`; `0` keeps compiled widths).
::

::param-field{name="Dark" type="bool" default="false"}
Selects the compiled `@media (prefers-color-scheme: dark)` IR (or `DocConfig.DarkOps`) when present.
::

::param-field{name="Fit" type="svg.FitMode" default="svg.FitContain"}
`FitContain`, `FitCover`, `FitFill`, `FitNone`, or `FitScaleDown`.
::

::param-field{name="Alt / TestID" type="string" default="\"\""}
Accessibility label and `ui/uitest` selector ID.
::

### Programmatic `*svg.Doc`, Paths and Strokes

For icon libraries or procedural vectors, construct `*svg.Doc` directly in Go with zero XML parsing and share it across windows and sizes:

```go [paths.go]
var checkIcon = svg.NewDoc(24, 24,
	svg.StrokeOp(
		svg.WrapPath(svg.MustParsePath("M 4 12 L 10 18 L 20 6")),
		svg.StrokeStyle{Width: 2, Cap: svg.CapRound, Join: svg.JoinRound},
		svg.CurrentColorPaint(),
	),
)

var pb svg.PathBuilder
pb.MoveTo(10, 40)
pb.CubicTo(30, 5, 70, 5, 90, 40)
pb.Close()
curve := pb.Build() // precomputes Bounds() and 64-bit Hash()

rounded := svg.WrapPath(svg.RectPath(0, 0, 80, 40, 8, 8))
ring := svg.WrapPath(svg.CirclePath(40, 40, 24))
```

`svg.StrokeStyle` supports caps (`CapButt`/`Round`/`Square`), joins (`JoinMiter`/`Round`/`Bevel`), `MiterLimit`, `DashArray`, and `DashOffset`. Inside `ui.SVG` and `Canvas.DrawSVG`, stroke contours are expanded lazily and cached per op and stroke width on `*svg.Doc` (`(*svg.Op).ExpandStroke()`, up to 8 widths/op, goroutine-safe). For standalone `Canvas.StrokePath` calls on static complex paths, precompute `expanded := path.ExpandStroke(st)` once and draw with `cv.FillPath(expanded, svg.FillNonZero, col)`.

+++
title = "Canvas, Images, and SVG"
nav_title = "Canvas, Images, and SVG"
description = "Mental models and runnable recipes for retained 2D ui.Canvas drawing with Ref.RequestDraw, 128 MiB LRU ImageCache async decoding and in-place updates, and pure-Go gfx/svg icons."
+++

# Canvas, Images, and SVG

Three graphics workflows :badge[L0]{variant="important"} :badge[L2]{variant="info"} complement declarative `ui.Node` chrome, all sharing pure-Go DIP primitives from `ekesti.dev/etch/gfx/geom`:

- **`ui.Canvas`** — retained immediate-mode 2D drawing inside `Node.Draw` / `Node.DrawOver`, redrawable without layout via `Ref.RequestDraw()`.
- **`ui.Image`** — decoded raster bitmaps backed by each surface's **128 MiB** LRU `ImageCache` (pair with `ui.Task` + `c.Resources().UploadImage` and `ui.Use[T].Dispose()`).
- **`ui.SVG` and `gfx/svg`** — zero-dependency pure-Go SVG parser, CSS cascade, programmatic `svg.NewDoc` builder, and GPU curve emitter.

For exhaustive symbol tables (`gfx/geom`, `ui.Canvas` stacks and 16 draw ops, `ui.ImageOpts`, `ImageCache` residency tiers, `gfx/svg`, and `ui.SVGOpts`), see [Geometry, Canvas, and Images Reference](/reference/graphics/geom-and-canvas) and [Pure-Go SVG Reference](/reference/graphics/svg).

## Retained 2D Drawing (`ui.Canvas`)

Unlike a traditional immediate-mode canvas that repaints every frame, Etch records `Node.Draw` (painted **before** children) and `Node.DrawOver` (painted **after** children inside the node's clip and layer) into a **per-node retained scene segment**. While the node is unchanged, Etch replays that GPU segment at zero CPU cost and never invokes your callback.

When live data changes without changing bounds — audio waveforms, telemetry sparklines, CAD cursors — bind a `*ui.Ref` and call **`ref.RequestDraw()`** from any goroutine. Etch re-runs *only* that node's draw hooks and splices its updated segment straight into `GPUScene`, bypassing L2 builders and layout completely.

### Live Waveform Recipe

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

### Practical `Canvas` Habits

- **Prefer `PushOpacity` over `PushLayer`:** `PushOpacity` multiplies premultiplied alpha inline at zero offscreen RT cost; reserve `PushLayer(opacity, blend)` for overlapping shapes that must flatten together or use one of the 21 non-normal `ui.BlendMode`s.
- **Balance every stack push with `defer`:** Pair every `PushTransform` / `PushTranslate` / `PushScale` / `PushRotate`, `PushClip` / `PushRoundedClip`, `PushOpacity`, and `PushLayer` with `defer cv.Pop*()`.
- **Corner contour caveat:** `FillRoundedRect` and `PushRoundedClip` use circular SDF arcs. For G2 continuous squircles (`CornerContinuous`) or `CornerBevel`, apply `.CornerStyle(...)` + `.Clip(ui.ClipRounded)` on the host `ui.Node`, or fill an `svg.Path`.
- **Pre-expand static complex strokes:** `Canvas.StrokePath` calls `p.ExpandStroke(st)` on each redraw. For static complex paths redrawn frequently via `RequestDraw()`, precompute `expanded := path.ExpandStroke(st)` once and emit `cv.FillPath(expanded, svg.FillNonZero, col)`.

See [Geometry, Canvas, and Images Reference](/reference/graphics/geom-and-canvas) for all `gfx/geom` methods and all 16 `ui.Canvas` primitives.

## Images and the 128 MiB LRU `ImageCache`

Every surface owns an `ImageCache` capped at **128 MiB** (`DefaultImageCacheBudget`) and **65,535** `uint16` generational slots. Always perform image decoding off the UI thread with `ui.Task`, upload through the goroutine-safe `c.Resources()` facade, and free handles deterministically in a `ui.Use[T]` `Dispose()` hook. For fixed-size CPU bitmaps that refresh continuously (spectrograms, live previews), call **`UpdateImage`** or **`UpdateImageBytes`** to replace pixels in place with **zero GPU texture reallocations and zero L2 rebuilds**.

### Embedded Assets (`//go:embed`) and Async Loading

Blank-import `_ "image/png"` / `_ "image/jpeg"` for stdlib `image.Decode`:

:::tabs{group="embed-image" label="Embedded image loading strategy"}
::tab{label="ui.Task + ui.Image (Recommended)" value="async" badge="Auto Cleanup"}
Decode off the UI thread with `ui.Task`, upload via goroutine-safe `c.Resources().UploadImage`, and release the handle deterministically on unmount:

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
Upload synchronously right after `etch.NewWindow` attaches `root.Content()` when you want a hero asset ready on Frame 1:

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

::callout
+++
type = "warning"
title = "Two UploadImage lifecycle traps"
+++
1. Calling `root.UploadImage*` **before** `etch.NewWindow` attaches `root.Content()` fails with `errViewNotAttached`.
2. Never retain `*ui.Ctx` across frames or call `UploadImage` unconditionally inside a builder — capture `res := c.Resources()` for `ui.Task` and `ui.Use[T].Dispose()`.
::

## Pure-Go SVG (`gfx/svg` and `ui.SVG`)

`ekesti.dev/etch/gfx/svg` compiles SVG XML (`svg.Parse` / `svg.ParseBasic`) or zero-XML programmatic Go ops (`svg.NewDoc` / `svg.NewDocWith`) into a flat, immutable, goroutine-safe `*svg.Doc` IR. Parse once at package initialization and share the `*svg.Doc` across every window, theme, and DPI scale:

```lineform inspector
@title "Pure-Go gfx/svg Compilation & Per-Frame GPU Curve Emission"
@port_labels

@style compile_w { style=signal color=blue }
@style emit_w { style=signal color=cyan }

row gap=2.3 align=center {
  comp: group "1 · Startup / Init" badge="IMMUTABLE" padding=0.5 {
    col gap=1.1 align=stretch {
      src: box "SVG XML / NewDoc" sub="//go:embed · ops" detail="Embedded SVG bytes or zero-XML programmatic svg.NewDoc / NewDocWith"
      parse: box "DOM & CSS Cascade" sub="Parse / ParseBasic" detail="Parse evaluates <style>, dark @media, <text>, <marker>; ParseBasic skips them for icons"
      src#s -> parse#n id=w_parse use=compile_w
    }
  }
  doc: box "*svg.Doc IR" accent fill=dots sub="Immutable\n8w cache" size=[7.6, 5.8] ports=[
    { id="in", side=w, label="IR", along=0.5 },
    { id="emit", side=e, label="Emit", along=0.3 },
    { id="hash", side=e, label="Hash", along=0.7 }
  ] detail="Goroutine-safe across windows & DPI; (*svg.Op).ExpandStroke caches up to 8 widths/op lock-free"
  emit: group "2 · Per-Frame Emit" badge="ZERO-ALLOC" padding=0.5 {
    col gap=1.0 align=stretch {
      node: box "ui.SVG Cascade" color=cyan sub="Tint > Cur > EnvFg" detail="Supports L1 Mix, Interactive.Fg, and Animate AnimFg with 0 L2 rebuilds"
      tbl: store "CurveTable" sub="64-bit Path.Hash()" detail="Interns quadratic & cubic curve contours once across instances"
      gpu: store "GPUScene Curves" fill=solid sub="Zero-alloc GPU emit" detail="Zero-opacity static ops cull; dynamic L1 preserves alpha-0 fade-ins"
      node#s -> tbl#n id=w_intern use=emit_w
      tbl#s -> gpu#n id=w_gpu style=signal
    }
  }
}

comp.parse#e -> doc.in id=w_ir use=compile_w
doc.emit -> emit.node#w id=w_emit use=emit_w
doc.hash --> emit.tbl#w id=w_hash style=dashed color=cyan

dim comp#w .. doc#e "Compile once (package init)" offset=-1.8 color=blue
dim doc#w .. emit#e "Per-frame L1 -> L0 emit" offset=1.5 color=cyan

@step "1. Compile Once -> *svg.Doc IR" focus=[comp.src, comp.parse, doc] wires=[w_parse, w_ir] caption="Parse //go:embed XML (Parse/ParseBasic) or build Go ops once into an immutable, cross-window *svg.Doc with a lock-free 8-width stroke cache."
@step "2. L1 Color Cascade & 64-Bit Interning" focus=[doc, emit.node, emit.tbl] wires=[w_emit, w_hash, w_intern] caption="ui.SVG resolves Tint > CurrentColor > EnvFg on L1 (0 L2 rebuilds) and interns curve contours by 64-bit Path.Hash() in CurveTable."
@step "3. Zero-Alloc GPUScene Emission" focus=[emit.tbl, emit.gpu] wires=[w_gpu] caption="Emits flat GPU curves directly into GPUScene; static zero-opacity ops cull while PreserveDynamicPaint keeps L1 fade-ins alive."
```

### Themed Icon Button with L1 Hover Color

`ui.SVG` automatically inherits ambient `ui.EnvFg()` (overridable via `.Fg(col)`). Precedence is **`opts.Tint` > `opts.CurrentColor` > `.Fg()` / `ui.EnvFg()` > opaque black**. Because `.Fg()` maps to `currentColor`, multi-color illustrations keep explicit fills untouched while monochrome icons animate hover/focus colors directly on L1 with zero L2 rebuilds:

```go [icon_button.go]
//go:embed icons/sparkle.svg
var sparkleSVGBytes []byte

var sparkleIcon = svg.MustParseBasic(sparkleSVGBytes)

func IconButton(c *ui.Ctx, accent ui.Color) ui.Node {
	return ui.Box(c).PadAll(8).Body(func() {
		ui.SVG(c, sparkleIcon, ui.SVGOpts{
			Width: 20, Height: 20, StrokeWidth: 1.75, Fit: svg.FitContain, Alt: "Enhance",
		}).Fg(accent).Interactive(ui.Interactive{
			Hover: ui.Visual{}.Fg(ui.Hex(0xFFFFFF)),
		})
	})
}
```

### Programmatic `*svg.Doc` and `PathBuilder`

For icon libraries or procedural vector shapes, skip XML parsing altogether with `svg.NewDoc` / `svg.NewDocWith`:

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

Inside `ui.SVG` and `Canvas.DrawSVG`, stroke contours expand lazily and cache per op and stroke width on `*svg.Doc` (`(*svg.Op).ExpandStroke()`, bounded at **8 widths/op**, lock-free atomic read on hit). For full `gfx/svg` APIs, `Doc.Unsupported()` checks, and zero-opacity culling (`PreserveDynamicPaint`), see the [Pure-Go SVG Reference](/reference/graphics/svg).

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

When live data changes without changing bounds — audio waveforms, telemetry sparklines, CAD cursors — bind a `*ui.Ref` and call **`ref.RequestDraw()`** from any goroutine. Etch re-runs *only* that node's draw hooks and splices its updated segment straight into `GPUScene`, bypassing L2 builders and layout completely:

```lineform
@title "ui.Canvas Retained Segment & Ref.RequestDraw() Zero-Layout Redraw"

col gap=1.5 align=center {
  row gap=2.2 align=stretch {
    normal: group "Normal State Update" badge="FULL L2" {
      col gap=0.9 align=stretch {
        st: box "State.Set" sub="Marks Scope dirty"
        bld: box "L2 Build & Layout" sub="Reconcile + measure"
      }
    }
    fast: group "Live Canvas Redraw" accent badge="0 LAYOUT" {
      col gap=0.9 align=stretch {
        req: box "Ref.RequestDraw()" accent sub="Goroutine-safe" detail="Enqueues pending draw without touching UI tree or key index"
        cb: box "Draw / DrawOver" fill=dots sub="Re-encodes 1 node" detail="Runs only this node's canvas callbacks against cached layout rect"
      }
    }
  }
  seg: box "Retained Scene Segment -> GPUScene" fill=solid sub="Replayed at 0 CPU cost on idle frames" detail="Unchanged nodes skip callbacks; dirty segment updates only its local GPU range"
}

normal.st#s -> normal.bld#n
normal.bld#s -> seg#n
fast.req#s -> fast.cb#n style=signal accent
fast.cb#s -> seg#n "patch segment" style=signal accent
```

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

Every surface owns an `ImageCache` capped at **128 MiB** (`DefaultImageCacheBudget`) and **65,535** `uint16` generational slots. Always perform image decoding off the UI thread with `ui.Task`, upload through the goroutine-safe `c.Resources()` facade, and free handles deterministically in a `ui.Use[T]` `Dispose()` hook. For fixed-size CPU bitmaps that refresh continuously (spectrograms, live previews), call **`UpdateImage`** or **`UpdateImageBytes`** to replace pixels in place with **zero GPU texture reallocations and zero L2 rebuilds**:

```lineform
@title "ImageCache 128 MiB LRU, Async ui.Task Decode & In-Place UpdateImage"

col gap=1.5 align=center {
  task: box "ui.Task (Off-UI)" sub="image.Decode PNG/JPEG" detail="Decodes compressed bytes without stalling the UI thread"
  row gap=2.0 align=center {
    upd: box "UpdateImage*" color=green sub="Same W×H & format" detail="Swaps pixel payload in place -> InvalidateResources() (0 L2 rebuilds)"
    cache: store "ImageCache\n128 MiB LRU" accent fill=dots sub="65,535 slots" detail="Copies tightly packed premul RGBA8/BGRA8; trims by residency tier"
    widget: box "ui.Image" fill=solid sub="ImageFit UV crop" detail="Reads State[ImageHandle] inside narrow ui.Scope"
  }
  disp: box "ui.Use.Dispose()" color=yellow sub="DeleteImage(h) via c.Resources()" detail="Deterministic unmount cleanup via retained c.Resources()"
}

task#s -> cache#n "UploadImage*" style=signal
upd#e -> cache#w "version++" style=signal color=green
cache#e -> widget#w "State.Set(h)" style=signal
disp#n -> cache#s "free slot" style=dashed color=yellow
```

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

```lineform
@title "Pure-Go gfx/svg Compilation & GPU Curve Emission"

col gap=1.5 align=stretch {
  comp: group "1 · Compile Once (Startup / Package Init)" badge="IMMUTABLE IR" {
    row gap=2.2 align=stretch {
      src: box "SVG XML / NewDoc" sub="//go:embed or Go ops" detail="Embedded SVG bytes or programmatic svg.NewDoc / NewDocWith"
      parse: box "DOM & CSS Cascade" sub="Parse vs ParseBasic" detail="Parse evaluates <style>, dark @media, <text>, <marker>; ParseBasic skips them for icons"
      doc: box "*svg.Doc IR" accent fill=dots sub="Immutable · 8w cache" detail="Share across windows; (*svg.Op).ExpandStroke caches up to 8 widths/op lock-free"
    }
  }
  emit: group "2 · Emit Per Frame (L1 Color Cascade → L0 GPU)" badge="ZERO-ALLOC" {
    row gap=2.2 align=stretch {
      gpu: store "GPUScene Curves" fill=solid sub="Zero-alloc emit" detail="Zero-opacity static ops cull; dynamic L1 preserves alpha-0 fade-ins"
      tbl: store "CurveTable" sub="64-bit Path.Hash()" detail="Interns quadratic/cubic curve contours once across instances"
      node: box "ui.SVG Color Cascade" color=cyan sub="Tint > Cur > EnvFg" detail="Supports L1 Mix, Interactive.Fg, and Animate AnimFg with 0 L2 rebuilds"
    }
  }
}

comp.src#e -> comp.parse#w style=signal
comp.parse#e -> comp.doc#w style=signal
comp.doc#s -> emit.node#n "Emit / StrokeWidth" style=signal
emit.node#w -> emit.tbl#e "intern paths" style=signal
emit.tbl#w -> emit.gpu#e style=signal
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

+++
title = "Geometry, Canvas, and Images Reference"
nav_title = "Geom, Canvas & Images"
description = "Exhaustive API reference for ekesti.dev/etch/gfx/geom, retained ui.Canvas state stacks and draw primitives, Ref.RequestDraw, ui.Image, ImageOpts, UploadImage*/UpdateImage*, and the 128 MiB LRU ImageCache."
+++

# Geometry, Canvas, and Images Reference

`ekesti.dev/etch/gfx/geom` :badge[L0]{variant="important"} :badge[Leaf]{variant="tip"} · `ekesti.dev/etch/ui` :badge[L2]{variant="info"} :badge[UI thread only]{variant="warning"} · [Canvas, Images, and SVG Guide](/guides/graphics-and-shaders/canvas-images-and-svg)

Complete symbol reference for Etch's DIP-space geometry types (`gfx/geom`), retained immediate-mode 2D drawing (`ui.Canvas`), and raster image upload/display (`ui.Image` and the **128 MiB** LRU `ImageCache`).

## Decision Matrices

### When to Choose `ui.Node` vs `ui.Canvas` vs `ui.Image`

| Requirement | Choose | Why |
| :--- | :--- | :--- |
| Rounded boxes, squircles/bevels, borders, gradients, shadows, backdrop blur | `ui.Node` styling modifiers | Native `CornerContinuous`/`CornerBevel` SDF, L1 `Bind()`/`Interactive`/`Animate`, automatic hit-testing and a11y. |
| Waveforms, charts, vector paths, crosshairs, custom compositing | `Node.Draw` / `Node.DrawOver` (`*ui.Canvas`) | Retained per-node scene segment; `ref.RequestDraw()` redraws without running builders or layout. |
| Decoded PNG/JPEG/WebP photos, thumbnails, avatars | `ui.Image` + `UploadImage` / `UploadImageBytes` | 128 MiB per-surface LRU `ImageCache` with pinning, residency trimming, and `ImageFit` UV calculation. |
| CPU-updated bitmap at fixed dimensions (e.g. live spectrogram, tile buffer) | `UpdateImage` / `UpdateImageBytes` | Replaces pixel bytes in place with **zero GPU texture reallocation and zero L2 rebuilds**. |
| Hardware video, camera capture, YCbCr (NV12/I420), zero-copy GPU handles | `ui.Texture` + `RegisterTexture` | See [External Textures and Backends](/reference/graphics/external-textures-and-backends). |

### `Canvas.PushOpacity` vs `Canvas.PushLayer`

| Operation | Offscreen RT? | Semantics | Use When |
| :--- | :---: | :--- | :--- |
| `PushOpacity(alpha)` | **No** (0 RT cost) | Multiplies each emitted draw's premultiplied RGBA inline (`curOp *= clamp01(alpha)`). | Non-overlapping shapes, faded gridlines, tinted annotations. |
| `PushLayer(alpha, blend)` | **Yes** (TBDR tile SRAM ≤ depth 4, else IMR scratch/per-group RT) | Renders children into an isolated target, then composites once with `alpha` and `blend`. | Overlapping shapes that must flatten without double-blending, or non-`BlendNormal` blend modes. |

---

## `gfx/geom` — Pure-Go 2D Geometry

`ekesti.dev/etch/gfx/geom` :badge[L0]{variant="important"} :badge[Leaf]{variant="tip"} :badge[Goroutine-safe]{variant="tip"}

Zero-dependency stdlib geometry primitives in logical DIPs (`+X` right, `+Y` down) shared across every Etch tier (`Imports: math` only).

### Full API Surface

```go [gfx_geom.go]
type Point struct{ X, Y float64 }
type Size struct{ W, H float64 }
type Insets struct{ Top, Right, Bottom, Left float64 }
type RectF struct{ X, Y, W, H float64 }

func (r RectF) Contains(x, y float64) bool   // half-open: x >= X && y >= Y && x < X+W && y < Y+H
func (r RectF) Empty() bool                  // r.W <= 0 || r.H <= 0
func (r RectF) Center() Point                // (X + W*0.5, Y + H*0.5)
func (r RectF) Inset(in Insets) RectF        // shrinks by in; clamps W, H >= 0
func (r RectF) Intersect(other RectF) RectF  // overlap, or zero RectF{} if empty/disjoint
func (r RectF) Union(other RectF) RectF      // bounding rect; returns the other if either is empty
func (r RectF) Offset(dx, dy float64) RectF  // translates by (dx, dy)

// Transform2D stores a 2D affine matrix [a, b, c, d, tx, ty] mapping
// (x, y) -> (a*x + c*y + tx, b*x + d*y + ty).
type Transform2D [6]float32

func Identity() Transform2D                  // {1, 0, 0, 1, 0, 0}
func Translate(tx, ty float32) Transform2D   // {1, 0, 0, 1, tx, ty}
func Scale(sx, sy float32) Transform2D       // {sx, 0, 0, sy, 0, 0}
func Rotate(rad float32) Transform2D         // {cos, sin, -sin, cos, 0, 0} (radians)

func (t Transform2D) Mul(other Transform2D) Transform2D   // t * other
func (t Transform2D) Invert() (Transform2D, bool)         // false when |det| < 1e-12 or Inf
func (t Transform2D) Apply(x, y float32) (float32, float32)
func (t Transform2D) IsAxisAligned() bool                 // b == 0 && c == 0 && a >= 0 && d >= 0
func (t Transform2D) IsUnitTranslation() bool             // unit scale, no rot/skew within 1e-4
func (t Transform2D) TransformRect(r RectF) RectF         // tight axis-aligned AABB (fast path when IsAxisAligned)
```

---

## `ui.Canvas` — Retained 2D Drawing

`ekesti.dev/etch/ui` :badge[L2]{variant="info"} :badge[UI thread only]{variant="warning"}

`Canvas` is a reusable scene-graph encoder passed to `Node.Draw` and `Node.DrawOver`. Unchanged nodes reuse their retained scene segment across frames with zero callback invocations. Passing `nil` detaches the callback and releases its segment.

### Host Node Hooks and Zero-Layout Redraws

| Symbol | Signature | Thread Rule | Behavior |
| :--- | :--- | :--- | :--- |
| `Node.Draw` | `func (h Node) Draw(fn func(*Canvas, geom.RectF)) Node` | :badge[UI thread only]{variant="warning"} | Renders **before** `h`'s children (after node `Bg`/`Border`). Use `ui.Box(c).Draw(fn)` for standalone canvases. |
| `Node.DrawOver` | `func (h Node) DrawOver(fn func(*Canvas, geom.RectF)) Node` | :badge[UI thread only]{variant="warning"} | Renders **after** `h`'s children, still inside `h`'s clip/layer/transform. |
| `(*Ref).RequestDraw` | `func (r *Ref) RequestDraw()` | :badge[Goroutine-safe]{variant="tip"} | Re-runs only the bound node's `Draw`/`DrawOver` callbacks and commits its retained segment; skips L2 builders and layout completely. |

### Frame State Queries

| Method | Signature | Behavior |
| :--- | :--- | :--- |
| `Now` | `func (c *Canvas) Now() time.Duration` | Monotonic frame timestamp from the owning `*ui.Root`. |
| `Scale` | `func (c *Canvas) Scale() float32` | Physical-to-DIP display scale factor (`>= 1`; defaults to `1`). |

### State Stacks and Hole Punching

Every `Push*` call must be balanced with its matching `Pop*` before the draw callback returns (prefer `defer cv.Pop*()`).

| Method | Signature | Pop Pair | Behavior |
| :--- | :--- | :--- | :--- |
| `PushTransform` | `(m geom.Transform2D)` | `PopTransform()` | Composes arbitrary local 2D affine matrix `m`. |
| `PushTranslate` | `(dx, dy float32)` | `PopTransform()` | Shorthand for `PushTransform(geom.Translate(dx, dy))`. |
| `PushScale` | `(sx, sy float32)` | `PopTransform()` | Shorthand for `PushTransform(geom.Scale(sx, sy))`. |
| `PushRotate` | `(rad float32)` | `PopTransform()` | Shorthand for `PushTransform(geom.Rotate(rad))` (radians). |
| `PushClip` | `(r geom.RectF)` | `PopClip()` | Axis-aligned rectangular clip (`PushRoundedClip(r, [4]float32{})`). |
| `PushRoundedClip` | `(r geom.RectF, radii [4]float32)` | `PopClip()` | Per-corner `[TL, TR, BR, BL]` circular clip; uniform radii set `ClipFlagUniform` for fast SDF evaluation. |
| `PushOpacity` | `(opacity float32)` | `PopOpacity()` | Multiplies inline draw opacity (`curOp *= clamp01(opacity)`); **zero offscreen RT**. |
| `PushLayer` | `(opacity float32, blend BlendMode)` | `PopLayer()` | Pushes isolated compositing layer (`Opacity: clamp01(opacity)`, `Blend: blend`). |
| `PunchHole` | `(dst geom.RectF, radii [4]float32)` | *(self-contained)* | Clears `dst` (optionally rounded via `MaskInvertedAlpha`) to transparent `RGBA(0,0,0,0)` via `BlendDstIn` to reveal OS vibrancy or embedded native views. |

Supported `ui.BlendMode` constants (21 modes): `BlendNormal`, `BlendMultiply`, `BlendScreen`, `BlendOverlay`, `BlendDarken`, `BlendLighten`, `BlendColorDodge`, `BlendColorBurn`, `BlendHardLight`, `BlendSoftLight`, `BlendDifference`, `BlendExclusion`, `BlendHue`, `BlendSaturation`, `BlendColor`, `BlendLuminosity`, `BlendPlus`, `BlendSrcIn`, `BlendDstIn`, `BlendSrcOut`, `BlendPlusLighter`.

### Drawing Primitives

All primitives are no-ops when `c.curOp <= 0`, target dimensions are non-positive, or effective alpha is `<= 0`.

| Method | Signature | Behavior |
| :--- | :--- | :--- |
| `FillRect` | `(r geom.RectF, col Color)` | Solid axis-aligned or transformed rectangle (`FillRoundedRect(r, [4]float32{}, col)`). |
| `FillRoundedRect` | `(r geom.RectF, radii [4]float32, col Color)` | Analytic circular SDF rounded rectangle (`[TL, TR, BR, BL]`). |
| `FillCircle` | `(cx, cy, radius float32, col Color)` | Analytic circle centered at `(cx, cy)` with `radius > 0`. |
| `FillBrush` | `(r geom.RectF, radii [4]float32, br Brush)` | Linear, radial, or conic gradient (`SpreadPad`/`Repeat`/`Reflect`, `MixOklab`/`MixSRGB`), honoring `curOp`. |
| `Border` | `(r geom.RectF, radii [4]float32, width float32, col Color)` | Uniform analytic rounded stroke (`width > 0`). |
| `Shadow` | `(r geom.RectF, radii [4]float32, sh Shadow)` | Outer or inner (`sh.Inset`) analytic box shadow; uses `max(radii)` and expands bounds by `ceil(max(Spread,0) + max(Blur,0)*2.5)`. |
| `Line` | `(p0, p1 [2]float32, width float32, col Color)` | Straight segment (`width > 0`); horizontal/vertical use axis-aligned `FillRect`, diagonals push a local rotation transform (skipped when length `<= 1e-5`). |
| `FillPath` | `(p svg.Path, rule svg.FillRule, col Color)` | GPU curve fill (`svg.FillNonZero` / `svg.FillEvenOdd`); interns geometry in `CurveTable` by 64-bit `p.Hash()`. |
| `FillPathBrush` | `(p svg.Path, rule svg.FillRule, br Brush)` | Gradient-filled vector path via a `MaskAlpha` layer over the interned curve. |
| `StrokePath` | `(p svg.Path, st svg.StrokeStyle, col Color)` | Calls `p.ExpandStroke(st)` and fills the contour with `svg.FillNonZero`. |
| `DrawSVG` | `(doc *svg.Doc, dst geom.RectF, opts ...svg.DrawOptions)` | Emits compiled `*svg.Doc` into `dst`, auto-attaching the root's `text.System` shaper when `opts.TextShaper == nil`. |
| `DrawText` | `(x, y float32, layout *text.Layout, col Color)` | Draws shaped `*text.Layout` using bitmap glyph runs or vector curves per glyph render mode. |
| `DrawTextColored` | `(x, y float32, layout *text.Layout, defaultCol Color, spans []TextColorSpan)` | Per-rune foreground overrides (`[Start, End)`). Uses O(log N) binary search when `spans` are sorted and disjoint; otherwise scans last-writer-wins. |
| `DrawImage` | `(dst geom.RectF, img gpu.ImageHandle, uv geom.RectF, tint Color, radius float32)` | Zero `uv` (`W <= 0 \|\| H <= 0`) defaults to `{0, 0, 1, 1}`; zero `tint` defaults to opaque white. |
| `DrawTexture` | `(dst geom.RectF, tex gpu.TextureHandle, uv geom.RectF, tint Color, radius float32, filterNearest bool)` | Draws an external `gpu.TextureHandle` with bilinear (`false`) or nearest-neighbor (`true`) filtering; same `uv`/`tint` defaults as `DrawImage`. |
| `DrawShader` | `(dst geom.RectF, shader gpu.ShaderSource, opts ...ShaderOpts)` | Draws an AOT `gpu.ShaderAsset` or `gpu.MaterialHandle` with static `Uniforms`, L1 `UniformChannels`, `Tex0..Tex3`, `BackdropBlur`, and `Radius`/`Radii` (`Radius > 0` overrides `Radii`). Zero `Tint` defaults to `{curOp, curOp, curOp, curOp}`. |

```go [ui_canvas_types.go]
// TextColorSpan overrides the text foreground color for rune offsets [Start, End).
type TextColorSpan struct {
	Start int
	End   int
	Color Color
}
```

---

## `ui.Image` and 128 MiB LRU `ImageCache`

`ekesti.dev/etch/ui` · `ekesti.dev/etch/gfx/gpu` :badge[Goroutine-safe]{variant="tip"} (upload/update/delete)

### Declarative Widget (`ui.Image`)

```go [ui_image.go]
func Image(c *Ctx, img gpu.ImageHandle, opts ...ImageOpts) Node

type ImageFit uint8

const (
	ImageFitContain ImageFit = iota // preserve aspect ratio inside box, letterbox centered
	ImageFitCover                   // fill box preserving aspect ratio, crop centered via UV
	ImageFitFill                    // stretch to fill box (full UV {0,0,1,1})
	ImageFitNone                    // 1:1 source size centered; crops via UV if source > box
	ImageFitScaleDown               // ImageFitNone when src <= box, else ImageFitContain
)

type ImageOpts struct {
	Fit                   ImageFit
	Tint                  Color
	Radius, Width, Height float32
	Alt                   string
}
```

#### `ui.ImageOpts` Fields

::param-field
+++
name = "Width / Height"
type = "float32"
lang = "go"
default = "0"
+++
Explicit node dimensions in DIPs (applied via `.W(Px(Width))` / `.H(Px(Height))` when `> 0`). When omitted, size the returned `Node` via layout modifiers (e.g., `.Fill()`, `.Size(...)`).
::

::param-field
+++
name = "Fit"
type = "ui.ImageFit"
lang = "go"
default = "ui.ImageFitContain"
+++
Aspect-ratio and UV-cropping strategy against intrinsic pixel dimensions queried from `ImageCache`. `ImageFitCover` and oversized `ImageFitNone` crop cleanly in UV space without requiring an extra clip pass.
::

::param-field
+++
name = "Radius"
type = "float32"
lang = "go"
default = "0"
+++
Uniform corner radius in DIPs. When `> 0`, `ui.Image` automatically sets `.Radius(Radius).Clip(ui.ClipRounded)`. If you apply a uniform radius manually without `ClipRounded`, `emitImageNode` honors the node's resolved `CornerStyle` (`CornerContinuous` squircle or `CornerBevel`).
::

::param-field
+++
name = "Tint"
type = "ui.Color"
lang = "go"
default = "ui.Color{} (untinted)"
+++
Premultiplied color multiplier. Zero `ui.Color{}` leaves image pixels untinted (`[1, 1, 1, 1]`).
::

::param-field
+++
name = "Alt"
type = "string"
lang = "go"
default = '""'
+++
When non-empty, attaches `ui.Access{Role: input.RoleImage, Label: Alt}`.
::

### Upload, In-Place Update, and Delete (`c.Resources()` / `*ui.Root`)

| Method | Signature | Format & Validation Contract |
| :--- | :--- | :--- |
| `UploadImage` | `(img image.Image) (gpu.ImageHandle, error)` | Converts arbitrary `image.Image` to premultiplied `RGBA8`. **Zero-copy fast path** when `img` is `*image.RGBA` with `Bounds().Min == (0,0)`, `Stride == w*4`, and `len(Pix) >= w*h*4`; otherwise draws into a fresh `*image.RGBA`. |
| `UploadImageBytes` | `(w, h int, data []byte, format gpu.TextureFormat) (gpu.ImageHandle, error)` | Accepts `gpu.TexFormatRGBA8Premul` or `gpu.TexFormatBGRA8Premul` only (`w > 0`, `h > 0`, exact `len(data) == w*h*4`). Rejects YCbCr formats (`NV12`/`I420` require `RegisterTexture`). |
| `UpdateImage` | `(h gpu.ImageHandle, img image.Image) error` | Replaces pixels of `h` **in place** without changing `h` or reallocating GPU textures. `img` dimensions must match `h` and format must be `RGBA8Premul`. Marks the surface dirty (`InvalidateResources`) and wakes rendering with **zero L2 rebuilds**. |
| `UpdateImageBytes` | `(h gpu.ImageHandle, w, hgt int, data []byte, format gpu.TextureFormat) error` | In-place raw byte replacement; `w`, `hgt`, and `format` (`RGBA8Premul`/`BGRA8Premul`) must match `h`, and `len(data) == w*hgt*4`. Zero GPU texture reallocs or L2 rebuilds. |
| `DeleteImage` | `(h gpu.ImageHandle) bool` | Generation-checked removal from `ImageCache`. Returns `false` if `h` is invalid, stale, already deleted, or root is detached. |

### `ImageCache` Internals (`internal/gfx/gpu.ImageCache`)

:badge[Internal]{variant="danger"} Documented for budgeting and eviction predictability — do not import `internal/gfx/gpu`.

- **Handle format:** `gpu.ImageHandle` pairs a non-zero `uint16` slot ID (`1..65535`) with a `uint64` generation. Copies of pixels are stored tightly packed in `ImageCache` so concurrent GPU uploads never race with caller buffers.
- **Byte budget & LRU eviction:** Capped at **`DefaultImageCacheBudget = 128 MiB`** (`128 * 1024 * 1024` bytes). Inserting past budget evicts unpinned LRU entries (**volatile** entries first, then oldest unpinned).
- **Residency-aware trimming (`SetResidency`):**
  - `Active` / `Tier1A` (visible idle 2.5 s focused / 1.25 s unfocused): keep all resident.
  - `Tier1B` (visible idle 20 s): mark unpinned entries untouched for `>= 60` frames volatile and trim to **50% budget** (`64 MiB`).
  - `Hidden` (500 ms after occluded/hidden): mark all unpinned entries volatile and trim to **25% budget** (`32 MiB`).
  - `LowMemory` (OS memory warning): flush all unpinned entries immediately (`target = 0`).
- **Lock-free backend sync:** `EvictEpoch` and `WriteEpoch` let GPU backends skip dead-texture sweeps on steady frames; `UpdateHandle` increments per-entry `Version` so backends re-upload directly into the existing GPU texture.
- **Wrapped error causes (`UpdateImage*`):** `ErrImageInvalidHandle` (stale/deleted/evicted), `ErrImageInvalidInput`, `ErrImageDimensionsMismatch`, `ErrImageFormatMismatch`.

---

## Hard Invariants and Anti-Patterns

::callout
+++
type = "warning"
title = "Canvas and ImageCache pitfalls"
+++
1. **Unbalanced `Canvas.Push*`/`Pop*` corrupts sibling/child state:** Always pair every `PushTransform`, `PushTranslate`, `PushScale`, `PushRotate`, `PushClip`, `PushRoundedClip`, `PushOpacity`, and `PushLayer` with `defer cv.Pop*()`.
2. **Circular SDF only inside `Canvas`:** `FillRoundedRect` and `PushRoundedClip` evaluate circular corner arcs. For `CornerContinuous` (G2 squircle) or `CornerBevel`, style the host `ui.Node` with `.CornerStyle(...)` + `.Clip(ui.ClipRounded)`, or emit an `svg.Path`.
3. **Never call `UploadImage*` directly inside a builder:** Builders re-run on state/layout invalidation and will thrash the 128 MiB LRU and leak handles. Decode inside `ui.Task` using a captured `res := c.Resources()`, store the handle in `ui.State[gpu.ImageHandle]`, and release it in `ui.Use[T].Dispose()`.
4. **Never upload before `etch.NewWindow` attaches `root.Content()`:** Calling `root.UploadImage*` on an unattached `*ui.Root` returns `errViewNotAttached`.
5. **Pre-expand static complex strokes on `Canvas`:** `Canvas.StrokePath` calls `p.ExpandStroke(st)` on every invocation. For static paths redrawn frequently via `ref.RequestDraw()`, precompute `contour := p.ExpandStroke(st)` once and draw with `cv.FillPath(contour, svg.FillNonZero, col)`.
6. **Blank-import Go image decoders:** Remember `_ "image/png"` / `_ "image/jpeg"` when using `image.Decode` with `//go:embed` assets.
::

## Debugging and Verification Hooks

- **Inspect uploaded image memory:** `go tool etch ctl memory` reports live `ImageCache` byte usage, entry count, and evictions alongside atlas pages.
- **Inspect emitted canvas/image primitives:** `go tool etch ctl pixel <x> <y>` dumps the primitive stack (`KindRect`, `KindCurve`, `KindImage`, `KindShadow`) and final RGBA at `(x, y)`; `go tool etch ctl xray` reports total items and `CurveTable` counts.
- **Deterministic headless pixel tests (`ui/uitest`):** Create `uitest.NewTestRoot(t, root, uitest.TestRootOpts{Backend: uitest.BackendSoftware})` to validate `Canvas` drawings, `Ref.RequestDraw()` zero-rebuild redraws, and `UploadImage`/`UpdateImage` output via `tv.Screenshot()` / `tv.AssertGolden(t, "name")`. See [UITest Reference](/reference/tooling/uitest).

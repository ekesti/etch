+++
title = "Graphics API Reference (gfx/*)"
nav_title = "Graphics"
description = "Symbol reference for ekesti.dev/etch/gfx/{geom,gpu,svg,text}: 2D geometry, GPU handles and shaders, pure-Go SVG, and native text shaping."
+++

# Graphics API Reference (`gfx/*`)

Symbol reference for the four public graphics packages :badge[L0]{variant="important"} :badge[CGO_ENABLED=0]{variant="accent"}.

| Package | Tier | Key Symbols |
| :--- | :--- | :--- |
| [`gfx/geom`](#gfxgeom) | Leaf | `Point`, `Size`, `Insets`, `RectF`, `Transform2D` |
| [`gfx/gpu`](#gfxgpu) | GPU | `ImageHandle`, `MaterialHandle`, `TextureHandle`, `ShaderAsset`, `MaterialDesc`, `ExternalTextureDesc` |
| [`gfx/svg`](#gfxsvg) | Graphics | `Doc`, `Parse`, `NewDoc`, `DrawOptions`, `Op`, `Path`, `PathBuilder`, `StrokeStyle`, `Paint` |
| [`gfx/text`](#gfxtext) | Graphics | `System`, `Style`, `Span`, `Params`, `Layout`, `Source`, `DocLayout`, `Boundaries` |

## `gfx/geom`

`ekesti.dev/etch/gfx/geom` · :badge[L0]{variant="important"} :badge[Leaf]{variant="tip"} · [Canvas and SVG](../guides/graphics-and-shaders/canvas-images-and-svg.md)

Pure stdlib 2D geometry primitives (`Point`, `Size`, `Insets`, `RectF`) and affine matrices (`Transform2D`) in logical DIPs.

```go [gfx_geom.go]
type Point struct{ X, Y float64 }
type Size struct{ W, H float64 }
type Insets struct{ Top, Right, Bottom, Left float64 }
type RectF struct{ X, Y, W, H float64 }
// Center() Point; Contains(x, y float64) bool; Empty() bool;
// Inset(Insets) RectF; Intersect(RectF) RectF; Offset(dx, dy float64) RectF; Union(RectF) RectF

// 2D affine matrix [a, b, c, d, tx, ty]: (x, y) -> (a*x + c*y + tx, b*x + d*y + ty)
type Transform2D [6]float32
func Identity() Transform2D; func Translate(tx, ty float32) Transform2D
func Scale(sx, sy float32) Transform2D; func Rotate(rad float32) Transform2D
// Apply(x, y float32) (float32, float32); Mul(Transform2D) Transform2D;
// Invert() (Transform2D, bool); IsAxisAligned() bool; IsUnitTranslation() bool; TransformRect(RectF) RectF
```

## `gfx/gpu`

`ekesti.dev/etch/gfx/gpu` · :badge[L0]{variant="important"} · [WGSL Shaders](../guides/graphics-and-shaders/shaders-wgsl-aot.md)

Opaque generational GPU handles, AOT-compiled `ShaderAsset` containers, runtime `MaterialDesc`, and zero-copy `ExternalTextureDesc` descriptors.

::callout
+++
type = "warning"
title = "Shader fallback cap and unwired 1.0 fields"
+++
- Always pass a **package-level function** to `ShaderAsset.WithSoftware(fn)` (never an inline closure) to avoid exhausting the global registry cap (**65,535 slots**).
- **`ExternalTextureDesc.HasKeyedMutex` / `KeyedMutexKey` are unwired in 1.0** (forward-compat only).
- `OnRelease` runs after the **3-frame GPU retire fence** — never assume synchronous execution or a specific thread.
::

### Key Configuration Fields

#### `MaterialDesc`

::param-field
+++
name = "BlendMode / ExpectsTextures / ReadsBackdrop"
type = "MaterialBlendMode / int / bool"
default = "MaterialBlendPremul / 0 / false"
+++
Blend mode (`Premul`, `Opaque`, `Add`), expected texture slot count (`0..MaxCustomTextures`), and backdrop sampling toggle.
::

::param-field
+++
name = "MSLSource / MTLLib / SPIRV / HLSLSource / DXIL"
type = "string / []byte"
+++
Backend shader payloads; supply `SoftwareFrag` for CPU fallback (`uitest.BackendSoftware` / `ctl screenshot`).
::

#### `ExternalTextureDesc`

::param-field
+++
name = "Kind / Format / ColorSpace / Range"
type = "ExternalHandleKind / TextureFormat / YCbCrColorSpace / YCbCrRange"
+++
Selects native handle (`IOSurface`, `MTLTexture`, `DMABuf`, `VkImage`, `DXGIShared`, `SoftwareBuffer`) and texel layout (`RGBA8Premul`, `BGRA8Premul`, `NV12`, `I420`).
::

::param-field
+++
name = "Width / Height"
type = "int"
+++
Physical texel dimensions.
::

::param-field
+++
name = "HasKeyedMutex / KeyedMutexKey"
type = "bool / uint64"
+++
Forward-compatibility fields for D3D12 keyed-mutex sync; **unwired in 1.0**.
::

### Full API Surface

```go [gfx_gpu.go]
const MaxCustomTextures = 4
type BackendKind uint8 // BackendSoftware, BackendMetal, BackendVulkan, BackendD3D12 (+ String)

type ImageHandle struct { /* unexported */ }    // Valid() bool
type MaterialHandle struct { /* unexported */ } // Valid() bool
type TextureHandle struct { /* unexported */ }  // Valid() bool
type ShaderSource interface { Valid() bool /* sealed: ShaderAsset, MaterialHandle */ }

type CompiledPayload struct {
	EntryPoint string // default "_etch_custom_fs"
	MTLLib []byte; MSL string; SPIRV []byte; HLSL string; DXBC []byte
}
type ShaderAsset struct { /* unexported */ }
func NewCompiledShader(name string, hash uint64, blend MaterialBlendMode, expectsTextures int, readsBackdrop bool, payload CompiledPayload) ShaderAsset
// Valid() bool; Name() string; Hash() uint64; BlendMode() MaterialBlendMode;
// ExpectsTextures() int; ReadsBackdrop() bool; WithSoftware(func(CustomFragInput) [4]float32) ShaderAsset

type MaterialBlendMode uint8 // MaterialBlendPremul, MaterialBlendOpaque, MaterialBlendAdd (+ String)
type CustomFragInput struct {
	UV, LocalPx, SizePx [2]float32; Color, U0, U1, U2 [4]float32
	SampleTex0, SampleTex1, SampleTex2, SampleTex3 func(u, v float32) [4]float32
}
type MaterialDesc struct {
	Name, EntryPoint string; BlendMode MaterialBlendMode; ExpectsTextures int; ReadsBackdrop bool
	MSLSource string; MTLLib []byte; SPIRV []byte; HLSLSource string; DXIL []byte
	SoftwareFrag func(CustomFragInput) [4]float32; OnRelease func()
}

type ExternalHandleKind uint8 // ExternalHandleNone, ExternalHandleIOSurface, ExternalHandleMTLTexture,
                              // ExternalHandleDMABuf, ExternalHandleVkImage, ExternalHandleDXGIShared,
                              // ExternalHandleSoftwareBuffer (+ String)
type TextureFormat uint8   // TexFormatRGBA8Premul, TexFormatBGRA8Premul, TexFormatNV12, TexFormatI420 (+ IsYCbCr, Planes, String)
type YCbCrColorSpace uint8 // YCbCrBT709, YCbCrBT601, YCbCrBT2020 (+ String)
type YCbCrRange uint8      // YCbCrRangeLimited, YCbCrRangeFull (+ String)
type ExternalTextureDesc struct {
	Kind ExternalHandleKind; Width, Height int
	Format TextureFormat; ColorSpace YCbCrColorSpace; Range YCbCrRange; BackendHint BackendKind
	Handle, AuxHandle uintptr; FD int32; PlaneCount int; Strides, Offsets [4]uint32; DRMModifier uint64
	KeyedMutexKey uint64; HasKeyedMutex bool // forward-compat; unwired in 1.0
	SyncFence uintptr; SyncValue uint64
	CPUPixels []byte; CPUStride int; CPUChroma []byte; CPUChromaStride int; CPUChromaV []byte; OnRelease func()
}
```

## `gfx/svg`

`ekesti.dev/etch/gfx/svg` · :badge[L0]{variant="important"} · [Canvas and SVG](../guides/graphics-and-shaders/canvas-images-and-svg.md)

Pure-Go SVG parser, CSS cascade, programmatic `*svg.Doc` builder, and vector path/stroke/paint compiler producing immutable `*svg.Doc` and `svg.Path` values.

### Full API Surface

```go [gfx_svg.go]
type Doc struct { /* unexported */ }
func Parse(data []byte) (*Doc, error); func MustParse(data []byte) *Doc
func ParseBasic(data []byte) (*Doc, error); func MustParseBasic(data []byte) *Doc
func NewDoc(w, h float32, ops ...DocOp) *Doc; func NewDocWith(cfg DocConfig, ops ...DocOp) *Doc
// Size() (w, h float32); ViewBox() geom.RectF; OpCount() int; PathCount() int;
// HasText() bool; UsesColorScheme() bool; UsesCurrentColor() bool; Unsupported() []string;
// FitTransform(geom.RectF, DrawOptions) geom.Transform2D;
// Emit(geom.RectF, DrawOptions, func(*Op)); EmitWith(geom.Transform2D, DrawOptions, func(*Op))

type DocPaint struct { Color [4]float32; CurrentColor bool; Opacity float32; HasOpacity bool }
func CurrentColorPaint() DocPaint; func CurrentColorPaintAlpha(alpha float32) DocPaint
func SolidPaint(premulRGBA [4]float32) DocPaint
type DocOp struct {
	Kind OpKind; Path Path; FillRule FillRule; Stroke StrokeStyle; NonScaling bool
	Paint DocPaint; Transform geom.Transform2D; Rect geom.RectF; Radii [4]float32; Opacity float32
}
func FillOp(path Path, paint DocPaint, rule ...FillRule) DocOp
func StrokeOp(path Path, style StrokeStyle, paint DocPaint) DocOp
func TransformOp(m geom.Transform2D) DocOp; func PopTransformOp() DocOp
func OpacityOp(opacity float32) DocOp; func PopOpacityOp() DocOp
func ClipRectOp(rect geom.RectF, radii ...[4]float32) DocOp; func PopClipOp() DocOp
type DocConfig struct { ViewBox geom.RectF; Width, Height float32; Align Align; MeetOrSlice MeetOrSlice; DarkOps []DocOp }

type FitMode uint8 // FitContain, FitCover, FitFill, FitNone, FitScaleDown
type TextStyle struct { Family string; Size float32; Weight int; Italic bool; LetterSpacing float32 }
type TextShaper interface { Layout(content string, style TextStyle) *text.Layout }
func NewTextSystemShaper(sys *text.System) TextShaper
type DrawOptions struct {
	CurrentColor [4]float32; HasCurrentColor bool; OverrideColor [4]float32; HasOverride bool
	Dark bool; Fit FitMode; AlignX, AlignY float32; HasAlign bool; StrokeWidth float32; TextShaper TextShaper
}

type OpKind uint8 // OpPushTransform, OpPopTransform, OpPushClip, OpPopClip,
                  // OpPushOpacity, OpPopOpacity, OpFillPath, OpStrokePath, OpDrawText
type Op struct {
	Kind OpKind; Transform geom.Transform2D; Rect geom.RectF; Radii [4]float32; Opacity float32
	Path Path; FillRule FillRule; Stroke StrokeStyle; Paint Paint; TextX, TextY float32; TextLayout *text.Layout
}
// (*Op).ExpandStroke() Path — concurrency-safe, bounded (8 widths/op) cached stroke expansion on *Doc

type PathOp uint8   // PathMove, PathLine, PathQuad, PathCubic, PathClose
type FillRule uint8 // FillNonZero, FillEvenOdd
type LineCap uint8  // CapButt, CapRound, CapSquare
type LineJoin uint8 // JoinMiter, JoinRound, JoinBevel
type PathCmd struct { Op PathOp; X0, Y0, X1, Y1, X2, Y2 float32 }
type Path struct { /* unexported */ }
func WrapPath(cmds []PathCmd) Path
// Empty() bool; Len() int; At(int) PathCmd; Bounds() geom.RectF; Hash() uint64; ExpandStroke(StrokeStyle) Path

type PathBuilder struct { /* unexported */ }
// MoveTo(x, y float32); LineTo(x, y float32); QuadTo(cx, cy, x, y float32);
// CubicTo(c1x, c1y, c2x, c2y, x, y float32); Close(); Rect(x, y, w, h float32); Circle(cx, cy, r float32);
// Commands() []PathCmd; Build() Path

func ParsePath(d string) ([]PathCmd, error); func MustParsePath(d string) []PathCmd
func RectPath(x, y, w, h, rx, ry float32) []PathCmd; func CirclePath(cx, cy, r float32) []PathCmd
func EllipsePath(cx, cy, rx, ry float32) []PathCmd; func LinePath(x1, y1, x2, y2 float32) []PathCmd
func PolyPath(points string, closed bool) ([]PathCmd, error); func PathBounds(cmds []PathCmd) geom.RectF

type StrokeStyle struct { Width, MiterLimit float32; Cap LineCap; Join LineJoin; DashArray []float32; DashOffset float32 }
func NeedsStrokeExpansion(st StrokeStyle) bool; func ExpandStroke(cmds []PathCmd, st StrokeStyle) []PathCmd

type PaintKind uint8      // PaintSolid, PaintLinearGradient, PaintRadialGradient
type GradientSpread uint8 // SpreadPad, SpreadRepeat, SpreadReflect
type GradientInterp uint8 // InterpSRGB, InterpLinearRGB
type PaintStop struct { Offset float32; Color [4]float32 }
type Paint struct {
	Kind PaintKind; Color [4]float32; Spread GradientSpread; Interp GradientInterp
	P0, P1 [2]float32; InnerRadius, Radius float32; Transform geom.Transform2D
}
// StopCount() int; StopAt(int) PaintStop; LinearEndpoints() (p0, p1 [2]float32); RadialCircle() ([2]float32, float32, float32)

type Align uint8       // AlignXMidYMid, AlignNone, AlignX{Min,Mid,Max}Y{Min,Mid,Max}
type MeetOrSlice uint8 // AspectMeet, AspectSlice
func ParsePreserveAspectRatio(s string) (Align, MeetOrSlice, bool)
func ViewBoxTransform(vb, dst geom.RectF, align Align, mos MeetOrSlice) geom.Transform2D
func ParseTransform(s string) (geom.Transform2D, error)
```

## `gfx/text`

`ekesti.dev/etch/gfx/text` · :badge[L0]{variant="important"} :badge[Goroutine-Safe]{variant="tip"} · [Text and Rich Text](../guides/core/text-and-rich-text.md)

Native CoreText/DirectWrite/Pango text shaping, paragraph layout, caret/selection geometry, glyph outlines, incremental `Source`, and viewport-windowed `DocLayout`.

### Key Configuration Fields

#### `text.Style`

::param-field
+++
name = "Family / Size / Weight"
type = "string / float32 / int"
default = '"" (system UI) / 14 / 400'
+++
Comma-separated font families, DIP font size, and weight (`100..900`).
::

::param-field
+++
name = "LineHeight / LetterSpacing / Features / Lang / TabSize"
type = "float32 / string"
+++
Line-height multiplier (`0` = font default), extra DIP tracking, OpenType feature tags (e.g., `"tnum, liga=0"`), BCP 47 tag, and tab stop width.
::

### Full API Surface

```go [gfx_text.go]
type Align uint8             // Start, Center, End, Left, Right
type FontStyle uint8         // StyleInherit, StyleNormal, StyleItalic
type Affinity uint8          // Downstream, Upstream
type Decoration uint8        // Underline, Strikethrough, SolidUnderline
type DecorationPattern uint8 // DecoSolid, DecoDotted, DecoDashed, DecoWavy, DecoDouble
type Antialias uint8         // AntialiasDefault, AntialiasNone, AntialiasGray, AntialiasSubpixel
type Hinting uint8           // HintingDefault, HintingNone, HintingSlight, HintingMedium, HintingFull
type SubpixelOrder uint8     // SubpixelDefault, SubpixelRGB, SubpixelBGR, SubpixelVRGB, SubpixelVBGR

type Style struct {
	Family string; Size float32; Weight int; Italic bool
	LineHeight, LetterSpacing float32; Features, Lang string; TabSize float32
} // FontSize() float32

type Span struct {
	End int; Family string; Size float32; Weight int; FontStyle FontStyle
	LetterSpacing float32; SpacingSet bool; Features, Lang string
	ObjectWidth, ObjectHeight, ObjectDescent, BaselineShift, PaddingX, PaddingStart float32
}
type Params struct {
	Text string; Style Style; Width float32; MaxLines int; Ellipsis string
	TruncateMiddle, TruncateStart, NoWrap bool; Align Align
	RTL, KeepSpaces, NoBreakWords bool; Indent float32
	Justify, Balance, Pretty bool; Spans []Span
} // Equal(Params) bool

type LineStyle struct { Thick, Offset float32; HasOffset bool; Pattern DecorationPattern; Period, Phase float32 }
type Stroke struct{ X0, X1, Top, Bottom float32 }
type FontRendering struct{ Antialias Antialias; Hinting Hinting; Subpixels SubpixelOrder }
type FontFamily struct{ Name string; Monospaced, Registered bool }
type Font struct { Size, Ascent, Descent, LineGap, CapHeight float32 } // Color() bool

func Shared() *System; func New() *System; func RegisterAppFont(data []byte, family string) error
type System interface { // concrete *System (goroutine-safe)
	Close(); Preload(); Forget(); ReleaseShaping(); TrimMemory()
	RegisterFont(data []byte, family string) error; FontFamilies() []FontFamily
	SetUIFamily(family string); SetLanguage(tag string); Language() string
	SetFontRendering(Antialias, Hinting, SubpixelOrder); SetLayoutTTL(frames uint64)
	ConcurrentShaping() bool; Generation() uint64; LayoutsMade() uint64
	Layout(Params) *Layout; LayoutFrom(*Layout, Params) *Layout; Shape(Params) *Layout; PreLayoutBatch([]Params)
	Measure(Params) (width, height, baseline float32, singleLine bool)
	IntrinsicWidths(Params) (minW, maxW float32); Metrics(Style) (ascent, descent, lineHeight float32)
	CapHeight(Style) float32; Baseline(y float32) float32; Origin(f *Font, scale, x float32, opaque bool) float32
	Decorate(l *Layout, li, i, j int, x, y, scale float32, d Decoration, ls LineStyle) []Stroke
	GlyphBitmap(f *Font, id uint32, scale, dx, stroke float32) (left, top, w, h int, pix []byte)
	ColorGlyphBitmap(f *Font, id uint32, scale float32) (left, top, w, h int, pix []byte, ok bool)
}

type CaretPosition struct{ Index int; Affinity Affinity }
type Range struct{ Start, End int }; type Rect struct{ X, Y, W, H float32 }
type Glyph struct { Font *Font; ID uint32; Size, X, Y, Advance float32; RTL, Object bool; Cluster, Runes int }
type Line struct {
	X, Y, Width, Height, Baseline, Ascent, Descent, GlyphYOffset float32
	RTL bool; Start, End, GlyphClusterOffset int; Glyphs []Glyph
} // GlyphY(Glyph) float32; GlyphCluster(Glyph) int
type Layout struct { Params Params; Runes []rune; Lines []Line; Width, Height float32; Truncated bool }
// LineAt(int) int; Caret(int) (x, y, h float32); CaretLine(CaretPosition) int; CaretAt(CaretPosition) (x, y, h float32);
// IndexAt(x, y float32) int; PositionAt(x, y float32) CaretPosition; MoveCaret(CaretPosition, int) CaretPosition;
// NextGrapheme(int) int; Selection(int, int) []Rect; SelectionOn(int, int, bool) []Rect;
// SelectionVisual(int, int, bool) []Rect; SelectionRanges(CaretPosition, CaretPosition) []Range;
// AppendSelection([]Rect, int, int, bool) []Rect; AppendLineRangeRects([]Rect, int, int, int) []Rect

type PathOp uint8 // PathMove, PathLine, PathQuad, PathCubic, PathClose
type PathSeg struct{ Op PathOp; Pts [3][2]float32 }; func GlyphPath(f *Font, id uint32) []PathSeg

func NewSource(initial string) *Source
type Source interface { // concrete *Source
	Edit(byteOff, delLen int, insert string); EditUTF16(utf16Off, delUnits int, insert string)
	String() string; Version() uint64; ByteLen() int; RuneLen() int; UTF16Len() int
	ParagraphCount() int; Paragraph(i int) string
	ParagraphByteRange(i int) (int, int); ParagraphRuneRange(i int) (int, int); ParagraphUTF16Range(i int) (int, int)
	ParagraphAtByte(int) int; ParagraphAtRune(int) int; ParagraphAtUTF16(int) int
	ConsumeDirtyRange() (startPara, oldEndPara, newEndPara int, ok bool)
}

type ParagraphStyle struct {
	Style Style; Indent, MarginLeft, MarginRight, SpaceBefore, SpaceAfter float32; Align Align; NoWrap bool; Spans []Span
}
type ParagraphStyler func(paraIdx int, paraText string) ParagraphStyle
func NewDocLayout(sys *System, params Params, src *Source) *DocLayout
type DocLayout interface { // concrete *DocLayout
	Source() *Source; SetSource(*Source); Params() Params; SetParams(Params); SetParagraphStyler(ParagraphStyler)
	SyncSource() bool; SyncSourceDelta() (startPara, oldEndPara, newEndPara int, changed bool)
	ApplyStringDiff(oldText, newText string) bool; InvalidateParagraphs(startPara, endPara int)
	EnsureWindow(y0, y1 float32)
	ForEachVisibleParagraph(y0, y1 float32, fn func(paraIdx int, paraY, paraH float32) bool)
	ForEachVisibleLine(y0, y1 float32, fn func(lineIdx, paraIdx int, paraY float32, line *Line) bool)
	ParagraphCount() int; ParagraphAtY(float32) int; ParagraphY(int) float32; ParagraphHeight(int) float32
	ParagraphLines(int) []Line; ParagraphShaped(int) bool; ParagraphGen(int) uint64
	ShapedCount() int; ShapeOps() uint64; TotalHeight() float32; Width() float32; CachedSize() (w, h float32)
	LineCountEstimate() int; LineAt(runeIdx int) (paraIdx, lineIdx int)
	CaretAt(CaretPosition) (x, y, h float32); PositionAt(x, y float32) CaretPosition
	AppendSelection(dst []Rect, start, end int, y0, y1 float32) []Rect
	AppendLineRangeRects(dst []Rect, paraIdx, lineIdx int, paraY float32, start, end int) []Rect
	MaterializeLayout() *Layout; Version() uint64
}

func NewBoundaries() *Boundaries
// Reset([]rune); GraphemeOffsets() []int; NextGrapheme(int) int; PrevGrapheme(int) int;
// NextWord(int) int; PrevWord(int) int; WordAt(int) (start, end int)
func IsCombiningMark(r rune) bool; func IsWordRune(r rune) bool; func StandsAlone(r rune) bool; func WordBoundary(a, b rune) bool
```

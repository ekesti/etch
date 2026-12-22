+++
title = "Text and Typography Reference"
nav_title = "Text and Typography"
description = "Complete API reference for ui.Text, Textf, TextSource, RichText, TextSpan, Selectable, and the full ekesti.dev/etch/gfx/text package (System, Style, Params, Span, Layout, Source, DocLayout, GlyphPath, and native engines)."
+++

# Text and Typography Reference

`import "ekesti.dev/etch/ui"` :badge[L2]{variant="info"} · `import "ekesti.dev/etch/gfx/text"` :badge[L0]{variant="important"} :badge[Goroutine-safe]{variant="tip"} :badge[CGO_ENABLED=0]{variant="accent"}

Declarative typography nodes in `ui` (`Text`, `Textf`, `TextSource`, `RichText`, `Selectable`) layered over pure-Go `gfx/text` bindings to CoreText (macOS), DirectWrite (Windows), and Pango/HarfBuzz/Cairo (Linux). For typography patterns and recipes, see [Text and Rich Text Guide](/guides/core/text-and-rich-text).

## When to Choose Text Primitives & `gfx/text` Entry Points

### `ui` Text Primitive Chooser

| Need | Use | Tier | Notes |
| :--- | :--- | :---: | :--- |
| Static label, heading, or paragraph | `ui.Text(c, s, styles...)` | :badge[L2]{variant="info"} | Inherits `EnvTextStyle` / `EnvFg`; cached layout reused when string unchanged. |
| `fmt.Sprintf`-formatted reactive text | `ui.Textf(c, format, args...)` inside a narrow `ui.Scope` | :badge[L2]{variant="info"} | Explicit `state.Get(c)` (no implicit unwrapping). |
| Live 60–120 Hz counter/value from L1 `Channel` | `control.ObservedText(c, ch, fmtFn)` | :badge[L3]{variant="accent"} | Isolates `Channel.Observe(c)` into a 1-node leaf scope (zero `l2_anim_heavy_scope`). See [Kit Control](/reference/kit/control). |
| Mixed inline styles or clickable inline links | `ui.RichText(c, spans...)` | :badge[L2]{variant="info"} | Single shaped paragraph; exact per-span hit-testing even across line wraps. |
| Read-only copyable logs or prose | `ui.Text(...).Selectable(opts...)` | :badge[L2]{variant="info"} | Wires drag/double/triple-click selection, `Cmd/Ctrl+A`, and `Cmd/Ctrl+C`. |
| Multi-megabyte incremental document | `ui.TextSource(c, src, styles...)` | :badge[L2]{variant="info"} | Backed by `*text.Source` B+ tree rope + Fenwick-indexed lazy `text.DocLayout`. |
| Editable text field / multiline editor with IME | `kit/edit.TextInput` / `TextArea` | :badge[L3]{variant="accent"} | Full undo/redo, UTF-16 IME, and auto-promotion to `DocLayout`. See [Kit Edit](/reference/kit/edit). |

### `gfx/text` Layout Entry-Point Chooser

| Method | Caching / Ownership | Best For |
| :--- | :--- | :--- |
| `sys.Layout(p) *Layout` | Cached & **shared** (do not mutate) | Repeated UI rendering of the same `Params`. |
| `sys.LayoutFrom(prev, p) *Layout` | Reuses `prev` when width change does not re-wrap | Resizing containers / split panes. |
| `sys.Shape(p) *Layout` | Uncached; **owned by caller** | One-off or caller-retained layouts. |
| `sys.Measure(p)` | Zero-alloc fast path when possible | Fast width/height/baseline probing without allocating full glyph slices. |
| `text.NewDocLayout(sys, p, src)` | Per-paragraph Fenwick lazy shaping | Multi-thousand-line editors, code viewers, long markdown documents. |

## Part 1: `ekesti.dev/etch/ui` Text API

### Constructors, Aliases & Option Structs

```go [ui_text_api.go]
type TextStyle = text.Style
type TextAlign = text.Align
const (
	TextAlignStart  = text.Start
	TextAlignCenter = text.Center
	TextAlignEnd    = text.End
	TextAlignLeft   = text.Left
	TextAlignRight  = text.Right
)

type DecorationPattern = text.DecorationPattern
const (
	DecoSolid  = text.DecoSolid
	DecoDotted = text.DecoDotted
	DecoDashed = text.DecoDashed
	DecoWavy   = text.DecoWavy
	DecoDouble = text.DecoDouble
)

type TruncateMode uint8
const (
	TruncateNone   TruncateMode = iota
	TruncateEnd                 // Defaults MaxLines=1 when MaxLines==0
	TruncateMiddle              // Keeps start + end graphemes (ideal for file paths)
	TruncateStart               // Keeps trailing graphemes
)

type TextOpts struct {
	MaxLines                 int          // 0 = unlimited (auto-defaults to 1 if Truncate != TruncateNone)
	Ellipsis                 string       // Empty defaults to "…"
	Truncate                 TruncateMode
	NoWrap, NoBreakWords     bool
	Align                    TextAlign
	Justify, Balance, Pretty bool
	Indent                   float32      // First-line DIP indent
	Spans                    []text.Span  // Low-level gfx/text inline spans
}

type TextSpan struct {
	Text                             string
	Color, Bg                        Color
	Font                             string
	FontSize, LetterSpacing          float32
	Weight                           int
	Italic, Underline, Strikethrough bool
	OnClick                          func(*InputEvent) // Hit-tested against shaped span rects
}

type TextColorSpan struct { Start, End int; Color Color } // Rune offsets [Start, End)

type SelectableOpts struct {
	SelectionColor Color                 // Zero defaults to RGBA(0.24, 0.52, 0.96, 0.35)
	OnCopy         func(selected string)
	WriteClipboard func(string)          // Nil defaults to sys/clipboard.WriteText (panic-recovered)
}

func Text(c *Ctx, s string, styles ...TextStyle) Node
func Textf(c *Ctx, format string, args ...any) Node
func TextSource(c *Ctx, src *text.Source, styles ...TextStyle) Node
func RichText(c *Ctx, spans ...TextSpan) Node
```

### `Node` Text Modifiers & `*Ctx` Typography Helpers

| Method | Signature | Behavior |
| :--- | :--- | :--- |
| `TextStyle` | `func(TextStyle) Node` | Sets text style (merges over ambient `EnvTextStyle`). |
| `FontSize` / `Weight` | `FontSize(dp float32)`, `Weight(int)` | Overrides size or weight (`100..900`) without clearing inherited style fields. |
| `TextAlign` | `func(TextAlign) Node` | Sets horizontal alignment (`Start`/`Center`/`End`/`Left`/`Right`). |
| `TextOpts` | `func(TextOpts) Node` | Configures full wrap, justification, balance/pretty, truncation, indent, and `text.Span`s. |
| `NoWrap` | `func() Node` | Disables word wrapping (breaks only on `\n`). |
| `MaxLines` | `func(n int) Node` | Clamps displayed lines to `n` (`0` = unlimited). |
| `Truncate` | `func(TruncateMode) Node` | Enables truncation (sets `MaxLines = 1` if unset; auto-enables horizontal `Shrink(1)` inside `Row`). |
| `Selectable` | `func(...SelectableOpts) Node` | Enables read-only text selection on a text node or its first descendant text node. Auto-sets `CursorText`, `Focusable()`, `Opaque()`, pointer capture drag, double-click word, triple-click all, :kbd[⌘]/:kbd[Ctrl]+:kbd[A], and :kbd[⌘]/:kbd[Ctrl]+:kbd[C]. |
| `c.TextSystem()` | `func() *text.System` | Returns the root's shared `*text.System` (shared automatically with child `OpenFlyout` roots). |
| `c.CanShowDefinition()` / `c.ShowDefinition(...)` | `CanShowDefinition() bool` / `ShowDefinition(word string, x, y float64, style text.Style) bool` | Presents native macOS dictionary Look Up popover at surface DIPs `(x, y)`. |

## Part 2: Complete `ekesti.dev/etch/gfx/text` API

### Platform Text Engines (Zero-CGO)

| OS | Native Stack | Key Capabilities |
| :--- | :--- | :--- |
| **macOS** | CoreText (`coretext_*_darwin.go`) | Native SF Pro / optical sizing, OpenType features, Apple Color Emoji, ink-skipping `Underline`, `CTFontCreatePathForGlyph` vector outlines. |
| **Windows** | DirectWrite (`dwrite_*_windows.go`) | ClearType / grayscale rasterization, private app font collection, COLR/CPAL color emoji, `IDWriteGeometrySink` outlines. |
| **Linux** | Pango + HarfBuzz + Cairo / FreeType (`pango_*_linux.go`) | Fontconfig fallback, `SetFontRendering` (antialias/hinting/subpixel), `SetUIFamily`, color emoji, FreeType/Cairo vector outlines. |

### Enums, Value Types & Package Functions

```go [gfx_text_types.go]
// Enums:
type Align uint8             // Start, Center, End, Left, Right
type FontStyle uint8         // StyleInherit, StyleNormal, StyleItalic
type Affinity uint8          // Downstream, Upstream
type Decoration uint8        // Underline, Strikethrough, SolidUnderline
type DecorationPattern uint8 // DecoSolid, DecoDotted, DecoDashed, DecoWavy, DecoDouble
type Antialias uint8         // AntialiasDefault, AntialiasNone, AntialiasGray, AntialiasSubpixel
type Hinting uint8           // HintingDefault, HintingNone, HintingSlight, HintingMedium, HintingFull
type SubpixelOrder uint8     // SubpixelDefault, SubpixelRGB, SubpixelBGR, SubpixelVRGB, SubpixelVBGR
type PathOp uint8            // PathMove, PathLine, PathQuad, PathCubic, PathClose

// Package-level functions:
func Shared() *System
func New() *System // Isolated System + atlasPool; call Close() when done
func RegisterAppFont(data []byte, family string) error // Registers globally (Shared + future New); data must remain immutable
func GlyphPath(f *Font, id uint32) []PathSeg           // Vector curves in DIPs, y-up from glyph origin (nil if unavailable)
func NewSource(initial string) *Source
func NewDocLayout(sys *System, params Params, src *Source) *DocLayout
func NewBoundaries() *Boundaries
func IsCombiningMark(r rune) bool // Backspace-alone marks (excludes variation selectors; includes Thai sara am)
func IsWordRune(r rune) bool      // Letter, digit, or underscore
func StandsAlone(r rune) bool     // Han ideographs (incl. 々), Hiragana, Katakana (incl. ー)
func WordBoundary(a, b rune) bool // True across word/non-word or CJK script boundaries

// Data structs:
type FontRendering struct { Antialias Antialias; Hinting Hinting; Subpixels SubpixelOrder }
type FontFamily struct { Name string; Monospaced, Registered bool }
type Font struct { Size, Ascent, Descent, LineGap, CapHeight float32 } // (*Font).Color() bool
type LineStyle struct { Thick, Offset float32; HasOffset bool; Pattern DecorationPattern; Period, Phase float32 }
type Stroke struct { X0, X1, Top, Bottom float32 } // Device pixels
type CaretPosition struct { Index int; Affinity Affinity }
type Range struct { Start, End int }
type Rect struct { X, Y, W, H float32 }
type PathSeg struct { Op PathOp; Pts [3][2]float32 }
type Glyph struct {
	Font           *Font
	ID             uint32
	Size, X, Y     float32 // Drawing origin (with shaping offsets) and baseline
	Advance        float32
	RTL, Object    bool    // Object=true for U+FFFC inline boxes (draws no glyph)
	Cluster, Runes int     // Runes==0 for ellipsis glyphs
}
type Line struct {
	X, Y, Width, Height      float32
	Baseline, Ascent, Descent float32
	GlyphYOffset             float32
	RTL                      bool
	Start, End               int // Rune range (excludes trailing '\n')
	GlyphClusterOffset       int
	Glyphs                   []Glyph // Always in left-to-right visual order
}
// (*Line).GlyphY(g Glyph) float32; (*Line).GlyphCluster(g Glyph) int
```

### `text.Style`, `text.Span` & `text.Params`

::param-field
+++
name = "Style.Family / Size / Weight / Italic"
type = "string / float32 / int / bool"
default = '"" (system UI) / 14 / 400 / false'
lang = "go"
+++
Comma-separated font fallback list (`"system-ui"`, `"monospace"` supported), DIP size (`Style.FontSize()` returns effective DIP size), weight `100..900`, and italic slant.
::

::param-field
+++
name = "Style.LineHeight / LetterSpacing / Features / Lang / TabSize"
type = "float32 / float32 / string / string / float32"
default = '0 / 0 / "" / "" / 0'
lang = "go"
+++
`LineHeight`: multiplier of `Size` (`0` = font default). `LetterSpacing`: extra DIPs per char. `Features`: comma-separated OpenType tags (`"tnum, liga=0, salt=2"`). `Lang`: BCP-47 tag (`"ja"`, `"zh-Hant"`, `"ko"` — guides Han glyph selection and Korean word breaking; `""` uses `System.Language()`). `TabSize`: tab stop interval in space advances (`0` = platform default).
::

::param-field
+++
name = "Span (15 fields)"
type = "End, Family, Size, Weight, FontStyle, LetterSpacing, SpacingSet, Features, Lang, ObjectWidth, ObjectHeight, ObjectDescent, BaselineShift, PaddingX, PaddingStart"
lang = "go"
+++
Styles runes up to rune offset `End` (after preceding spans). Non-zero fields override base `Style`. `FontStyle` (`StyleNormal`) resets italic back to upright; `SpacingSet: true` resets `LetterSpacing` to `0`; `ObjectWidth`/`ObjectHeight`/`ObjectDescent` turn `U+FFFC` runes into inline object boxes; `BaselineShift` raises/lowers superscripts/subscripts; `PaddingX` and RTL-aware `PaddingStart` reserve horizontal inline box padding.
::

::param-field
+++
name = "Params (17 fields) & Params.Equal"
type = "Text, Style, Width, MaxLines, Ellipsis, TruncateMiddle, TruncateStart, NoWrap, Align, RTL, KeepSpaces, NoBreakWords, Indent, Justify, Balance, Pretty, Spans"
lang = "go"
+++
`Width <= 0` or `NoWrap: true` breaks only on `\n`. `RTL` sets paragraph base direction for weakly directional text (strongly directional runs still obey Unicode UAX #9 P2/P3). `KeepSpaces` retains trailing wrapped whitespace advance for editors. `Balance` minimizes line-length variance (ignored when `MaxLines` truncates); `Pretty` avoids single-word orphan last lines (ignored when `Balance` or `MaxLines` applies); `Justify` widens inter-word spaces and CJK/kana room on wrapped lines. `TruncateStart` takes precedence if both `TruncateStart` and `TruncateMiddle` are true.
::

### `*text.System` (All 28 Methods — :badge[Goroutine-safe]{variant="tip"})

| Category | Methods |
| :--- | :--- |
| **Lifecycle & Memory** | `Close()` (no-op on `Shared()`), `Preload()`, `Forget()`, `ReleaseShaping()`, `TrimMemory()`, `SetLayoutTTL(frames uint64)` (`0` = disabled) |
| **Fonts & Settings** | `RegisterFont(data []byte, family string) error`, `FontFamilies() []FontFamily`, `SetUIFamily(family string)`, `SetLanguage(tag string)`, `Language() string`, `SetFontRendering(Antialias, Hinting, SubpixelOrder)` |
| **Shaping & Layout** | `Layout(Params) *Layout`, `LayoutFrom(*Layout, Params) *Layout`, `Shape(Params) *Layout`, `PreLayoutBatch([]Params)`, `ConcurrentShaping() bool`, `Generation() uint64`, `LayoutsMade() uint64` |
| **Measurement & Metrics** | `Measure(Params) (width, height, baseline float32, singleLine bool)`, `IntrinsicWidths(Params) (minW, maxW float32)`, `Metrics(Style) (ascent, descent, lineHeight float32)`, `CapHeight(Style) float32`, `Baseline(y float32) float32`, `Origin(f *Font, scale, x float32, opaque bool) float32` |
| **Decorations & Rasterization** | `Decorate(l *Layout, li, i, j int, x, y, scale float32, d Decoration, ls LineStyle) []Stroke`, `GlyphBitmap(f *Font, id uint32, scale, dx, stroke float32) (left, top, w, h int, pix []byte)`, `ColorGlyphBitmap(f *Font, id uint32, scale float32) (left, top, w, h int, pix []byte, ok bool)` |

### `*text.Layout` (All 14 Methods)

```go [gfx_text_layout.go]
type Layout struct {
	Params        Params
	Runes         []rune
	Lines         []Line
	Width, Height float32
	Truncated     bool
}

func (l *Layout) LineAt(index int) int
func (l *Layout) Caret(index int) (x, y, h float32)
func (l *Layout) CaretLine(p CaretPosition) int
func (l *Layout) CaretAt(p CaretPosition) (x, y, h float32)
func (l *Layout) IndexAt(x, y float32) int
func (l *Layout) PositionAt(x, y float32) CaretPosition
func (l *Layout) MoveCaret(p CaretPosition, direction int) CaretPosition
func (l *Layout) NextGrapheme(i int) int
func (l *Layout) Selection(start, end int) []Rect
func (l *Layout) SelectionOn(start, end int, on bool) []Rect
func (l *Layout) SelectionVisual(start, end int, on bool) []Rect
func (l *Layout) SelectionRanges(a, b CaretPosition) []Range
func (l *Layout) AppendSelection(dst []Rect, start, end int, on bool) []Rect
func (l *Layout) AppendLineRangeRects(dst []Rect, li, start, end int) []Rect // 0 allocs
```

### Incremental Documents: `*text.Source` (16 Methods) & `*text.DocLayout` (32 Methods)

```go [gfx_text_doc.go]
// *Source: chunked paragraph B+ tree rope — O(log P + edit_bytes) incremental edits:
func (s *Source) Edit(byteOff, delLen int, insert string)
func (s *Source) EditUTF16(utf16Off, delUnits int, insert string)
func (s *Source) String() string
func (s *Source) Version() uint64 // Starts at 1
func (s *Source) ByteLen() int; func (s *Source) RuneLen() int; func (s *Source) UTF16Len() int
func (s *Source) ParagraphCount() int // Always >= 1
func (s *Source) Paragraph(i int) string // Excludes trailing '\n'
func (s *Source) ParagraphByteRange(i int) (start, end int)
func (s *Source) ParagraphRuneRange(i int) (start, end int)
func (s *Source) ParagraphUTF16Range(i int) (start, end int)
func (s *Source) ParagraphAtByte(byteOff int) int
func (s *Source) ParagraphAtRune(runeOff int) int
func (s *Source) ParagraphAtUTF16(utf16Off int) int
func (s *Source) ConsumeDirtyRange() (startPara, oldEndPara, newEndPara int, ok bool)

type ParagraphStyle struct {
	Style                                                 Style
	Indent, MarginLeft, MarginRight, SpaceBefore, SpaceAfter float32
	Align                                                 Align
	NoWrap                                                bool
	Spans                                                 []Span
}
type ParagraphStyler func(paraIdx int, paraText string) ParagraphStyle

// *DocLayout: Fenwick-indexed lazy viewport paragraph layout:
func (d *DocLayout) Source() *Source; func (d *DocLayout) SetSource(src *Source)
func (d *DocLayout) Params() Params; func (d *DocLayout) SetParams(p Params)
func (d *DocLayout) SetParagraphStyler(fn ParagraphStyler)
func (d *DocLayout) SyncSource() bool
func (d *DocLayout) SyncSourceDelta() (startPara, oldEndPara, newEndPara int, changed bool)
func (d *DocLayout) ApplyStringDiff(oldText, newText string) bool
func (d *DocLayout) InvalidateParagraphs(startPara, endPara int)
func (d *DocLayout) EnsureWindow(y0, y1 float32)
func (d *DocLayout) ForEachVisibleParagraph(y0, y1 float32, fn func(paraIdx int, paraY, paraH float32) bool)
func (d *DocLayout) ForEachVisibleLine(y0, y1 float32, fn func(lineIdx, paraIdx int, paraY float32, line *Line) bool)
func (d *DocLayout) ParagraphCount() int
func (d *DocLayout) ParagraphAtY(y float32) int      // O(log P) Fenwick binary lift
func (d *DocLayout) ParagraphY(i int) float32        // O(log P)
func (d *DocLayout) ParagraphHeight(paraIdx int) float32
func (d *DocLayout) ParagraphLines(paraIdx int) []Line
func (d *DocLayout) ParagraphShaped(paraIdx int) bool
func (d *DocLayout) ParagraphGen(paraIdx int) uint64 // 0 if out of range, unshaped, or dirty
func (d *DocLayout) ShapedCount() int; func (d *DocLayout) ShapeOps() uint64
func (d *DocLayout) TotalHeight() float32; func (d *DocLayout) Width() float32
func (d *DocLayout) CachedSize() (w, h float32); func (d *DocLayout) LineCountEstimate() int
func (d *DocLayout) LineAt(runeIdx int) (paraIdx, lineIdx int)
func (d *DocLayout) CaretAt(pos CaretPosition) (x, y, h float32)
func (d *DocLayout) PositionAt(x, y float32) CaretPosition
func (d *DocLayout) AppendSelection(dst []Rect, start, end int, y0, y1 float32) []Rect
func (d *DocLayout) AppendLineRangeRects(dst []Rect, paraIdx, lineIdx int, paraY float32, start, end int) []Rect
func (d *DocLayout) MaterializeLayout() *Layout
func (d *DocLayout) Version() uint64
```

### `*text.Boundaries` (All 7 Methods)

```go [gfx_text_boundaries.go]
// Zero value ready via Reset; or allocate via NewBoundaries():
func (b *Boundaries) Reset(runes []rune)
func (b *Boundaries) GraphemeOffsets() []int
func (b *Boundaries) NextGrapheme(i int) int
func (b *Boundaries) PrevGrapheme(i int) int
func (b *Boundaries) NextWord(i int) int
func (b *Boundaries) PrevWord(i int) int
func (b *Boundaries) WordAt(i int) (start, end int)
```

## Invariants & Anti-Patterns

::callout
+++
type = "warning"
title = "Text offsets, truncation, font registration, and glyph scaling"
+++
1. **Never mix UTF-8 bytes, runes, and UTF-16 code units:** `text.Span.End`, `TextColorSpan`, and `text.Layout` carets use **rune offsets**; `Source.Edit` uses **UTF-8 byte offsets**; `Source.EditUTF16` and `sys/input.TextInputClient` use **UTF-16 code units**.
2. **Never mutate `Layout` returned by `System.Layout`:** It is shared from the internal cache. Use `System.Shape` when you need an owned `*Layout`.
3. **Never mutate font `data []byte` passed to `RegisterAppFont` / `RegisterFont`:** The slice is retained by the text engine. Call `text.RegisterAppFont` before `etch.App.Run()` to prevent frame-1 font fallback flicker.
4. **Truncation requires a bounded outer container:** `.Truncate(...)` sets `MaxLines = 1` (when unset) and auto-enables horizontal `Shrink(1)` inside a `Row`, but if the enclosing `Row` is `W(ui.Auto)`, there is no width bound to truncate against.
5. **Dynamic scale glyph threshold (`1.5x`):** Axis-aligned scales in `[0, 1.5]` (and axis-aligned `CacheLayer`/`CacheScaled` subtrees) stay on native OS font-smoothed bitmap glyphs (`KindGlyphRun`). Rotation, negative scale, unbounded scale expressions, or magnification `> 1.5x` switch to Slug vector outlines (`KindCurve`).
6. **Always read `Line.GlyphY(g)` and `Line.GlyphCluster(g)`:** Incremental layout reuses untouched suffix lines with `GlyphYOffset` / `GlyphClusterOffset` without cloning `Line.Glyphs`.
7. **Do not pass 50,000-line text to a single `ui.Text`:** Use `ui.TextSource(c, src)` (`DocLayout`) or virtualized `ui.ForN` for large multi-paragraph files.
::

## Debugging & Verification Hooks

- **Live `etch ctl` probes:** Inspect shaped text content and bounds with `go tool etch ctl tree`, verify clipping/overflow with `go tool etch ctl audit layout`, and sample antialiased pixels via `go tool etch ctl screenshot` / `pixel`. See [CTL Reference](/reference/tooling/ctl).
- **Headless `uitest` verification:** Query rendered labels via `tv.FindByText(...)`, test accessibility font scaling via `tv.SetTextScale(1.5)`, test Look Up popovers via `tv.LookUp(x, y)` / `tv.Definitions()`, and compare goldens with `tv.AssertGolden(...)`. See [UITest Reference](/reference/tooling/uitest).

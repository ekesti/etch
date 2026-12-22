+++
title = "Text and Rich Text"
nav_title = "Text and Rich Text"
description = "Mental models and patterns for native-shaped typography in Etch: CoreText/DirectWrite/Pango shaping, 1.5x bitmap-vs-Slug curve rendering, ui.Text/Textf/RichText/TextSource, Selectable, custom font bundling, and incremental DocLayout."
+++

# Text and Rich Text

Two clean layers: declarative `ui` typography nodes (`ui.Text`, `ui.Textf`, `ui.TextSource`, `ui.RichText`, `Node.Selectable`) :badge[L2]{variant="info"} over pure-Go `gfx/text` bindings to **CoreText** (macOS), **DirectWrite** (Windows), and **Pango/HarfBuzz/Cairo** (Linux) :badge[CGO_ENABLED=0]{variant="accent"}.

For complete `TextStyle`/`TextOpts`/`TextSpan`/`SelectableOpts` structs and the full `gfx/text` (`System`, `Layout`, `Source`, `DocLayout`, `Boundaries`) API, see the [Text and Typography Reference](/reference/core/text).

## Pure-Go Native Typography Pipeline

Every `ui.Root` owns a goroutine-safe `*text.System` (shared automatically with child OS flyouts so glyph atlas pages are never duplicated). Text flows through the host OS native shaper, cross-platform wrapping/BiDi/truncation, and an automatic **bitmap-vs-vector render switch**:

- **Native bitmap glyphs (`KindGlyphRun`, default):** Axis-aligned text at scales in **`[0, 1.5x]`** (and inside axis-aligned `CacheLayer`/`CacheScaled` subtrees) renders from native OS font-smoothed bitmap atlas pages (plus native color emoji pages). Downscales and subtle near-unit animations (`0.85..1.0` reveals, `1.08..1.0` depth settles) stay on crisp OS-hinted bitmaps without snapping mid-flight.
- **Slug vector outlines (`KindCurve`):** Rotated or perspective text, negative scales, magnification **`> 1.5x`**, or effective sizes **`>= 64 DIP`** automatically extract exact curves via `text.GlyphPath` and render on the GPU Slug curve path—staying razor-sharp at any zoom or angle without huge atlas textures.

```lineform
@title "Pure-Go Native Typography Pipeline (CGO_ENABLED=0)"

col gap=1.5 align=center {
  row gap=1.6 align=center {
    src: box "ui.Text / Textf /\nRichText / Source" fill=solid detail="Inherits EnvFg & EnvTextStyle from env_cascade"
    shape: box "Native OS Shaper" accent sub="CoreText · DirectWrite · Pango" detail="Zero-CGO native bindings with OS font fallback, OpenType features & color emoji"
    wrap: box "Wrap, BiDi &\nTruncate" sub="UAX #14 · Balance · Pretty" detail="Grapheme-safe ellipsis (Start/Middle/End), justification, and BiDi runs"
  }
  gate: diamond "Axis-aligned &\n<= 1.5x & < 64dp?" detail="Also stays on bitmap glyphs inside axis-aligned CacheLayer/CacheScaled subtrees"
  row gap=2.2 align=stretch {
    atlas: store "Glyph Bitmap Atlas\n(KindGlyphRun)" color=green fill=dots sub="OS font-smoothed + color emoji" detail="Shared GPU alpha/color pages; subtle scales <= 1.2x reuse surfScale without jitter"
    slug: box "Slug Vector Curves\n(KindCurve)" color=cyan fill=hatch sub="text.GlyphPath outlines" detail="Crisp outlines for > 1.5x zoom, rotation, perspective, or >= 64 DIP display text"
  }
}

src -> shape -> wrap style=signal
wrap#s -> gate#n style=signal
gate#w -> atlas#n "yes (body)" style=signal color=green
gate#e -> slug#n "no (>1.5x / rot)" style=signal color=cyan
```

## Choosing `ui.Text`, `ui.Textf`, `ui.RichText`, and `ui.TextSource`

All four primitives inherit ambient `ui.WithTextStyle` and `ui.WithFg` defaults from `env_cascade` and return a standard `ui.Node`. Pick based on formatting richness, update frequency, and document size:

```lineform
@title "Choosing the Right Text Primitive"

col gap=1.5 align=center {
  q: diamond "Document shape &\ninteractivity?" detail="Match the primitive to update rate, inline styling, and line count"
  row gap=1.4 align=stretch {
    t: box "ui.Text / ui.Textf" accent fill=solid sub="Labels · headings · prose" detail="Read State inside a narrow ui.Scope; use control.ObservedText for 60-120 Hz Channels"
    rt: box "ui.RichText(spans)" color=cyan sub="Mixed styles & links" detail="Single shaped paragraph with per-span colors, fonts, underlines, and OnClick"
    ts: box "ui.TextSource(src)" color=green fill=dots sub="50k+ lines / editors" detail="Backed by *text.Source B+ tree rope + Fenwick lazy DocLayout"
  }
  row gap=1.8 align=stretch {
    sel: box "+ .Selectable(opts)" fill=hatch sub="Read-only drag / copy" detail="Adds CursorText, double/triple-click, Cmd/Ctrl+A and Cmd/Ctrl+C"
    edit: box "kit/edit TextInput / Area" color=yellow sub="Editable + UTF-16 IME" detail="Full caret, undo/redo, and OS IME composition"
  }
}

q#w -> t#n "single style" style=signal
q#s -> rt#n "inline spans" style=signal
q#e -> ts#n "huge / multi-para" style=signal
[t#s, rt#s] -> sel#n "read-only copy" style=dashed
ts#s -> edit#n "full editing" style=dashed
```

- **Everyday typography (`ui.Text` & `ui.Textf`):** Use `ui.Text(c, s)` for static strings and `ui.Textf(c, "Items: %d", count.Get(c))` for formatted strings (note `Textf` never unwraps `State` implicitly—call `.Get(c)` inside a narrow `ui.Scope`). For 60–120 Hz L1 `ui.Channel` readouts (FPS counters, playback timers), use `control.ObservedText` (see [Kit Control Reference](/reference/kit/control)) so updates stay isolated to a single leaf node.
- **Wrapping, balancing, and truncation:** Chain `.FontSize(dp)`, `.Weight(w)`, `.Fg(col)`, `.NoWrap()`, `.MaxLines(n)`, `.Truncate(TruncateEnd|Middle|Start)`, or `.TextOpts(ui.TextOpts{Balance: true, Pretty: true, ...})`. `Balance: true` evens heading line lengths, `Pretty: true` prevents single-word orphans, and `TruncateMiddle` preserves leading directories plus the filename on long paths while slicing safely at Unicode grapheme boundaries.

```go [typography.go]
ui.Col(c).W(ui.Px(360)).Gap(8).Body(func() {
	ui.Text(c, "Quarterly Architecture Review").
		FontSize(22).Weight(700).
		TextOpts(ui.TextOpts{Balance: true}) // Even heading line lengths

	ui.Text(c, "/Users/dev/projects/etch/internal/gfx/gpu/rdg.go").
		TextStyle(ui.TextStyle{Family: "monospace", Size: 12}).
		MaxLines(1).Truncate(ui.TruncateMiddle) // Keeps leading dirs + filename
})
```

## Rich Text (`ui.RichText`), Hit-Testing, and Inline Objects

`ui.RichText(c, spans...)` concatenates `ui.TextSpan` segments into **one shaped paragraph** so wrapping, kerning, BiDi reordering, and baseline alignment flow seamlessly across style boundaries.

When any span provides `OnClick`, `RichText` marks the node pressable. On click, `dispatchRichTextSpanClick` subtracts the node's content insets from `(LocalX, LocalY)`, walks each clickable span's rune range `[start, end)`, and tests the point against `tx.layout.AppendSelection(...)`—matching accurately even when a link wraps across two lines or BiDi runs.

For inline badges, icons, or superscripts inside low-level `TextOpts{Spans: []text.Span{...}}`, `text.Span` supports `BaselineShift`, RTL-aware `PaddingStart`/`PaddingX`, and **inline object boxes** (`ObjectWidth`, `ObjectHeight`, `ObjectDescent`) anchored to `U+FFFC` (Object Replacement Character) so custom inline widgets reserve exact wrapped space alongside prose.

```lineform
@title "RichText Span Hit-Testing & Inline Object Boxes"

row gap=2.2 align=center {
  para: group "Single Shaped Paragraph (Rune Offsets)" gap=0.9 {
    s0: box "Span 0 · \"Read the \"" sub="[0..9) prose" detail="Plain prose inheriting base style"
    s1: box "Span 1 · Clickable Link" accent fill=dots sub="[9..37) · wraps L1 → L2" detail="Single OnClick span yields multiple line rects when wrapped"
    s2: box "U+FFFC Inline Object" color=cyan fill=hatch sub="ObjectW × H · Descent" detail="text.Span reserves exact inline space for icons, pills, or math"
    s3: box "Span 3 · \"Cmd+K\"" fill=solid sub="Mono + Bg pill" detail="Inline monospace span with background highlight"
  }
  hitflow: group "Click Hit-Testing (dispatchRichTextSpanClick)" gap=1.1 {
    lay: box "Shaped text.Layout" accent fill=solid sub="Unified wrap & BiDi" detail="Shapes all spans together across line and script boundaries"
    clk: box "Click − Content Insets" sub="(LocalX, LocalY)" detail="Node marked FlagPressable; subtracts RTL-aware padding & border"
    hit: box "AppendSelection(start, end)" color=green sub="Zero-alloc stack [16]Rect" detail="Tests click point against every wrapped/BiDi rect of clickable spans"
    cb: box "Invoke Span.OnClick(ev)" accent sub="First matching span" detail="Fires handler even when link wraps across lines or BiDi runs"
  }
}

[para.s0#e, para.s1#e, para.s2#e, para.s3#e] -> hitflow.lay#w style=signal
hitflow.lay -> hitflow.clk -> hitflow.hit -> hitflow.cb style=signal
```

```go [rich_text.go]
ui.RichText(c,
	ui.TextSpan{Text: "Read the "},
	ui.TextSpan{
		Text:      "Etch Architecture Guide",
		Color:     ui.Hex(0x60A5FA),
		Underline: true,
		OnClick:   func(*ui.InputEvent) { openDocs("architecture") },
	},
	ui.TextSpan{Text: " or press "},
	ui.TextSpan{
		Text: "Cmd+K", Font: "monospace", Weight: 600,
		Bg: ui.RGBA(1, 1, 1, 0.08),
	},
	ui.TextSpan{Text: " to search."},
).FontSize(14)
```

## Read-Only Selection (`Node.Selectable`)

Call `.Selectable(opts ...ui.SelectableOpts)` on a `ui.Text`, `ui.TextSource`, `ui.RichText`, or enclosing container (it finds the first descendant text node automatically) to add read-only selection and clipboard copy:

- Automatically configures `CursorText`, `.Focusable()`, and `.Opaque()`.
- Wires pointer-capture click-and-drag, double-click word selection, triple-click select-all, :kbd[⌘]/:kbd[Ctrl] + :kbd[A], and :kbd[⌘]/:kbd[Ctrl] + :kbd[C] (writing to `sys/clipboard.WriteText` or a custom `WriteClipboard` hook and invoking `OnCopy`).

```go [selectable.go]
ui.Text(c, "Error 0x4F2A: connection reset by peer").
	TextStyle(ui.TextStyle{Family: "monospace", Size: 13}).
	Selectable(ui.SelectableOpts{
		OnCopy: func(s string) { showToast("Copied: " + s) },
	})
```

::callout{type="note" title="Read-only selection vs editable inputs"}
`Node.Selectable` is strictly for **read-only** prose, diagnostics, and logs. For editable text fields with carets, undo/redo, and OS UTF-16 IME composition, use `kit/edit.TextInput` or `kit/edit.TextArea` (see [Kit Edit Guide](../kit/edit.md) and [Kit Edit Reference](/reference/kit/edit)).
::

## Font Bundling, Fallback, and Language Tags

- **Fallback chains & script tags:** `TextStyle.Family` takes a comma-separated fallback chain (`"Inter, JetBrains Mono, system-ui"`), falling through to OS script-aware fallback fonts guided by `TextStyle.Lang` (for example, `"ja"` vs `"zh-Hant"` select appropriate Han glyph variants, and `"ko"` enables Korean word-level line breaking).
- **Embedding TTF/OTF fonts:** Call `text.RegisterAppFont(fontBytes, "Inter")` during startup (before `App.Run()`) so Frame 1 shapes with your bundled font immediately with zero fallback flash. Keep the passed byte slice immutable—the text engine retains it directly.

```go [fonts.go]
//go:embed fonts/Inter-Variable.ttf
var interTTF []byte

func init() {
	if err := text.RegisterAppFont(interTTF, "Inter"); err != nil {
		panic(err)
	}
}
```

## Incremental Document Layout (`text.Source` and `text.DocLayout`)

Shaping a 50,000-line file inside a single `ui.Text(c, hugeString)` forces the shaper to process the entire document at once. For large logs, markdown panes, and code editors, Etch pairs two incremental structures—accessible directly via **`ui.TextSource(c, src, style)`** or `gfx/text`:

1. **`*text.Source` (Paragraph B+ Tree Rope):** Stores paragraphs in balanced leaf chunks (`<= 64` paragraphs/leaf) with per-subtree summaries of `(paras, bytes, utf16, runes)`. `Edit` (UTF-8 bytes) and `EditUTF16` (UTF-16 code units for IME) mutate in **`O(log P + edit_bytes)`** without whole-document string copies and record the dirty paragraph range `[startPara, oldEndPara -> newEndPara]`.
2. **`*text.DocLayout` (Fenwick Tree + Lazy Window):** Maintains a 1-indexed **Fenwick tree (Binary Indexed Tree)** over per-paragraph heights. Off-screen paragraphs keep O(1) deterministic height estimates; calling `EnsureWindow(y0, y1)` or `ForEachVisibleLine(y0, y1, fn)` shapes **only the paragraphs intersecting the viewport**, invokes an optional lazy `ParagraphStyler` only for visible paragraphs, and updates prefix heights in **`O(log P)`**.

```lineform
@title "text.Source B+ Tree Rope & DocLayout Fenwick Lazy Shaping Window"

col gap=1.6 align=stretch {
  rope: group "*text.Source · Chunked Paragraph B+ Tree Rope" badge="O(log P) EDIT" {
    row gap=1.6 align=center {
      edit: box "Edit() / EditUTF16()" accent sub="Bytes or UTF-16" detail="Incremental edit without copying the whole document"
      btree: box "Internal Summaries" fill=solid sub="paras · bytes · utf16 · runes" detail="Balanced internal nodes speed up O(log P) offset conversions"
      leaves: box "Leaf Chunks (<= 64)" fill=dots sub="Dirty [start..newEnd]" detail="Tracks monotonic Version() and dirty paragraph range"
    }
  }
  doc: group "*text.DocLayout · Fenwick BIT & Lazy Viewport Shaping" badge="O(visible) SHAPE" {
    row gap=1.6 align=center {
      bit: store "Fenwick BIT\nHeight Prefix Sum" color=cyan sub="ParagraphY / AtY\nO(log P)" detail="Unshaped off-screen paragraphs use O(1) deterministic height estimates"
      win: box "EnsureWindow(y0, y1)" accent fill=solid sub="Shapes visible only" detail="Runs optional lazy ParagraphStyler + native shaper only on dirty visible paras"
      out: box "Visible Lines\nEmit / Caret / Select" color=green sub="Zero off-screen work" detail="Updates Fenwick delta in O(log P) and emits only on-screen glyphs"
    }
  }
}

rope.edit -> rope.btree -> rope.leaves style=signal
rope.leaves#s -> doc.bit#n "SyncSourceDelta()" style=signal
doc.bit -> doc.win -> doc.out style=signal
doc.win#w -> doc.bit#e "height delta" style=dashed
```

## Common Pitfalls

1. **Expecting `.Truncate(...)` to work inside an unbounded `Row`:** `.Truncate(...)` sets `MaxLines = 1` (when unset) and auto-enables horizontal `Shrink(1)`, but if the enclosing `Row` is `W(ui.Auto)`, there is no outer width bound to truncate against. Give the parent `W(ui.Fill)` or `MaxW(...)`.
2. **Updating a 60–120 Hz counter with `ui.Textf` inside a large scope:** Rebuilds the whole enclosing scope every frame. Wrap the read in a tiny leaf [`ui.Scope`](./roots-scopes-and-state.md), or use `control.ObservedText` ([Kit Control Reference](/reference/kit/control)) when reading an L1 `ui.Channel`.
3. **Registering embedded fonts after creating windows (or mutating the slice):** Call `text.RegisterAppFont(...)` before `App.Run()` to prevent Frame-1 fallback flicker, and never mutate the retained `[]byte`.
4. **Mixing UTF-8 bytes, runes, and UTF-16 code units:** `text.Span.End`, `TextColorSpan`, and `text.Layout` carets use **rune offsets**; `Source.Edit` uses **UTF-8 bytes**; `Source.EditUTF16` and `sys/input.TextInputClient` (OS IME) use **UTF-16 code units**.
5. **Passing a 50,000-line file to `ui.Text(c, hugeString)`:** A single `ui.Text` shapes as one block. Use `ui.TextSource(c, src)` (`DocLayout`) or virtualized [`ui.ForN`](./layout.md) for large multi-paragraph documents.
6. **Mutating a cached `*text.Layout` from `sys.Layout(...)`:** `System.Layout` returns a shared cached instance—call `System.Shape` when you need caller-owned ownership, and always read `Line.GlyphY(g)` / `Line.GlyphCluster(g)` when walking incremental lines.

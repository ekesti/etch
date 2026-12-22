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

```lineform inspector
@title "Pure-Go Native Typography Pipeline (CGO_ENABLED=0)"
@port_labels

@style main { style=signal }
@style bmp { color=green style=signal }
@style vec { color=cyan style=signal }

col gap=2.1 align=center {
  row gap=1.8 align=center {
    src: box "ui.Text / Textf\nRichText / Source" fill=solid detail="Inherits EnvFg & EnvTextStyle from env_cascade"
    shape: box "Native OS Shaper" accent sub="CoreText · DirectWrite · Pango" detail="Zero-CGO native bindings with OS font fallback, OpenType features & color emoji"
    wrap: box "Wrap, BiDi & Render Route" sub="UAX #14 · Balance · Pretty" size=[14.4, 4.4] accent ports=[
      { id="bmp", side=s, label="<=1.5x & <64dp", along=0.22 },
      { id="vec", side=s, label=">1.5x / rot / >=64dp", along=0.78 }
    ] detail="Grapheme-safe ellipsis, justification, BiDi runs, and automatic bitmap-vs-Slug routing (CacheLayer/CacheScaled stay bitmap when axis-aligned)"
  }
  row gap=2.6 align=stretch {
    atlas: store "Glyph Bitmap Atlas (KindGlyphRun)" sub="OS font-smoothed + color emoji" color=green fill=dots detail="Shared GPU alpha/color pages; subtle scales <= 1.5x and axis-aligned CacheScaled stay crisp without jitter"
    slug: box "Slug Vector Curves (KindCurve)" sub="text.GlyphPath · GPU curve outlines" color=cyan fill=hatch detail="Crisp GPU curve outlines for > 1.5x magnification, rotation, perspective, negative scale, or >= 64 DIP display text"
  }
}

src#e -> shape#w id=w_sh use=main
shape#e -> wrap#w id=w_wr use=main
wrap.bmp -> atlas#n id=w_bmp use=bmp
wrap.vec -> slug#n id=w_vec use=vec

dim src#w .. shape#e "Zero-CGO native shaping (shared *text.System)" offset=-1.4 color=cyan
note atlas "CacheLayer / CacheScaled stay bitmap when axis-aligned" side=s n=1

@step "1. Zero-CGO Shaping & BiDi Wrap" focus=[src, shape, wrap] wires=[w_sh, w_wr] caption="Native OS shapers (CoreText, DirectWrite, Pango) feed cross-platform UAX #14 wrapping, BiDi reordering, and grapheme-safe truncation."
@step "2. Bitmap Atlas Path (<=1.5x & <64dp)" focus=[wrap, atlas] wires=[w_bmp] caption="Axis-aligned body text in [0, 1.5x] (and CacheScaled) stays on native OS font-smoothed bitmap atlas pages plus color emoji."
@step "3. Slug Vector Curves (>1.5x / Rot / >=64dp)" focus=[wrap, slug] wires=[w_vec] caption="Magnification > 1.5x, rotation, perspective, negative scales, or >= 64 DIP text promote automatically to GPU Slug vector curves."
```

## Choosing `ui.Text`, `ui.Textf`, `ui.RichText`, and `ui.TextSource`

All four primitives inherit ambient `ui.WithTextStyle` and `ui.WithFg` defaults from `env_cascade` and return a standard `ui.Node`. Pick based on formatting richness, update frequency, and document size:

| Primitive | Best For | Selection / Editing | Scaling & Update Model |
| :--- | :--- | :--- | :--- |
| **`ui.Text` / `ui.Textf`** | Single-style labels, headings, formatted prose | Add `.Selectable(...)` for read-only drag/copy | Rebuilds only enclosing `ui.Scope`; use `control.ObservedText` for 60–120 Hz L1 `Channel` readouts. |
| **`ui.RichText(spans)`** | Mixed inline fonts, colors, underlines, clickable links, `U+FFFC` objects | Per-span `OnClick` hit-testing + optional `.Selectable(...)` | Single shaped `text.Layout` across wrapped lines and BiDi runs. |
| **`ui.TextSource(src)`** | 50k+ line logs, markdown panes, multi-paragraph documents | Optional `.Selectable(...)` or custom editor bridge | `*text.Source` B+ tree rope (`O(log P)` edits) + Fenwick `DocLayout` (`O(visible)` shaping). |
| **`kit/edit` (`TextInput` / `TextArea`)** | Editable single-line fields and multi-line text areas | Full caret, undo/redo, selection, and UTF-16 OS IME | Uses `TextBuffer` with sparse L1 caret blink and automatic large-doc promotion. |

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

```lineform inspector
@title "text.Source B+ Tree Rope & DocLayout Fenwick Lazy Window"

@style edit { color=cyan style=signal }
@style lazy { style=signal accent }

row gap=1.5 align=center {
  col gap=1.5 align=stretch {
    rope: record "*text.Source B+ Tree Rope" accent badge="O(log P)" detail="Chunked paragraph B+ tree (<=64 paras/leaf); Edit() UTF-8 / EditUTF16() mutates without whole-doc copy" {
      sum: "Internal: paras·bytes·utf16·runes" color=blue
      leaf: "Leaf (<=64): dirty [start..end]" color=cyan badge="EDIT"
    }
    bit: record "*text.DocLayout Fenwick BIT" color=cyan badge="O(log P)" detail="1-indexed Binary Indexed Tree over paragraph heights; ParagraphY / AtY in O(log P)" {
      est: "Off-screen: O(1) est. height" color=blue
      vis: "Visible [y0..y1]: shaped delta" color=green badge="LIVE"
    }
  }
  vp: group "50k-Line Viewport (Lazy Shaping)" border=dashed padding=0.8 {
    col gap=0.8 align=stretch {
      above: region "Off-screen Above (O(1) est.)" fill=dots size=[9.8, 2.8] detail="Unshaped paragraphs keep deterministic height estimates"
      win: box "Visible Window [y0..y1]" accent fill=solid sub="ParagraphStyler + Shaper" size=[9.8, 4.0] detail="EnsureWindow / ForEachVisibleLine shapes ONLY dirty paragraphs intersecting [y0..y1]"
      below: region "Off-screen Below (O(1) est.)" fill=dots size=[9.8, 2.8] detail="Zero off-screen shaping or glyph emission"
    }
  }
}

rope.leaf#s -> bit#n "SyncSourceDelta()" id=w_sync use=edit
bit.vis#e <-> vp.win#w "EnsureWindow / delta" id=w_win use=lazy
dim vp.win#n:1 .. vp.win#s:1 "y0..y1" offset=1.1 accent
note rope "Edit / EditUTF16: O(log P + edit_bytes)" side=n n=1

@step "1. O(log P) Dirty Rope Edit" focus=[rope, bit] wires=[w_sync] caption="Edit() / EditUTF16() mutates balanced leaf chunks (<=64 paras) in O(log P + edit_bytes) and forwards dirty [start..end] via SyncSourceDelta()."
@step "2. O(visible) Lazy Viewport Shape" focus=[bit, vp.win, vp.above, vp.below] wires=[w_win] caption="EnsureWindow(y0, y1) shapes only visible dirty paragraphs and writes exact height deltas back into the Fenwick BIT in O(log P)."
```

## Common Pitfalls

1. **Expecting `.Truncate(...)` to work inside an unbounded `Row`:** `.Truncate(...)` sets `MaxLines = 1` (when unset) and auto-enables horizontal `Shrink(1)`, but if the enclosing `Row` is `W(ui.Auto)`, there is no outer width bound to truncate against. Give the parent `W(ui.Fill)` or `MaxW(...)`.
2. **Updating a 60–120 Hz counter with `ui.Textf` inside a large scope:** Rebuilds the whole enclosing scope every frame. Wrap the read in a tiny leaf [`ui.Scope`](./roots-scopes-and-state.md), or use `control.ObservedText` ([Kit Control Reference](/reference/kit/control)) when reading an L1 `ui.Channel`.
3. **Registering embedded fonts after creating windows (or mutating the slice):** Call `text.RegisterAppFont(...)` before `App.Run()` to prevent Frame-1 fallback flicker, and never mutate the retained `[]byte`.
4. **Mixing UTF-8 bytes, runes, and UTF-16 code units:** `text.Span.End`, `TextColorSpan`, and `text.Layout` carets use **rune offsets**; `Source.Edit` uses **UTF-8 bytes**; `Source.EditUTF16` and `sys/input.TextInputClient` (OS IME) use **UTF-16 code units**.
5. **Passing a 50,000-line file to `ui.Text(c, hugeString)`:** A single `ui.Text` shapes as one block. Use `ui.TextSource(c, src)` (`DocLayout`) or virtualized [`ui.ForN`](./layout.md) for large multi-paragraph documents.
6. **Mutating a cached `*text.Layout` from `sys.Layout(...)`:** `System.Layout` returns a shared cached instance—call `System.Shape` when you need caller-owned ownership, and always read `Line.GlyphY(g)` / `Line.GlyphCluster(g)` when walking incremental lines.

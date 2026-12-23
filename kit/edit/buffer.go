// Package edit provides headless text-editing primitives and components
// (TextBuffer, TextInput, TextArea, NumberInput) built on Etch's text shaping,
// UTF-16 IME, pointer capture, and accessibility pipelines.
package edit

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

const (
	defaultMaxUndo          = 100
	defaultMaxUndoBytes     = 16 << 20 // 16 MiB UTF-16 delta budget
	defaultMaxCoalesceUnits = 4096     // 8 KiB per coalesced typing chunk
)

type editKind uint8

const (
	editNone editKind = iota
	editInsert
	editBackspace
	editDelete
	editOther
)

type undoDelta struct {
	pos          int
	oldUnits     []uint16
	newUnits     []uint16
	prevAnchor   int
	prevCaret    int
	prevAffinity text.Affinity
	nextAnchor   int
	nextCaret    int
	nextAffinity text.Affinity
	txGroup      uint64
}

type lastUnmarkState struct {
	start   int
	end     int
	origEnd int
	prePos  int
	preLen  int
	preOld  []uint16
	anchor  int
	caret   int
	aff     text.Affinity
	inTx    bool
	pushed  bool
}

// TextBuffer is a headless UTF-16/rune text editing controller implementing
// input.TextInputClient with undo/redo coalescing, word/line/grapheme
// navigation, shaped *text.Layout geometry, and reactive ui.State[string] binding.
type TextBuffer struct {
	Multiline    bool
	ReadOnly     bool
	MaxLength    int  // max runes; 0 = unlimited
	MaskChar     rune // non-zero masks DisplayText while preserving real Text
	MaxUndo      int  // max logical undo steps; 0 defaults to 100, <0 disables undo
	MaxUndoBytes int  // max undo delta bytes; <=0 defaults to 16 MiB
	Filter       func(string) string
	OnChange     func(string)

	units    []uint16
	runes    []rune
	anchor   int
	caret    int
	affinity text.Affinity

	marked        input.TextRange
	hasMarked     bool
	hasPreMark    bool
	preMarkPos    int
	preMarkCurLen int
	preMarkOld    []uint16
	preMarkAnchor int
	preMarkCaret  int
	preMarkAff    text.Affinity
	hasLastUnmark bool
	lastUnmark    lastUnmarkState

	preferredX    float32
	hasPreferredX bool
	preferredCol  int

	undoStack      []undoDelta
	redoStack      []undoDelta
	txPending      []undoDelta
	undoSteps      int
	undoUnits      int
	redoUnits      int
	txPendingUnits int
	lastEditKind   editKind
	lastEditCaret  int
	txDepth        int
	txSeq          uint64
	activeTxGroup  uint64

	layout          *text.Layout
	layoutDirty     bool
	textEditGen     uint64
	layoutShapedGen uint64
	shaper          func(displayText string) *text.Layout
	doc             *text.DocLayout
	docSrc          *text.Source
	docDirty        bool
	docParams       text.Params
	docSys          *text.System
	docParamsFn     func() text.Params
	newlineCount    int
	scrollX         float32
	scrollY         float32
	viewportH       float32
	originX         float32
	originY         float32
	lineHeight      float32
	charAdvance     float32
	bounds          text.Boundaries
	localBounds     text.Boundaries
	boundsValid     bool
	cachedText      string
	cachedTextValid bool
	useSourceView   bool
	bound           *ui.State[string]
	displayState    ui.State[string]
	rev             ui.State[uint64]
	caretRev        uint64
	onIMEEdit       func()
	placeholder     string
	lastSynced      string
	hasSynced       bool
}

func countNewlinesRunes(rs []rune) int {
	n := 0
	for _, r := range rs {
		if r == '\n' {
			n++
		}
	}
	return n
}

func initTextBuffer(b *TextBuffer, initial string) {
	r := []rune(initial)
	u := utf16.Encode(r)
	n := len(u)
	b.MaxUndo = defaultMaxUndo
	b.units = u
	b.runes = r
	b.newlineCount = countNewlinesRunes(r)
	b.textEditGen = 1
	b.anchor = n
	b.caret = n
	b.preferredCol = -1
	b.lineHeight = 18
	b.charAdvance = 8
	b.displayState.Set(initial)
	b.lastSynced = initial
	b.hasSynced = true
}

// NewTextBuffer constructs a detached TextBuffer initialized with text and caret at end.
func NewTextBuffer(initial string) *TextBuffer {
	b := &TextBuffer{}
	initTextBuffer(b, initial)
	return b
}

// UseTextBuffer pins a TextBuffer created with NewTextBuffer to the active ui.Scope.
func UseTextBuffer(c *ui.Ctx, initial string) *TextBuffer {
	return ui.Use(c, func(b *TextBuffer) { initTextBuffer(b, initial) })
}

func (b *TextBuffer) effectiveMaxUndo() int {
	if b.MaxUndo < 0 {
		return 0
	}
	if b.MaxUndo == 0 {
		return defaultMaxUndo
	}
	return b.MaxUndo
}

func (b *TextBuffer) effectiveMaxUndoUnits() int {
	bytes := b.MaxUndoBytes
	if bytes <= 0 {
		bytes = defaultMaxUndoBytes
	}
	return max(bytes/2, 1)
}

func (b *TextBuffer) maxCoalesceUnits() int {
	return min(defaultMaxCoalesceUnits, max(b.effectiveMaxUndoUnits()/4, 1))
}

func deltaUnits(d undoDelta) int {
	return len(d.oldUnits) + len(d.newUnits)
}

func (b *TextBuffer) clearRedo() {
	if len(b.redoStack) > 0 {
		clear(b.redoStack)
		b.redoStack = b.redoStack[:0]
	}
	b.redoUnits = 0
}

func (b *TextBuffer) clearHistory() {
	if len(b.undoStack) > 0 {
		clear(b.undoStack)
		b.undoStack = b.undoStack[:0]
	}
	b.undoSteps = 0
	b.undoUnits = 0
	b.clearRedo()
	if len(b.txPending) > 0 {
		clear(b.txPending)
		b.txPending = b.txPending[:0]
	}
	b.txPendingUnits = 0
	b.txDepth = 0
	b.activeTxGroup = 0
	b.lastEditKind = editNone
	b.clearLastUnmark()
}

func (b *TextBuffer) logicalStepEnd(start int) int {
	if start >= len(b.undoStack) {
		return len(b.undoStack)
	}
	grp := b.undoStack[start].txGroup
	if grp == 0 {
		return start + 1
	}
	end := start + 1
	for end < len(b.undoStack) && b.undoStack[end].txGroup == grp {
		end++
	}
	return end
}

func (b *TextBuffer) trimUndoStack(protectGroup uint64) {
	maxU := b.effectiveMaxUndo()
	if maxU <= 0 {
		if len(b.undoStack) > 0 {
			clear(b.undoStack)
			b.undoStack = b.undoStack[:0]
		}
		b.undoSteps = 0
		b.undoUnits = 0
		return
	}
	maxUnits := b.effectiveMaxUndoUnits()
	drop := 0
	for drop < len(b.undoStack) && (b.undoSteps > maxU || (b.undoUnits > maxUnits && b.undoSteps > 1)) {
		if protectGroup != 0 && b.undoStack[drop].txGroup == protectGroup {
			break
		}
		end := b.logicalStepEnd(drop)
		if end >= len(b.undoStack) {
			break
		}
		for k := drop; k < end; k++ {
			b.undoUnits -= deltaUnits(b.undoStack[k])
		}
		drop = end
		b.undoSteps--
	}
	if drop > 0 {
		rem := len(b.undoStack) - drop
		copy(b.undoStack, b.undoStack[drop:])
		clear(b.undoStack[rem:])
		b.undoStack = b.undoStack[:rem]
	}
	// Hard byte ceiling: if even a single logical step exceeds 4x budget, drop it
	// so undo memory stays strictly bounded on pathological single-op pastes.
	if b.undoSteps == 1 && b.undoUnits > maxUnits*4 && (protectGroup == 0 || b.undoStack[0].txGroup != protectGroup) {
		clear(b.undoStack)
		b.undoStack = b.undoStack[:0]
		b.undoSteps = 0
		b.undoUnits = 0
	}
}

func (b *TextBuffer) flushOpenTransaction() uint64 {
	if b.txDepth <= 0 {
		return 0
	}
	grp := b.activeTxGroup
	maxU := b.effectiveMaxUndo()
	if maxU > 0 && len(b.txPending) > 0 {
		b.undoStack = append(b.undoStack, b.txPending...)
		b.undoUnits += b.txPendingUnits
		b.undoSteps++
		b.clearRedo()
	}
	if len(b.txPending) > 0 {
		clear(b.txPending)
		b.txPending = b.txPending[:0]
	}
	b.txPendingUnits = 0
	b.txDepth = 0
	b.activeTxGroup = 0
	b.lastEditKind = editNone
	return grp
}

func (b *TextBuffer) effectiveLineHeight() float32 {
	if b.lineHeight > 0 {
		return b.lineHeight
	}
	return 18
}

func (b *TextBuffer) effectiveCharAdvance() float32 {
	if b.charAdvance > 0 {
		return b.charAdvance
	}
	return 8
}

func (b *TextBuffer) ensureState() {
	b.syncDisplayState()
}

func (b *TextBuffer) bumpRev() {
	b.rev.Set(b.rev.Peek() + 1)
}

func (b *TextBuffer) clamp(i int) int {
	return max(0, min(i, len(b.units)))
}

func isHighSurrogate(u uint16) bool { return u >= 0xD800 && u <= 0xDBFF }
func isLowSurrogate(u uint16) bool  { return u >= 0xDC00 && u <= 0xDFFF }

func snapUTF16Down(u []uint16, i int) int {
	if i <= 0 {
		return 0
	}
	if i >= len(u) {
		return len(u)
	}
	if isLowSurrogate(u[i]) && isHighSurrogate(u[i-1]) {
		return i - 1
	}
	return i
}

func snapUTF16Up(u []uint16, i int) int {
	if i <= 0 {
		return 0
	}
	if i >= len(u) {
		return len(u)
	}
	if isLowSurrogate(u[i]) && isHighSurrogate(u[i-1]) {
		return i + 1
	}
	return i
}

func utf16PrevRune(u []uint16, i int) int {
	if i <= 0 {
		return 0
	}
	i--
	if i > 0 && isLowSurrogate(u[i]) && isHighSurrogate(u[i-1]) {
		return i - 1
	}
	return i
}

func utf16NextRune(u []uint16, i int) int {
	if i >= len(u) {
		return len(u)
	}
	if i+1 < len(u) && isHighSurrogate(u[i]) && isLowSurrogate(u[i+1]) {
		return i + 2
	}
	return i + 1
}

func countRunesUTF16(u []uint16) int {
	n := 0
	for i := 0; i < len(u); n++ {
		i = utf16NextRune(u, i)
	}
	return n
}

func (b *TextBuffer) rebuildRunes() {
	b.runes = utf16.Decode(b.units)
	b.newlineCount = countNewlinesRunes(b.runes)
	b.textEditGen++
	b.boundsValid = false
	b.cachedTextValid = false
	b.invalidateLayout()
}

func (b *TextBuffer) ensureBoundaries() *text.Boundaries {
	if !b.boundsValid {
		b.bounds.Reset(b.runes)
		b.boundsValid = true
	}
	return &b.bounds
}

func isGraphemeJoinerOrRI(r rune) bool {
	if r < 0x80 {
		return false
	}
	if r == '\u200D' || (r >= 0x1F1E6 && r <= 0x1F1FF) || (r >= 0xFE00 && r <= 0xFE0F) ||
		(r >= 0x1F3FB && r <= 0x1F3FF) || (r >= 0xE0020 && r <= 0xE007F) || (r >= 0xE0100 && r <= 0xE01EF) ||
		(r >= 0x1100 && r <= 0x11FF) || (r >= 0xA960 && r <= 0xA97F) || (r >= 0xD7B0 && r <= 0xD7FF) {
		return true
	}
	return unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Mc, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r)
}

func (b *TextBuffer) prevGraphemeRune(rIdx int) int {
	n := len(b.runes)
	if rIdx <= 0 || n == 0 {
		return 0
	}
	if rIdx > n {
		rIdx = n
	}
	prev := b.runes[rIdx-1]
	if prev < 0x80 {
		if prev == '\n' && rIdx >= 2 && b.runes[rIdx-2] == '\r' {
			return rIdx - 2
		}
		if rIdx < 2 || b.runes[rIdx-2] < 0x80 {
			return rIdx - 1
		}
	}
	winStart := max(0, rIdx-32)
	for winStart > 0 && (isGraphemeJoinerOrRI(b.runes[winStart]) || isGraphemeJoinerOrRI(b.runes[winStart-1]) || b.runes[winStart-1] == '\r') {
		winStart--
	}
	winEnd := min(n, rIdx+32)
	for winEnd < n && (isGraphemeJoinerOrRI(b.runes[winEnd]) || b.runes[winEnd-1] == '\u200D' || b.runes[winEnd-1] == '\r') {
		winEnd++
	}
	b.localBounds.Reset(b.runes[winStart:winEnd])
	return winStart + b.localBounds.PrevGrapheme(rIdx-winStart)
}

func (b *TextBuffer) nextGraphemeRune(rIdx int) int {
	n := len(b.runes)
	if rIdx >= n {
		return n
	}
	if rIdx < 0 {
		rIdx = 0
	}
	cur := b.runes[rIdx]
	if cur < 0x80 {
		if cur == '\r' && rIdx+1 < n && b.runes[rIdx+1] == '\n' {
			return rIdx + 2
		}
		if rIdx+1 >= n || b.runes[rIdx+1] < 0x80 {
			return rIdx + 1
		}
	}
	winStart := max(0, rIdx-32)
	for winStart > 0 && (isGraphemeJoinerOrRI(b.runes[winStart]) || isGraphemeJoinerOrRI(b.runes[winStart-1]) || b.runes[winStart-1] == '\r') {
		winStart--
	}
	winEnd := min(n, rIdx+32)
	for winEnd < n && (isGraphemeJoinerOrRI(b.runes[winEnd]) || b.runes[winEnd-1] == '\u200D' || b.runes[winEnd-1] == '\r') {
		winEnd++
	}
	b.localBounds.Reset(b.runes[winStart:winEnd])
	return winStart + b.localBounds.NextGrapheme(rIdx-winStart)
}

func (b *TextBuffer) wordAtRune(i int) (start, end int) {
	n := len(b.runes)
	if n == 0 {
		return 0, 0
	}
	if i < 0 {
		i = 0
	} else if i >= n {
		i = n - 1
	}
	start, end = i, i
	for start > 0 && b.runes[start-1] != '\n' && !text.WordBoundary(b.runes[start-1], b.runes[start]) {
		start--
	}
	if b.runes[i] != '\n' {
		end = i + 1
		for end < n && b.runes[end] != '\n' && !text.WordBoundary(b.runes[end-1], b.runes[end]) {
			end++
		}
	}
	return start, end
}

func (b *TextBuffer) prevWordRune(i int) int {
	n := len(b.runes)
	if i > n {
		i = n
	}
	for i > 0 && !text.IsWordRune(b.runes[i-1]) {
		i--
	}
	if i > 0 {
		i--
		for i > 0 && !text.WordBoundary(b.runes[i-1], b.runes[i]) {
			i--
		}
	}
	return i
}

func (b *TextBuffer) nextWordRune(i int) int {
	n := len(b.runes)
	if i < 0 {
		i = 0
	}
	for i < n && !text.IsWordRune(b.runes[i]) {
		i++
	}
	if i < n {
		i++
		for i < n && !text.WordBoundary(b.runes[i-1], b.runes[i]) {
			i++
		}
	}
	return i
}

// UTF16ToRune converts a UTF-16 code unit offset in b to a rune index.
func (b *TextBuffer) UTF16ToRune(utf16Idx int) int {
	i := max(0, min(utf16Idx, len(b.units)))
	if len(b.units) == len(b.runes) {
		return i
	}
	i = snapUTF16Down(b.units, i)
	r := 0
	for k := 0; k < i; r++ {
		k = utf16NextRune(b.units, k)
	}
	return r
}

// RuneToUTF16 converts a rune index in b to a UTF-16 code unit offset.
func (b *TextBuffer) RuneToUTF16(runeIdx int) int {
	if runeIdx <= 0 {
		return 0
	}
	if runeIdx >= len(b.runes) {
		return len(b.units)
	}
	if len(b.units) == len(b.runes) {
		return runeIdx
	}
	u := 0
	for i := 0; i < runeIdx && i < len(b.runes); i++ {
		if b.runes[i] > 0xFFFF {
			u += 2
		} else {
			u++
		}
	}
	return min(u, len(b.units))
}

// Text returns the real plain text stored in b.
func (b *TextBuffer) Text() string {
	if b.cachedTextValid {
		return b.cachedText
	}
	b.cachedText = string(b.runes)
	b.cachedTextValid = true
	return b.cachedText
}

// DisplayText returns the rendered text (masked by MaskChar when non-zero).
func (b *TextBuffer) DisplayText() string {
	if b.MaskChar == 0 {
		return b.Text()
	}
	n := len(b.runes)
	if n == 0 {
		return ""
	}
	return strings.Repeat(string(b.MaskChar), n)
}

// Len returns the document length in UTF-16 code units.
func (b *TextBuffer) Len() int { return len(b.units) }

// RuneCount returns the document length in Unicode runes.
func (b *TextBuffer) RuneCount() int { return len(b.runes) }

// HasSelection reports whether a non-empty range is selected.
func (b *TextBuffer) HasSelection() bool { return b.anchor != b.caret }

func (b *TextBuffer) selBounds() (int, int) {
	a, e := b.clamp(b.anchor), b.clamp(b.caret)
	if e < a {
		return e, a
	}
	return a, e
}

// RuneSelection returns the ordered [start, end] selection range in rune indices.
func (b *TextBuffer) RuneSelection() [2]int {
	a, e := b.selBounds()
	return [2]int{b.UTF16ToRune(a), b.UTF16ToRune(e)}
}

// DirectedRuneSelection returns the directed [anchor, caret] selection bounds
// in 0-based rune offsets. When reversed, caret < anchor.
func (b *TextBuffer) DirectedRuneSelection() (anchor, caret int) {
	return b.UTF16ToRune(b.clamp(b.anchor)), b.UTF16ToRune(b.clamp(b.caret))
}

// SelectedText returns the currently selected real substring.
func (b *TextBuffer) SelectedText() string {
	a, e := b.selBounds()
	if e <= a {
		return ""
	}
	return string(utf16.Decode(b.units[a:e]))
}

func (b *TextBuffer) normalizeInput(txt string) string {
	if txt == "" {
		return ""
	}
	if b.Multiline {
		if strings.ContainsRune(txt, '\r') {
			txt = strings.ReplaceAll(txt, "\r\n", "\n")
			txt = strings.ReplaceAll(txt, "\r", "\n")
		}
	} else {
		if strings.ContainsAny(txt, "\r\n") {
			txt = strings.ReplaceAll(txt, "\r\n", "")
			txt = strings.ReplaceAll(txt, "\r", "")
			txt = strings.ReplaceAll(txt, "\n", "")
		}
	}
	if b.Filter != nil {
		txt = b.Filter(txt)
	}
	return txt
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	n := 0
	for idx := range s {
		if n == maxRunes {
			return s[:idx]
		}
		n++
	}
	return s
}

func (b *TextBuffer) ensureDocSource() *text.Source {
	if b.docSrc == nil {
		b.docSrc = text.NewSource(b.Text())
	}
	return b.docSrc
}

func (b *TextBuffer) clearPreMark() {
	b.hasPreMark = false
	b.preMarkPos = 0
	b.preMarkCurLen = 0
	b.preMarkOld = nil
}

func (b *TextBuffer) clearLastUnmark() {
	if b.hasLastUnmark {
		b.hasLastUnmark = false
		b.lastUnmark = lastUnmarkState{}
	}
}

func (b *TextBuffer) takeLastUnmark() lastUnmarkState {
	lu := b.lastUnmark
	b.hasLastUnmark = false
	b.lastUnmark = lastUnmarkState{}
	return lu
}

func (b *TextBuffer) popLastUnmarkUndo(inTx bool, prePos, preLen int) {
	if inTx {
		if b.txDepth > 0 && len(b.txPending) > 0 {
			top := b.txPending[len(b.txPending)-1]
			if top.pos == prePos && len(top.newUnits) == preLen {
				b.txPendingUnits -= deltaUnits(top)
				b.txPending[len(b.txPending)-1] = undoDelta{}
				b.txPending = b.txPending[:len(b.txPending)-1]
			}
		}
		return
	}
	if b.txDepth == 0 && len(b.undoStack) > 0 {
		top := b.undoStack[len(b.undoStack)-1]
		if top.txGroup == 0 && top.pos == prePos && len(top.newUnits) == preLen {
			b.undoUnits -= deltaUnits(top)
			b.undoStack[len(b.undoStack)-1] = undoDelta{}
			b.undoStack = b.undoStack[:len(b.undoStack)-1]
			if b.undoSteps > 0 {
				b.undoSteps--
			}
		}
	}
}

func decodeUTF16RunesTo(dst []rune, u []uint16) []rune {
	if len(u) == 0 {
		return dst[:0]
	}
	bmp := true
	for _, v := range u {
		if v >= 0xD800 && v <= 0xDFFF {
			bmp = false
			break
		}
	}
	if bmp {
		if cap(dst) < len(u) {
			dst = make([]rune, len(u))
		} else {
			dst = dst[:len(u)]
		}
		for i, v := range u {
			dst[i] = rune(v)
		}
		return dst
	}
	return utf16.Decode(u)
}

func (b *TextBuffer) applySplice(a, e int, ins []uint16, insRunes []rune, insStr string) {
	var ra, re int
	if len(b.units) == len(b.runes) {
		ra, re = a, e
	} else {
		ra = countRunesUTF16(b.units[:a])
		re = ra + countRunesUTF16(b.units[a:e])
	}
	var stackRunes [16]rune
	if len(ins) > 0 && len(insRunes) == 0 {
		insRunes = decodeUTF16RunesTo(stackRunes[:0], ins)
	}
	if re > ra {
		b.newlineCount -= countNewlinesRunes(b.runes[ra:re])
	}
	if len(insRunes) > 0 {
		b.newlineCount += countNewlinesRunes(insRunes)
	}
	b.units = slices.Replace(b.units, a, e, ins...)
	b.runes = slices.Replace(b.runes, ra, re, insRunes...)
	b.textEditGen++
	if b.docSrc != nil || b.doc != nil {
		if len(ins) > 0 && insStr == "" {
			insStr = string(insRunes)
		}
		if b.docSrc != nil {
			b.docSrc.EditUTF16(a, e-a, insStr)
		}
		if b.doc != nil && b.doc.Source() != b.docSrc {
			b.doc.Source().EditUTF16(a, e-a, insStr)
		}
	}
	b.boundsValid = false
	b.cachedTextValid = false
	b.invalidateLayout()
}

func encodeStringParts(txt string, rScratch *[4]rune, uScratch *[4]uint16) ([]rune, []uint16) {
	if txt == "" {
		return nil, nil
	}
	if len(txt) <= 4 {
		r, sz := utf8.DecodeRuneInString(txt)
		if sz == len(txt) {
			rScratch[0] = r
			if r <= 0xFFFF {
				uScratch[0] = uint16(r)
				return rScratch[:1], uScratch[:1]
			}
			r1, r2 := utf16.EncodeRune(r)
			uScratch[0], uScratch[1] = uint16(r1), uint16(r2)
			return rScratch[:1], uScratch[:2]
		}
	}
	rs := []rune(txt)
	return rs, utf16.Encode(rs)
}

func (b *TextBuffer) recordEditDelta(a, e int, ins []uint16, nextAnchor, nextCaret int, nextAff text.Affinity, kind editKind) {
	if b.effectiveMaxUndo() <= 0 {
		b.lastEditKind = editNone
		return
	}
	if b.txDepth == 0 &&
		(kind == editInsert || kind == editBackspace || kind == editDelete) &&
		b.lastEditKind == kind &&
		b.anchor == b.caret &&
		b.caret == b.lastEditCaret &&
		len(b.undoStack) > 0 {
		top := &b.undoStack[len(b.undoStack)-1]
		maxCoalesce := b.maxCoalesceUnits()
		if top.txGroup == 0 {
			switch kind {
			case editInsert:
				if a == e && len(top.oldUnits) == 0 && a == top.pos+len(top.newUnits) &&
					len(top.newUnits)+len(ins) <= maxCoalesce {
					top.newUnits = append(top.newUnits, ins...)
					top.nextAnchor = nextAnchor
					top.nextCaret = nextCaret
					top.nextAffinity = nextAff
					b.undoUnits += len(ins)
					b.clearRedo()
					b.trimUndoStack(0)
					b.lastEditKind = kind
					return
				}
			case editBackspace:
				if len(ins) == 0 && len(top.newUnits) == 0 && e == top.pos && a < e &&
					len(top.oldUnits)+(e-a) <= maxCoalesce {
					delLen := e - a
					oldLen := len(top.oldUnits)
					if cap(top.oldUnits) < oldLen+delLen {
						grown := make([]uint16, oldLen+delLen, max(oldLen*2, oldLen+delLen, 16))
						copy(grown[delLen:], top.oldUnits)
						copy(grown[:delLen], b.units[a:e])
						top.oldUnits = grown
					} else {
						top.oldUnits = top.oldUnits[:oldLen+delLen]
						copy(top.oldUnits[delLen:], top.oldUnits[:oldLen])
						copy(top.oldUnits[:delLen], b.units[a:e])
					}
					top.pos = a
					top.nextAnchor = nextAnchor
					top.nextCaret = nextCaret
					top.nextAffinity = nextAff
					b.undoUnits += delLen
					b.clearRedo()
					b.trimUndoStack(0)
					b.lastEditKind = kind
					return
				}
			case editDelete:
				if len(ins) == 0 && len(top.newUnits) == 0 && a == top.pos && a < e &&
					len(top.oldUnits)+(e-a) <= maxCoalesce {
					delLen := e - a
					top.oldUnits = append(top.oldUnits, b.units[a:e]...)
					top.nextAnchor = nextAnchor
					top.nextCaret = nextCaret
					top.nextAffinity = nextAff
					b.undoUnits += delLen
					b.clearRedo()
					b.trimUndoStack(0)
					b.lastEditKind = kind
					return
				}
			}
		}
	}
	var oldU []uint16
	if e > a {
		oldU = slices.Clone(b.units[a:e])
	}
	var newU []uint16
	if len(ins) > 0 {
		newU = slices.Clone(ins)
	}
	b.pushUndo(undoDelta{
		pos:          a,
		oldUnits:     oldU,
		newUnits:     newU,
		prevAnchor:   b.anchor,
		prevCaret:    b.caret,
		prevAffinity: b.affinity,
		nextAnchor:   nextAnchor,
		nextCaret:    nextCaret,
		nextAffinity: nextAff,
		txGroup:      b.activeTxGroup,
	})
	b.lastEditKind = kind
}

func (b *TextBuffer) pushUndo(d undoDelta) {
	maxU := b.effectiveMaxUndo()
	if maxU <= 0 {
		return
	}
	b.clearRedo()
	if b.txDepth > 0 {
		b.txPending = append(b.txPending, d)
		b.txPendingUnits += deltaUnits(d)
		return
	}
	b.undoStack = append(b.undoStack, d)
	b.undoUnits += deltaUnits(d)
	b.undoSteps++
	b.trimUndoStack(0)
}

// BeginTransaction groups subsequent edits into a single undo entry until a
// matching CommitHistory call.
func (b *TextBuffer) BeginTransaction() {
	b.clearLastUnmark()
	b.txDepth++
	if b.txDepth == 1 {
		b.txSeq++
		if b.txSeq == 0 {
			b.txSeq = 1
		}
		b.activeTxGroup = b.txSeq
		if len(b.txPending) > 0 {
			clear(b.txPending)
			b.txPending = b.txPending[:0]
		}
		b.txPendingUnits = 0
		b.lastEditKind = editNone
	}
}

func (b *TextBuffer) breakCoalescing() {
	b.clearLastUnmark()
	if b.txDepth == 0 {
		b.lastEditKind = editNone
	}
}

// CommitHistory closes an active transaction (combining its deltas into one undo
// step) or, outside a transaction, breaks edit coalescing so the next edit
// starts a fresh undo delta.
func (b *TextBuffer) CommitHistory() {
	b.clearLastUnmark()
	if b.txDepth > 0 {
		b.txDepth--
		if b.txDepth == 0 {
			maxU := b.effectiveMaxUndo()
			grp := b.activeTxGroup
			if maxU > 0 && len(b.txPending) > 0 {
				b.undoStack = append(b.undoStack, b.txPending...)
				b.undoUnits += b.txPendingUnits
				b.undoSteps++
				b.clearRedo()
				b.trimUndoStack(grp)
			}
			if len(b.txPending) > 0 {
				clear(b.txPending)
				b.txPending = b.txPending[:0]
			}
			b.txPendingUnits = 0
			b.activeTxGroup = 0
			b.lastEditKind = editNone
		}
		return
	}
	b.lastEditKind = editNone
}

// CanUndo reports whether an undo delta is available.
func (b *TextBuffer) CanUndo() bool { return len(b.undoStack) > 0 }

// CanRedo reports whether a redo delta is available.
func (b *TextBuffer) CanRedo() bool { return len(b.redoStack) > 0 }

// Undo reverts the most recent edit or transaction.
func (b *TextBuffer) Undo() bool {
	if b.ReadOnly {
		return false
	}
	if len(b.undoStack) == 0 && (b.txDepth == 0 || len(b.txPending) == 0) {
		return false
	}
	if b.txDepth > 0 {
		b.flushOpenTransaction()
	}
	if len(b.undoStack) == 0 {
		return false
	}
	grp := b.undoStack[len(b.undoStack)-1].txGroup
	applied := false
	for len(b.undoStack) > 0 {
		top := b.undoStack[len(b.undoStack)-1]
		if grp != 0 && top.txGroup != grp {
			break
		}
		a, e := top.pos, top.pos+len(top.newUnits)
		if a < 0 || e < a || e > len(b.units) {
			b.clearHistory()
			if applied {
				b.publish(true)
			}
			return applied
		}
		du := deltaUnits(top)
		b.undoStack[len(b.undoStack)-1] = undoDelta{}
		b.undoStack = b.undoStack[:len(b.undoStack)-1]
		b.undoUnits -= du
		b.redoStack = append(b.redoStack, top)
		b.redoUnits += du
		applied = true
		b.applySplice(a, e, top.oldUnits, nil, "")
		b.anchor = b.clamp(top.prevAnchor)
		b.caret = b.clamp(top.prevCaret)
		b.affinity = top.prevAffinity
		if grp == 0 {
			break
		}
	}
	if applied {
		if b.undoSteps > 0 {
			b.undoSteps--
		}
	}
	b.hasMarked = false
	b.marked = input.TextRange{}
	b.clearPreMark()
	b.clearLastUnmark()
	b.hasPreferredX = false
	b.preferredCol = -1
	b.lastEditKind = editNone
	b.caretRev++
	b.publish(true)
	return true
}

// Redo re-applies the most recently undone edit or transaction.
func (b *TextBuffer) Redo() bool {
	if b.ReadOnly || len(b.redoStack) == 0 {
		return false
	}
	if b.txDepth > 0 {
		if len(b.txPending) > 0 {
			grp := b.flushOpenTransaction()
			b.trimUndoStack(grp)
			return false
		}
		b.txDepth = 0
		b.activeTxGroup = 0
	}
	if len(b.redoStack) == 0 {
		return false
	}
	grp := b.redoStack[len(b.redoStack)-1].txGroup
	applied := false
	maxU := b.effectiveMaxUndo()
	for len(b.redoStack) > 0 {
		top := b.redoStack[len(b.redoStack)-1]
		if grp != 0 && top.txGroup != grp {
			break
		}
		a, e := top.pos, top.pos+len(top.oldUnits)
		if a < 0 || e < a || e > len(b.units) {
			b.clearHistory()
			if applied {
				b.publish(true)
			}
			return applied
		}
		du := deltaUnits(top)
		b.redoStack[len(b.redoStack)-1] = undoDelta{}
		b.redoStack = b.redoStack[:len(b.redoStack)-1]
		b.redoUnits -= du
		if maxU > 0 {
			b.undoStack = append(b.undoStack, top)
			b.undoUnits += du
		}
		applied = true
		b.applySplice(a, e, top.newUnits, nil, "")
		b.anchor = b.clamp(top.nextAnchor)
		b.caret = b.clamp(top.nextCaret)
		b.affinity = top.nextAffinity
		if grp == 0 {
			break
		}
	}
	if applied && maxU > 0 {
		b.undoSteps++
		b.trimUndoStack(grp)
	}
	b.hasMarked = false
	b.marked = input.TextRange{}
	b.clearPreMark()
	b.clearLastUnmark()
	b.hasPreferredX = false
	b.preferredCol = -1
	b.lastEditKind = editNone
	b.caretRev++
	b.publish(true)
	return true
}

func (b *TextBuffer) publish(notify bool) {
	if b.useSourceView && b.bound == nil && (!notify || b.OnChange == nil) {
		b.bumpRev()
		return
	}
	cur := b.Text()
	b.lastSynced = cur
	b.hasSynced = true
	if b.bound != nil && b.bound.Peek() != cur {
		b.bound.Set(cur)
	}
	if !b.useSourceView {
		b.syncDisplayState()
	}
	b.bumpRev()
	if notify && b.OnChange != nil {
		b.OnChange(cur)
	}
}

func (b *TextBuffer) syncDisplayState() {
	shown := b.DisplayText()
	if shown == "" {
		shown = b.placeholder
	}
	if b.displayState.Peek() != shown {
		b.displayState.Set(shown)
	}
}

// BindState attaches a reactive ui.State[string] for bidirectional sync.
func (b *TextBuffer) BindState(st *ui.State[string]) {
	b.bound = st
}

// SyncFromState reconciles b with its bound ui.State[string], preserving cursor
// and selection when the external value matches lastSynced, and resetting cleanly
// when external code changes the state value.
func (b *TextBuffer) SyncFromState(placeholder string) {
	_ = b.syncFromStateChanged(placeholder)
}

func (b *TextBuffer) syncFromStateChanged(placeholder string) bool {
	b.placeholder = placeholder
	changedExt := false
	if b.bound != nil {
		ext := b.bound.Peek()
		if !b.hasSynced || ext != b.lastSynced {
			norm := b.normalizeInput(ext)
			if b.MaxLength > 0 {
				norm = truncateRunes(norm, b.MaxLength)
			}
			if norm == b.Text() {
				b.lastSynced = ext
				b.hasSynced = true
			} else {
				changedExt = true
				b.units = utf16.Encode([]rune(norm))
				b.rebuildRunes()
				if b.docSrc != nil {
					b.docSrc.EditUTF16(0, b.docSrc.UTF16Len(), norm)
				}
				b.doc = nil
				n := len(b.units)
				b.anchor = n
				b.caret = n
				b.affinity = text.Downstream
				b.hasMarked = false
				b.marked = input.TextRange{}
				b.clearPreMark()
				b.hasPreferredX = false
				b.preferredCol = -1
				b.clearHistory()
				b.lastSynced = ext
				b.hasSynced = true
			}
		}
	}
	if !b.useSourceView || changedExt {
		b.syncDisplayState()
	}
	return changedExt
}

// SetTextSilent replaces the buffer contents without pushing an undo entry or
// firing OnChange. If the normalized value already matches the buffer text,
// cursor and selection are preserved.
func (b *TextBuffer) SetTextSilent(v string) {
	norm := b.normalizeInput(v)
	if b.MaxLength > 0 {
		norm = truncateRunes(norm, b.MaxLength)
	}
	if norm == b.Text() {
		b.lastSynced = v
		b.hasSynced = true
		if b.bound != nil && b.bound.Peek() != norm {
			b.bound.Set(norm)
		}
		return
	}
	b.units = utf16.Encode([]rune(norm))
	b.rebuildRunes()
	if b.docSrc != nil {
		b.docSrc.EditUTF16(0, b.docSrc.UTF16Len(), norm)
	}
	b.doc = nil
	n := len(b.units)
	b.anchor = n
	b.caret = n
	b.affinity = text.Downstream
	b.hasMarked = false
	b.marked = input.TextRange{}
	b.clearPreMark()
	b.hasPreferredX = false
	b.preferredCol = -1
	b.clearHistory()
	b.publish(false)
}

// SetText replaces the buffer contents programmatically and resets selection to end.
func (b *TextBuffer) SetText(v string) {
	v = b.normalizeInput(v)
	if b.MaxLength > 0 {
		v = truncateRunes(v, b.MaxLength)
	}
	b.units = utf16.Encode([]rune(v))
	b.rebuildRunes()
	if b.docSrc != nil {
		b.docSrc.EditUTF16(0, b.docSrc.UTF16Len(), v)
	}
	b.doc = nil
	n := len(b.units)
	b.anchor = n
	b.caret = n
	b.affinity = text.Downstream
	b.hasMarked = false
	b.marked = input.TextRange{}
	b.clearPreMark()
	b.hasPreferredX = false
	b.preferredCol = -1
	b.clearHistory()
	b.caretRev++
	b.publish(true)
}

// Clear empties the buffer and resets selection, marked text, and history.
func (b *TextBuffer) Clear() {
	b.units = b.units[:0]
	b.runes = b.runes[:0]
	b.newlineCount = 0
	b.textEditGen++
	if b.docSrc != nil {
		b.docSrc.EditUTF16(0, b.docSrc.UTF16Len(), "")
	}
	b.doc = nil
	b.boundsValid = false
	b.cachedText = ""
	b.cachedTextValid = false
	b.invalidateLayout()
	b.anchor = 0
	b.caret = 0
	b.affinity = text.Downstream
	b.hasMarked = false
	b.marked = input.TextRange{}
	b.clearPreMark()
	b.hasPreferredX = false
	b.preferredCol = -1
	b.clearHistory()
	b.caretRev++
	b.publish(true)
}

// SetLayout binds a shaped *text.Layout and viewport scroll/metrics to b.
func (b *TextBuffer) SetLayout(lay *text.Layout, scrollX, scrollY, lineHeight float32) {
	b.layout = lay
	b.layoutDirty = false
	b.layoutShapedGen = 0
	b.doc = nil
	b.docDirty = false
	b.scrollX = scrollX
	b.scrollY = scrollY
	if lineHeight > 0 {
		b.lineHeight = lineHeight
	} else if lay != nil && len(lay.Lines) > 0 && lay.Lines[0].Height > 0 {
		b.lineHeight = lay.Lines[0].Height
	}
	if lay != nil && lay.Params.Style.Size > 0 {
		b.charAdvance = max(lay.Params.Style.Size*0.55, 6)
	}
}

// SetOrigin sets the node-local offset of the text content origin (e.g. padding).
func (b *TextBuffer) SetOrigin(ox, oy float32) {
	b.originX = ox
	b.originY = oy
}

// SetCharAdvance sets the fallback monospace advance used when no layout is bound.
func (b *TextBuffer) SetCharAdvance(adv float32) {
	if adv > 0 {
		b.charAdvance = adv
	}
}

func (b *TextBuffer) invalidateLayout() {
	b.layoutDirty = true
	b.docDirty = true
}

func (b *TextBuffer) setShaper(fn func(displayText string) *text.Layout) {
	b.shaper = fn
}

func (b *TextBuffer) setDocShaper(sys *text.System, paramsFn func() text.Params) {
	b.docSys = sys
	b.docParamsFn = paramsFn
}

const docLayoutThresholdBytes = 4096

func (b *TextBuffer) usableDocLayout() *text.DocLayout {
	if !b.Multiline || b.MaskChar != 0 || b.docSys == nil || b.docParamsFn == nil {
		return nil
	}
	if len(b.units) < docLayoutThresholdBytes || b.newlineCount <= 0 {
		b.doc = nil
		return nil
	}
	p := b.docParamsFn()
	src := b.ensureDocSource()
	if b.doc == nil || b.doc.Source() != src || !b.docParams.Equal(p) {
		b.doc = text.NewDocLayout(b.docSys, p, src)
		b.docParams = p
		b.docDirty = false
		return b.doc
	}
	if b.docDirty {
		b.doc.SyncSource()
		b.docDirty = false
	}
	return b.doc
}

func (b *TextBuffer) usableLayout() *text.Layout {
	if b.usableDocLayout() != nil {
		return nil
	}
	if (b.layoutDirty || b.layout == nil) && b.shaper != nil {
		b.layout = b.shaper(b.DisplayText())
		b.layoutDirty = false
		b.layoutShapedGen = b.textEditGen
	}
	if b.layout == nil || len(b.layout.Runes) != len(b.runes) {
		return nil
	}
	if b.MaskChar == 0 && b.layoutShapedGen != b.textEditGen && len(b.runes) > 0 && !slices.Equal(b.layout.Runes, b.runes) {
		return nil
	}
	return b.layout
}

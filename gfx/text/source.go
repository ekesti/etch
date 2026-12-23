package text

import (
	"strings"
	"unicode/utf8"
)

const (
	sourceNodeMax      = 64
	sourceNodeMin      = sourceNodeMax / 2
	sourceEditRingSize = 128
	sourceEditRingMask = sourceEditRingSize - 1
)

type sourceEditEntry struct {
	version    uint64
	startPara  int
	oldEndPara int
	newEndPara int
}

type paraEntry struct {
	text     string
	utf16Len int // excludes implicit '\n'
	runeLen  int // excludes implicit '\n'
}

func makeParaEntry(s string) paraEntry {
	ascii := true
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			ascii = false
			break
		}
	}
	if ascii {
		return paraEntry{text: s, utf16Len: len(s), runeLen: len(s)}
	}
	runes, u16 := 0, 0
	for i := 0; i < len(s); {
		r, sz := utf8.DecodeRuneInString(s[i:])
		runes++
		if r >= 0x10000 {
			u16 += 2
		} else {
			u16++
		}
		i += sz
	}
	return paraEntry{text: s, utf16Len: u16, runeLen: runes}
}

func (e paraEntry) summary() nodeSummary {
	return nodeSummary{
		paras: 1,
		bytes: len(e.text) + 1,
		utf16: e.utf16Len + 1,
		runes: e.runeLen + 1,
	}
}

type nodeSummary struct {
	paras int
	bytes int // sum of len(text)+1
	utf16 int // sum of utf16Len+1
	runes int // sum of runeLen+1
}

func (a *nodeSummary) add(b nodeSummary) {
	a.paras += b.paras
	a.bytes += b.bytes
	a.utf16 += b.utf16
	a.runes += b.runes
}

type sourceNode struct {
	sum      nodeSummary
	height   int // 0 for leaf, >= 1 for internal
	paras    []paraEntry
	children []*sourceNode
}

func (n *sourceNode) recompute() {
	var s nodeSummary
	if n.height == 0 {
		for i := range n.paras {
			s.add(n.paras[i].summary())
		}
	} else {
		for _, ch := range n.children {
			s.add(ch.sum)
		}
	}
	n.sum = s
}

func (n *sourceNode) len() int {
	if n.height == 0 {
		return len(n.paras)
	}
	return len(n.children)
}

// Source is a chunked paragraph B+ tree buffer optimized for O(log P + edit_bytes)
// incremental edits without whole-document string copies.
type Source struct {
	root        *sourceNode
	version     uint64
	edits       *[sourceEditRingSize]sourceEditEntry
	hasDirty    bool
	dirtyStart  int
	dirtyOldEnd int
	dirtyNewEnd int
}

// NewSource constructs a Source seeded with initial without copying whole-document bytes.
func NewSource(initial string) *Source {
	// Pre-count paragraphs to avoid repeated slice growth on large documents.
	paraCount := strings.Count(initial, "\n") + 1
	entries := make([]paraEntry, 0, paraCount)
	start := 0
	for i := 0; i < len(initial); i++ {
		if initial[i] == '\n' {
			entries = append(entries, makeParaEntry(initial[start:i]))
			start = i + 1
		}
	}
	entries = append(entries, makeParaEntry(initial[start:]))
	return &Source{
		root:    buildSourceTree(entries),
		version: 1,
	}
}

func buildSourceTree(entries []paraEntry) *sourceNode {
	if len(entries) == 0 {
		entries = []paraEntry{{}}
	}
	var leaves []*sourceNode
	for i := 0; i < len(entries); {
		end := min(i+sourceNodeMax, len(entries))
		// Avoid an undersized trailing leaf when splitting a larger slice.
		if end < len(entries) && len(entries)-end < sourceNodeMin && end-i > sourceNodeMin {
			end = i + (len(entries)-i)/2
		}
		leaf := &sourceNode{
			height: 0,
			paras:  append([]paraEntry(nil), entries[i:end]...),
		}
		leaf.recompute()
		leaves = append(leaves, leaf)
		i = end
	}
	level := leaves
	h := 1
	for len(level) > 1 {
		var next []*sourceNode
		for i := 0; i < len(level); {
			end := min(i+sourceNodeMax, len(level))
			if end < len(level) && len(level)-end < sourceNodeMin && end-i > sourceNodeMin {
				end = i + (len(level)-i)/2
			}
			node := &sourceNode{
				height:   h,
				children: append([]*sourceNode(nil), level[i:end]...),
			}
			node.recompute()
			next = append(next, node)
			i = end
		}
		level = next
		h++
	}
	return level[0]
}

// Version returns a monotonically increasing edit counter (starting at 1).
func (s *Source) Version() uint64 {
	if s == nil {
		return 0
	}
	return s.version
}

// ParagraphCount returns the number of '\n'-delimited paragraphs (always >= 1).
func (s *Source) ParagraphCount() int {
	if s == nil || s.root == nil {
		return 0
	}
	return s.root.sum.paras
}

// ByteLen returns the total document length in UTF-8 bytes.
func (s *Source) ByteLen() int {
	if s == nil || s.root == nil || s.root.sum.bytes == 0 {
		return 0
	}
	return s.root.sum.bytes - 1
}

// UTF16Len returns the total document length in UTF-16 code units.
func (s *Source) UTF16Len() int {
	if s == nil || s.root == nil || s.root.sum.utf16 == 0 {
		return 0
	}
	return s.root.sum.utf16 - 1
}

// RuneLen returns the total document length in Unicode runes.
func (s *Source) RuneLen() int {
	if s == nil || s.root == nil || s.root.sum.runes == 0 {
		return 0
	}
	return s.root.sum.runes - 1
}

// Paragraph returns paragraph i without its trailing '\n'.
func (s *Source) Paragraph(i int) string {
	if s == nil || s.root == nil || i < 0 || i >= s.root.sum.paras {
		return ""
	}
	n := s.root
	idx := i
	for n.height > 0 {
		for _, ch := range n.children {
			if idx < ch.sum.paras {
				n = ch
				break
			}
			idx -= ch.sum.paras
		}
	}
	return n.paras[idx].text
}

func (s *Source) paraEntryAndPrefix(i int) (paraEntry, nodeSummary) {
	var prefix nodeSummary
	n := s.root
	idx := i
	for n.height > 0 {
		for _, ch := range n.children {
			if idx < ch.sum.paras {
				n = ch
				break
			}
			prefix.add(ch.sum)
			idx -= ch.sum.paras
		}
	}
	for k := 0; k < idx; k++ {
		prefix.add(n.paras[k].summary())
	}
	return n.paras[idx], prefix
}

// ParagraphByteRange returns the byte range [start, end) of paragraph i (excluding '\n').
func (s *Source) ParagraphByteRange(i int) (start, end int) {
	if s == nil || s.root == nil || i < 0 || i >= s.root.sum.paras {
		return 0, 0
	}
	e, prefix := s.paraEntryAndPrefix(i)
	return prefix.bytes, prefix.bytes + len(e.text)
}

// ParagraphUTF16Range returns the UTF-16 code-unit range [start, end) of paragraph i (excluding '\n').
func (s *Source) ParagraphUTF16Range(i int) (start, end int) {
	if s == nil || s.root == nil || i < 0 || i >= s.root.sum.paras {
		return 0, 0
	}
	e, prefix := s.paraEntryAndPrefix(i)
	return prefix.utf16, prefix.utf16 + e.utf16Len
}

// ParagraphRuneRange returns the rune range [start, end) of paragraph i (excluding '\n').
func (s *Source) ParagraphRuneRange(i int) (start, end int) {
	if s == nil || s.root == nil || i < 0 || i >= s.root.sum.paras {
		return 0, 0
	}
	e, prefix := s.paraEntryAndPrefix(i)
	return prefix.runes, prefix.runes + e.runeLen
}

// ParagraphAtByte returns the paragraph index containing byteOff (clamped to [0, ByteLen()]).
func (s *Source) ParagraphAtByte(byteOff int) int {
	if s == nil || s.root == nil {
		return 0
	}
	if byteOff <= 0 {
		return 0
	}
	if byteOff >= s.ByteLen() {
		return s.root.sum.paras - 1
	}
	pIdx, _, _ := s.findByByte(byteOff)
	return pIdx
}

// ParagraphAtUTF16 returns the paragraph index containing utf16Off (clamped to [0, UTF16Len()]).
func (s *Source) ParagraphAtUTF16(utf16Off int) int {
	if s == nil || s.root == nil {
		return 0
	}
	if utf16Off <= 0 {
		return 0
	}
	if utf16Off >= s.UTF16Len() {
		return s.root.sum.paras - 1
	}
	pIdx, _, _ := s.findByUTF16(utf16Off)
	return pIdx
}

// ParagraphAtRune returns the paragraph index containing runeOff (clamped to [0, RuneLen()]).
func (s *Source) ParagraphAtRune(runeOff int) int {
	if s == nil || s.root == nil {
		return 0
	}
	if runeOff <= 0 {
		return 0
	}
	if runeOff >= s.RuneLen() {
		return s.root.sum.paras - 1
	}
	pIdx, _, _ := s.findByRune(runeOff)
	return pIdx
}

func (s *Source) findByByte(off int) (paraIdx, paraStartByte int, e paraEntry) {
	n := s.root
	for n.height > 0 {
		for _, ch := range n.children {
			if off < ch.sum.bytes {
				n = ch
				break
			}
			off -= ch.sum.bytes
			paraIdx += ch.sum.paras
			paraStartByte += ch.sum.bytes
		}
	}
	for k := range n.paras {
		sum := n.paras[k].summary()
		if off < sum.bytes || k == len(n.paras)-1 {
			return paraIdx + k, paraStartByte, n.paras[k]
		}
		off -= sum.bytes
		paraStartByte += sum.bytes
	}
	return paraIdx, paraStartByte, paraEntry{}
}

func (s *Source) findByUTF16(off int) (paraIdx, paraStartUTF16 int, e paraEntry) {
	n := s.root
	for n.height > 0 {
		for _, ch := range n.children {
			if off < ch.sum.utf16 {
				n = ch
				break
			}
			off -= ch.sum.utf16
			paraIdx += ch.sum.paras
			paraStartUTF16 += ch.sum.utf16
		}
	}
	for k := range n.paras {
		sum := n.paras[k].summary()
		if off < sum.utf16 || k == len(n.paras)-1 {
			return paraIdx + k, paraStartUTF16, n.paras[k]
		}
		off -= sum.utf16
		paraStartUTF16 += sum.utf16
	}
	return paraIdx, paraStartUTF16, paraEntry{}
}

func (s *Source) findByRune(off int) (paraIdx, paraStartRune int, e paraEntry) {
	n := s.root
	for n.height > 0 {
		for _, ch := range n.children {
			if off < ch.sum.runes {
				n = ch
				break
			}
			off -= ch.sum.runes
			paraIdx += ch.sum.paras
			paraStartRune += ch.sum.runes
		}
	}
	for k := range n.paras {
		sum := n.paras[k].summary()
		if off < sum.runes || k == len(n.paras)-1 {
			return paraIdx + k, paraStartRune, n.paras[k]
		}
		off -= sum.runes
		paraStartRune += sum.runes
	}
	return paraIdx, paraStartRune, paraEntry{}
}

// String materializes the full document text.
func (s *Source) String() string {
	if s == nil || s.root == nil {
		return ""
	}
	var b strings.Builder
	b.Grow(s.ByteLen())
	first := true
	var walk func(n *sourceNode)
	walk = func(n *sourceNode) {
		if n.height == 0 {
			for i := range n.paras {
				if !first {
					b.WriteByte('\n')
				}
				first = false
				b.WriteString(n.paras[i].text)
			}
			return
		}
		for _, ch := range n.children {
			walk(ch)
		}
	}
	walk(s.root)
	return b.String()
}

// DirtyRangeSince returns the coalesced paragraph range [startPara, oldEndPara)
// replaced by [startPara, newEndPara) across all edits in (fromVer, s.Version()],
// without mutating s so multiple consumers (such as multiple DocLayout instances)
// can observe one Source independently.
// Returns ok=false when fromVer == s.Version() (no edits) or when fromVer is
// invalid or older than the retained edit ring (in which case callers observing
// fromVer != s.Version() should rebuild from Source).
func (s *Source) DirtyRangeSince(fromVer uint64) (startPara, oldEndPara, newEndPara int, ok bool) {
	if s == nil || fromVer == 0 || fromVer >= s.version {
		return 0, 0, 0, false
	}
	if s.edits == nil || s.version-fromVer > sourceEditRingSize {
		return 0, 0, 0, false
	}
	first := s.edits[(fromVer-1)&sourceEditRingMask]
	if first.version != fromVer+1 {
		return 0, 0, 0, false
	}
	startPara, oldEndPara, newEndPara = first.startPara, first.oldEndPara, first.newEndPara
	for v := fromVer + 2; v <= s.version; v++ {
		e := s.edits[(v-2)&sourceEditRingMask]
		if e.version != v {
			return 0, 0, 0, false
		}
		d1 := newEndPara - oldEndPara
		d2 := e.newEndPara - e.oldEndPara
		startPara = min(startPara, e.startPara)
		oldEndPara = max(oldEndPara, e.oldEndPara-d1)
		newEndPara = max(e.newEndPara, newEndPara+d2)
	}
	return startPara, oldEndPara, newEndPara, true
}

// ConsumeDirtyRange returns the coalesced paragraph range [startPara, oldEndPara)
// replaced by [startPara, newEndPara) since the previous ConsumeDirtyRange call.
// Single-consumer compatibility helper; multi-consumer callers should prefer DirtyRangeSince.
func (s *Source) ConsumeDirtyRange() (startPara, oldEndPara, newEndPara int, ok bool) {
	if s == nil || !s.hasDirty {
		return 0, 0, 0, false
	}
	startPara, oldEndPara, newEndPara = s.dirtyStart, s.dirtyOldEnd, s.dirtyNewEnd
	s.hasDirty = false
	s.dirtyStart, s.dirtyOldEnd, s.dirtyNewEnd = 0, 0, 0
	return startPara, oldEndPara, newEndPara, true
}

func (s *Source) recordDirty(startPara, oldEndPara, newEndPara int) {
	if s.edits == nil {
		s.edits = new([sourceEditRingSize]sourceEditEntry)
	}
	s.edits[(s.version-2)&sourceEditRingMask] = sourceEditEntry{
		version:    s.version,
		startPara:  startPara,
		oldEndPara: oldEndPara,
		newEndPara: newEndPara,
	}
	if !s.hasDirty {
		s.dirtyStart = startPara
		s.dirtyOldEnd = oldEndPara
		s.dirtyNewEnd = newEndPara
		s.hasDirty = true
		return
	}
	d1 := s.dirtyNewEnd - s.dirtyOldEnd
	d2 := newEndPara - oldEndPara
	s.dirtyStart = min(s.dirtyStart, startPara)
	s.dirtyOldEnd = max(s.dirtyOldEnd, oldEndPara-d1)
	s.dirtyNewEnd = max(newEndPara, s.dirtyNewEnd+d2)
}

// Edit replaces delLen UTF-8 bytes starting at byteOff with insert in O(log P + edit_bytes).
func (s *Source) Edit(byteOff, delLen int, insert string) {
	if s == nil || s.root == nil {
		return
	}
	total := s.ByteLen()
	if byteOff < 0 {
		delLen += byteOff
		byteOff = 0
	}
	if byteOff > total {
		byteOff = total
	}
	if delLen < 0 {
		delLen = 0
	}
	if delLen > total-byteOff {
		delLen = total - byteOff
	}
	if delLen == 0 && insert == "" {
		return
	}

	endOff := byteOff + delLen
	startPara, pStartByte, startEntry := s.findByByte(byteOff)
	localStart := clampInt(byteOff-pStartByte, 0, len(startEntry.text))

	var endPara int
	var localEnd int
	var endEntry paraEntry
	if delLen == 0 {
		endPara = startPara
		localEnd = localStart
		endEntry = startEntry
	} else {
		var pEndByte int
		endPara, pEndByte, endEntry = s.findByByte(endOff)
		localEnd = clampInt(endOff-pEndByte, 0, len(endEntry.text))
	}

	prefix := startEntry.text[:localStart]
	suffix := endEntry.text[localEnd:]

	// Fast path: single-paragraph edit with no newlines inserted or deleted.
	if startPara == endPara && !strings.ContainsRune(insert, '\n') {
		var updated string
		if len(prefix) == 0 && len(suffix) == 0 {
			updated = insert
		} else {
			var b strings.Builder
			b.Grow(len(prefix) + len(insert) + len(suffix))
			b.WriteString(prefix)
			b.WriteString(insert)
			b.WriteString(suffix)
			updated = b.String()
		}
		s.replaceSinglePara(startPara, makeParaEntry(updated))
		s.version++
		s.recordDirty(startPara, startPara+1, startPara+1)
		return
	}

	newCount := strings.Count(insert, "\n") + 1
	newParas := make([]paraEntry, 0, newCount)
	if newCount == 1 {
		var b strings.Builder
		b.Grow(len(prefix) + len(insert) + len(suffix))
		b.WriteString(prefix)
		b.WriteString(insert)
		b.WriteString(suffix)
		newParas = append(newParas, makeParaEntry(b.String()))
	} else {
		cur := 0
		first := true
		for i := 0; i < len(insert); i++ {
			if insert[i] == '\n' {
				part := insert[cur:i]
				if first {
					part = prefix + part
					first = false
				}
				newParas = append(newParas, makeParaEntry(part))
				cur = i + 1
			}
		}
		newParas = append(newParas, makeParaEntry(insert[cur:]+suffix))
	}

	oldEndPara := endPara + 1
	s.spliceParas(startPara, oldEndPara, newParas)
	s.version++
	s.recordDirty(startPara, oldEndPara, startPara+len(newParas))
}

// EditUTF16 replaces delUnits UTF-16 code units starting at utf16Off with insert.
func (s *Source) EditUTF16(utf16Off, delUnits int, insert string) {
	if s == nil || s.root == nil {
		return
	}
	totalU16 := s.UTF16Len()
	if utf16Off < 0 {
		delUnits += utf16Off
		utf16Off = 0
	}
	if utf16Off > totalU16 {
		utf16Off = totalU16
	}
	if delUnits < 0 {
		delUnits = 0
	}
	if delUnits > totalU16-utf16Off {
		delUnits = totalU16 - utf16Off
	}
	if delUnits == 0 && insert == "" {
		return
	}

	pStart, uStart, eStart := s.findByUTF16(utf16Off)
	bStartPrefix, _ := s.ParagraphByteRange(pStart)
	bStart := bStartPrefix + utf16OffsetToByte(eStart.text, eStart.utf16Len, utf16Off-uStart, false)

	var bEnd int
	if delUnits == 0 {
		bEnd = bStart
	} else {
		endU16 := utf16Off + delUnits
		pEnd, uEnd, eEnd := s.findByUTF16(endU16)
		bEndPrefix, _ := s.ParagraphByteRange(pEnd)
		bEnd = bEndPrefix + utf16OffsetToByte(eEnd.text, eEnd.utf16Len, endU16-uEnd, true)
	}
	if bEnd < bStart {
		bEnd = bStart
	}
	s.Edit(bStart, bEnd-bStart, insert)
}

func utf16OffsetToByte(s string, utf16Len, target int, snapEnd bool) int {
	if target <= 0 {
		return 0
	}
	if target >= utf16Len {
		return len(s)
	}
	if utf16Len == len(s) {
		return target
	}
	u := 0
	for i := 0; i < len(s); {
		if u == target {
			return i
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		step := 1
		if r >= 0x10000 {
			step = 2
		}
		if u+step > target {
			if snapEnd {
				return i + sz
			}
			return i
		}
		u += step
		i += sz
	}
	return len(s)
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (s *Source) replaceSinglePara(paraIdx int, entry paraEntry) {
	var update func(n *sourceNode, idx int)
	update = func(n *sourceNode, idx int) {
		if n.height == 0 {
			n.paras[idx] = entry
			n.recompute()
			return
		}
		for _, ch := range n.children {
			if idx < ch.sum.paras {
				update(ch, idx)
				break
			}
			idx -= ch.sum.paras
		}
		n.recompute()
	}
	update(s.root, paraIdx)
}

func (s *Source) spliceParas(startPara, oldEndPara int, newParas []paraEntry) {
	if len(newParas) <= sourceNodeMax {
		if ok := trySpliceInSingleLeaf(s.root, startPara, oldEndPara, newParas); ok {
			return
		}
	}
	left, rest := splitSourceTree(s.root, startPara)
	_, right := splitSourceTree(rest, oldEndPara-startPara)
	mid := buildSourceTree(newParas)
	merged := joinSourceTrees(left, mid)
	s.root = joinSourceTrees(merged, right)
}

func trySpliceInSingleLeaf(n *sourceNode, startPara, oldEndPara int, newParas []paraEntry) bool {
	if n.height == 0 {
		delCount := oldEndPara - startPara
		newLen := len(n.paras) - delCount + len(newParas)
		if newLen == 0 || newLen > sourceNodeMax {
			return false
		}
		// Require root-only or at least minimum occupancy to prevent underflowed leaves.
		if n.sum.paras != len(n.paras) && newLen < sourceNodeMin {
			return false
		}
		updated := make([]paraEntry, 0, newLen)
		updated = append(updated, n.paras[:startPara]...)
		updated = append(updated, newParas...)
		updated = append(updated, n.paras[oldEndPara:]...)
		n.paras = updated
		n.recompute()
		return true
	}
	// Descend only if [startPara, oldEndPara) lies strictly inside one child.
	off := 0
	for _, ch := range n.children {
		chEnd := off + ch.sum.paras
		if startPara >= off && oldEndPara <= chEnd {
			// When ch is a leaf, we must avoid underflowing non-root leaves.
			if ch.height == 0 {
				delCount := oldEndPara - startPara
				newLen := len(ch.paras) - delCount + len(newParas)
				if newLen < sourceNodeMin || newLen > sourceNodeMax {
					return false
				}
			}
			if !trySpliceInSingleLeaf(ch, startPara-off, oldEndPara-off, newParas) {
				return false
			}
			n.recompute()
			return true
		}
		off = chEnd
	}
	return false
}

func splitSourceTree(n *sourceNode, k int) (left, right *sourceNode) {
	if n == nil || k <= 0 {
		return nil, n
	}
	if k >= n.sum.paras {
		return n, nil
	}
	if n.height == 0 {
		l := &sourceNode{height: 0, paras: append([]paraEntry(nil), n.paras[:k]...)}
		l.recompute()
		r := &sourceNode{height: 0, paras: append([]paraEntry(nil), n.paras[k:]...)}
		r.recompute()
		return l, r
	}
	off := 0
	for i, ch := range n.children {
		chEnd := off + ch.sum.paras
		if k == chEnd {
			l := makeInternalNode(n.height, n.children[:i+1])
			r := makeInternalNode(n.height, n.children[i+1:])
			return l, r
		}
		if k < chEnd {
			cLeft, cRight := splitSourceTree(ch, k-off)
			var lChildren []*sourceNode
			if i > 0 {
				lChildren = append(lChildren, n.children[:i]...)
			}
			if cLeft != nil {
				lChildren = append(lChildren, cLeft)
			}
			var rChildren []*sourceNode
			if cRight != nil {
				rChildren = append(rChildren, cRight)
			}
			if i+1 < len(n.children) {
				rChildren = append(rChildren, n.children[i+1:]...)
			}
			return joinChildrenAsTree(lChildren), joinChildrenAsTree(rChildren)
		}
		off = chEnd
	}
	return n, nil
}

func makeInternalNode(h int, children []*sourceNode) *sourceNode {
	if len(children) == 0 {
		return nil
	}
	if len(children) == 1 {
		return children[0]
	}
	node := &sourceNode{
		height:   h,
		children: append([]*sourceNode(nil), children...),
	}
	node.recompute()
	return node
}

func joinChildrenAsTree(nodes []*sourceNode) *sourceNode {
	var cur *sourceNode
	for _, n := range nodes {
		cur = joinSourceTrees(cur, n)
	}
	return cur
}

func joinSourceTrees(a, b *sourceNode) *sourceNode {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	if a.height == b.height {
		if a.len()+b.len() <= sourceNodeMax {
			return mergeSameHeight(a, b)
		}
		root := &sourceNode{
			height:   a.height + 1,
			children: []*sourceNode{a, b},
		}
		root.recompute()
		return root
	}
	if a.height > b.height {
		extra := insertRight(a, b)
		if extra != nil {
			root := &sourceNode{
				height:   a.height + 1,
				children: []*sourceNode{a, extra},
			}
			root.recompute()
			return root
		}
		return a
	}
	extra := insertLeft(b, a)
	if extra != nil {
		root := &sourceNode{
			height:   b.height + 1,
			children: []*sourceNode{extra, b},
		}
		root.recompute()
		return root
	}
	return b
}

func mergeSameHeight(a, b *sourceNode) *sourceNode {
	if a.height == 0 {
		merged := &sourceNode{
			height: 0,
			paras:  make([]paraEntry, 0, len(a.paras)+len(b.paras)),
		}
		merged.paras = append(merged.paras, a.paras...)
		merged.paras = append(merged.paras, b.paras...)
		merged.recompute()
		return merged
	}
	merged := &sourceNode{
		height:   a.height,
		children: make([]*sourceNode, 0, len(a.children)+len(b.children)),
	}
	merged.children = append(merged.children, a.children...)
	merged.children = append(merged.children, b.children...)
	merged.recompute()
	return merged
}

func insertRight(a, b *sourceNode) *sourceNode {
	// a.height > b.height
	if a.height == b.height+1 {
		last := a.children[len(a.children)-1]
		if last.len()+b.len() <= sourceNodeMax {
			a.children[len(a.children)-1] = mergeSameHeight(last, b)
			a.recompute()
			return nil
		}
		a.children = append(a.children, b)
		return splitIfOverflow(a)
	}
	extra := insertRight(a.children[len(a.children)-1], b)
	if extra != nil {
		a.children = append(a.children, extra)
		return splitIfOverflow(a)
	}
	a.recompute()
	return nil
}

func insertLeft(b, a *sourceNode) *sourceNode {
	// b.height > a.height
	if b.height == a.height+1 {
		first := b.children[0]
		if a.len()+first.len() <= sourceNodeMax {
			b.children[0] = mergeSameHeight(a, first)
			b.recompute()
			return nil
		}
		children := make([]*sourceNode, 0, len(b.children)+1)
		children = append(children, a)
		children = append(children, b.children...)
		b.children = children
		return splitIfOverflow(b)
	}
	extra := insertLeft(b.children[0], a)
	if extra != nil {
		children := make([]*sourceNode, 0, len(b.children)+1)
		children = append(children, extra)
		children = append(children, b.children...)
		b.children = children
		return splitIfOverflow(b)
	}
	b.recompute()
	return nil
}

func splitIfOverflow(n *sourceNode) *sourceNode {
	if len(n.children) <= sourceNodeMax {
		n.recompute()
		return nil
	}
	mid := len(n.children) / 2
	right := &sourceNode{
		height:   n.height,
		children: append([]*sourceNode(nil), n.children[mid:]...),
	}
	right.recompute()
	n.children = n.children[:mid]
	n.recompute()
	return right
}

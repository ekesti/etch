//go:build darwin && !ios

package darwin

import (
	"strings"
	"sync"
	"unicode/utf16"
	"unsafe"

	"github.com/ebitengine/purego/objc"

	"ekesti.dev/etch/internal/os/driver"
)

var _ driver.SpellingProvider = (*Backend)(nil)

// Spelling returns the macOS NSSpellChecker implementation of driver.Spelling.
func (b *Backend) Spelling() driver.Spelling { return darwinSpelling{b: b} }

type darwinSpelling struct{ b *Backend }

// The checking types of NSTextCheckingResult.
const (
	nsTextCheckingTypeOrthography = 1 << 0
	nsTextCheckingTypeSpelling    = 1 << 1
	nsTextCheckingTypeGrammar     = 1 << 2
	nsTextCheckingTypeCorrection  = 1 << 9
)

// spellChecker is the application's shared NSSpellChecker.
func spellChecker() id { return send(class("NSSpellChecker"), "sharedSpellChecker") }

// checking runs fn with AppKit loaded, in its own autorelease pool, as a
// goroutine's thread has none. NSSpellChecker's checking methods are safe
// from any thread (AppKit's 10.6 notes).
func checking(fn func()) {
	load()
	withPool(fn)
}

// CheckText reports the misspelled words of text and, where grammar is
// asked, its grammar issues, in the languages the system's settings name.
func (darwinSpelling) CheckText(text string, grammar bool) []driver.TextIssue {
	if text == "" {
		return nil
	}
	var out []driver.TextIssue
	checking(func() {
		types := uintptr(nsTextCheckingTypeSpelling)
		if grammar {
			types |= nsTextCheckingTypeGrammar
		}
		offs := utf16Offsets(text)
		units := offs[len(offs)-1].units
		checker := spellChecker()
		nsText := nsString(text)
		var orthography id
		var words int
		results := send(checker, "checkString:range:types:options:inSpellDocumentWithTag:orthography:wordCount:",
			uintptr(nsText), 0, uintptr(units), types, 0, 0,
			uintptr(unsafe.Pointer(&orthography)), uintptr(unsafe.Pointer(&words)))
		hasSpelling := false
		for _, r := range arrayItems(results) {
			kind := sendInt(r, "resultType")
			rg := msgRange(r, sel("range"))
			switch kind {
			case nsTextCheckingTypeSpelling:
				hasSpelling = true
				out = append(out, driver.TextIssue{From: byteAt(offs, rg.Location), To: byteAt(offs, rg.Location+rg.Length)})
			case nsTextCheckingTypeGrammar:
				for _, d := range arrayItems(send(r, "grammarDetails")) {
					v := send(d, "objectForKey:", uintptr(nsString("NSGrammarRange")))
					if v == 0 {
						continue
					}
					dr := msgRange(v, sel("rangeValue"))
					out = append(out, driver.TextIssue{
						From: byteAt(offs, dr.Location), To: byteAt(offs, dr.Location+dr.Length), Grammar: true,
						Description: goString(send(d, "objectForKey:", uintptr(nsString("NSGrammarUserDescription")))),
					})
				}
			}
		}
		// When NSSpellChecker misclassifies a short phrase as a language with no
		// active dictionary loaded (e.g. "uk" or "bg" for short Russian text),
		// checkString: silently returns no spelling issues. Retry spelling with
		// the best active dictionary matching the detected script.
		if !hasSpelling {
			if lang := fallbackCheckLanguage(checker, orthography); lang != "" {
				out = append(out, checkSpellingInLanguage(checker, nsText, units, offs, lang)...)
			}
		}
	})
	return out
}

// Guesses are the checker's corrections for the word from to to of text,
// in bytes, best first.
func (darwinSpelling) Guesses(text string, from, to int) []string {
	if from < 0 || from >= to || to > len(text) {
		return nil
	}
	var out []string
	checking(func() {
		offs := utf16Offsets(text)
		lo, hi := unitAt(offs, from), unitAt(offs, to)
		units := offs[len(offs)-1].units
		checker := spellChecker()
		nsText := nsString(text)
		lang := languageForRange(checker, text, nsText, units, from, to)
		guesses := send(checker, "guessesForWordRange:inString:language:inSpellDocumentWithTag:",
			uintptr(lo), uintptr(hi-lo), uintptr(nsText), uintptr(lang), 0)
		for _, g := range arrayItems(guesses) {
			out = append(out, goString(g))
		}
	})
	return out
}

// Correction returns the checker's single automatic correction for the
// word from to to of text, in bytes, or "" when none is offered.
func (darwinSpelling) Correction(text string, from, to int) string {
	if from < 0 || from >= to || to > len(text) {
		return ""
	}
	var out string
	checking(func() {
		offs := utf16Offsets(text)
		lo, hi := unitAt(offs, from), unitAt(offs, to)
		units := offs[len(offs)-1].units
		checker := spellChecker()
		nsText := nsString(text)
		lang := languageForRange(checker, text, nsText, units, from, to)
		corr := send(checker, "correctionForWordRange:inString:language:inSpellDocumentWithTag:",
			uintptr(lo), uintptr(hi-lo), uintptr(nsText), uintptr(lang), 0)
		if corr != 0 {
			out = goString(corr)
		}
	})
	return out
}

// orthographyForText asks NSSpellChecker to identify the script and language
// of nsText (length units in UTF-16).
func orthographyForText(checker, nsText id, units int) id {
	if checker == 0 || nsText == 0 || units <= 0 {
		return 0
	}
	var ortho id
	var words int
	send(checker, "checkString:range:types:options:inSpellDocumentWithTag:orthography:wordCount:",
		uintptr(nsText), 0, uintptr(units), uintptr(nsTextCheckingTypeOrthography), 0, 0,
		uintptr(unsafe.Pointer(&ortho)), uintptr(unsafe.Pointer(&words)))
	return ortho
}

var (
	langActiveMu    sync.Mutex
	langActiveCache = map[string]bool{}
)

// langActive reports whether NSSpellChecker actually has an active spelling
// dictionary loaded for lang. macOS lists downloadable languages in
// availableLanguages even when no dictionary asset is installed (e.g. "uk"
// and "bg"), causing checkString: and guessesForWordRange: to silently return
// empty results when automatic detection guesses them.
func langActive(checker id, lang string) bool {
	if checker == 0 || lang == "" || lang == "und" {
		return false
	}
	langActiveMu.Lock()
	if ok, cached := langActiveCache[lang]; cached {
		langActiveMu.Unlock()
		return ok
	}
	langActiveMu.Unlock()

	rg := msgCheckSpelling(checker, sel("checkSpellingOfString:startingAt:language:wrap:inSpellDocumentWithTag:wordCount:"),
		nsString("zxqjvkpw"), 0, nsString(lang), false, 0, nil)
	active := rg.Location != nsNotFound && rg.Length > 0

	langActiveMu.Lock()
	langActiveCache[lang] = active
	langActiveMu.Unlock()
	return active
}

func checkSpellingInLanguage(checker, nsText id, units int, offs []offset, lang string) []driver.TextIssue {
	nsLang := nsString(lang)
	var out []driver.TextIssue
	start := uint(0)
	for start < uint(units) {
		rg := msgCheckSpelling(checker, sel("checkSpellingOfString:startingAt:language:wrap:inSpellDocumentWithTag:wordCount:"),
			nsText, int(start), nsLang, false, 0, nil)
		if rg.Location == nsNotFound || rg.Length == 0 || rg.Location+rg.Length > uint(units) {
			break
		}
		out = append(out, driver.TextIssue{From: byteAt(offs, rg.Location), To: byteAt(offs, rg.Location+rg.Length)})
		next := rg.Location + rg.Length
		if next <= start {
			break
		}
		start = next
	}
	return out
}

func checkerLanguages(checker id, selector string) []string {
	if checker == 0 || !respondsTo(checker, selector) {
		return nil
	}
	items := arrayItems(send(checker, selector))
	out := make([]string, 0, len(items))
	for _, it := range items {
		if s := goString(it); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func defaultOrthographyForLanguage(lang string) id {
	if lang == "" {
		return 0
	}
	cls := class("NSOrthography")
	if cls == 0 || !respondsTo(cls, "defaultOrthographyForLanguage:") {
		return 0
	}
	return send(cls, "defaultOrthographyForLanguage:", uintptr(nsString(lang)))
}

func preferredLanguageForScript(checker id, script string) string {
	if script == "" || script == "Zyyy" || script == "Zinh" || script == "Zzzz" {
		return ""
	}
	// Prefer the user's ordered spelling languages first, keeping only active dictionaries.
	for _, lang := range checkerLanguages(checker, "userPreferredLanguages") {
		if !langActive(checker, lang) {
			continue
		}
		if o := defaultOrthographyForLanguage(lang); o != 0 && goString(send(o, "dominantScript")) == script {
			return lang
		}
	}
	// Fall back to any installed active dictionary matching the script.
	for _, lang := range checkerLanguages(checker, "availableLanguages") {
		if !langActive(checker, lang) {
			continue
		}
		if o := defaultOrthographyForLanguage(lang); o != 0 && goString(send(o, "dominantScript")) == script {
			return lang
		}
	}
	return ""
}

// fallbackCheckLanguage returns an active spelling language when an automatic
// CheckText call detected an undetermined or inactive language (such as "uk"
// or "bg" for short Russian phrases on macOS) whose script has an active
// dictionary installed.
func fallbackCheckLanguage(checker, ortho id) string {
	if checker == 0 || ortho == 0 || !sendBool(checker, "automaticallyIdentifiesLanguages") {
		return ""
	}
	domLang := goString(send(ortho, "dominantLanguage"))
	if langActive(checker, domLang) {
		return ""
	}
	return preferredLanguageForScript(checker, goString(send(ortho, "dominantScript")))
}

// languageForRange chooses the spelling language for bytes [from:to] of text,
// using orthography detection (with script-matched active-dictionary fallback
// when automatic detection picks an inactive language or when a word uses a
// different script than its enclosing line) instead of hardcoding checker.language().
func languageForRange(checker id, text string, nsText id, totalUnits, from, to int) id {
	fallback := send(checker, "language")
	if checker == 0 || !sendBool(checker, "automaticallyIdentifiesLanguages") {
		return fallback
	}
	lineOrtho := orthographyForText(checker, nsText, totalUnits)
	lineScript := ""
	if lineOrtho != 0 {
		lineScript = goString(send(lineOrtho, "dominantScript"))
	}

	wordScript := lineScript
	if word := text[from:to]; word != text && word != "" {
		wordUnits := len(utf16.Encode([]rune(word)))
		if wordOrtho := orthographyForText(checker, nsString(word), wordUnits); wordOrtho != 0 {
			if ws := goString(send(wordOrtho, "dominantScript")); ws != "" && ws != "Zyyy" && ws != "Zinh" && ws != "Zzzz" {
				wordScript = ws
			}
		}
	}

	if lineOrtho != 0 && wordScript != "" && wordScript != "Zyyy" {
		if lang := goString(send(lineOrtho, "dominantLanguageForScript:", uintptr(nsString(wordScript)))); langActive(checker, lang) {
			return nsString(lang)
		}
	}
	if lineOrtho != 0 {
		domLang := goString(send(lineOrtho, "dominantLanguage"))
		if langActive(checker, domLang) && (wordScript == "" || wordScript == "Zyyy" || lineScript == wordScript) {
			return nsString(domLang)
		}
	}
	if lang := preferredLanguageForScript(checker, wordScript); lang != "" {
		return nsString(lang)
	}
	return fallback
}

// LearnWord adds word to the user's dictionary, which every app shares.
func (darwinSpelling) LearnWord(word string) {
	if word == "" {
		return
	}
	checking(func() { send(spellChecker(), "learnWord:", uintptr(nsString(word))) })
}

// UnlearnWord takes word out of the user's dictionary.
func (darwinSpelling) UnlearnWord(word string) {
	if word == "" {
		return
	}
	checking(func() { send(spellChecker(), "unlearnWord:", uintptr(nsString(word))) })
}

// HasLearnedWord reports whether the user's dictionary holds word.
func (darwinSpelling) HasLearnedWord(word string) bool {
	if word == "" {
		return false
	}
	var ok bool
	checking(func() { ok = sendBool(spellChecker(), "hasLearnedWord:", uintptr(nsString(word))) })
	return ok
}

// CorrectsAutomatically reports whether the system's keyboard settings
// correct spelling automatically.
func (darwinSpelling) CorrectsAutomatically() bool {
	var ok bool
	checking(func() { ok = sendBool(class("NSSpellChecker"), "isAutomaticSpellingCorrectionEnabled") })
	return ok
}

// PredictsInline reports whether the system's keyboard settings enable
// inline predictive text (macOS 14+).
func (darwinSpelling) PredictsInline() bool {
	var ok bool
	checking(func() {
		sc := class("NSSpellChecker")
		if sendBool(sc, "respondsToSelector:", uintptr(sel("isAutomaticInlinePredictionEnabled"))) {
			ok = sendBool(sc, "isAutomaticInlinePredictionEnabled")
		}
	})
	return ok
}

type rawCandidate struct {
	loc, length uint
	repl        string
}

type predictReq struct {
	b        *Backend
	text     string
	caretU16 int
	offs     []offset
	cb       func(string)
}

var (
	predictOnce    sync.Once
	predictBlk     objc.Block
	predictMu      sync.Mutex
	predictPending = map[int]predictReq{}
	predictEarly   = map[int][]rawCandidate{}
)

func deliverPredict(b *Backend, cb func(string), res string) {
	if cb == nil {
		return
	}
	if b != nil && b.h != nil && b.running.Load() && !b.IsMainThread() {
		if b.h.Post(func() { cb(res) }) {
			return
		}
	}
	cb(res)
}

func initPredictBlock() {
	predictOnce.Do(func() {
		predictBlk = newBlock(func(_ objc.Block, seq int, candidates id) {
			var cands []rawCandidate
			withPool(func() {
				items := arrayItems(candidates)
				cands = make([]rawCandidate, 0, len(items))
				for _, r := range items {
					rg := msgRange(r, sel("range"))
					repl := goString(send(r, "replacementString"))
					cands = append(cands, rawCandidate{loc: rg.Location, length: rg.Length, repl: repl})
				}
			})
			predictMu.Lock()
			req, ok := predictPending[seq]
			if ok {
				delete(predictPending, seq)
			} else {
				predictEarly[seq] = cands
			}
			predictMu.Unlock()
			if ok {
				deliverPredict(req.b, req.cb, pickPrediction(req, cands))
			}
		})
	})
}

// Predict requests inline text prediction candidates asynchronously at byte
// offset at of text and invokes cb on the main thread with the predicted suffix, or "".
func (s darwinSpelling) Predict(text string, at int, cb func(string)) {
	if cb == nil {
		return
	}
	if text == "" || at < 0 || at > len(text) {
		deliverPredict(s.b, cb, "")
		return
	}
	if s.b != nil && s.b.running.Load() && !s.b.IsMainThread() {
		s.b.post(func() { s.predictNow(text, at, cb) })
		return
	}
	s.predictNow(text, at, cb)
}

func (s darwinSpelling) predictNow(text string, at int, cb func(string)) {
	var (
		early   []rawCandidate
		hasData bool
		req     predictReq
	)
	checking(func() {
		key := constString(libAppKit, "NSTextCheckingGenerateInlinePredictionsKey")
		if key == 0 {
			early = nil
			hasData = true
			return
		}
		initPredictBlock()
		offs := utf16Offsets(text)
		caretU16 := unitAt(offs, at)
		req = predictReq{b: s.b, text: text, caretU16: caretU16, offs: offs, cb: cb}
		opts := send(class("NSDictionary"), "dictionaryWithObject:forKey:", uintptr(nsBool(true)), uintptr(key))
		seq := sendInt(spellChecker(), "requestCandidatesForSelectedRange:inString:types:options:inSpellDocumentWithTag:completionHandler:",
			uintptr(caretU16), 0, uintptr(nsString(text)), uintptr(nsTextCheckingTypeCorrection), uintptr(opts), 0, uintptr(predictBlk))
		predictMu.Lock()
		if cands, ok := predictEarly[seq]; ok {
			delete(predictEarly, seq)
			early, hasData = cands, true
		} else {
			predictPending[seq] = req
		}
		predictMu.Unlock()
	})
	if hasData {
		if req.cb == nil {
			cb("")
			return
		}
		cb(pickPrediction(req, early))
	}
}

func pickPrediction(req predictReq, cands []rawCandidate) string {
	for _, c := range cands {
		if c.loc+c.length != uint(req.caretU16) {
			continue
		}
		fromByte := byteAt(req.offs, c.loc)
		toByte := byteAt(req.offs, c.loc+c.length)
		if fromByte < 0 || fromByte > toByte || toByte > len(req.text) {
			continue
		}
		prefix := req.text[fromByte:toByte]
		trimmed := strings.TrimRight(c.repl, " ")
		if trimmed == "" || strings.ContainsAny(trimmed, "\r\n") {
			continue
		}
		if !strings.HasPrefix(trimmed, prefix) || len(trimmed) <= len(prefix) {
			continue
		}
		return trimmed[len(prefix):]
	}
	return ""
}

// offset is where a rune of a string starts, in bytes and UTF-16 units.
type offset struct{ bytes, units int }

// utf16Offsets are the starts of text's runes, and its end.
func utf16Offsets(text string) []offset {
	out := make([]offset, 0, len(text)+1)
	units := 0
	for i, r := range text {
		out = append(out, offset{i, units})
		units += utf16.RuneLen(r)
	}
	return append(out, offset{len(text), units})
}

// byteAt is the byte offset of the rune at u UTF-16 units, or of the
// rune holding it.
func byteAt(offs []offset, u uint) int {
	lo, hi := 0, len(offs)-1
	for lo < hi {
		m := (lo + hi + 1) / 2
		if uint(offs[m].units) <= u {
			lo = m
		} else {
			hi = m - 1
		}
	}
	return offs[lo].bytes
}

// unitAt is the UTF-16 offset of the rune at byte b, or of the rune
// holding it.
func unitAt(offs []offset, b int) int {
	lo, hi := 0, len(offs)-1
	for lo < hi {
		m := (lo + hi + 1) / 2
		if offs[m].bytes <= b {
			lo = m
		} else {
			hi = m - 1
		}
	}
	return offs[lo].units
}

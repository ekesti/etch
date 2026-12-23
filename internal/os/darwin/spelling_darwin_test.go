//go:build darwin && !ios

package darwin

import (
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"ekesti.dev/etch/internal/os/driver"
)

func TestSpellingCheckAndGuesses(t *testing.T) {
	b := New()
	var prov driver.SpellingProvider = b
	sp := prov.Spelling()
	if sp == nil {
		t.Fatal("darwin.Backend.Spelling() returned nil")
	}

	const sample = "This is teh best."
	issues := sp.CheckText(sample, false)
	var found *driver.TextIssue
	for i := range issues {
		if !issues[i].Grammar && sample[issues[i].From:issues[i].To] == "teh" {
			found = &issues[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("expected misspelled word \"teh\" in CheckText(%q), got %+v", sample, issues)
	}
	guesses := sp.Guesses(sample, found.From, found.To)
	if len(guesses) == 0 {
		t.Fatalf("expected non-empty guesses for \"teh\"")
	}
	if !slices.Contains(guesses, "the") {
		t.Logf("guesses for \"teh\": %v (expected \"the\" among suggestions)", guesses)
	}

	// Verify UTF-16 surrogate-pair offset conversion (emoji = 4 UTF-8 bytes, 2 UTF-16 units).
	const emojiSample = "😀 This is teh best."
	emojiIssues := sp.CheckText(emojiSample, false)
	emojiOK := false
	for _, iss := range emojiIssues {
		if !iss.Grammar && iss.From >= 0 && iss.To <= len(emojiSample) && emojiSample[iss.From:iss.To] == "teh" {
			emojiOK = true
			break
		}
	}
	if !emojiOK {
		t.Fatalf("expected UTF-16 offset conversion for \"teh\" after emoji in %q, got %+v", emojiSample, emojiIssues)
	}

	// Verify Correction and settings queries do not crash.
	_ = sp.Correction(sample, found.From, found.To)
	_ = sp.CorrectsAutomatically()
	_ = sp.PredictsInline()
}

func TestSpellingLearnUnlearnRoundTrip(t *testing.T) {
	sp := New().Spelling()
	const word = "etchsentineldicword98765"

	sp.UnlearnWord(word)
	defer sp.UnlearnWord(word)

	if sp.HasLearnedWord(word) {
		t.Fatalf("sentinel word %q should not be learned before LearnWord", word)
	}
	sp.LearnWord(word)
	if !sp.HasLearnedWord(word) {
		t.Fatalf("expected HasLearnedWord(%q) == true after LearnWord", word)
	}
	sp.UnlearnWord(word)
	if sp.HasLearnedWord(word) {
		t.Fatalf("expected HasLearnedWord(%q) == false after UnlearnWord", word)
	}
}

func TestSpellingRussianCheckAndGuesses(t *testing.T) {
	sp := New().Spelling()
	var hasRussian bool
	checking(func() {
		hasRussian = langActive(spellChecker(), "ru")
	})
	if !hasRussian {
		t.Skip("macOS Russian spelling dictionary (ru) not installed")
	}

	// Regression for ekesti/etch#15: short Cyrillic strings that cold NSSpellChecker
	// previously misclassified as unsupported languages ("uk", "bg") and returned [].
	for _, tc := range []struct {
		text string
		want string
	}{
		{"входить по пронускам", "пронускам"},
		{"абвгд", "абвгд"},
	} {
		issues := sp.CheckText(tc.text, false)
		found := false
		for _, iss := range issues {
			if !iss.Grammar && iss.From >= 0 && iss.To <= len(tc.text) && tc.text[iss.From:iss.To] == tc.want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("CheckText(%q) = %+v, want misspelled %q", tc.text, issues, tc.want)
		}
	}

	// Guesses must detect Russian orthography instead of hardcoding checker.language() ("en").
	const ruLine = "входить по пронускам"
	const ruWord = "пронускам"
	from := strings.Index(ruLine, ruWord)
	to := from + len(ruWord)
	guesses := sp.Guesses(ruLine, from, to)
	if len(guesses) == 0 {
		t.Fatalf("expected non-empty Russian guesses for %q in %q", ruWord, ruLine)
	}
	if !slices.Contains(guesses, "пропускам") {
		t.Logf("Russian guesses for %q: %v", ruWord, guesses)
	}

	// Mixed-language sentence: Cyrillic word inside English line should still get Russian guesses.
	const mixedLine = "The word пронускам is misspelled"
	mFrom := strings.Index(mixedLine, ruWord)
	mTo := mFrom + len(ruWord)
	mixedGuesses := sp.Guesses(mixedLine, mFrom, mTo)
	if len(mixedGuesses) == 0 {
		t.Fatalf("expected non-empty Russian guesses for %q in mixed line %q", ruWord, mixedLine)
	}

	// Isolated Cyrillic word fallback should also resolve Russian guesses.
	isolated := sp.Guesses(ruWord, 0, len(ruWord))
	if len(isolated) == 0 {
		t.Fatalf("expected non-empty Russian guesses for isolated %q", ruWord)
	}

	// Correction should also use detected orthography instead of hardcoded checker.language().
	corr := sp.Correction(ruLine, from, to)
	if corr == "" {
		t.Logf("Correction(%q, %q) returned empty (macOS lexicon choice)", ruLine, ruWord)
	}
}

// TestSpellingC0ConcurrentAndNilWordCount verifies DARWIN-03: c0 bindings
// msgRange and msgCheckSpelling work safely across concurrent goroutines and GC
// without passing unpinned Go stack pointers to objc.Send.
func TestSpellingC0ConcurrentAndNilWordCount(t *testing.T) {
	sp := New().Spelling()
	const sample = "This is teh wrng speling."
	var wg sync.WaitGroup
	errs := make(chan string, 16)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 8 {
				runtime.GC()
				issues := sp.CheckText(sample, false)
				if len(issues) == 0 {
					errs <- "CheckText returned no issues"
					return
				}
				checking(func() {
					checker := spellChecker()
					offs := utf16Offsets(sample)
					units := offs[len(offs)-1].units
					langIssues := checkSpellingInLanguage(checker, nsString(sample), units, offs, "en")
					if len(langIssues) == 0 {
						errs <- "checkSpellingInLanguage(en) returned no issues"
					}
				})
			}
		}()
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Fatal(msg)
	}
}

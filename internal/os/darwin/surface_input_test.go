//go:build darwin && !ios

package darwin

import (
	"testing"

	"ekesti.dev/etch/internal/os/driver"
)

type stubTextClient struct {
	sel         driver.TextSelection
	mark        driver.TextRange
	hasMark     bool
	text        string
	inserted    []string
	markedText  string
	markedSel   driver.TextRange
	unmarked    int
	lastQueried driver.TextRange
	queried     int
}

func (c *stubTextClient) TextForRange(r driver.TextRange) (string, driver.TextRange) {
	c.queried++
	c.lastQueried = r
	return c.text, r
}
func (c *stubTextClient) Selection() driver.TextSelection { return c.sel }
func (c *stubTextClient) MarkedRange() (driver.TextRange, bool) {
	return c.mark, c.hasMark
}
func (c *stubTextClient) ReplaceText(_ *driver.TextRange, s string) {
	c.inserted = append(c.inserted, s)
}
func (c *stubTextClient) SetMarkedText(_ *driver.TextRange, text string, sel driver.TextRange) {
	c.markedText = text
	c.markedSel = sel
	c.hasMark = text != ""
	if c.hasMark {
		c.mark = driver.TextRange{Start: c.sel.Range.Start, End: c.sel.Range.Start + driver.UTF16Len(text)}
	} else {
		c.mark = driver.TextRange{}
	}
}
func (c *stubTextClient) UnmarkText() {
	c.hasMark = false
	c.mark = driver.TextRange{}
	c.unmarked++
}
func (c *stubTextClient) BoundsForRange(r driver.TextRange) (driver.RectF, driver.TextRange, bool) {
	return driver.RectF{X: 10, Y: 20, W: 1, H: 16}, r, true
}
func (c *stubTextClient) IndexForPoint(_, _ float64) (int, bool) { return 0, false }

func TestSurfaceInsertTextWhileBlurred(t *testing.T) {
	client := &stubTextClient{sel: driver.TextSelection{Range: driver.TextRange{Start: 3, End: 5}}}
	s := &surface{
		blurred: driver.TextInputState{Active: true, Client: client},
	}

	if got := s.selectedRange(); got != (nsRange{Location: 3, Length: 2}) {
		t.Fatalf("selectedRange while blurred = %+v, want {3 2}", got)
	}

	s.insertText("😀", nsRange{Location: nsNotFound})
	if len(client.inserted) != 1 || client.inserted[0] != "😀" {
		t.Fatalf("insertText while blurred delivered %q, want [😀]", client.inserted)
	}

	// Clearing blurred (e.g. on resignFirstResponder) disables fallback.
	s.blurred = driver.TextInputState{}
	if got := s.selectedRange(); got.Location != nsNotFound {
		t.Fatalf("selectedRange after clearing blurred = %+v, want nsNotFound", got)
	}
}

func TestSurfaceInputBlurredAndNSNotFoundGuards(t *testing.T) {
	client := &stubTextClient{
		sel:     driver.TextSelection{Range: driver.TextRange{Start: 2, End: 2}},
		mark:    driver.TextRange{Start: 2, End: 5},
		hasMark: true,
	}
	s := &surface{
		blurred: driver.TextInputState{Active: true, Client: client},
	}

	// Blurred NSTextInputClient methods must read s.textInput().Client consistently.
	if !s.hasMarkedText() {
		t.Fatal("hasMarkedText while blurred = false, want true")
	}
	if got := s.markedRange(); got != (nsRange{Location: 2, Length: 3}) {
		t.Fatalf("markedRange while blurred = %+v, want {2 3}", got)
	}

	// setMarkedText with nsNotFound selected range clamps safely instead of wrapping to -1.
	s.setMarkedText("あいう", nsRange{Location: nsNotFound, Length: 0}, nsRange{Location: nsNotFound})
	if client.markedText != "あいう" || client.markedSel != (driver.TextRange{Start: 3, End: 3}) {
		t.Fatalf("setMarkedText(nsNotFound) got text=%q sel=%+v, want %q {3 3}", client.markedText, client.markedSel, "あいう")
	}

	// setMarkedText with overflowing selected range clamps without uint wraparound.
	s.setMarkedText("ab", nsRange{Location: ^uint(0) - 2, Length: 10}, nsRange{Location: nsNotFound})
	if client.markedSel != (driver.TextRange{Start: 2, End: 2}) {
		t.Fatalf("setMarkedText(overflow) sel=%+v, want {2 2}", client.markedSel)
	}

	// substring with nsNotFound returns 0 and sets *actual = {nsNotFound, 0} without querying client.
	var actual nsRange
	if got := s.substring(nsRange{Location: nsNotFound, Length: 4}, &actual); got != 0 {
		t.Fatalf("substring(nsNotFound) = %v, want 0", got)
	}
	if actual != (nsRange{Location: nsNotFound}) || client.queried != 0 {
		t.Fatalf("substring(nsNotFound) actual=%+v queried=%d, want {nsNotFound 0}, 0", actual, client.queried)
	}

	// clientRange guards overflow and nsNotFound.
	if got := clientRange(nsRange{Location: nsNotFound, Length: 1}); got != nil {
		t.Fatalf("clientRange(nsNotFound) = %+v, want nil", got)
	}
	if got := clientRange(nsRange{Location: ^uint(0) - 5, Length: 20}); got == nil || got.Start < 0 || got.End < got.Start {
		t.Fatalf("clientRange(overflow) = %+v, want valid non-negative range", got)
	}

	s.unmarkText()
	if client.unmarked != 1 || s.hasMarkedText() {
		t.Fatalf("unmarkText while blurred: unmarked=%d hasMarked=%v", client.unmarked, s.hasMarkedText())
	}

	// Non-client blurred textInput state must be used by document() and textRange().
	s2 := &surface{
		blurred: driver.TextInputState{Active: true, Text: "hello world", Start: 2, End: 5},
		marked:  "XY",
	}
	doc, start, end := s2.document()
	if string(doc) != "heXY world" || start != 2 || end != 4 {
		t.Fatalf("document while blurred = (%q, %d, %d), want (%q, 2, 4)", string(doc), start, end, "heXY world")
	}
	if from, to := s2.textRange(nsRange{Location: 5, Length: 5}); from != 6 || to != 11 {
		t.Fatalf("textRange while blurred = (%d, %d), want (6, 11)", from, to)
	}
	if from, to := s2.textRange(nsRange{Location: nsNotFound, Length: 1}); from != 2 || to != 4 {
		t.Fatalf("textRange(nsNotFound) = (%d, %d), want (2, 4)", from, to)
	}
}

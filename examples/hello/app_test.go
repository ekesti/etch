package main

import (
	"testing"

	"ekesti.dev/etch/ui/uitest"
)

func TestHelloCounterAndTheme(t *testing.T) {
	tv, err := uitest.NewTestRoot(Root, uitest.TestRootOpts{
		Backend: uitest.BackendSoftware,
		Width:   420,
		Height:  280,
		Scale:   1,
	})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	t.Cleanup(tv.Close)

	tv.StepFrame(0)
	if got := tv.MustFindByTestID(t, "title").Text; got != "Hello, Etch" {
		t.Fatalf("title = %q, want %q", got, "Hello, Etch")
	}
	if got := tv.MustFindByTestID(t, "count").Text; got != "Clicks: 0" {
		t.Fatalf("initial count = %q, want %q", got, "Clicks: 0")
	}
	countNode := tv.MustFindByTestID(t, "count")
	btnNode := tv.MustFindByTestID(t, "increment-btn")
	if btnNode.Bounds.Y < countNode.Bounds.Y+countNode.Bounds.H {
		t.Fatalf("increment-btn (%v) overlaps count (%v)", btnNode.Bounds, countNode.Bounds)
	}
	tv.AssertAuditRebuildParity(t, 0)

	tv.ClickTestID(t, "increment-btn")
	tv.ClickTestID(t, "increment-btn")
	tv.Settle()
	if got := tv.MustFindByTestID(t, "count").Text; got != "Clicks: 2" {
		t.Fatalf("count text = %q, want %q", got, "Clicks: 2")
	}

	// Verify light and dark mode both render non-blank pixels.
	tv.SetDark(false)
	tv.Settle()
	_, _, lightPix := tv.Readback()
	tv.SetDark(true)
	tv.Settle()
	_, _, darkPix := tv.Readback()

	if len(lightPix) == 0 || len(lightPix) != len(darkPix) {
		t.Fatalf("unexpected pixel buffer lengths light=%d dark=%d", len(lightPix), len(darkPix))
	}
	differs := false
	for i := 0; i < len(lightPix); i += 4 {
		if lightPix[i] != darkPix[i] || lightPix[i+1] != darkPix[i+1] || lightPix[i+2] != darkPix[i+2] {
			differs = true
			break
		}
	}
	if !differs {
		t.Fatal("expected dark mode toggle to change rendered framebuffer")
	}

	tv.AssertNoDevWarnings(t)
}

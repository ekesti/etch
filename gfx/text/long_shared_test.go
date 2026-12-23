//go:build (windows && (amd64 || arm64)) || (linux && !android && (amd64 || arm64))

package text

import (
	"slices"
	"testing"
)

// TXTCORE-07 / TXTPLAT-06: verify shapeScratch.cloneShapedLines decouples
// returned slices from cached e.long entries so caller mutations (such as
// hy.place / inVisualOrder) never corrupt cached long-paragraph lines.
func TestShapeScratchCloneShapedLinesImmutability(t *testing.T) {
	t.Parallel()
	f := &Font{Size: 14}
	orig := []shapedLine{
		{
			start: 0,
			end:   2,
			runs: []shapedRun{
				{
					font:   f,
					start:  0,
					end:    2,
					glyphs: []Glyph{{Font: f, ID: 'a', X: 0, Advance: 10, Cluster: 0}, {Font: f, ID: softHyphen, X: 10, Advance: 0, Cluster: 1}},
				},
			},
		},
	}
	entry := makeLongEntryOwned(orig, []rune("a\u00ADb"), nil, longCacheKey{})
	var sc shapeScratch
	got := sc.cloneShapedLines(entry.lines)
	if len(got) != 1 || len(got[0].runs) != 1 || len(got[0].runs[0].glyphs) != 2 {
		t.Fatalf("unexpected cloned lines: %+v", got)
	}
	// Mutate returned line, run, and glyph slices aggressively.
	got[0].runs[0].glyphs[1].ID = '-'
	got[0].runs[0].glyphs[1].Advance = 8
	got[0].runs[0].glyphs = append(got[0].runs[0].glyphs, Glyph{Font: f, ID: 'x', X: 18, Advance: 10, Cluster: 2})
	got[0].runs = append(got[0].runs, shapedRun{font: f, start: 2, end: 3})

	// Cached entry.lines must remain untouched.
	wantGlyphs := []Glyph{
		{Font: f, ID: 'a', X: 0, Advance: 10, Cluster: 0},
		{Font: f, ID: softHyphen, X: 10, Advance: 0, Cluster: 1},
	}
	if len(entry.lines[0].runs) != 1 || !slices.Equal(entry.lines[0].runs[0].glyphs, wantGlyphs) {
		t.Fatalf("mutating cloneShapedLines result corrupted cached longEntry: %+v", entry.lines)
	}
}

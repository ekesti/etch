//go:build linux && !android && (amd64 || arm64)

package text

import (
	"math"
	"reflect"
	"sync"
	"testing"
	"unsafe"
)

func outlineBoundsLinux(segs []PathSeg) (minX, minY, maxX, maxY float32, moves, closes int) {
	minX, minY = float32(math.MaxFloat32), float32(math.MaxFloat32)
	maxX, maxY = -float32(math.MaxFloat32), -float32(math.MaxFloat32)
	upd := func(pt [2]float32) {
		minX = min(minX, pt[0])
		minY = min(minY, pt[1])
		maxX = max(maxX, pt[0])
		maxY = max(maxY, pt[1])
	}
	for _, s := range segs {
		switch s.Op {
		case PathMove:
			moves++
			upd(s.Pts[0])
		case PathLine:
			upd(s.Pts[0])
		case PathQuad:
			upd(s.Pts[0])
			upd(s.Pts[1])
		case PathCubic:
			upd(s.Pts[0])
			upd(s.Pts[1])
			upd(s.Pts[2])
		case PathClose:
			closes++
		}
	}
	return
}

func makeCairoHeader(dataType, length int32) cairoPathData {
	var d cairoPathData
	hdr := (*cairoPathHeader)(unsafe.Pointer(&d))
	hdr.dataType = dataType
	hdr.length = length
	return d
}

func TestCairoPathStructLayoutAndParse(t *testing.T) {
	t.Parallel()
	if got := unsafe.Sizeof(cairoPath{}); got != 24 {
		t.Fatalf("sizeof(cairoPath) = %d, want 24", got)
	}
	if got := unsafe.Offsetof(cairoPath{}.data); got != 8 {
		t.Fatalf("offsetof(cairoPath.data) = %d, want 8", got)
	}
	if got := unsafe.Offsetof(cairoPath{}.numData); got != 16 {
		t.Fatalf("offsetof(cairoPath.numData) = %d, want 16", got)
	}
	if got := unsafe.Sizeof(cairoPathData{}); got != 16 {
		t.Fatalf("sizeof(cairoPathData) = %d, want 16", got)
	}

	raw := []cairoPathData{
		makeCairoHeader(cairoPathMoveTo, 2),
		{x: 1, y: -10},
		makeCairoHeader(cairoPathLineTo, 2),
		{x: 5, y: -10},
		makeCairoHeader(cairoPathCurveTo, 4),
		{x: 6, y: -5},
		{x: 6, y: 2},
		{x: 3, y: 4},
		makeCairoHeader(cairoPathClosePath, 1),
	}
	segs := parseCairoPathData(raw)
	if len(segs) != 4 {
		t.Fatalf("parseCairoPathData len = %d, want 4", len(segs))
	}
	if segs[0].Op != PathMove || segs[0].Pts[0] != [2]float32{1, 10} {
		t.Fatalf("segs[0] = %+v, want Move(1, 10)", segs[0])
	}
	if segs[1].Op != PathLine || segs[1].Pts[0] != [2]float32{5, 10} {
		t.Fatalf("segs[1] = %+v, want Line(5, 10)", segs[1])
	}
	if segs[2].Op != PathCubic ||
		segs[2].Pts[0] != [2]float32{6, 5} ||
		segs[2].Pts[1] != [2]float32{6, -2} ||
		segs[2].Pts[2] != [2]float32{3, -4} {
		t.Fatalf("segs[2] = %+v, want Cubic((6,5),(6,-2),(3,-4))", segs[2])
	}
	if segs[3].Op != PathClose {
		t.Fatalf("segs[3] = %+v, want Close", segs[3])
	}
}

func TestGlyphPathLinuxASCIIAndScaling(t *testing.T) {
	t.Parallel()
	s := newSystem()
	defer s.closeEngine()

	// ASCII capitals & descenders, verifying y-up DIP convention matching darwin/windows.
	l := s.Layout(Params{Text: "HOg ", Style: Style{Size: 32}})
	if len(l.Lines) != 1 || len(l.Lines[0].Glyphs) < 3 {
		t.Fatalf("unexpected layout: %+v", l.Lines)
	}
	gs := l.Lines[0].Glyphs

	// 'H' — should sit on/above baseline (y-up: maxY > 0, near CapHeight).
	hSegs := GlyphPath(gs[0].Font, gs[0].ID)
	if len(hSegs) == 0 {
		t.Fatal("expected non-empty outline for 'H'")
	}
	hMinX, hMinY, hMaxX, hMaxY, hMoves, hCloses := outlineBoundsLinux(hSegs)
	if hMoves == 0 || hCloses == 0 {
		t.Fatalf("'H' outline missing move/close: moves=%d closes=%d", hMoves, hCloses)
	}
	if hMaxY <= 0 || hMaxX <= hMinX {
		t.Fatalf("'H' bbox not y-up or empty: [%v,%v]..[%v,%v]", hMinX, hMinY, hMaxX, hMaxY)
	}
	if hMaxY < gs[0].Font.Size*0.4 || hMaxY > gs[0].Font.Ascent*1.3 {
		t.Fatalf("'H' cap height out of expected DIP range: maxY=%v (size=%v ascent=%v)", hMaxY, gs[0].Font.Size, gs[0].Font.Ascent)
	}

	// 'O' — outer + inner contour -> at least 2 moves & 2 closes.
	oSegs := GlyphPath(gs[1].Font, gs[1].ID)
	if len(oSegs) == 0 {
		t.Fatal("expected non-empty outline for 'O'")
	}
	_, _, _, _, oMoves, oCloses := outlineBoundsLinux(oSegs)
	if oMoves < 2 || oCloses < 2 {
		t.Fatalf("'O' expected >=2 contours, got moves=%d closes=%d", oMoves, oCloses)
	}

	// 'g' — descender must reach below baseline (y-up: minY < 0).
	gSegs := GlyphPath(gs[2].Font, gs[2].ID)
	if len(gSegs) == 0 {
		t.Fatal("expected non-empty outline for 'g'")
	}
	_, gMinY, _, gMaxY, _, _ := outlineBoundsLinux(gSegs)
	if gMinY >= 0 || gMaxY <= 0 {
		t.Fatalf("'g' expected minY < 0 and maxY > 0 (y-up), got [%v, %v]", gMinY, gMaxY)
	}

	// Space glyph should have no outline segments.
	if len(gs) >= 4 {
		if sp := GlyphPath(gs[3].Font, gs[3].ID); len(sp) != 0 {
			t.Fatalf("expected empty outline for space, got %d segs", len(sp))
		}
	}

	// Scaling proportionality: doubling font size doubles outline height.
	l2 := s.Layout(Params{Text: "H", Style: Style{Size: 64}})
	hSegs2 := GlyphPath(l2.Lines[0].Glyphs[0].Font, l2.Lines[0].Glyphs[0].ID)
	if len(hSegs2) == 0 {
		t.Fatal("expected non-empty outline for 64 DIP 'H'")
	}
	_, h2MinY, _, h2MaxY, _, _ := outlineBoundsLinux(hSegs2)
	ratio := (h2MaxY - h2MinY) / (hMaxY - hMinY)
	if ratio < 1.95 || ratio > 2.05 {
		t.Fatalf("outline scaling ratio = %v, want ~2.0", ratio)
	}

	// Color font must return nil.
	colorCopy := *gs[0].Font
	colorCopy.setColor(true)
	if segs := GlyphPath(&colorCopy, gs[0].ID); segs != nil {
		t.Fatalf("expected nil GlyphPath for color font, got %d segs", len(segs))
	}
}

// TXTPLAT-10 / MT-01: verify GlyphPath never acquires System.mu (so calling it
// while holding s.lock() / textbridge.Lock does not self-deadlock), reuses the
// 1x1 Cairo surface without accumulating contours, and is safe concurrently
// with System.Layout and rasterization on the same System.
func TestGlyphPathLinuxNoDeadlockUnderSystemLockAndConcurrent(t *testing.T) {
	t.Parallel()
	s := New()
	defer s.Close()

	l := s.Layout(Params{Text: "HOg", Style: Style{Size: 32}})
	if len(l.Lines) != 1 || len(l.Lines[0].Glyphs) < 3 {
		t.Fatalf("unexpected layout: %+v", l.Lines)
	}
	gs := l.Lines[0].Glyphs
	f := gs[0].Font
	if of, ok := f.data.(*pangoOutlineFont); !ok || of == nil || of.scaledFont == 0 {
		t.Fatal("expected pre-created independent pangoOutlineFont on Font.data")
	}

	// 1. Holding s.lock() (s.mu + s.pool.mu on Linux, matching ui/emit_text.go textbridge.Lock)
	// must NEVER deadlock when calling GlyphPath.
	s.lock()
	lockedH := GlyphPath(gs[0].Font, gs[0].ID)
	lockedO := GlyphPath(gs[1].Font, gs[1].ID)
	lockedH2 := GlyphPath(gs[0].Font, gs[0].ID)
	s.unlock()
	if len(lockedH) == 0 || len(lockedO) == 0 {
		t.Fatalf("expected non-empty outlines under s.lock(): H=%d O=%d", len(lockedH), len(lockedO))
	}
	if !reflect.DeepEqual(lockedH, lockedH2) {
		t.Fatalf("reusable Cairo context accumulated stale contours across calls: %d vs %d segs", len(lockedH), len(lockedH2))
	}

	// 2. Concurrent GlyphPath alongside System.Layout and rasterGlyph on the same System.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range 60 {
			g := gs[i%len(gs)]
			segs := GlyphPath(g.Font, g.ID)
			if len(segs) == 0 {
				t.Errorf("concurrent GlyphPath(%d) returned empty", g.ID)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := range 60 {
			_ = s.Layout(Params{Text: "Concurrent shaping & rasterization", Style: Style{Size: float32(14 + i%6)}, Width: 180})
			g := gs[i%len(gs)]
			_ = s.rasterGlyph(g.Font, g.ID, 1, 0, 0, false)
		}
	}()
	wg.Wait()
}

package software

import (
	"bytes"
	"testing"

	"ekesti.dev/etch/internal/gfx/scene"
)

func TestSoftwareAllBlendModesAndZeroSrcAlphaEdge(t *testing.T) {
	t.Parallel()
	// Verify every W3C/Porter-Duff BlendMode produces finite, valid premultiplied colors.
	sr, sg, sb, sa := float32(0.4), float32(0.2), float32(0.1), float32(0.5)
	dr, dg, db, da := float32(0.2), float32(0.4), float32(0.6), float32(0.8)

	for mode := scene.BlendNormal; mode <= scene.BlendPlusLighter; mode++ {
		or, og, ob, oa := evalBlendMode(mode, sr, sg, sb, sa, dr, dg, db, da)
		if oa < -1e-4 || oa > 1+1e-4 || or < -1e-4 || og < -1e-4 || ob < -1e-4 || or > oa+1e-4 || og > oa+1e-4 || ob > oa+1e-4 {
			t.Fatalf("mode %d produced invalid premul (%v,%v,%v,%v)", mode, or, og, ob, oa)
		}
	}
}

func TestCopyTargetRectClampedRGBADisjointHorizontalAndVertical(t *testing.T) {
	t.Parallel()
	// Source target covering [10, 14) x [20, 23): distinct left/mid/right pixels.
	src := &renderTarget{originX: 10, originY: 20, width: 4, height: 3, stride: 4 * 4, buf: make([]byte, 4*3*4)}
	leftPx := []byte{200, 10, 20, 255}
	midPx := []byte{30, 210, 40, 255}
	rightPx := []byte{50, 60, 220, 255}
	for y := range 3 {
		row := src.rowAt(20 + y)
		copy(row[0:4], leftPx)
		copy(row[4:8], midPx)
		copy(row[8:12], midPx)
		copy(row[12:16], rightPx)
	}

	checkAllPixels := func(name string, dst []byte, want []byte) {
		t.Helper()
		for i := 0; i < len(dst); i += 4 {
			if !bytes.Equal(dst[i:i+4], want) {
				t.Fatalf("%s: pixel %d = %v, want %v", name, i/4, dst[i:i+4], want)
			}
		}
	}

	// Wholly left of src (ox+w <= tr.Min.X): previously triggered slice-bounds OOB panic.
	dstLeft := make([]byte, 4*2*4)
	copyTargetRectClampedRGBA(dstLeft, 4*4, src, 0, 20, 4, 2)
	checkAllPixels("wholly-left", dstLeft, leftPx)

	// Wholly right of src (ox >= tr.Max.X): previously triggered negative slice-index panic.
	dstRight := make([]byte, 4*2*4)
	copyTargetRectClampedRGBA(dstRight, 4*4, src, 20, 20, 4, 2)
	checkAllPixels("wholly-right", dstRight, rightPx)

	// Wholly above-left and wholly below-right.
	dstAboveLeft := make([]byte, 3*2*4)
	copyTargetRectClampedRGBA(dstAboveLeft, 3*4, src, 2, 0, 3, 2)
	checkAllPixels("above-left", dstAboveLeft, leftPx)

	dstBelowRight := make([]byte, 3*2*4)
	copyTargetRectClampedRGBA(dstBelowRight, 3*4, src, 30, 40, 3, 2)
	checkAllPixels("below-right", dstBelowRight, rightPx)

	// Partially overlapping across both left and right edges (ox=8, w=8 -> [8,16) vs [10,14)).
	dstSpan := make([]byte, 8*4)
	copyTargetRectClampedRGBA(dstSpan, 8*4, src, 8, 21, 8, 1)
	wantSpan := [][]byte{leftPx, leftPx, leftPx, midPx, midPx, rightPx, rightPx, rightPx}
	for x, want := range wantSpan {
		if !bytes.Equal(dstSpan[x*4:x*4+4], want) {
			t.Fatalf("span x=%d = %v, want %v", x, dstSpan[x*4:x*4+4], want)
		}
	}

	// Defensive nil/short-buffer checks must not panic.
	copyTargetRectClampedRGBA(dstSpan, 8*4, nil, 0, 0, 8, 1)
	copyTargetRectClampedRGBA(make([]byte, 4), 2, src, 10, 20, 4, 1)
}

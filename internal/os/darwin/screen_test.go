//go:build darwin && !ios

package darwin

import (
	"testing"

	"ekesti.dev/etch/gfx/geom"
)

func TestMacSafeAreaAndCutoutGeometry(t *testing.T) {
	// NSEdgeInsets layout is {Top, Left, Bottom, Right}.
	in := macSafeAreaInsets(NSRect{
		Origin: NSPoint{X: 32, Y: 0},
		Size:   NSSize{Width: 0, Height: 0},
	})
	if in != (geom.Insets{Top: 32}) {
		t.Fatalf("macSafeAreaInsets = %+v, want Top=32", in)
	}

	// Primary notched MacBook Pro with fractional 663.5pt notch origin.
	frame := NSRect{Origin: NSPoint{0, 0}, Size: NSSize{1512, 982}}
	auxL := NSRect{Origin: NSPoint{0, 950}, Size: NSSize{663.5, 32}}
	auxR := NSRect{Origin: NSPoint{848.5, 950}, Size: NSSize{663.5, 32}}
	cutout := macDisplayCutout(frame, auxL, auxR, 982)
	want := geom.RectF{X: 663.5, Y: 0, W: 185, H: 32}
	if cutout != want {
		t.Fatalf("primary notch cutout = %+v, want %+v", cutout, want)
	}

	// Non-notched display yields empty RectF.
	if got := macDisplayCutout(frame, NSRect{}, NSRect{}, 982); !got.Empty() {
		t.Fatalf("non-notched cutout = %+v, want empty", got)
	}

	// Secondary notched display stacked above a 1080p primary display.
	secFrame := NSRect{Origin: NSPoint{100, 1080}, Size: NSSize{1512, 982}}
	secAuxL := NSRect{Origin: NSPoint{100, 2030}, Size: NSSize{663.5, 32}}
	secAuxR := NSRect{Origin: NSPoint{948.5, 2030}, Size: NSSize{663.5, 32}}
	secCutout := macDisplayCutout(secFrame, secAuxL, secAuxR, 1080)
	wantSec := geom.RectF{X: 763.5, Y: -982, W: 185, H: 32}
	if secCutout != wantSec {
		t.Fatalf("secondary notch cutout = %+v, want %+v", secCutout, wantSec)
	}
}

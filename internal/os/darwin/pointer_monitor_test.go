//go:build darwin && !ios

package darwin

import "testing"

func TestPointerMonitorTransition(t *testing.T) {
	cases := []struct {
		name        string
		cur, want   uint64
		wantRemove  bool
		wantInstall bool
	}{
		{"idle stays idle", 0, 0, false, false},
		{"idle to active installs", 0, inputRegionPointerMask, false, true},
		{"same mask is noop", inputRegionPointerMask, inputRegionPointerMask, false, false},
		{"mask change replaces monitors", inputRegionPointerMask, inputRegionPointerMask | (1 << 6), true, true},
		{"active to idle removes", inputRegionPointerMask, 0, true, false},
	}
	for _, tc := range cases {
		rem, inst := pointerMonitorTransition(tc.cur, tc.want)
		if rem != tc.wantRemove || inst != tc.wantInstall {
			t.Errorf("%s: transition(%#x, %#x) = (%v, %v), want (%v, %v)",
				tc.name, tc.cur, tc.want, rem, inst, tc.wantRemove, tc.wantInstall)
		}
	}
}

func TestCombinedPointerMask(t *testing.T) {
	if got := combinedPointerMask(false, false); got != 0 {
		t.Fatalf("combinedPointerMask(false, false) = %#x, want 0", got)
	}
	if got := combinedPointerMask(true, false); got != inputRegionPointerMask {
		t.Fatalf("combinedPointerMask(true, false) = %#x, want %#x", got, inputRegionPointerMask)
	}
	if got := combinedPointerMask(false, true); got != cursorPointerMask {
		t.Fatalf("combinedPointerMask(false, true) = %#x, want %#x", got, cursorPointerMask)
	}
	if got := combinedPointerMask(true, true); got != inputRegionPointerMask|cursorPointerMask {
		t.Fatalf("combinedPointerMask(true, true) = %#x, want %#x", got, inputRegionPointerMask|cursorPointerMask)
	}
}

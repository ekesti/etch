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

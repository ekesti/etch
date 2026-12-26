//go:build !darwin && !linux && !windows

package term

func EnterRawMode(_ int) (func(), bool) {
	return func() {}, false
}

func EnterRawModeNoISIG(_ int) (func(), bool) {
	return func() {}, false
}

func Size(_ int) (width, height int) {
	return 100, 30
}

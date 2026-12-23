package ctl

import "ekesti.dev/etch/internal/devparam"

// EnterDevParamBuild marks entry into an active UI build pass for Tier 0 live-patching.
func EnterDevParamBuild() {
	if devparam.Registered() {
		devparam.EnterBuild()
	}
}

// ExitDevParamBuild marks exit from an active UI build pass for Tier 0 live-patching.
func ExitDevParamBuild() {
	if devparam.Registered() {
		devparam.ExitBuild()
	}
}

// SuspendDevParamBuild temporarily clears active build tracking (e.g. inside ui.Use init)
// and returns the prior depth to pass back to RestoreDevParamBuild.
func SuspendDevParamBuild() int32 {
	if devparam.Registered() {
		return devparam.SuspendBuild()
	}
	return 0
}

// RestoreDevParamBuild restores build depth returned by SuspendDevParamBuild.
func RestoreDevParamBuild(prev int32) {
	if prev > 0 {
		devparam.RestoreBuild(prev)
	}
}

// OnDevParamChange registers fn to run whenever Tier 0 DevParam overrides change.
func OnDevParamChange(fn func()) func() {
	return devparam.OnChange(fn)
}

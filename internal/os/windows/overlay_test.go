//go:build windows && (amd64 || arm64)

package windows

import (
	"math"
	"testing"
	"time"

	"ekesti.dev/etch/internal/os/driver"
)

// TestOverlayCOMVtableSlots verifies MSVC reverse-overload vtable indices for
// DirectComposition interfaces where (IDCompositionAnimation*)/(object*) come
// at odd slots and (float)/(const struct&) come at even slots.
func TestOverlayCOMVtableSlots(t *testing.T) {
	checks := []struct {
		name string
		got  int
		want int
	}{
		{"IDCompositionVisual::SetOffsetX(Anim*)", dcompVisualSetOffsetXAnim, 3},
		{"IDCompositionVisual::SetOffsetY(Anim*)", dcompVisualSetOffsetYAnim, 5},
		{"IDCompositionVisual::SetTransform(Transform*)", dcompVisualSetTransformObj, 7},
		{"IDCompositionVisual::SetEffect", dcompVisualSetEffect, 10},
		{"IDCompositionVisual::SetClip(Clip*)", dcompVisualSetClipObj, 13},
		{"IDCompositionVisual::AddVisual", dcompVisualAddVisual, 16},
		{"IDCompositionVisual::RemoveAllVisuals", dcompVisualRemoveAll, 18},
		{"IDCompositionEffectGroup::SetOpacity(Anim*)", dcompEffectSetOpacityAnim, 3},
		{"IDCompositionTranslateTransform::SetOffsetX(Anim*)", dcompTranslateSetXAnim, 3},
		{"IDCompositionTranslateTransform::SetOffsetY(Anim*)", dcompTranslateSetYAnim, 5},
		{"IDCompositionScaleTransform::SetScaleX(Anim*)", dcompScaleSetXAnim, 3},
		{"IDCompositionScaleTransform::SetScaleY(Anim*)", dcompScaleSetYAnim, 5},
		{"IDCompositionRotateTransform::SetAngle(Anim*)", dcompRotateSetAngleAnim, 3},
	}
	for _, tc := range checks {
		if tc.got != tc.want {
			t.Errorf("%s: slot = %d, want %d", tc.name, tc.got, tc.want)
		}
	}
}

// TestOverlayDirectCompositionSetupAndAnimations exercises real DirectComposition
// COM calls on all overloaded visual, clip, effect, transform, and animation
// vtable slots (including AddRepeat beginOffset and Elapsed phase shifting).
func TestOverlayDirectCompositionSetupAndAnimations(t *testing.T) {
	comInit(t)
	dev, err := newCompositionDevice()
	if err != nil || dev == nil {
		t.Skipf("DirectComposition device unavailable in test environment: %v", err)
	}
	defer dev.release()

	animCases := []struct {
		name string
		anim driver.OverlayAnim
	}{
		{
			name: "cosine_infinite_elapsed",
			anim: driver.OverlayAnim{
				Prop:     driver.OverlayPropOpacity,
				From:     1.0,
				To:       0.2,
				Duration: 800 * time.Millisecond,
				Elapsed:  250 * time.Millisecond,
				Curve:    driver.OverlayCurveCosine,
				Repeat:   -1,
			},
		},
		{
			name: "cosine_finite_repeat",
			anim: driver.OverlayAnim{
				Prop:     driver.OverlayPropOpacity,
				From:     1.0,
				To:       0.0,
				Duration: 500 * time.Millisecond,
				Elapsed:  100 * time.Millisecond,
				Curve:    driver.OverlayCurveCosine,
				Repeat:   2,
			},
		},
		{
			name: "bezier_autoreverse_infinite_elapsed",
			anim: driver.OverlayAnim{
				Prop:        driver.OverlayPropTranslateX,
				From:        0,
				To:          48,
				Duration:    600 * time.Millisecond,
				Elapsed:     400 * time.Millisecond,
				Curve:       driver.OverlayCurveBezier,
				Bezier:      [4]float32{0.42, 0, 0.58, 1},
				Autoreverse: true,
				Repeat:      -1,
			},
		},
		{
			name: "bezier_finite_settled",
			anim: driver.OverlayAnim{
				Prop:     driver.OverlayPropScaleX,
				From:     0.5,
				To:       1.0,
				Duration: 300 * time.Millisecond,
				Elapsed:  500 * time.Millisecond,
				Curve:    driver.OverlayCurveBezier,
				Bezier:   [4]float32{0.25, 0.1, 0.25, 1},
				Repeat:   0,
			},
		},
		{
			name: "linear_autoreverse_repeat_elapsed",
			anim: driver.OverlayAnim{
				Prop:        driver.OverlayPropRotate,
				From:        0,
				To:          360,
				Duration:    1000 * time.Millisecond,
				Elapsed:     1300 * time.Millisecond,
				Curve:       driver.OverlayCurveLinear,
				Autoreverse: true,
				Repeat:      3,
			},
		},
		{
			name: "linear_single_midway",
			anim: driver.OverlayAnim{
				Prop:     driver.OverlayPropTranslateY,
				From:     -10,
				To:       10,
				Duration: 400 * time.Millisecond,
				Elapsed:  150 * time.Millisecond,
				Curve:    driver.OverlayCurveLinear,
				Repeat:   0,
			},
		},
	}
	for _, tc := range animCases {
		t.Run(tc.name, func(t *testing.T) {
			ca := buildDCompAnimation(dev.dcomp, tc.anim)
			if ca == 0 {
				t.Fatalf("buildDCompAnimation(%s) failed", tc.name)
			}
			release(ca)
		})
	}

	// Exercise buildItem across clip (rounded), opacity (static & animated),
	// scale (static & animated), rotate (static & animated), and translate.
	host := &winOverlayHost{}
	layers := []driver.OverlayLayer{
		{
			ID:           1,
			Rect:         driver.RectF{X: 10, Y: 20, W: 32, H: 16},
			Color:        [4]float32{1, 0.5, 0.25, 1},
			CornerRadius: 4,
			Opacity:      0.8,
			ScaleX:       1.2,
			ScaleY:       0.9,
			Rotate:       float32(math.Pi / 6),
			AnchorX:      0.5,
			AnchorY:      0.5,
			HasClip:      true,
			ClipRect:     driver.RectF{X: 0, Y: 0, W: 100, H: 100},
			ClipRadius:   8,
		},
		{
			ID:      2,
			Rect:    driver.RectF{X: 4, Y: 8, W: 24, H: 24},
			Color:   [4]float32{0.2, 0.6, 1, 1},
			Opacity: 1,
			ScaleX:  1,
			ScaleY:  1,
			AnchorX: 0.5,
			AnchorY: 0.5,
			Anims: []driver.OverlayAnim{
				{Prop: driver.OverlayPropOpacity, From: 1, To: 0.2, Duration: 500 * time.Millisecond, Elapsed: 100 * time.Millisecond, Curve: driver.OverlayCurveCosine, Repeat: -1},
				{Prop: driver.OverlayPropTranslateX, From: 0, To: 20, Duration: 600 * time.Millisecond, Elapsed: 150 * time.Millisecond, Curve: driver.OverlayCurveBezier, Bezier: [4]float32{0.4, 0, 0.2, 1}, Autoreverse: true, Repeat: -1},
				{Prop: driver.OverlayPropTranslateY, From: -5, To: 5, Duration: 600 * time.Millisecond, Curve: driver.OverlayCurveLinear, Repeat: -1},
				{Prop: driver.OverlayPropScale, From: 0.8, To: 1.2, Duration: 700 * time.Millisecond, Curve: driver.OverlayCurveLinear, Autoreverse: true, Repeat: -1},
				{Prop: driver.OverlayPropRotate, From: 0, To: float32(2 * math.Pi), Duration: time.Second, Curve: driver.OverlayCurveLinear, Repeat: -1},
			},
		},
		{
			// WIN-04: static TranslateX/TranslateY without translate animations.
			ID:         3,
			Rect:       driver.RectF{X: 10, Y: 10, W: 20, H: 20},
			Color:      [4]float32{0.3, 0.7, 0.4, 1},
			Opacity:    1,
			TranslateX: 14.5,
			TranslateY: -6.25,
			ScaleX:     1,
			ScaleY:     1,
			AnchorX:    0.5,
			AnchorY:    0.5,
		},
	}
	for _, ol := range layers {
		it, ok := host.buildItem(dev, ol, 1.25)
		if !ok {
			t.Fatalf("buildItem(layer %d) returned false", ol.ID)
		}
		if ol.ID == 3 && it.tx == 0 {
			it.release()
			t.Fatal("buildItem(static TranslateX/Y) did not create IDCompositionTranslateTransform")
		}
		it.release()
	}
	if hr := comCall(dev.dcomp, dcompDevCommit); failed(hr) {
		t.Fatalf("IDCompositionDevice::Commit failed: %v", hresultError("Commit", hr))
	}
}

// TestOverlayFreeDeviceResourcesClearsShown verifies WIN-04: detaching device
// resources clears o.shown so stale visibility state does not survive recovery.
func TestOverlayFreeDeviceResourcesClearsShown(t *testing.T) {
	o := &winOverlayHost{shown: true, lastScale: 2}
	o.freeDeviceResources()
	if o.shown {
		t.Fatal("freeDeviceResources left o.shown == true")
	}
	if o.lastScale != 0 || len(o.items) != 0 {
		t.Fatalf("freeDeviceResources left stale state: scale=%v items=%d", o.lastScale, len(o.items))
	}
}

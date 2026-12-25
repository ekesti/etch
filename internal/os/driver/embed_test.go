package driver

import "testing"

func TestViewPlacementsEqualZeroAlloc(t *testing.T) {
	evA := &testEmbeddedView{tag: 1}
	evB := &testEmbeddedView{tag: 2}
	a := []ViewPlacement{
		{
			View:    evA,
			Frame:   RectF{X: 10, Y: 20, W: 300, H: 200},
			Clip:    RectF{X: 10, Y: 20, W: 300, H: 180},
			Width:   300,
			Height:  200,
			Radii:   [4]float64{8, 8, 8, 8},
			Opacity: 0.9,
			Covers:  []RectF{{X: 40, Y: 50, W: 100, H: 40}},
		},
	}
	b := []ViewPlacement{
		{
			View:    evA,
			Frame:   RectF{X: 10, Y: 20, W: 300, H: 200},
			Clip:    RectF{X: 10, Y: 20, W: 300, H: 180},
			Width:   300,
			Height:  200,
			Radii:   [4]float64{8, 8, 8, 8},
			Opacity: 0.9,
			Covers:  []RectF{{X: 40, Y: 50, W: 100, H: 40}},
		},
	}
	if !ViewPlacementsEqual(a, b) {
		t.Fatal("expected identical placements to compare equal")
	}
	allocs := testing.AllocsPerRun(100, func() {
		if !ViewPlacementsEqual(a, b) {
			t.Fatal("unexpected mismatch")
		}
	})
	if allocs != 0 {
		t.Fatalf("ViewPlacementsEqual allocs = %v, want 0", allocs)
	}

	b[0].Covers[0].W = 101
	if ViewPlacementsEqual(a, b) {
		t.Fatal("expected Cover mutation to compare unequal")
	}
	b[0].Covers[0].W = 100
	b[0].View = evB
	if ViewPlacementsEqual(a, b) {
		t.Fatal("expected different View to compare unequal")
	}
	if ViewPlacementsEqual(a, nil) {
		t.Fatal("expected different lengths to compare unequal")
	}
}

func TestViewPlacementAtCoversAndCorners(t *testing.T) {
	p := ViewPlacement{
		Frame:  RectF{X: 0, Y: 0, W: 100, H: 100},
		Clip:   RectF{X: 0, Y: 0, W: 100, H: 100},
		Radii:  [4]float64{20, 20, 20, 20},
		Covers: []RectF{{X: 40, Y: 40, W: 20, H: 20}},
	}
	if !p.At(50, 20) {
		t.Fatal("expected interior point outside Covers to hit")
	}
	if p.At(50, 50) {
		t.Fatal("expected point inside Cover to be blocked")
	}
	if p.At(2, 2) {
		t.Fatal("expected point outside rounded corner arc to miss")
	}
}

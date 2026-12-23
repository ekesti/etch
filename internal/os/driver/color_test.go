package driver

import "testing"

func TestSHELL22ParseColorValidation(t *testing.T) {
	valid := []struct {
		in   string
		want Color
	}{
		{"transparent", Color{}},
		{"#f0a", Color{R: 0xff, G: 0x00, B: 0xaa, A: 0xff}},
		{"rgb(10, 20, 30)", Color{R: 10, G: 20, B: 30, A: 255}},
		{"rgba(10, 20, 30, 0.5)", Color{R: 10, G: 20, B: 30, A: 128}},
		{"  RGB( 100% 0% 50% / 50% )  ", Color{R: 255, G: 0, B: 128, A: 128}},
	}
	for _, tt := range valid {
		got, err := ParseColor(tt.in)
		if err != nil {
			t.Fatalf("ParseColor(%q) err = %v", tt.in, err)
		}
		if got != tt.want {
			t.Fatalf("ParseColor(%q) = %+v, want %+v", tt.in, got, tt.want)
		}
	}

	invalid := []string{
		"rgbfoo(1, 2, 3)",
		"rgba2(1, 2, 3, 1)",
		"rgb(1, 2, 3)trailing",
		"rgba(1, 2, 3, 1) ", // wait: trimmed before check -> valid! omit trailing space
		"rgb(1, 2, 3) junk",
		"rgb(NaN, 0, 0)",
		"rgb(Inf, 0, 0)",
		"rgb(-Inf, 0, 0)",
		"rgba(1, 2, 3, NaN)",
		"rgba(1, 2, 3, Inf)",
	}
	for _, in := range invalid {
		if in == "rgba(1, 2, 3, 1) " {
			continue
		}
		if got, err := ParseColor(in); err == nil {
			t.Errorf("ParseColor(%q) = %+v, want error", in, got)
		}
	}
}

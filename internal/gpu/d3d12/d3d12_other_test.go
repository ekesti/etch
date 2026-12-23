//go:build !windows || (!amd64 && !arm64)

package d3d12

import (
	"testing"

	"ekesti.dev/etch/internal/gfx/gpu"
)

func TestNonWindowsStubCompliance(t *testing.T) {
	var r Renderer
	var iface gpu.Renderer = &r
	if iface.Caps() != (gpu.Caps{}) {
		t.Fatalf("expected empty Caps on non-Windows")
	}
	if err := iface.Resize(800, 600, 1); err != ErrUnsupported {
		t.Fatalf("Resize err = %v, want ErrUnsupported", err)
	}
	if err := iface.Present(); err != ErrUnsupported {
		t.Fatalf("Present err = %v, want ErrUnsupported", err)
	}
	if _, err := iface.Render(nil, nil, gpu.Resources{}); err != ErrUnsupported {
		t.Fatalf("Render err = %v, want ErrUnsupported", err)
	}
	if _, err := SharedDevice(); err != ErrUnsupported {
		t.Fatalf("SharedDevice err = %v, want ErrUnsupported", err)
	}
	if _, err := NewDevice(); err != ErrUnsupported {
		t.Fatalf("NewDevice err = %v, want ErrUnsupported", err)
	}
	if _, err := NewHostRenderer(nil); err != ErrUnsupported {
		t.Fatalf("NewHostRenderer err = %v, want ErrUnsupported", err)
	}
	if _, err := NewRenderer(nil, nil); err != ErrUnsupported {
		t.Fatalf("NewRenderer err = %v, want ErrUnsupported", err)
	}
	if _, err := NewOffscreenRenderer(64, 64, 1); err != ErrUnsupported {
		t.Fatalf("NewOffscreenRenderer err = %v, want ErrUnsupported", err)
	}
}

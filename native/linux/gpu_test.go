package linux

import (
	"errors"
	"runtime"
	"testing"

	"ekesti.dev/etch"
)

func TestLinuxGPUInteropDescriptors(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		if ctx, ok := VulkanHandles(); ok || ctx != (VulkanContext{}) {
			t.Fatalf("expected zero VulkanHandles off Linux, got (%+v, %v)", ctx, ok)
		}
		if SupportsDMABuf() {
			t.Fatal("expected SupportsDMABuf false off Linux")
		}
		if err := WithVulkanQueue(func() {}); !errors.Is(err, etch.ErrUnsupported) {
			t.Fatalf("WithVulkanQueue off Linux = %v, want etch.ErrUnsupported", err)
		}
	}
	if ctx, ok := WaylandHandles(nil); ok || ctx != (WaylandContext{}) {
		t.Fatalf("WaylandHandles(nil) = (%+v, %v), want zero/false", ctx, ok)
	}
}

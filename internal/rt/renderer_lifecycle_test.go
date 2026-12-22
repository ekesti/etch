package rt

import (
	"sync/atomic"
	"testing"

	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
)

type countingRenderer struct {
	*software.Renderer
	destroys atomic.Int32
}

func newCountingRenderer() *countingRenderer {
	return &countingRenderer{Renderer: software.NewRenderer(32, 32, 1)}
}

func (r *countingRenderer) Destroy() {
	r.destroys.Add(1)
	r.Renderer.Destroy()
}

type fakeGPUSurface struct {
	driver.Surface
	created []*countingRenderer
}

func (f *fakeGPUSurface) Size() (float64, float64, float64) { return 120, 80, 1 }
func (f *fakeGPUSurface) RequestFrame(driver.FrameUrgency)  {}
func (f *fakeGPUSurface) NewGPURenderer() gpu.Renderer {
	r := newCountingRenderer()
	f.created = append(f.created, r)
	return r
}

func TestAttachContentDestroysOwnedHostRendererOnDetach(t *testing.T) {
	t.Parallel()
	hostSurf := &fakeGPUSurface{}

	const cycles = 100
	for i := range cycles {
		s := NewSurface(nil, 120, 80, 1)
		conn := &content.Conn{Surface: hostSurf}
		s.AttachContent(conn)
		if s.Renderer() == nil {
			t.Fatalf("cycle %d: expected host renderer to be attached", i)
		}
		if conn.Detach == nil {
			t.Fatalf("cycle %d: expected conn.Detach to be wired", i)
		}
		conn.Detach()
		if s.Renderer() != nil {
			t.Fatalf("cycle %d: expected renderer to be cleared on Detach", i)
		}
		// Calling Destroy after Detach must be idempotent and not double-destroy.
		s.Destroy()
	}
	if len(hostSurf.created) != cycles {
		t.Fatalf("expected %d created renderers, got %d", cycles, len(hostSurf.created))
	}
	for i, r := range hostSurf.created {
		if got := r.destroys.Load(); got != 1 {
			t.Fatalf("cycle %d: expected Destroy called exactly once, got %d", i, got)
		}
	}
}

func TestSurfaceDestroyReleasesOwnedRendererWithoutTouchingCallerRenderer(t *testing.T) {
	t.Parallel()

	// 1. Owned renderer created by AttachContent is destroyed by Surface.Destroy().
	hostSurf := &fakeGPUSurface{}
	s1 := NewSurface(nil, 120, 80, 1)
	conn1 := &content.Conn{Surface: hostSurf}
	s1.AttachContent(conn1)
	s1.Destroy()
	conn1.Detach() // safe no-op after Destroy
	if got := hostSurf.created[0].destroys.Load(); got != 1 {
		t.Fatalf("owned renderer Destroy count = %d, want 1", got)
	}

	// 2. Caller-injected renderer via SetRenderer is NOT destroyed by Detach or Surface.Destroy,
	//    while replacing an owned renderer via SetRenderer destroys the prior owned one.
	callerR := newCountingRenderer()
	s2 := NewSurface(nil, 120, 80, 1)
	conn2 := &content.Conn{Surface: hostSurf}
	s2.AttachContent(conn2)
	ownedR := hostSurf.created[1]
	s2.SetRenderer(callerR)
	if got := ownedR.destroys.Load(); got != 1 {
		t.Fatalf("replaced owned renderer Destroy count = %d, want 1", got)
	}
	conn2.Detach()
	s2.Destroy()
	if got := callerR.destroys.Load(); got != 0 {
		t.Fatalf("caller-owned renderer was unexpectedly destroyed (%d times)", got)
	}
	callerR.Destroy()
}

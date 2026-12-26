package macos

import (
	"testing"

	"ekesti.dev/etch"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
)

func TestEmbeddedViewHandles(t *testing.T) {
	if ctx, ok := EmbeddedViewHandles(nil); ok || ctx != (EmbeddedViewContext{}) {
		t.Fatalf("EmbeddedViewHandles(nil) = (%+v, %v), want zero/false", ctx, ok)
	}

	ct := host.MakeContent(func(*content.Conn) {}).(etch.Content)
	w, fw := testWindow(t, etch.WindowOptions{Hidden: true, Content: ct})
	fs := fw.FakeSurface()

	const rawNSView uintptr = 0xCAFEBABE
	nv, err := w.EmbedView(rawNSView)
	if err != nil {
		t.Fatalf("EmbedView: %v", err)
	}

	evs := fs.EmbeddedViews()
	if len(evs) != 1 {
		t.Fatalf("EmbeddedViews len = %d, want 1", len(evs))
	}
	evs[0].SetHandles(driver.EmbeddedViewHandles{
		NSView:   rawNSView,
		NSWindow: 0xDEAD1234,
	})

	ctx, ok := EmbeddedViewHandles(nv)
	if !ok || ctx.NSView != rawNSView || ctx.NSWindow != 0xDEAD1234 {
		t.Fatalf("EmbeddedViewHandles(nv) = (%+v, %v), want NSView=%#x NSWindow=0xdead1234", ctx, ok, rawNSView)
	}

	// Zero NSView handles (e.g. non-macOS host) report false.
	evs[0].SetHandles(driver.EmbeddedViewHandles{Visual: 0x111})
	if ctx, ok := EmbeddedViewHandles(nv); ok || ctx != (EmbeddedViewContext{}) {
		t.Fatalf("non-macOS handles = (%+v, %v), want zero/false", ctx, ok)
	}

	// Destroyed view reports false.
	evs[0].SetHandles(driver.EmbeddedViewHandles{NSView: rawNSView})
	nv.Destroy()
	if ctx, ok := EmbeddedViewHandles(nv); ok || ctx != (EmbeddedViewContext{}) {
		t.Fatalf("destroyed EmbeddedViewHandles = (%+v, %v), want zero/false", ctx, ok)
	}
}

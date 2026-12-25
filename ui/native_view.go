package ui

import (
	"ekesti.dev/etch"
	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt/hit"
)

// NativeViewHandle is a host-managed native platform view mounted by ui.NativeView.
// Implemented by *etch.NativeView and *uitest.MockNativeView.
type NativeViewHandle interface {
	IsDestroyed() bool
	Focus()
	Blur()
	Close() error
}

var _ NativeViewHandle = (*etch.NativeView)(nil)

type nativeViewNodeState struct {
	handle   NativeViewHandle
	resolved input.EmbeddedView
}

// NativeView mounts an embedded OS native view inside the node's content box.
//
// A NativeView has no intrinsic size of its own: it defaults to
// AlignSelf(AlignStretch) and takes its layout size from constraints (.Fill(),
// .Grow(1), .Size(...)). While built and visible, it punches a transparent
// rounded hole through Etch's surface using its border+padding inner corner
// radii so the OS view shows underneath while its children (.Body(...)),
// higher-z siblings, popovers, menus, dialogs, and modals paint over it.
//
// Scrolling or animating a NativeView runs entirely in L1 with zero L2 rebuilds.
// When v is nil or destroyed, NativeView degrades gracefully to a plain
// non-focusable stretch box so fallback UI can render in its place.
func NativeView(c *Ctx, v NativeViewHandle) Node {
	h := Box(c).AlignSelf(AlignStretch)
	if !h.ok() {
		return h
	}
	root := h.c.v
	if v == nil || v.IsDestroyed() {
		if root.hdr(h.id).SparseMask&sparseNativeView != 0 {
			delSparse(root.nativeViews, h.id)
			root.hdr(h.id).SparseMask &^= sparseNativeView
			root.markNodeDirty(h.id, nodeDirtySubtreeEmit)
			root.markFocusNode(h.id)
		}
		return h
	}
	hdr := root.hdr(h.id)
	wasFocusable := hdr.HitFlags&uint16(hit.FlagFocusable) != 0
	hdr.HitFlags |= uint16(hit.FlagFocusable | hit.FlagOpaque)
	if !wasFocusable {
		root.markFocusNode(h.id)
	}
	if existing := root.nativeViews[h.id]; existing != nil {
		hdr.SparseMask |= sparseNativeView
		if existing.handle != v {
			existing.handle = v
			existing.resolved = nil
			root.markNodeDirty(h.id, nodeDirtySubtreeEmit)
		}
	} else {
		setNodeSparse(root, h.id, sparseNativeView, &root.nativeViews, &nativeViewNodeState{handle: v})
		root.markNodeDirty(h.id, nodeDirtySubtreeEmit)
	}
	return h
}

func (v *Root) nativeViewForNode(id NodeID) (NativeViewHandle, input.EmbeddedView) {
	if v == nil || id == 0 || !v.nodeAlive(id) || v.hdr(id).SparseMask&sparseNativeView == 0 {
		return nil, nil
	}
	nv := v.nativeViews[id]
	if nv == nil || nv.handle == nil || nv.handle.IsDestroyed() {
		return nil, nil
	}
	ev := nv.resolved
	if ev == nil && v.surf != nil {
		ev = v.surf.ResolveEmbeddedView(nv.handle)
		nv.resolved = ev
	}
	return nv.handle, ev
}

func (v *Root) findNativeViewNode(ev input.EmbeddedView) NodeID {
	if v == nil || ev == nil || len(v.nativeViews) == 0 {
		return 0
	}
	for id, nv := range v.nativeViews {
		if nv == nil || !v.nodeAlive(id) || v.hdr(id).SparseMask&sparseNativeView == 0 {
			continue
		}
		if nv.handle == nil || nv.handle.IsDestroyed() {
			continue
		}
		resolved := nv.resolved
		if resolved == nil && v.surf != nil {
			resolved = v.surf.ResolveEmbeddedView(nv.handle)
			nv.resolved = resolved
		}
		if resolved == ev {
			return id
		}
	}
	return 0
}

func clampInnerRadii(r [4]float32, w, h float32) [4]float32 {
	if w <= 0 || h <= 0 {
		return [4]float32{}
	}
	for i := range 4 {
		if r[i] < 0 {
			r[i] = 0
		}
	}
	scale := float32(1)
	if s := r[0] + r[1]; s > w && s > 0 {
		scale = min(scale, w/s)
	}
	if s := r[3] + r[2]; s > w && s > 0 {
		scale = min(scale, w/s)
	}
	if s := r[0] + r[3]; s > h && s > 0 {
		scale = min(scale, h/s)
	}
	if s := r[1] + r[2]; s > h && s > 0 {
		scale = min(scale, h/s)
	}
	if scale < 1 {
		for i := range 4 {
			r[i] *= scale
		}
	}
	return r
}

func (v *Root) nativeViewContentBoxAndRadii(id NodeID, rect geom.RectF, vis *visualFacet) (geom.RectF, [4]float32) {
	insets := v.nodeContentInsets(id, v.effectiveDir(id) == DirRTL)
	inT := max(insets.Top, 0)
	inR := max(insets.Right, 0)
	inB := max(insets.Bottom, 0)
	inL := max(insets.Left, 0)
	cw := max(rect.W-float64(inL+inR), 0)
	ch := max(rect.H-float64(inT+inB), 0)
	cb := geom.RectF{
		X: rect.X + float64(inL),
		Y: rect.Y + float64(inT),
		W: cw,
		H: ch,
	}
	var radii [4]float32
	if vis != nil && vis.Radii != ([4]float32{}) {
		radii = [4]float32{
			max(vis.Radii[0]-max(inL, inT), 0),
			max(vis.Radii[1]-max(inR, inT), 0),
			max(vis.Radii[2]-max(inR, inB), 0),
			max(vis.Radii[3]-max(inL, inB), 0),
		}
		radii = clampInnerRadii(radii, float32(cw), float32(ch))
	}
	return cb, radii
}

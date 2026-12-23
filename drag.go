package etch

import (
	"crypto/rand"
	"errors"
	"image"
	"image/draw"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/sys/transfer"
)

var errDragBusy = errors.New("etch: a native data drag is already active")

// dataSource is the core's one live native drag. Main thread only. Its
// random token can resolve a Go value only inside this process and only
// for this session; native data never contains a Go pointer.
type dataSource struct {
	w          *Window
	token      string
	data       transfer.Data
	local      any
	done       func(transfer.Result)
	finished   bool
	escaped    bool // canceled by the core: CancelDataDrag or destruction
	operations transfer.Operation
}

var activeDataDrag *dataSource

// StartDataDrag starts a native drag from this window's current pointer
// gesture. The window must show native UI. It returns after scheduling the
// drag; options.Done receives completion on the main thread. Use an
// element's DragData in package ui to start after the movement threshold.
// It is safe from any goroutine. An immediate validation error starts no
// session and does not call Done.
func (w *Window) StartDataDrag(data transfer.Data, options transfer.DragOptions) error {
	pix, width, height, err := dragImage(options.Preview)
	if err != nil {
		return err
	}
	err = ErrLoopStopped
	onMain(func() {
		err = w.startDataDragPrepared(data, nil, options, -1, -1, pix, width, height)
	})
	return err
}

// CancelDataDrag cancels a native data drag sourced by this window. It is
// safe from any goroutine and does nothing when the window has no drag.
func (w *Window) CancelDataDrag() { onMain(func() { w.cancelDataDrag() }) }

func (w *Window) startDataDrag(data transfer.Data, local any, options transfer.DragOptions, x, y float64) error {
	pix, width, height, err := dragImage(options.Preview)
	if err != nil {
		return err
	}
	return w.startDataDragPrepared(data, local, options, x, y, pix, width, height)
}

func (w *Window) startDataDragPrepared(data transfer.Data, local any, options transfer.DragOptions, x, y float64, pix []byte, width, height int) error {
	if w.native == nil {
		return errDestroyed
	}
	conn := w.conn.Load()
	if conn == nil {
		return errors.New("etch: a data drag requires native UI")
	}
	if activeDataDrag != nil {
		return errDragBusy
	}
	req := driver.DragRequest{
		Data: data, Operations: options.Operations,
		X: x, Y: y, Preview: pix, Width: width, Height: height,
		HotX: options.Hotspot.X, HotY: options.Hotspot.Y,
	}
	if err := driver.ValidateDragRequest(&req); err != nil {
		return err
	}
	src := &dataSource{w: w, token: rand.Text(), data: data.Snapshot(), local: local, done: options.Done, operations: req.Operations}
	activeDataDrag = src
	req.Data = src.data
	req.Session = src.token
	req.Done = src.finish
	// OLE tracks in a nested event loop. Enter it after the input callback
	// returns, so UI input and frames are never suspended halfway through.
	if !PostOnMain(func() {
		if src.finished {
			return
		}
		if w.native == nil {
			src.finish(transfer.Result{Canceled: true, Escaped: true, Point: cursorPoint()})
			return
		}
		c := w.conn.Load()
		if c == nil || c.Surface == nil {
			src.finish(transfer.Result{Canceled: true, Escaped: true, Point: cursorPoint()})
			return
		}
		c.Surface.StartDataDrag(req)
	}) {
		src.finish(transfer.Result{Canceled: true, Escaped: true, Err: ErrLoopStopped})
	}
	return nil
}

func dragImage(img image.Image) ([]byte, int, int, error) {
	if img == nil {
		return nil, 0, 0, nil
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || w > driver.MaxDragPreviewDim || h > driver.MaxDragPreviewDim {
		return nil, 0, 0, errors.New("etch: drag preview size must be 1..4096 pixels")
	}
	rgba := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(rgba, rgba.Bounds(), img, b.Min, draw.Src)
	for i := 0; i < len(rgba.Pix); i += 4 {
		rgba.Pix[i], rgba.Pix[i+2] = rgba.Pix[i+2], rgba.Pix[i]
	}
	return rgba.Pix, w, h, nil
}

func (s *dataSource) finish(result transfer.Result) {
	if s.finished {
		return
	}
	s.finished = true
	if op := result.Operation; op != transfer.None && ((op != transfer.Copy && op != transfer.Move) || op&s.operations == 0) {
		result = transfer.Result{Point: result.Point, Err: errors.New("etch: destination returned a disallowed drag operation")}
	}
	if result.Err != nil || result.Canceled {
		result.Operation = transfer.None
	}
	if result.Operation == transfer.None && result.Err == nil {
		result.Canceled = true
	}
	result.Escaped = result.Canceled && (result.Escaped || s.escaped)
	if activeDataDrag == s {
		activeDataDrag = nil
	}
	s.data, s.local = transfer.Data{}, nil
	if done := s.done; done != nil {
		s.done = nil
		done(result)
	}
}

func (w *Window) cancelDataDrag() {
	if s := activeDataDrag; s != nil && s.w == w {
		// Invalidate the registry before callbacks or a native cancel can
		// reenter. The backend may report completion later; finish is once.
		activeDataDrag = nil
		s.escaped = true
		if c := w.conn.Load(); c != nil {
			c.Surface.CancelDataDrag()
		}
		s.finish(transfer.Result{Canceled: true, Escaped: true, Point: cursorPoint()})
	}
}

// cursorPoint is where a drag the core ends itself ended.
func cursorPoint() image.Point {
	p := backend().Screen().CursorPoint()
	return image.Point{X: p.X, Y: p.Y}
}

func resolveDataDrag(d *driver.DataDragEvent) {
	if d == nil {
		return
	}
	d.Local = nil
	if d.Resolved && d.Session != "" {
		d.Data, d.Resolved = transfer.Data{}, false
	}
	if s := activeDataDrag; s != nil && d.Session != "" && s.token == d.Session {
		d.Local, d.Data = s.local, s.data
		d.Resolved = true
		d.Offer.Formats = s.data.Formats()
	}
}

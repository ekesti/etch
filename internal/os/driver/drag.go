package driver

import (
	"errors"
	"math"
	"slices"

	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/sys/transfer"
)

const (
	DragSessionFormat transfer.Format = input.DragSessionFormat
	MaxDragPreviewDim                 = 4096
)

type (
	DragRequest   = input.DragRequest
	DataDragEvent = input.DataDragEvent
)

// ValidateDragRequest validates that r carries non-empty non-reserved drag data,
// at least one allowed operation, finite coordinates, and (when present) a
// well-formed premultiplied BGRA preview within MaxDragPreviewDim bounds.
// On success it normalizes r.Operations to r.Operations.Allowed().
func ValidateDragRequest(r *DragRequest) error {
	if r == nil {
		return errors.New("etch: nil drag request")
	}
	items := r.Data.Items()
	if len(items) == 0 {
		return errors.New("etch: a data drag needs non-reserved representations")
	}
	for _, it := range items {
		if len(it.Formats()) == 0 {
			return errors.New("etch: a data drag needs non-reserved representations")
		}
	}
	formats := r.Data.Formats()
	if len(formats) == 0 || slices.Contains(formats, DragSessionFormat) {
		return errors.New("etch: a data drag needs non-reserved representations")
	}
	ops := r.Operations.Allowed()
	if ops == transfer.None {
		return errors.New("etch: no supported drag operation")
	}
	if math.IsNaN(r.X) || math.IsInf(r.X, 0) || math.IsNaN(r.Y) || math.IsInf(r.Y, 0) {
		return errors.New("etch: drag coordinates must be finite")
	}
	if len(r.Preview) > 0 || r.Width != 0 || r.Height != 0 {
		if r.Width <= 0 || r.Height <= 0 || r.Width > MaxDragPreviewDim || r.Height > MaxDragPreviewDim {
			return errors.New("etch: drag preview size must be 1..4096 pixels")
		}
		if len(r.Preview) != r.Width*r.Height*4 {
			return errors.New("etch: drag preview buffer size mismatch")
		}
	}
	r.Operations = ops
	return nil
}

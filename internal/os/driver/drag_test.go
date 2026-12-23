package driver

import (
	"math"
	"testing"

	"ekesti.dev/etch/sys/transfer"
)

func TestValidateDragRequest(t *testing.T) {
	validData := transfer.TextData("hello")

	// Valid request without preview normalizes Operations.
	req := DragRequest{
		Data:       validData,
		Operations: transfer.Copy | transfer.Operation(1<<7),
		X:          12,
		Y:          34,
	}
	if err := ValidateDragRequest(&req); err != nil {
		t.Fatalf("valid request failed: %v", err)
	}
	if req.Operations != transfer.Copy {
		t.Fatalf("normalized Operations = %v, want Copy", req.Operations)
	}

	// Valid request with exact 2x2 BGRA preview.
	reqWithPreview := DragRequest{
		Data:       validData,
		Operations: transfer.Copy,
		Preview:    make([]byte, 2*2*4),
		Width:      2,
		Height:     2,
	}
	if err := ValidateDragRequest(&reqWithPreview); err != nil {
		t.Fatalf("valid preview request failed: %v", err)
	}

	// Zero Operations defaults to transfer.Copy via Operation.Allowed().
	reqDefault := DragRequest{
		Data: validData,
	}
	if err := ValidateDragRequest(&reqDefault); err != nil {
		t.Fatalf("default Operations request failed: %v", err)
	}
	if reqDefault.Operations != transfer.Copy {
		t.Fatalf("default normalized Operations = %v, want Copy", reqDefault.Operations)
	}

	reserved := transfer.New(transfer.NewItem(transfer.Bytes(DragSessionFormat, []byte("x"))))
	for _, tc := range []struct {
		name string
		req  *DragRequest
	}{
		{"nil request", nil},
		{"empty data", &DragRequest{Operations: transfer.Copy}},
		{"empty item", &DragRequest{Data: transfer.New(transfer.NewItem()), Operations: transfer.Copy}},
		{"reserved session format", &DragRequest{Data: reserved, Operations: transfer.Copy}},
		{"no supported operation", &DragRequest{Data: validData, Operations: transfer.Operation(1 << 7)}},
		{"NaN X", &DragRequest{Data: validData, Operations: transfer.Copy, X: math.NaN()}},
		{"Inf Y", &DragRequest{Data: validData, Operations: transfer.Copy, Y: math.Inf(1)}},
		{"negative preview dim", &DragRequest{Data: validData, Operations: transfer.Copy, Preview: make([]byte, 4), Width: -1, Height: 1}},
		{"zero preview dim with bytes", &DragRequest{Data: validData, Operations: transfer.Copy, Preview: make([]byte, 4), Width: 0, Height: 1}},
		{"oversized preview dim", &DragRequest{Data: validData, Operations: transfer.Copy, Preview: make([]byte, 4), Width: MaxDragPreviewDim + 1, Height: 1}},
		{"undersized preview buffer", &DragRequest{Data: validData, Operations: transfer.Copy, Preview: make([]byte, 15), Width: 2, Height: 2}},
		{"non-matching preview buffer", &DragRequest{Data: validData, Operations: transfer.Copy, Preview: make([]byte, 17), Width: 2, Height: 2}},
		{"non-zero dims with nil preview", &DragRequest{Data: validData, Operations: transfer.Copy, Width: 2, Height: 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateDragRequest(tc.req); err == nil {
				t.Fatalf("ValidateDragRequest(%s) succeeded, want error", tc.name)
			}
		})
	}
}

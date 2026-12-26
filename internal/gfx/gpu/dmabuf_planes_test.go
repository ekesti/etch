package gpu

import (
	"math"
	"testing"
)

func TestDMABufPlanesValidationAndSelection(t *testing.T) {
	t.Parallel()

	t.Run("legacySinglePlaneBackwardsCompat", func(t *testing.T) {
		desc := ExternalTextureDesc{
			Kind:   ExternalHandleDMABuf,
			Width:  64,
			Height: 32,
			Format: TexFormatBGRA8Premul,
			FD:     7,
		}
		pl, err := DMABufPlanes(&desc)
		if err != nil {
			t.Fatalf("legacy single-plane DMA-BUF rejected: %v", err)
		}
		if pl.Count != 1 {
			t.Fatalf("Count = %d, want 1", pl.Count)
		}
		got := pl.Planes[0]
		if got.FD != 7 || got.Width != 64 || got.Height != 32 || got.Offset != 0 || got.Stride != 0 || got.BPP != 4 {
			t.Fatalf("plane 0 = %+v", got)
		}
	})

	t.Run("singlePlaneExplicitLinearModifierRequiresStride", func(t *testing.T) {
		desc := ExternalTextureDesc{
			Kind:           ExternalHandleDMABuf,
			Width:          64,
			Height:         32,
			Format:         TexFormatRGBA8Premul,
			FD:             3,
			DRMModifier:    0,
			HasDRMModifier: true,
		}
		if _, err := DMABufPlanes(&desc); err == nil {
			t.Fatal("expected error when explicit DRM_FORMAT_MOD_LINEAR has Strides[0]==0")
		}
		desc.Strides[0] = 64*4 - 1
		if _, err := DMABufPlanes(&desc); err == nil {
			t.Fatal("expected error when Strides[0] < W*4")
		}
		desc.Strides[0] = 64 * 4
		pl, err := DMABufPlanes(&desc)
		if err != nil {
			t.Fatalf("valid explicit linear RGBA8 rejected: %v", err)
		}
		if pl.Planes[0].Stride != 256 {
			t.Fatalf("stride = %d, want 256", pl.Planes[0].Stride)
		}
	})

	t.Run("nv12SingleFDAndOddDimensions", func(t *testing.T) {
		desc := ExternalTextureDesc{
			Kind:           ExternalHandleDMABuf,
			Width:          191,
			Height:         107,
			Format:         TexFormatNV12,
			FD:             11,
			PlaneCount:     2,
			Strides:        [4]uint32{256, 256},
			Offsets:        [4]uint32{0, 256 * 107},
			DRMModifier:    0,
			HasDRMModifier: true,
		}
		pl, err := DMABufPlanes(&desc)
		if err != nil {
			t.Fatalf("valid NV12 single-FD rejected: %v", err)
		}
		if pl.Count != 2 {
			t.Fatalf("Count = %d, want 2", pl.Count)
		}
		if pl.Planes[0] != (DMABufPlane{FD: 11, Width: 191, Height: 107, Offset: 0, Stride: 256, BPP: 1}) {
			t.Fatalf("plane 0 = %+v", pl.Planes[0])
		}
		if pl.Planes[1] != (DMABufPlane{FD: 11, Width: 96, Height: 54, Offset: 256 * 107, Stride: 256, BPP: 2}) {
			t.Fatalf("plane 1 = %+v", pl.Planes[1])
		}
		// UV min stride for width 191 is ((191+1)/2)*2 = 192.
		bad := desc
		bad.Strides[1] = 191
		if _, err := DMABufPlanes(&bad); err == nil {
			t.Fatal("expected error for NV12 UV stride 191 < 192")
		}
	})

	t.Run("nv12PerPlaneFDsIgnoresBaseFD", func(t *testing.T) {
		desc := ExternalTextureDesc{
			Kind:        ExternalHandleDMABuf,
			Width:       16,
			Height:      8,
			Format:      TexFormatNV12,
			FD:          -1,
			PlaneFDs:    [4]int32{21, 22, -1, -1},
			HasPlaneFDs: true,
			Strides:     [4]uint32{16, 16},
			Offsets:     [4]uint32{0, 64},
		}
		pl, err := DMABufPlanes(&desc)
		if err != nil {
			t.Fatalf("valid NV12 per-plane FDs rejected: %v", err)
		}
		if pl.Planes[0].FD != 21 || pl.Planes[1].FD != 22 || pl.Planes[1].Offset != 64 {
			t.Fatalf("unexpected planes: %+v", pl)
		}
		// Negative plane FD must fail even if base FD >= 0.
		bad := desc
		bad.FD = 21
		bad.PlaneFDs[1] = -1
		if _, err := DMABufPlanes(&bad); err == nil {
			t.Fatal("expected error for negative PlaneFDs[1] when HasPlaneFDs=true")
		}
	})

	t.Run("i420PerPlaneFDsAndSingleFD", func(t *testing.T) {
		desc := ExternalTextureDesc{
			Kind:        ExternalHandleDMABuf,
			Width:       63,
			Height:      47,
			Format:      TexFormatI420,
			PlaneFDs:    [4]int32{31, 32, 33, -1},
			HasPlaneFDs: true,
			PlaneCount:  3,
			Strides:     [4]uint32{64, 32, 32},
			Offsets:     [4]uint32{0, 0, 0},
		}
		pl, err := DMABufPlanes(&desc)
		if err != nil {
			t.Fatalf("valid I420 rejected: %v", err)
		}
		if pl.Count != 3 {
			t.Fatalf("Count = %d, want 3", pl.Count)
		}
		if pl.Planes[0] != (DMABufPlane{FD: 31, Width: 63, Height: 47, Offset: 0, Stride: 64, BPP: 1}) {
			t.Fatalf("Y plane = %+v", pl.Planes[0])
		}
		if pl.Planes[1] != (DMABufPlane{FD: 32, Width: 32, Height: 24, Offset: 0, Stride: 32, BPP: 1}) {
			t.Fatalf("U plane = %+v", pl.Planes[1])
		}
		if pl.Planes[2] != (DMABufPlane{FD: 33, Width: 32, Height: 24, Offset: 0, Stride: 32, BPP: 1}) {
			t.Fatalf("V plane = %+v", pl.Planes[2])
		}
		// Missing V stride must fail.
		bad := desc
		bad.Strides[2] = 0
		if _, err := DMABufPlanes(&bad); err == nil {
			t.Fatal("expected error for missing I420 V stride")
		}
	})

	t.Run("invalidCases", func(t *testing.T) {
		cases := []struct {
			name string
			desc ExternalTextureDesc
		}{
			{"zeroWidth", ExternalTextureDesc{Width: 0, Height: 16, Format: TexFormatRGBA8Premul, FD: 1}},
			{"negativeFD", ExternalTextureDesc{Width: 16, Height: 16, Format: TexFormatRGBA8Premul, FD: -1}},
			{"unknownFormat", ExternalTextureDesc{Width: 16, Height: 16, Format: TextureFormat(99), FD: 1}},
			{"wrongPlaneCountNV12", ExternalTextureDesc{Width: 16, Height: 16, Format: TexFormatNV12, FD: 1, PlaneCount: 1, Strides: [4]uint32{16, 16}}},
			{"wrongPlaneCountI420", ExternalTextureDesc{Width: 16, Height: 16, Format: TexFormatI420, FD: 1, PlaneCount: 2, Strides: [4]uint32{16, 8, 8}}},
			{"negativePlaneCount", ExternalTextureDesc{Width: 16, Height: 16, Format: TexFormatRGBA8Premul, FD: 1, PlaneCount: -1}},
			{"nv12MissingStrides", ExternalTextureDesc{Width: 16, Height: 16, Format: TexFormatNV12, FD: 1}},
			{"widthOverflowRGBA", ExternalTextureDesc{Width: math.MaxInt32, Height: 2, Format: TexFormatRGBA8Premul, FD: 1}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := DMABufPlanes(&tc.desc); err == nil {
					t.Fatalf("expected error for %s, got nil", tc.name)
				}
			})
		}
	})
}

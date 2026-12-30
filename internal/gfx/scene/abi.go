package scene

import "structs"

// ItemKind selects the primitive shader branch inside UnifiedItem.
type ItemKind uint32

const (
	KindRect     ItemKind = 0
	KindGradient ItemKind = 1
	KindShadow   ItemKind = 2
	KindGlyph    ItemKind = 3
	KindBezier   ItemKind = 4
	KindGlyphRun ItemKind = 5
	KindCurve    ItemKind = 6
	KindImage    ItemKind = 7
	KindCustom   ItemKind = 8
	KindBackdrop ItemKind = 9
)

// ItemFlags are packed into the high 16 bits of Item.XFFlags and CullBounds.XFFlags.
type ItemFlags uint16

const (
	FlagOpaqueRect    ItemFlags = 1 << 0
	FlagParamColor    ItemFlags = 1 << 1
	FlagColorEmoji    ItemFlags = 1 << 2
	FlagSquircle      ItemFlags = 1 << 3
	FlagBevel         ItemFlags = 1 << 4
	FlagRadii4Packed  ItemFlags = 1 << 5
	FlagInsetShadow   ItemFlags = 1 << 6
	FlagBorderDashed  ItemFlags = 1 << 7
	FlagGradRadial    ItemFlags = 1 << 8
	FlagGradConic     ItemFlags = 1 << 9
	FlagGradOklab     ItemFlags = 1 << 10
	FlagGradMultiStop ItemFlags = 1 << 11
	FlagCurveEvenOdd  ItemFlags = 1 << 12
	FlagSubpixel      ItemFlags = 1 << 13
	FlagFilterNearest ItemFlags = 1 << 14
	FlagExternalTex   ItemFlags = 1 << 15
)

// ClipNone marks an item or clip node with no parent clip.
const ClipNone int32 = -1

// DrawBucket PSOBucket identifiers (Metal & RDNA 3 Wave64 use BucketUnified only).
const (
	BucketUnified    uint32 = 0
	BucketCurve      uint32 = 1
	BucketSimpleRect uint32 = 2
)

// Shared cross-backend numerical constants.
const (
	MaxGlyphsPerRun   = 16
	SlugEarlyBreakPad = float32(1.5)
	SlugBandBBoxEps   = float32(1e-3)
)

// PackItemKind packs kind (bits 0..7), paramID (bits 8..23), and aux (bits 24..31).
func PackItemKind(kind ItemKind, paramID ParamID, aux uint8) uint32 {
	return uint32(kind&0xff) | (uint32(paramID) << 8) | (uint32(aux) << 24)
}

// UnpackItemKind extracts kind, paramID, and aux from Item.Kind.
func UnpackItemKind(packed uint32) (ItemKind, ParamID, uint8) {
	return ItemKind(packed & 0xff), ParamID((packed >> 8) & 0xffff), uint8(packed >> 24)
}

// PackXFFlags packs transform index (low 16) and ItemFlags (high 16).
func PackXFFlags(xfIdx uint16, flags ItemFlags) uint32 {
	return uint32(xfIdx) | (uint32(flags) << 16)
}

// UnpackXFFlags extracts xfIdx and ItemFlags from XFFlags.
func UnpackXFFlags(packed uint32) (uint16, ItemFlags) {
	return uint16(packed & 0xffff), ItemFlags(packed >> 16)
}

// PackBorderAlpha encodes explicit border alpha into Item.Kind's 8-bit aux field without collapsing 0.0 into inherit:
// 0 = inherit fill alpha (or opaque fallback), 1 = explicit 0.0, 2..255 = linear alpha in (0, 1].
func PackBorderAlpha(a float32) uint8 {
	if a <= 0 {
		return 1
	}
	if a >= 1 {
		return 255
	}
	v := int(a*254.0 + 0.5)
	if v < 0 {
		v = 0
	} else if v > 254 {
		v = 254
	}
	return uint8(1 + v)
}

// UnpackBorderAlpha decodes Item.Kind aux into border alpha, inheriting fillA when aux == 0.
func UnpackBorderAlpha(aux uint8, fillA, fallbackMax float32) float32 {
	if aux == 0 {
		if fillA > 0 {
			return fillA
		}
		if fallbackMax < 0 {
			return 0
		}
		if fallbackMax > 1 {
			return 1
		}
		return fallbackMax
	}
	if aux == 1 {
		return 0
	}
	return float32(aux-1) / 254.0
}

// PassADepth returns the 0.25-step forward-biased Early-Z depth for Pass A (color+depth inset quad).
// Prevents 1-ULP float32 w-interpolation leakage across tilted 3D planes while rejecting Pass B on inset interiors.
func PassADepth(seq, total uint32) float32 {
	return 1.0 - (float32(seq)+1.25)/float32(total+2)
}

// PassBDepth returns the painter's-order depth for Pass B (main draw).
func PassBDepth(seq, total uint32) float32 {
	return 1.0 - (float32(seq)+1.0)/float32(total+2)
}

// Item is the pointer-free 64-byte L0 GPU primitive record.
type Item struct {
	_       structs.HostLayout
	Geom    [4]float32
	Color0  [4]float32
	Param   [4]float32
	Kind    uint32
	ClipIdx int32
	Extra0  float32
	XFFlags uint32
}

// CullBounds is the pointer-free 32-byte L0 culling bounding box record.
type CullBounds struct {
	_          structs.HostLayout
	LX0        float32
	LY0        float32
	LX1        float32
	LY1        float32
	XFFlags    uint32
	GlyphCount uint32
	SpanID     uint32
	PSOBucket  uint32
}

// ClipFlags configure analytical ClipNode evaluation.
type ClipFlags uint32

const (
	ClipFlagSquircle ClipFlags = 1 << 0
	ClipFlagBevel    ClipFlags = 1 << 1
	ClipFlagUniform  ClipFlags = 1 << 2
	ClipFlagAxisRect ClipFlags = 1 << 3
)

// ClipNode is the pointer-free 48-byte analytical clip descriptor.
type ClipNode struct {
	_         structs.HostLayout
	Rect      [4]float32
	Radii     [4]float32
	ParentIdx int32
	XFIdx     uint32
	Flags     uint32
	Pad0      uint32
}

// GlyphInst is the pointer-free 8-byte per-glyph instance inside a GlyphRun_8B chunk.
type GlyphInst struct {
	_         structs.HostLayout
	DXQ4      int16
	DYQ4      int16
	MetricIdx uint16
	Flags     uint16
}

// GlyphMetric is the pointer-free 32-byte glyph atlas UV & pixel box descriptor.
type GlyphMetric struct {
	_         structs.HostLayout
	U0, V0    float32
	DU, DV    float32
	W, H      float32
	Page      uint32
	AtlasKind uint32
}

// PatchFlags specify which fields of a PatchRec are scattered in gpu_scatter_patch.
type PatchFlags uint32

const (
	PatchItem   PatchFlags = 1 << 0
	PatchBounds PatchFlags = 1 << 1
	PatchClear  PatchFlags = 1 << 2
)

// PatchRec is the pointer-free 96-byte StagingRing scatter record.
type PatchRec struct {
	_          structs.HostLayout
	Item       Item
	Bounds     [4]float32
	Slot       uint32
	SpanID     uint32
	GlyphCount uint32
	Flags      uint32
}

// Handle is an 8-byte pointer-free generational slot reference for ABA safety.
type Handle struct {
	_    structs.HostLayout
	Slot uint32
	Gen  uint32
}

// DrawBucket describes a contiguous indirect draw slice for a PSO bucket.
type DrawBucket struct {
	_         structs.HostLayout
	PSOBucket uint32
	FirstIdx  uint32
	Count     uint32
}

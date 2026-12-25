package rt

import (
	"math"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt/hit"
	"ekesti.dev/etch/motion"
	"ekesti.dev/etch/sys/transfer"
)

const ScaleHysteresisRatio = float32(1.25)

// ChannelID packs a 20-bit slot index and 12-bit generation into a uint32 handle.
type ChannelID uint32

// MakeChannelID constructs a ChannelID from a 1-based slot (1..1048575) and generation.
func MakeChannelID(slot, gen uint32) ChannelID {
	if slot == 0 {
		return 0
	}
	return ChannelID((slot & 0xFFFFF) | ((gen & 0xFFF) << 20))
}

func (id ChannelID) Valid() bool  { return id != 0 && (uint32(id)&0xFFFFF) != 0 }
func (id ChannelID) Slot() uint32 { return uint32(id) & 0xFFFFF }
func (id ChannelID) Gen() uint32  { return (uint32(id) >> 20) & 0xFFF }

// ItemHandle addresses a stable slot + generation across snapshot updates.
type ItemHandle struct{ Slot, Gen uint32 }

// ChannelKind selects how ChannelBank evaluates a channel slot.
type ChannelKind uint8

const (
	ChanConst ChannelKind = iota
	ChanSpring
	ChanTween
	ChanTransition
	ChanScroll
	ChanExpr
)

// TargetKind selects which L0 GPU pool entry a ChannelBind mutates.
type TargetKind uint8

const (
	TargetNone TargetKind = iota
	TargetParamColor
	TargetTransform2D
	TargetTransform3D
	TargetLayerOpacity
	TargetHoverChannel
	TargetBorderColor
	TargetRectSize
	TargetItemRadius
	TargetClipRadius
	TargetClipSize
	TargetBorderWidth
	TargetShaderUniform
	TargetCompositorOpacity
)

// ExprOp selects a topological expression operator on ChanExpr slots.
type ExprOp uint8

const (
	ExprLerp ExprOp = iota
	ExprClamp
	ExprSmoothstep
	ExprAdd
	ExprMul
	ExprDiv
)

// EventMask declares interaction triggers for L1 Transient Interactive Leasing & ChannelBinds.
type EventMask uint8

const (
	EventDirect       EventMask = 0
	EventHover        EventMask = 1 << 0
	EventPress        EventMask = 1 << 1
	EventFocusVisible EventMask = 1 << 2
)

// InteractiveState carries the live pointer & keyboard focus state fed into ChannelBank
// for zero-idle-cost Hover + Press + FocusVisible transient leasing.
type InteractiveState struct {
	HoveredChain []uint64
	HoveredGen   uint32
	PressedNode  uint64
	PressedGen   uint32
	FocusedNode  uint64
	FocusedGen   uint32
	FocusVisible bool
}

// AnimFlags selects which committed properties participate in L1 implicit animation.
// Nodes with AnimFlags == 0 incur zero diffing or snapshot overhead on Commit.
type AnimFlags uint16

const (
	AnimFlagPos     AnimFlags = 1 << iota // FLIP position (RelRect.X, RelRect.Y) -> TransformSlot
	AnimFlagSize                          // FLIP size (RelRect.W, RelRect.H) -> BgItemSlot / BorderItemSlot / ClipSlot
	AnimFlagBg                            // Background fill RGBA -> BgItemSlot (+ optional BgParamSlot)
	AnimFlagFg                            // Foreground/glyph RGBA -> [FgItemStart, FgItemStart+FgItemCount)
	AnimFlagBorder                        // Border RGBA -> BorderItemSlot
	AnimFlagOpacity                       // Layer opacity -> LayerOpSlot
	AnimFlagRadius                        // Uniform corner radius -> BgItemSlot / BorderItemSlot / ClipSlot
	AnimFlagTX                            // Local transform TranslateX -> TransformSlot
	AnimFlagTY                            // Local transform TranslateY -> TransformSlot
	AnimFlagSX                            // Local transform ScaleX -> TransformSlot
	AnimFlagSY                            // Local transform ScaleY -> TransformSlot
	AnimFlagRot                           // Local transform Rotate (radians) -> TransformSlot
	AnimFlagInstant                       // Suppress animation spawn and snap snapshot to current values
)

// AnimFlagsVisual enables implicit animation for visual and transform properties.
const AnimFlagsVisual = AnimFlagBg | AnimFlagFg | AnimFlagBorder | AnimFlagOpacity | AnimFlagRadius |
	AnimFlagTX | AnimFlagTY | AnimFlagSX | AnimFlagSY | AnimFlagRot

// AnimFlagsAll enables implicit animation for all layout (FLIP) and visual properties.
const AnimFlagsAll = AnimFlagPos | AnimFlagSize | AnimFlagsVisual

// AnimTransitionSpec is a pointer-free subset of motion.TransitionSpec for L1 AnimNodes.
type AnimTransitionSpec struct {
	Duration, Delay       time.Duration
	Bezier                [4]float32
	Instant               bool
	NoProportionalReverse bool
}

// MotionSpec converts AnimTransitionSpec into a motion.TransitionSpec.
func (t AnimTransitionSpec) MotionSpec() motion.TransitionSpec {
	return motion.TransitionSpec{
		Duration:              t.Duration,
		Delay:                 t.Delay,
		Bezier:                t.Bezier,
		Instant:               t.Instant,
		NoProportionalReverse: t.NoProportionalReverse,
	}
}

// AnimTransitionFromMotion converts a motion.TransitionSpec into a pointer-free AnimTransitionSpec.
func AnimTransitionFromMotion(spec motion.TransitionSpec) AnimTransitionSpec {
	return AnimTransitionSpec{
		Duration:              spec.Duration,
		Delay:                 spec.Delay,
		Bezier:                spec.Bezier,
		Instant:               spec.Instant,
		NoProportionalReverse: spec.NoProportionalReverse,
	}
}

// AnimNode declares a node's committed properties and target GPU pool slots for
// L1 implicit property animation (visual properties + 2D FLIP position/size).
// Pointer-free so SceneMeta.AnimNodes incurs zero GC scan overhead.
type AnimNode struct {
	Key       uint64    // Stable animation identity (NodeKey or explicit Anim.Key)
	ParentKey uint64    // Enclosing FLIP parent key (suppresses Pos/Size FLIP when reparented)
	Flags     AnimFlags // Bitmask of properties participating in implicit animation

	UseTransition bool
	Spring        motion.SpringSpec
	Transition    AnimTransitionSpec

	// Committed visual & layout snapshot values for this frame.
	Rect    geom.RectF // Layout-space rect (damage + FLIP fallback when RelRect empty)
	RelRect geom.RectF // Parent-relative rect for FLIP position & size diffing
	Bg      [4]float32 // Committed premultiplied background RGBA
	Fg      [4]float32 // Committed premultiplied foreground/glyph RGBA
	Border  [4]float32 // Committed premultiplied border RGBA
	Opacity float32    // Committed layer opacity [0..1]
	Radius  float32    // Committed uniform corner radius
	TX, TY  float32    // Committed local translation (DIP)
	SX, SY  float32    // Committed local scale (defaults to 1, 1 when AnimFlagSX/SY clear and 0)
	Rot     float32    // Committed local rotation (radians)

	// Target L0 GPU pool slots (rebased automatically across retained segments).
	TransformSlot uint16 // Work.Transforms slot for Pos FLIP & TX/TY/SX/SY/Rot (0 = none)
	ParentXF      uint16 // Parent transform slot for TransformSlot / damage projection
	HasOrigin     bool
	OriginX       float32
	OriginY       float32

	HasBgItem   bool
	BgItemSlot  uint32  // Work.Items slot for Bg, Size FLIP, Radius
	BgParamSlot uint32  // Optional Work.Params slot for Bg (0 = none)
	BgBaseW     float32 // Committed Bg item Geom[2] (for Size FLIP; defaults to RelRect.W)
	BgBaseH     float32 // Committed Bg item Geom[3] (for Size FLIP; defaults to RelRect.H)

	FgItemStart  uint32 // First Work.Items slot for Fg glyph run chunks
	FgItemCount  uint32 // Number of contiguous Fg item slots
	FgParamStart uint32 // First Work.Params slot for dynamic Fg ParamEntry buckets (0 = none)
	FgParamCount uint32 // Number of contiguous Fg ParamEntry slots (Scalars[0] holds opacity weight)

	HasBorderItem  bool
	BorderItemSlot uint32 // Work.Items slot for Border color, Size FLIP, Radius (may equal BgItemSlot)
	BorderBaseW    float32
	BorderBaseH    float32

	HasLayerOp  bool
	LayerOpSlot uint32 // Work.LayerOps slot for Opacity
	CompLayerID uint32 // Work.CompositorLayers matching ID for Opacity (0 = none)

	HasClip         bool
	ClipSlot        int32   // Work.Clips slot for Size FLIP and Clip Radius
	ClipBaseW       float32 // Committed clip width
	ClipBaseH       float32 // Committed clip height
	ClipRadiusInset float32 // Border inset subtracted from Radius for ClipSlot
}

// AnimSpec configures an imperative or declarative L1 channel animation (zero interface boxing).
type AnimSpec struct {
	Kind       ChannelKind
	Spring     motion.SpringSpec
	Tween      motion.TweenSpec
	Transition motion.TransitionSpec
}

// ChannelBind is a pointer-free L2->L1 edge connecting an L1 Channel or EventMask
// to an L0 GPU pool target or transient hover/press lease. Never read by GPU shaders.
type ChannelBind struct {
	TargetKind                                                           TargetKind
	EventMask                                                            EventMask
	UniformSlot                                                          uint8
	MixOklab                                                             bool
	HasScale, HasOrigin, HasRot, HasSticky, IndependentScale, HasBaseSRT bool
	Channel, ChannelY, ChannelScale, ChannelScaleY, ChannelRot           ChannelID
	ItemSlot, TargetSlot                                                 uint32
	ParentXF                                                             uint16
	NodeID                                                               uint64
	NodeGen                                                              uint32
	ExprOp                                                               ExprOp

	FromColor, ToColor                                 [4]float32
	FromScalar, ToScalar                               [4]float32
	BaseTransform                                      scene.Transform2D
	BaseScaleX, BaseScaleY, BaseRot                    float32
	AxisX, AxisY, OriginX, OriginY                     float32
	ScaleBase, ScaleSpan                               float32
	SpringStiffness, SpringDamping, SpringMass         float32
	SpringSettleEps, SpringVelocityEps                 float32
	OutSpringStiffness, OutSpringDamping               float32
	OutSpringMass, OutSpringSettleEps, OutSpringVelEps float32
	HasOutSpring, OutSpringInstant, SuppressHover      bool

	Bounds geom.RectF
}

// TransformNode records a node's local transform and topological Parent slot parallel to GPUScene.Transforms.
type TransformNode struct {
	Parent                         uint16
	Is3D, BackfaceCull, SnapPixels bool
	Local2D                        scene.Transform2D
	LocalMat4                      [16]float32
}

// ComposeTransformGPU composes node's local transform onto parGPU at device scale.
func ComposeTransformGPU(parGPU scene.TransformGPU, node TransformNode, scale float32, snapAllowed bool) scene.TransformGPU {
	var xf scene.TransformGPU
	if !node.Is3D && parGPU.IsPersp == 0 {
		par2D := scene.Transform2D{parGPU.H[0][0], parGPU.H[1][0], parGPU.H[0][1], parGPU.H[1][1], parGPU.H[0][3], parGPU.H[1][3]}
		loc, snap := node.Local2D, snapAllowed && node.SnapPixels
		if node.Parent != 0 {
			if snap && scene.IsUnitTranslation(loc) && scale > 0 {
				invS := 1.0 / scale
				loc[4] = float32(math.Round(float64(loc[4]*scale))) * invS
				loc[5] = float32(math.Round(float64(loc[5]*scale))) * invS
			}
			xf = scene.TransformGPUFrom2D(scene.MulTransform(par2D, loc), scale, false)
		} else {
			xf = scene.TransformGPUFrom2D(scene.MulTransform(par2D, loc), scale, snap)
		}
	} else {
		parMat := [16]float32{
			parGPU.H[0][0], parGPU.H[1][0], 0, parGPU.H[2][0],
			parGPU.H[0][1], parGPU.H[1][1], 0, parGPU.H[2][1],
			0, 0, 1, 0,
			parGPU.H[0][3], parGPU.H[1][3], 0, parGPU.H[2][3],
		}
		locMat := node.LocalMat4
		if !node.Is3D {
			locMat = scene.FromTransform2D(node.Local2D)
		}
		xf = scene.TransformGPUFromMat4(scene.MulMat4(parMat, locMat), scale, node.BackfaceCull)
	}
	if parGPU.FrontFacing == 0 {
		xf.FrontFacing = 0
	}
	return xf
}

// TransformNodeFromGPU converts a standalone world TransformGPU into an unparented TransformNode.
func TransformNodeFromGPU(xf scene.TransformGPU, snapPixels bool) TransformNode {
	if xf.IsPersp != 0 {
		return TransformNode{
			Is3D: true, BackfaceCull: xf.FrontFacing != 0,
			LocalMat4: [16]float32{
				xf.H[0][0], xf.H[1][0], 0, xf.H[2][0],
				xf.H[0][1], xf.H[1][1], 0, xf.H[2][1],
				0, 0, 1, 0,
				xf.H[0][3], xf.H[1][3], 0, xf.H[2][3],
			},
		}
	}
	return TransformNode{
		SnapPixels: snapPixels,
		Local2D:    scene.Transform2D{xf.H[0][0], xf.H[1][0], xf.H[0][1], xf.H[1][1], xf.H[0][3], xf.H[1][3]},
	}
}

// ViewportWindow describes a virtualized visible window declared by L2 for pull paging.
type ViewportWindow struct {
	ViewportID                     uint64
	ScrollChannelX, ScrollChannelY ChannelID
	ViewportW, ViewportH           float32
	OverscanPx, TriggerThresholdPx float32
	OriginX, OriginY               float32
	ContentW, ContentH             float32
}

// ViewportNeed is emitted to L2 via Surface.OnViewportNeed when L1 scroll moves near an overscan edge.
type ViewportNeed struct {
	ViewportID                             uint64
	OffsetX, OffsetY, ViewportW, ViewportH float32
}

// DropTargetDesc declares a drop target node and its accepted transfer formats across L2->L1.
type DropTargetDesc struct {
	NodeID        uint64
	Gen           uint32
	AcceptFormats []transfer.Format
}

// DropHit records an L1-resolved drop target candidate along with local coordinates.
type DropHit struct {
	NodeID         uint64
	Gen            uint32
	LocalX, LocalY float32
}

// EventKind identifies an L1->L2 interaction notification emitted only for interactive handlers.
type EventKind uint8

const (
	EventKindInput EventKind = iota
	EventKindClick
	EventKindScroll
	EventKindModalDismiss
	EventKindChannelSettled
)

// Event delivers an interactive UI event from L1 to L2.
type Event struct {
	Kind         EventKind
	NodeID       uint64
	NodeGen      uint32
	Channel      ChannelID
	Input        input.SurfaceEvent
	RouterRes    hit.RouterResult
	DropHits     [4]DropHit
	DropHitCount uint8
}

type AccessGeo struct {
	NodeID uint64
	XFIdx  uint16
	Local  geom.RectF
}

type LayerGeo struct {
	OpIdx   uint32
	XFIdx   uint16
	ClipIdx int32 // -1 = none
	Local   geom.RectF
}

const maxNativeViewLayerOps = 8

// NativeViewDesc describes an embedded native platform view emitted by L2 into a segment.
// L1 projects its live Frame, Clip, Radii, Opacity, and Covers every frame with zero L2 rebuilds.
type NativeViewDesc struct {
	NodeID        uint64
	NodeGen       uint32
	View          input.EmbeddedView
	ContentBox    geom.RectF
	InnerRadii    [4]float32
	XFIdx         uint16
	ClipIdx       int32
	LayerOpCount  uint8
	LayerOpIdx    [maxNativeViewLayerOps]int32
	StaticOpacity float32
	ZOrder        int32
	HitEndIdx     int
	Inert         bool
}

type OverlayGeo struct {
	LayerIdx             uint32
	XFIdx                uint16
	LocalRect, LocalClip geom.RectF
}

// SceneMeta holds live L1 non-GPU scene metadata materialized by SceneStore alongside Surface.workScene.
type SceneMeta struct {
	SnapGen         uint64
	Opaque          bool
	TransformNodes  []TransformNode
	Hits            []hit.Region
	DropTargets     []DropTargetDesc
	ChannelBinds    []ChannelBind
	AnimNodes       []AnimNode
	AccessNodes     []input.AccessNode
	AccessGeos      []AccessGeo
	LayerGeos       []LayerGeo
	OverlayGeos     []OverlayGeo
	NativeViews     []NativeViewDesc
	CompositorClips []int32
	AccessFocus     uint64
	FocusedNode     uint64
	FocusedGen      uint32
	FocusVisible    bool
	DriverOverlays  []scene.DriverOverlayLayer
	Viewports       []ViewportWindow
	DevItemToNode   []uint64
}

// Reset clears metadata slices while retaining backing capacities.
func (m *SceneMeta) Reset() {
	if m == nil {
		return
	}
	m.SnapGen, m.Opaque, m.AccessFocus = 0, false, 0
	m.FocusedNode, m.FocusedGen, m.FocusVisible = 0, 0, false
	m.TransformNodes, m.Hits, m.DropTargets = m.TransformNodes[:0], m.Hits[:0], m.DropTargets[:0]
	m.ChannelBinds, m.AnimNodes, m.AccessNodes, m.AccessGeos = m.ChannelBinds[:0], m.AnimNodes[:0], m.AccessNodes[:0], m.AccessGeos[:0]
	clear(m.NativeViews)
	m.NativeViews = m.NativeViews[:0]
	m.LayerGeos, m.OverlayGeos, m.CompositorClips, m.DriverOverlays = m.LayerGeos[:0], m.OverlayGeos[:0], m.CompositorClips[:0], m.DriverOverlays[:0]
	m.Viewports, m.DevItemToNode = m.Viewports[:0], m.DevItemToNode[:0]
}

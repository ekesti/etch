package ui

import (
	"math"
	"slices"
	"unsafe"

	"ekesti.dev/etch"
	"ekesti.dev/etch/gfx/text"
)

// SizeKind selects how an axis dimension is resolved during layout.
type SizeKind uint8

const (
	SizeAuto SizeKind = iota
	SizeFixed
	SizePercent
	SizeHug
	SizeFill
)

// Size is a pointer-free 8 B packed axis sizing constraint (high 32 bits = SizeKind,
// low 32 bits = IEEE-754 float32 bits of DIPs, fraction, or flex weight).
// The zero value is Auto.
type Size uint64

var _ = [1]struct{}{}[unsafe.Sizeof(Size(0))-8]

// Common immutable sizing constants so typical layouts avoid extra constructor parens.
const (
	// Auto leaves sizing to container defaults (hugging content unless stretched by parent).
	Auto Size = Size(SizeAuto) << 32
	// Hug shrinks an axis to fit its content.
	Hug Size = Size(SizeHug) << 32
	// Fill expands an axis to claim available space with weight 1.
	Fill Size = (Size(SizeFill) << 32) | 0x3f800000
)

// Kind returns the sizing mode encoded in s.
func (s Size) Kind() SizeKind { return SizeKind(s >> 32) }

// Value returns the numeric DIPs, fraction, or flex weight encoded in s.
func (s Size) Value() float32 { return math.Float32frombits(uint32(s)) }

// Px sizes an axis to an exact DIP length.
func Px(dp float32) Size { return (Size(SizeFixed) << 32) | Size(math.Float32bits(dp)) }

// Pct sizes an axis to frac (0..1) of its parent's available inner extent.
func Pct(frac float32) Size { return (Size(SizePercent) << 32) | Size(math.Float32bits(frac)) }

// Flex expands an axis to claim available space weighted by weight (<= 0 defaults to 1).
func Flex(weight float32) Size {
	if weight <= 0 {
		weight = 1
	}
	return (Size(SizeFill) << 32) | Size(math.Float32bits(weight))
}

// Edge holds per-side padding/margin insets in DIPs.
type Edge struct{ Top, Right, Bottom, Left float32 }

// EdgeAll returns uniform insets on all four sides.
func EdgeAll(dp float32) Edge { return Edge{Top: dp, Right: dp, Bottom: dp, Left: dp} }

// EdgeXY returns symmetric horizontal and vertical insets.
func EdgeXY(x, y float32) Edge { return Edge{Top: y, Right: x, Bottom: y, Left: x} }

// EdgeTRBL returns explicit top, right, bottom, left insets.
func EdgeTRBL(t, r, b, l float32) Edge { return Edge{Top: t, Right: r, Bottom: b, Left: l} }

// Align selects main/cross alignment or distribution within containers.
type Align uint8

const (
	// AlignAuto selects the container's default alignment (AlignStart in Row/Col/Wrap/Box,
	// AlignStretch in Grid).
	AlignAuto Align = iota
	AlignStart
	AlignCenter
	AlignEnd
	AlignStretch
	AlignBaseline
	AlignSpaceBetween
	AlignSpaceAround
	AlignSpaceEvenly
)

// Dir selects logical inline layout direction for containers and text.
type Dir uint8

const (
	DirAuto Dir = iota
	DirLTR
	DirRTL
)

// TruncateMode selects how truncation places the ellipsis. Setting a non-none
// mode defaults MaxLines to 1 when MaxLines is unset (0).
type TruncateMode uint8

const (
	TruncateNone TruncateMode = iota
	TruncateEnd
	TruncateMiddle
	TruncateStart
)

// TextOpts configures wrapping, alignment, truncation, and span styling on Text.
type TextOpts struct {
	MaxLines                 int
	Ellipsis                 string
	Truncate                 TruncateMode
	NoWrap, NoBreakWords     bool
	KeepSpaces               bool
	Align                    TextAlign
	Justify, Balance, Pretty bool
	Indent                   float32
	Spans                    []text.Span
}

func (a TextOpts) equal(b TextOpts) bool {
	return a.MaxLines == b.MaxLines && a.Ellipsis == b.Ellipsis && a.Truncate == b.Truncate &&
		a.NoWrap == b.NoWrap && a.NoBreakWords == b.NoBreakWords && a.KeepSpaces == b.KeepSpaces &&
		a.Align == b.Align && a.Justify == b.Justify && a.Balance == b.Balance &&
		a.Pretty == b.Pretty && a.Indent == b.Indent && slices.Equal(a.Spans, b.Spans)
}

// ClipMode selects how a layered node clips descendants.
type ClipMode uint8

const (
	ClipNone ClipMode = iota
	ClipRect
	// ClipRounded clips descendants to the node's rounded Radii/Corners contour,
	// honoring the node's CornerStyle (such as CornerContinuous).
	ClipRounded
)

// CornerStyle selects the geometric continuity of rounded corners.
type CornerStyle uint8

const (
	// CornerAuto inherits RootOpts.CornerStyle (which defaults to CornerContinuous).
	CornerAuto CornerStyle = iota
	// CornerContinuous uses G2 continuous-curvature corners (Apple/macOS-style superellipse, default).
	CornerContinuous
	// CornerCircular uses G1 circular-arc rounded corners.
	CornerCircular
	// CornerBevel selects G0 straight chamfered corners.
	CornerBevel
)

// BorderPosition controls how stroke thickness aligns to the box boundary.
type BorderPosition uint8

const (
	// BorderInside strokes inward from the box edge (default, matches CSS border-box).
	BorderInside BorderPosition = iota
	// BorderCenter centers the stroke half-inside and half-outside the box edge.
	BorderCenter
	// BorderOutside strokes outward from the box edge without shrinking content.
	BorderOutside
	// BorderOverlay strokes inward from the box edge over children without
	// shrinking layout content or triggering relayout on width changes.
	BorderOverlay
)

// Border configures a rounded, per-side, gradient, or styled stroke on a container node.
// DashPeriod, DashLen, and DashPhase are currently reserved for future custom dash patterns;
// BorderDashed and BorderDotted currently render using the shader's built-in dash pattern.
type Border struct {
	Width      float32
	Sides      [4]float32 // Top, Right, Bottom, Left overrides when non-zero
	Color      Color
	Brush      Brush
	Style      BorderStyle
	Position   BorderPosition
	DashPeriod float32 // reserved; shader currently uses built-in dash period
	DashLen    float32 // reserved; shader currently uses built-in dash length
	DashPhase  float32 // reserved; shader currently uses built-in dash phase
}

// Stroke constructs a solid Border with uniform width in DIPs and col.
func Stroke(width float32, col Color) Border { return Border{Width: width, Color: col} }

// StrokeSides constructs a solid Border with independent top, right, bottom, left
// stroke widths in DIPs (parallels PadTRBL).
func StrokeSides(top, right, bottom, left float32, col Color) Border {
	return Border{Sides: [4]float32{top, right, bottom, left}, Color: col}
}

// active reports whether b paints any visible stroke.
func (b Border) active() bool {
	return b.Width > 0 || b.Sides[0] > 0 || b.Sides[1] > 0 || b.Sides[2] > 0 || b.Sides[3] > 0
}

// BrushKind selects the shading mode for a declarative L2 Brush.
type BrushKind uint8

const (
	BrushNone BrushKind = iota
	BrushLinear
	BrushRadial
	BrushConic
	BrushStripes
)

// GradientSpread controls how gradient brushes sample outside [0, 1].
type GradientSpread uint8

const (
	SpreadPad GradientSpread = iota
	SpreadRepeat
	SpreadReflect
)

// GradientStop defines a normalized stop offset in [0, 1] and color for Brush gradients.
type GradientStop struct {
	Offset float32
	Color  Color
}

// ColorStop constructs a GradientStop at normalized offset [0, 1] with col.
func ColorStop(offset float32, col Color) GradientStop {
	return GradientStop{Offset: offset, Color: col}
}

// Brush describes a normalized box-relative linear, radial, or conic gradient,
// or a DIP-pitched repeating stripe pattern fill or border stroke. Up to 2 stops
// remain completely pointer-free inline.
type Brush struct {
	Kind       BrushKind
	Spread     GradientSpread
	Space      MixSpace
	stopCount  uint8
	P0         [2]float32 // Linear start (0..1), Radial/Conic center (0..1), or Stripes unit direction (ux, uy)
	P1         [2]float32 // Linear end (0..1), Radial (innerFrac, outerFrac), Conic (startRad, sweepRad), or Stripes (periodDIP, duty)
	stops      [2]GradientStop
	extraStops []GradientStop
}

func (b Brush) withStops(stops []GradientStop) Brush {
	n := min(len(stops), 255)
	b.stopCount = uint8(n)
	b.extraStops = nil
	if n > 0 {
		b.stops[0] = stops[0]
	}
	if n > 1 {
		b.stops[1] = stops[1]
	}
	if n > 2 {
		b.extraStops = make([]GradientStop, n-2)
		copy(b.extraStops, stops[2:n])
	}
	return b
}

// LinearGradient constructs a linear gradient Brush along CSS angleDeg
// (0 deg bottom->top, 90 deg left->right, 180 deg top->bottom, 135 deg top-left->bottom-right).
func LinearGradient(angleDeg float32, stops ...GradientStop) Brush {
	rad := float64(angleDeg) * (math.Pi / 180.0)
	ux := float32(math.Sin(rad))
	uy := float32(-math.Cos(rad))
	span := float32((math.Abs(float64(ux)) + math.Abs(float64(uy))) * 0.5)
	dx := ux * span
	dy := uy * span
	return Brush{
		Kind: BrushLinear,
		P0:   [2]float32{0.5 - dx, 0.5 - dy},
		P1:   [2]float32{0.5 + dx, 0.5 + dy},
	}.withStops(stops)
}

// LinearGradientPoints constructs a linear gradient Brush between normalized box points (x0,y0)->(x1,y1).
func LinearGradientPoints(x0, y0, x1, y1 float32, stops ...GradientStop) Brush {
	return Brush{Kind: BrushLinear, P0: [2]float32{x0, y0}, P1: [2]float32{x1, y1}}.withStops(stops)
}

// RadialGradient constructs a radial gradient Brush centered at normalized (cx, cy) with
// innerFrac and outerFrac radii relative to max(width, height).
func RadialGradient(cx, cy, innerFrac, outerFrac float32, stops ...GradientStop) Brush {
	return Brush{Kind: BrushRadial, P0: [2]float32{cx, cy}, P1: [2]float32{innerFrac, outerFrac}}.withStops(stops)
}

// ConicGradient constructs a conic sweep gradient centered at normalized (cx, cy) from startRad over sweepRad.
func ConicGradient(cx, cy, startRad, sweepRad float32, stops ...GradientStop) Brush {
	return Brush{Kind: BrushConic, P0: [2]float32{cx, cy}, P1: [2]float32{startRad, sweepRad}}.withStops(stops)
}

// Stripes constructs a repeating two-color stripe Brush oriented along CSS angleDeg
// (0 deg bottom->top, 90 deg left->right, 135 deg top-left->bottom-right) with stripe
// pitch period in DIPs and duty cycle in (0, 1) for c0 (values outside (0, 1) default
// to 0.5). Returns an inactive Brush if period <= 0.
func Stripes(angleDeg, period, duty float32, c0, c1 Color) Brush {
	if period <= 0 {
		return Brush{}
	}
	rad := float64(angleDeg) * (math.Pi / 180.0)
	ux := float32(math.Sin(rad))
	uy := float32(-math.Cos(rad))
	return Brush{
		Kind:      BrushStripes,
		Spread:    SpreadRepeat,
		stopCount: 2,
		P0:        [2]float32{ux, uy},
		P1:        [2]float32{period, duty},
		stops:     [2]GradientStop{ColorStop(0, c0), ColorStop(1, c1)},
	}
}

// WithSpread returns a copy of b using spread outside [0, 1].
func (b Brush) WithSpread(s GradientSpread) Brush { b.Spread = s; return b }

// WithSpace returns a copy of b interpolating stops in color space sp (default MixOklab/MixSRGB).
func (b Brush) WithSpace(sp MixSpace) Brush { b.Space = sp; return b }

// Active reports whether b defines a renderable gradient brush.
func (b Brush) Active() bool { return b.Kind != BrushNone && b.stopCount > 0 }

// StopCount returns the number of color stops configured on b.
func (b Brush) StopCount() int { return int(b.stopCount) }

// StopAt returns the i-th color stop of b.
func (b Brush) StopAt(i int) GradientStop {
	if i < 0 || i >= int(b.stopCount) {
		return GradientStop{}
	}
	if i < 2 {
		return b.stops[i]
	}
	return b.extraStops[i-2]
}

func (b Brush) detached() Brush {
	if len(b.extraStops) > 0 {
		b.extraStops = b.extraStops[:len(b.extraStops):len(b.extraStops)]
	}
	return b
}

func brushEqual(a, b Brush) bool {
	if a.Kind != b.Kind || a.Spread != b.Spread || a.Space != b.Space ||
		a.stopCount != b.stopCount || a.P0 != b.P0 || a.P1 != b.P1 {
		return false
	}
	for i := range int(a.stopCount) {
		if a.StopAt(i) != b.StopAt(i) {
			return false
		}
	}
	return true
}

// CacheMode controls opt-in L0 static offscreen bitmap caching for a node subtree.
type CacheMode uint8

const (
	// CacheNone disables static layer caching (default).
	CacheNone CacheMode = iota
	// CacheLayer rasterizes the subtree into a persistent offscreen GPU texture
	// at the current display scale and reuses it across opacity, color-filter,
	// translation, and sibling/overlay repaints while content and pixel dimensions
	// remain unchanged.
	CacheLayer
	// CacheScaled behaves like CacheLayer and additionally retains the cached
	// bitmap across smooth scale changes within [0.5x, 2.0x] of its rasterized
	// pixel dimensions, bilinearly resampling on composite.
	CacheScaled
)

// Shadow configures an analytic outer or inner box shadow.
// A shadow is active when its Color is visible (or dynamic) and Blur > 0,
// Spread != 0, OffsetX != 0, or OffsetY != 0 (supporting zero-blur ring shadows).
type Shadow struct {
	Color            Color
	Blur, Spread     float32
	OffsetX, OffsetY float32
	Inset            bool
}

func (s Shadow) active() bool {
	return (s.Blur > 0 || s.Spread != 0 || s.OffsetX != 0 || s.OffsetY != 0) &&
		(s.Color.packRGBA8() != 0 || s.Color.exprHandle() != 0)
}

// FilterKind selects one declarative visual/backdrop filter effect.
type FilterKind uint8

const (
	FilterKindNone FilterKind = iota
	FilterKindBlur
	FilterKindProgressiveBlur
	FilterKindSaturate
	FilterKindBrightness
	FilterKindContrast
	FilterKindGrayscale
)

// Filter configures an element or backdrop filter operation. Keeping Kind explicit
// avoids Go's zero-value trap so Factor=0 (e.g. FilterSaturate(0)) stays distinct from unset.
type Filter struct {
	Kind      FilterKind
	Value     float32
	DirX      float32
	DirY      float32
	StartFrac float32
}

func (f Filter) active() bool { return f.Kind != FilterKindNone }

// FilterBlur constructs a Gaussian blur filter with radiusDP in DIPs.
func FilterBlur(radiusDP float32) Filter {
	return Filter{Kind: FilterKindBlur, Value: max(radiusDP, 0)}
}

// FilterProgressiveBlur constructs a directional progressive Gaussian blur filter
// with maximum radius radiusDP in DIPs, ramping along direction (dirX, dirY)
// starting at normalized fraction startFrac in [0, 1]. A zero direction defaults to (0, -1).
func FilterProgressiveBlur(radiusDP, dirX, dirY, startFrac float32) Filter {
	return Filter{
		Kind:      FilterKindProgressiveBlur,
		Value:     max(radiusDP, 0),
		DirX:      dirX,
		DirY:      dirY,
		StartFrac: clamp01(startFrac),
	}
}

// FilterSaturate constructs a saturation multiplier filter (1 = unchanged, 0 = desaturated).
func FilterSaturate(factor float32) Filter {
	return Filter{Kind: FilterKindSaturate, Value: max(factor, 0)}
}

// FilterBrightness constructs a linear brightness multiplier filter (1 = unchanged, 0 = black).
func FilterBrightness(factor float32) Filter {
	return Filter{Kind: FilterKindBrightness, Value: max(factor, 0)}
}

// FilterContrast constructs a contrast multiplier filter (1 = unchanged).
func FilterContrast(factor float32) Filter {
	return Filter{Kind: FilterKindContrast, Value: max(factor, 0)}
}

// FilterGrayscale constructs a grayscale blend filter in [0, 1].
func FilterGrayscale(amount float32) Filter {
	return Filter{Kind: FilterKindGrayscale, Value: min(max(amount, 0), 1)}
}

// FocusOpts configures programmatic focus requests.
type FocusOpts struct{ Quiet, PreventScroll bool }

// ScrollIntoOpts configures programmatic scroll-into-view requests.
type ScrollIntoOpts struct {
	Margin  Edge
	Animate bool
	Spring  SpringSpec
}

// ScrollAxes selects which axes of a Scroll container can scroll.
type ScrollAxes uint8

const (
	ScrollNone       ScrollAxes = 0
	ScrollVertical   ScrollAxes = 1 << 0
	ScrollHorizontal ScrollAxes = 1 << 1
	ScrollBoth       ScrollAxes = ScrollVertical | ScrollHorizontal
)

// ScrollOpts configures momentum scrolling, rubber-band bounce, snap points,
// and an optional external *ScrollState controller on GPU-bound Scroll containers.
// Zero Axes defaults to ScrollVertical.
type ScrollOpts struct {
	State                             *ScrollState
	Axes                              ScrollAxes
	Friction                          float64
	BounceStiffness, BounceDamping    float64
	Spring                            SpringSpec
	OverscrollResist, OverscrollLimit float64
	WheelOverscroll                   bool
	SnapIntervalX, SnapIntervalY      float32
	SnapPointsX, SnapPointsY          []float32
	OnOffset                          func(x, y float32)
}

// StickyOpts configures GPU-linked sticky positioning inside an enclosing Scroll container.
type StickyOpts struct {
	Top, Bottom, Left, Right             float32
	PinTop, PinBottom, PinLeft, PinRight bool
}

func StickyTop(dp float32) StickyOpts    { return StickyOpts{Top: dp, PinTop: true} }
func StickyBottom(dp float32) StickyOpts { return StickyOpts{Bottom: dp, PinBottom: true} }
func StickyLeft(dp float32) StickyOpts   { return StickyOpts{Left: dp, PinLeft: true} }
func StickyRight(dp float32) StickyOpts  { return StickyOpts{Right: dp, PinRight: true} }

// AnchorSide specifies which side of the target node an anchored overlay or flyout prefers.
type AnchorSide = etch.AnchorSide

const (
	AnchorBottom = etch.AnchorBottom
	AnchorTop    = etch.AnchorTop
	AnchorLeft   = etch.AnchorLeft
	AnchorRight  = etch.AnchorRight
)

// AnchorAlign specifies cross-axis alignment relative to the anchor target node.
type AnchorAlign = etch.AnchorAlign

const (
	AnchorStart  = etch.AnchorStart
	AnchorCenter = etch.AnchorCenter
	AnchorEnd    = etch.AnchorEnd
)

// AnchorOpts configures Portal anchor positioning, flipping, and viewport clamping.
type AnchorOpts struct {
	Side        AnchorSide
	Align       AnchorAlign
	Offset      float32
	CrossOffset float32
	NoFlip      bool
	NoClamp     bool
	Margin      float32
}

// TrackKind selects a Grid row or column sizing algorithm.
type TrackKind uint8

const (
	TrackKindAuto TrackKind = iota
	TrackKindFixed
	TrackKindFr
	TrackKindMinContent
	TrackKindMaxContent
	TrackKindFitContent
	TrackKindMinMax
)

// Track describes one Grid column or row track (12 B, 0 GC pointers).
type Track struct {
	Kind TrackKind
	Min  float32
	Max  float32
}

func TrackAuto() Track                   { return Track{Kind: TrackKindAuto} }
func TrackFixed(dp float32) Track        { return Track{Kind: TrackKindFixed, Min: dp, Max: dp} }
func TrackFr(fr float32) Track           { return Track{Kind: TrackKindFr, Min: fr} }
func TrackMinContent() Track             { return Track{Kind: TrackKindMinContent} }
func TrackMaxContent() Track             { return Track{Kind: TrackKindMaxContent} }
func TrackFitContent(max float32) Track  { return Track{Kind: TrackKindFitContent, Max: max} }
func TrackMinMax(min, max float32) Track { return Track{Kind: TrackKindMinMax, Min: min, Max: max} }

// GridAutoFlow selects how auto-placed children fill Grid cells.
type GridAutoFlow uint8

const (
	GridFlowRow GridAutoFlow = iota
	GridFlowColumn
	GridFlowRowDense
	GridFlowColumnDense
)

const (
	styleBg uint16 = 1 << iota
	styleFg
	styleOpacity
	styleBorder
	styleSuppressHover
	styleScale
	styleTranslateX
	styleTranslateY
)

// Visual is a compact, pointer-free value bundle of GPU-animated visual overrides
// (Bg, Fg, Border, Opacity, Scale, TranslateX, TranslateY) passed to Node.Interactive
// and PresenceSpec.From. Build fluently from ui.Visual{}.
//
// Note: Visual captures build-time RGBA values (Border.Brush is not carried inside Visual).
// For reusable multi-property component styling, prefer an ordinary Go function
// taking and returning ui.Node (e.g. func card(h ui.Node) ui.Node).
type Visual struct {
	mask           uint16
	bg, fg         Color
	opacity        float32
	scaleX, scaleY float32
	tx, ty         float32
	border         Border
	outSpring      SpringSpec
	hasOutSpring   bool
}

func (s Visual) Bg(c Color) Visual        { s.mask |= styleBg; s.bg = c; return s }
func (s Visual) Fg(c Color) Visual        { s.mask |= styleFg; s.fg = c; return s }
func (s Visual) Opacity(a float32) Visual { s.mask |= styleOpacity; s.opacity = a; return s }
func (s Visual) Border(b Border) Visual {
	s.mask |= styleBorder
	b.Brush = Brush{}
	s.border = b
	return s
}
func (s Visual) Scale(v float32) Visual {
	s.mask |= styleScale
	s.scaleX, s.scaleY = v, v
	return s
}
func (s Visual) ScaleXY(sx, sy float32) Visual {
	s.mask |= styleScale
	s.scaleX, s.scaleY = sx, sy
	return s
}
func (s Visual) Translate(dx, dy float32) Visual {
	s.mask |= styleTranslateX | styleTranslateY
	s.tx, s.ty = dx, dy
	return s
}
func (s Visual) TranslateX(dx float32) Visual {
	s.mask |= styleTranslateX
	s.tx = dx
	return s
}
func (s Visual) TranslateY(dy float32) Visual {
	s.mask |= styleTranslateY
	s.ty = dy
	return s
}

func (s Visual) HoverOut(sp SpringSpec) Visual { s.outSpring, s.hasOutSpring = sp, true; return s }
func (s Visual) SuppressHover(on bool) Visual {
	if on {
		s.mask |= styleSuppressHover
	} else {
		s.mask &^= styleSuppressHover
	}
	return s
}

func (s Visual) hasTransform() bool {
	return s.mask&(styleScale|styleTranslateX|styleTranslateY) != 0
}

// Interactive configures zero-idle-cost L1 transient leases for Hover, Press,
// and FocusVisible states across Bg, Fg, Border, Opacity, Scale, and TranslateX/Y.
// Source is currently reserved; L1 interactive hover tracks pointer hit-test state.
type Interactive struct {
	Hover, Press, Focus Visual
	Spring              SpringSpec
	Source              HoverSource // reserved; L1 hover currently tracks pointer hit-testing
}

// Merge overlays all fields set in over onto s and returns the combined Style.
func (s Visual) Merge(over Visual) Visual {
	m := over.mask
	if m&styleBg != 0 {
		s.bg = over.bg
	}
	if m&styleFg != 0 {
		s.fg = over.fg
	}
	if m&styleOpacity != 0 {
		s.opacity = over.opacity
	}
	if m&styleBorder != 0 {
		s.border = over.border
	}
	if m&styleScale != 0 {
		s.scaleX, s.scaleY = over.scaleX, over.scaleY
	}
	if m&styleTranslateX != 0 {
		s.tx = over.tx
	}
	if m&styleTranslateY != 0 {
		s.ty = over.ty
	}
	if over.hasOutSpring {
		s.outSpring, s.hasOutSpring = over.outSpring, true
	}
	s.mask |= m
	return s
}

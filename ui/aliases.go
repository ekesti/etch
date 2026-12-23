package ui

import (
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/motion"
)

// Zero-cost type and preset aliases so everyday apps need only import ui.
type (
	TextStyle         = text.Style
	TextAlign         = text.Align
	DecorationPattern = text.DecorationPattern
	SpringSpec        = motion.SpringSpec
	TransitionSpec    = motion.TransitionSpec
)

// BlendMode selects the Porter-Duff / W3C compositing blend mode for an isolated layer pass.
type BlendMode uint8

const (
	BlendNormal BlendMode = iota
	BlendMultiply
	BlendScreen
	BlendOverlay
	BlendDarken
	BlendLighten
	BlendColorDodge
	BlendColorBurn
	BlendHardLight
	BlendSoftLight
	BlendDifference
	BlendExclusion
	BlendHue
	BlendSaturation
	BlendColor
	BlendLuminosity
	BlendPlus
	BlendSrcIn
	BlendDstIn
	BlendSrcOut
	BlendPlusLighter
)

// MaskMode selects how a mask pass is sampled when compositing a masked layer pass.
type MaskMode uint8

const (
	MaskNone MaskMode = iota
	MaskAlpha
	MaskLuminance
	MaskInvertedAlpha
)

// BorderStyle selects how a box border stroke is rasterized.
type BorderStyle uint8

const (
	BorderSolid BorderStyle = iota
	BorderDashed
	BorderDotted // currently rendered with the shader's built-in dashed pattern
)

// MixSpace selects perceptual Oklab or straight sRGB color interpolation.
type MixSpace uint8

const (
	MixOklab MixSpace = iota
	MixSRGB
)

const (
	DecoSolid  = text.DecoSolid
	DecoDotted = text.DecoDotted
	DecoDashed = text.DecoDashed
	DecoWavy   = text.DecoWavy
	DecoDouble = text.DecoDouble
)

const (
	TextAlignStart  = text.Start
	TextAlignCenter = text.Center
	TextAlignEnd    = text.End
	TextAlignLeft   = text.Left
	TextAlignRight  = text.Right
)

func SpringSnappy() SpringSpec   { return motion.SpringSnappy() }
func SpringGentle() SpringSpec   { return motion.SpringGentle() }
func SpringBouncy() SpringSpec   { return motion.SpringBouncy() }
func SpringCritical() SpringSpec { return motion.SpringCritical() }

func TransitionDefault() TransitionSpec { return motion.DefaultTransitionSpec() }
func TransitionInstant() TransitionSpec { return motion.TransitionSpec{Instant: true} }

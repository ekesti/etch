package ui

import (
	"math"
	"strconv"
	"strings"
	"unsafe"

	"ekesti.dev/etch/internal/gfx/scene"
)

// ColorSpace identifies the source color space of a Color value.
type ColorSpace uint8

const (
	ColorSpaceSRGB ColorSpace = iota
	ColorSpaceDisplayP3
	ColorSpaceOklab
)

const (
	colorSpaceShift  = 30
	colorExplicitBit = uint32(1) << 28
	colorHandleMask  = (uint32(1) << 28) - 1
)

// Color is a pointer-free 20 B color value carrying premultiplied extended-sRGB
// RGBA channels, a 2-bit ColorSpace tag in meta[31:30], a 1-bit explicit flag in
// meta[28] (distinguishing Transparent() from an unset zero Color{}), and a
// 28-bit scoped colorExpr handle in meta[27:0] for reactive/mixed colors.
type Color struct {
	r, g, b, a float32
	meta       uint32
}

var _ = [1]struct{}{}[unsafe.Sizeof(Color{})-20]

// Transparent returns an explicit zero-alpha sRGB Color (IsZero() == false).
func Transparent() Color { return Color{meta: colorExplicitBit} }
func RGBA(r, g, b, a float32) Color {
	a = clamp01(a)
	return Color{r: clamp01(r) * a, g: clamp01(g) * a, b: clamp01(b) * a, a: a, meta: colorExplicitBit}
}
func PremulRGBA(r, g, b, a float32) Color {
	return Color{r: r, g: g, b: b, a: clamp01(a), meta: colorExplicitBit}
}
func Hex(rgb uint32) Color {
	return Color{r: float32((rgb>>16)&0xff) / 255, g: float32((rgb>>8)&0xff) / 255, b: float32(rgb&0xff) / 255, a: 1, meta: colorExplicitBit}
}
func HexA(rgba uint32) Color {
	return RGBA(float32((rgba>>24)&0xff)/255, float32((rgba>>16)&0xff)/255, float32((rgba>>8)&0xff)/255, float32(rgba&0xff)/255)
}
func ParseHex(s string) (Color, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	switch len(s) {
	case 3:
		if v, err := strconv.ParseUint(s, 16, 16); err == nil {
			return Hex(uint32((((v>>8)&0xf)*17)<<16 | (((v>>4)&0xf)*17)<<8 | ((v & 0xf) * 17))), true
		}
	case 6:
		if v, err := strconv.ParseUint(s, 16, 32); err == nil {
			return Hex(uint32(v)), true
		}
	case 8:
		if v, err := strconv.ParseUint(s, 16, 32); err == nil {
			return HexA(uint32(v)), true
		}
	}
	return Color{}, false
}

func DisplayP3(r, g, b, a float32) Color {
	a = clamp01(a)
	pr, pg, pb := srgbCompToLinear(clamp01(r)), srgbCompToLinear(clamp01(g)), srgbCompToLinear(clamp01(b))
	lr := 1.2249401762805588*pr - 0.2249401762805588*pg
	lg := -0.0420569547096881*pr + 1.0420569547096881*pg
	lb := -0.0196375545903345*pr - 0.0786360455506324*pg + 1.0982736001409669*pb
	return Color{r: linearToExtSRGB(lr) * a, g: linearToExtSRGB(lg) * a, b: linearToExtSRGB(lb) * a, a: a, meta: (uint32(ColorSpaceDisplayP3) << colorSpaceShift) | colorExplicitBit}
}

func Oklch(l, c, h, a float32) Color {
	a = clamp01(a)
	L, C, rad := float64(clamp01(l)), float64(max(c, 0)), float64(h)*(math.Pi/180.0)
	A, B := C*math.Cos(rad), C*math.Sin(rad)
	l_, m_, s_ := L+0.3963377774*A+0.2158037573*B, L-0.1055613458*A-0.0638541728*B, L-0.0894841775*A-1.2914855480*B
	lc, mc, sc := l_*l_*l_, m_*m_*m_, s_*s_*s_
	lr := +4.0767416621*lc - 3.3077115913*mc + 0.2309699292*sc
	lg := -1.2684380046*lc + 2.6097574011*mc - 0.3413193965*sc
	lb := -0.0041960863*lc - 0.7034186147*mc + 1.7076147010*sc
	return Color{r: linearToExtSRGB(lr) * a, g: linearToExtSRGB(lg) * a, b: linearToExtSRGB(lb) * a, a: a, meta: (uint32(ColorSpaceOklab) << colorSpaceShift) | colorExplicitBit}
}

func srgbCompToLinear(c float32) float64 {
	if v := float64(c); v <= 0.04045 {
		return v / 12.92
	} else {
		return math.Pow((v+0.055)/1.055, 2.4)
	}
}
func linearToExtSRGB(lin float64) float32 {
	al := math.Abs(lin)
	if al <= 0.0031308 {
		return float32(math.Copysign(12.92*al, lin))
	}
	return float32(math.Copysign(1.055*math.Pow(al, 1.0/2.4)-0.055, lin))
}

func (c Color) exprHandle() uint32 { return c.meta & colorHandleMask }
func (c Color) Space() ColorSpace  { return ColorSpace(c.meta >> colorSpaceShift) }
func (c Color) IsZero() bool {
	return c.meta&colorExplicitBit == 0 && c.r == 0 && c.g == 0 && c.b == 0 && c.a == 0 && c.exprHandle() == 0
}
func (c Color) Premul() [4]float32 { return [4]float32{c.r, c.g, c.b, c.a} }
func (c Color) RGBA() (r, g, b, a float32) {
	if c.a <= 0 {
		return 0, 0, 0, 0
	}
	if c.a == 1 {
		return c.r, c.g, c.b, 1
	}
	inv := 1 / c.a
	return c.r * inv, c.g * inv, c.b * inv, c.a
}

// WithAlpha returns a static literal Color with alpha set to a.
func (c Color) WithAlpha(a float32) Color {
	if a = clamp01(a); a <= 0 || c.a <= 0 {
		return Transparent()
	}
	sp := c.Space()
	meta := (uint32(sp) << colorSpaceShift) | colorExplicitBit
	if c.a == 1 {
		return Color{r: c.r * a, g: c.g * a, b: c.b * a, a: a, meta: meta}
	}
	s := a / c.a
	if sp == ColorSpaceSRGB {
		return Color{r: clamp01(c.r * s), g: clamp01(c.g * s), b: clamp01(c.b * s), a: a, meta: meta}
	}
	return Color{r: c.r * s, g: c.g * s, b: c.b * s, a: a, meta: meta}
}

// ScaleAlpha returns a static literal Color with alpha scaled by factor.
func (c Color) ScaleAlpha(factor float32) Color {
	f := clamp01(factor)
	if f <= 0 || c.a <= 0 {
		return Transparent()
	}
	meta := (uint32(c.Space()) << colorSpaceShift) | colorExplicitBit
	if f == 1 {
		return Color{r: c.r, g: c.g, b: c.b, a: c.a, meta: meta}
	}
	return Color{r: c.r * f, g: c.g * f, b: c.b * f, a: c.a * f, meta: meta}
}
func (c Color) packRGBA8() uint32 {
	if c.a <= 0 && c.r <= 0 && c.g <= 0 && c.b <= 0 {
		return 0
	}
	return scene.PackRGBA8(uint8(math.Round(float64(clamp01(c.r)*255))), uint8(math.Round(float64(clamp01(c.g)*255))), uint8(math.Round(float64(clamp01(c.b)*255))), uint8(math.Round(float64(clamp01(c.a)*255))))
}

// Mix returns a static literal blend of c and other; use ui.Mix for reactive Colors.
func (c Color) Mix(other Color, t float32, space ...MixSpace) Color {
	sp := MixOklab
	if len(space) > 0 {
		sp = space[0]
	}
	m := mixColorSpace(c.Premul(), other.Premul(), clamp01(t), sp)
	return Color{r: m[0], g: m[1], b: m[2], a: m[3], meta: (uint32(max(c.Space(), other.Space())) << colorSpaceShift) | colorExplicitBit}
}

type colorExprKind uint8

const (
	colorExprMix colorExprKind = iota + 1
)

type colorExpr struct {
	kind            colorExprKind
	space           MixSpace
	baseLit, mixLit [4]float32
	mixFloat        Channel
}

func Mix(c *Ctx, a, b Color, t Channel, spaceOpt ...MixSpace) Color {
	space := MixOklab
	if len(spaceOpt) > 0 {
		space = spaceOpt[0]
	}
	m := mixColorSpace(a.Premul(), b.Premul(), clamp01(t.val), space)
	outSpace := (uint32(max(a.Space(), b.Space())) << colorSpaceShift) | colorExplicitBit
	if (t.ch == 0 && t.handle == 0) || c == nil {
		return Color{r: m[0], g: m[1], b: m[2], a: m[3], meta: outSpace}
	}
	expr := colorExpr{kind: colorExprMix, space: space, baseLit: a.Premul(), mixLit: b.Premul(), mixFloat: t}
	return Color{r: m[0], g: m[1], b: m[2], a: m[3], meta: outSpace | (c.allocColorExpr(expr) & colorHandleMask)}
}
func mixColorSpace(a, b [4]float32, t float32, sp MixSpace) [4]float32 {
	if sp == MixOklab {
		return scene.OklabPremulLerp(a, b, t)
	}
	return [4]float32{a[0] + (b[0]-a[0])*t, a[1] + (b[1]-a[1])*t, a[2] + (b[2]-a[2])*t, a[3] + (b[3]-a[3])*t}
}
func clamp01(v float32) float32 { return min(max(v, 0), 1) }

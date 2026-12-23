package svg

import (
	"math"
	"strconv"
	"strings"
)

// rgbaColor holds straight-alpha RGBA channels in [0, 1].
type rgbaColor struct {
	R, G, B, A float32
}

func rgbaFloat(r, g, b, a float32) rgbaColor {
	return rgbaColor{R: clampUnit(r), G: clampUnit(g), B: clampUnit(b), A: clampUnit(a)}
}

func rgba8(r, g, b, a uint8) rgbaColor {
	return rgbaColor{
		R: float32(r) / 255.0,
		G: float32(g) / 255.0,
		B: float32(b) / 255.0,
		A: float32(a) / 255.0,
	}
}

func hexRGB(rgb uint32) rgbaColor {
	return rgbaColor{
		R: float32((rgb>>16)&0xff) / 255.0,
		G: float32((rgb>>8)&0xff) / 255.0,
		B: float32(rgb&0xff) / 255.0,
		A: 1,
	}
}

func hexRGBA(rgba uint32) rgbaColor {
	return rgbaColor{
		R: float32((rgba>>24)&0xff) / 255.0,
		G: float32((rgba>>16)&0xff) / 255.0,
		B: float32((rgba>>8)&0xff) / 255.0,
		A: float32(rgba&0xff) / 255.0,
	}
}

func (c rgbaColor) premul(alpha float32) [4]float32 {
	a := clampUnit(c.A * alpha)
	return [4]float32{c.R * a, c.G * a, c.B * a, a}
}

func mulPremulAlpha(c [4]float32, alpha float32) [4]float32 {
	a := clampUnit(alpha)
	return [4]float32{c[0] * a, c[1] * a, c[2] * a, c[3] * a}
}

// parseCSSColor parses a CSS/SVG color string, returning the parsed straight-alpha
// color, whether it is currentColor, whether it is "none", and whether parsing succeeded.
func parseCSSColor(s string) (col rgbaColor, isCurrent bool, isNone bool, ok bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return rgbaColor{}, false, false, false
	}
	lower := strings.ToLower(s)
	if lower == "none" {
		return rgbaColor{}, false, true, true
	}
	if lower == "currentcolor" {
		return rgbaColor{}, true, false, true
	}
	if lower == "transparent" {
		return rgbaColor{}, false, false, true
	}
	if lower[0] == '#' {
		c, errOK := parseHexColor(lower[1:])
		return c, false, false, errOK
	}
	if strings.HasPrefix(lower, "rgb(") || strings.HasPrefix(lower, "rgba(") {
		c, errOK := parseRGBFunc(lower)
		return c, false, false, errOK
	}
	if strings.HasPrefix(lower, "hsl(") || strings.HasPrefix(lower, "hsla(") {
		c, errOK := parseHSLFunc(lower)
		return c, false, false, errOK
	}
	if hex, exists := namedColors[lower]; exists {
		return hexRGB(hex), false, false, true
	}
	return rgbaColor{}, false, false, false
}

func parseHexColor(hex string) (rgbaColor, bool) {
	hexVal := func(b byte) (uint8, bool) {
		switch {
		case b >= '0' && b <= '9':
			return b - '0', true
		case b >= 'a' && b <= 'f':
			return b - 'a' + 10, true
		default:
			return 0, false
		}
	}
	switch len(hex) {
	case 3, 4:
		r, ok1 := hexVal(hex[0])
		g, ok2 := hexVal(hex[1])
		b, ok3 := hexVal(hex[2])
		if !ok1 || !ok2 || !ok3 {
			return rgbaColor{}, false
		}
		a := uint8(255)
		if len(hex) == 4 {
			av, ok4 := hexVal(hex[3])
			if !ok4 {
				return rgbaColor{}, false
			}
			a = av * 17
		}
		return rgba8(r*17, g*17, b*17, a), true
	case 6, 8:
		v, err := strconv.ParseUint(hex, 16, 32)
		if err != nil {
			return rgbaColor{}, false
		}
		if len(hex) == 6 {
			return hexRGB(uint32(v)), true
		}
		return hexRGBA(uint32(v)), true
	default:
		return rgbaColor{}, false
	}
}

func extractFuncArgs(lower string) (string, bool) {
	open := strings.IndexByte(lower, '(')
	if open < 0 || !strings.HasSuffix(lower, ")") {
		return "", false
	}
	return strings.TrimSpace(lower[open+1 : len(lower)-1]), true
}

func splitColorArgs(body string) ([]string, string) {
	alpha := ""
	if slash := strings.IndexByte(body, '/'); slash >= 0 {
		alpha = strings.TrimSpace(body[slash+1:])
		body = strings.TrimSpace(body[:slash])
	}
	if strings.ContainsRune(body, ',') {
		raw := strings.Split(body, ",")
		out := make([]string, 0, len(raw))
		for _, r := range raw {
			out = append(out, strings.TrimSpace(r))
		}
		if alpha == "" && len(out) == 4 {
			alpha = out[3]
			out = out[:3]
		}
		return out, alpha
	}
	return strings.Fields(body), alpha
}

func parseRGBComponent(s string) (float32, bool) {
	if strings.HasSuffix(s, "%") {
		v, err := strconv.ParseFloat(strings.TrimSuffix(s, "%"), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return clampUnit(float32(v / 100.0)), true
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return clampUnit(float32(v / 255.0)), true
}

func parseAlphaValue(s string) (float32, bool) {
	if s == "" {
		return 1, true
	}
	if strings.HasSuffix(s, "%") {
		v, err := strconv.ParseFloat(strings.TrimSuffix(s, "%"), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return clampUnit(float32(v / 100.0)), true
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return clampUnit(float32(v)), true
}

func parseRGBFunc(lower string) (rgbaColor, bool) {
	body, ok := extractFuncArgs(lower)
	if !ok {
		return rgbaColor{}, false
	}
	parts, alphaStr := splitColorArgs(body)
	if len(parts) != 3 {
		return rgbaColor{}, false
	}
	r, ok1 := parseRGBComponent(parts[0])
	g, ok2 := parseRGBComponent(parts[1])
	b, ok3 := parseRGBComponent(parts[2])
	a, ok4 := parseAlphaValue(alphaStr)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return rgbaColor{}, false
	}
	return rgbaFloat(r, g, b, a), true
}

func parseHSLFunc(lower string) (rgbaColor, bool) {
	body, ok := extractFuncArgs(lower)
	if !ok {
		return rgbaColor{}, false
	}
	parts, alphaStr := splitColorArgs(body)
	if len(parts) != 3 {
		return rgbaColor{}, false
	}
	hDeg, okH := parseAngleDeg(parts[0])
	sPct, okS := parsePercent(parts[1])
	lPct, okL := parsePercent(parts[2])
	a, okA := parseAlphaValue(alphaStr)
	if !okH || !okS || !okL || !okA {
		return rgbaColor{}, false
	}
	r, g, b := hslToRGB(hDeg, sPct, lPct)
	return rgbaFloat(float32(r), float32(g), float32(b), a), true
}

func parseAngleDeg(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	mult := 1.0
	switch {
	case strings.HasSuffix(s, "deg"):
		s = strings.TrimSuffix(s, "deg")
	case strings.HasSuffix(s, "rad"):
		s = strings.TrimSuffix(s, "rad")
		mult = 180.0 / math.Pi
	case strings.HasSuffix(s, "grad"):
		s = strings.TrimSuffix(s, "grad")
		mult = 0.9
	case strings.HasSuffix(s, "turn"):
		s = strings.TrimSuffix(s, "turn")
		mult = 360.0
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	res := v * mult
	if math.IsNaN(res) || math.IsInf(res, 0) {
		return 0, false
	}
	return res, true
}

func parsePercent(s string) (float64, bool) {
	s = strings.TrimSuffix(s, "%")
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return min(max(v/100.0, 0), 1), true
}

func hslToRGB(hDeg, s, l float64) (float64, float64, float64) {
	h := math.Mod(hDeg, 360)
	if h < 0 {
		h += 360
	}
	h /= 360.0
	if s == 0 {
		return l, l, l
	}
	var q float64
	if l < 0.5 {
		q = l * (1 + s)
	} else {
		q = l + s - l*s
	}
	p := 2*l - q
	hue2rgb := func(t float64) float64 {
		if t < 0 {
			t += 1
		}
		if t > 1 {
			t -= 1
		}
		switch {
		case t < 1.0/6.0:
			return p + (q-p)*6*t
		case t < 0.5:
			return q
		case t < 2.0/3.0:
			return p + (q-p)*(2.0/3.0-t)*6
		default:
			return p
		}
	}
	return hue2rgb(h + 1.0/3.0), hue2rgb(h), hue2rgb(h - 1.0/3.0)
}

func clampUnit(v float32) float32 {
	if !(v > 0) {
		return 0
	}
	if v >= 1 {
		return 1
	}
	return v
}

// parseLength parses an SVG/CSS length into CSS pixel units.
func parseLength(s string, refPx, fontPx float64) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	if fontPx <= 0 {
		fontPx = 16
	}
	mult := 1.0
	switch {
	case strings.HasSuffix(s, "%"):
		s = strings.TrimSuffix(s, "%")
		mult = refPx / 100.0
	case strings.HasSuffix(s, "px"):
		s = strings.TrimSuffix(s, "px")
	case strings.HasSuffix(s, "pt"):
		s = strings.TrimSuffix(s, "pt")
		mult = 96.0 / 72.0
	case strings.HasSuffix(s, "pc"):
		s = strings.TrimSuffix(s, "pc")
		mult = 16.0
	case strings.HasSuffix(s, "cm"):
		s = strings.TrimSuffix(s, "cm")
		mult = 96.0 / 2.54
	case strings.HasSuffix(s, "mm"):
		s = strings.TrimSuffix(s, "mm")
		mult = 96.0 / 25.4
	case strings.HasSuffix(s, "in"):
		s = strings.TrimSuffix(s, "in")
		mult = 96.0
	case strings.HasSuffix(s, "rem"):
		s = strings.TrimSuffix(s, "rem")
		mult = 16.0
	case strings.HasSuffix(s, "em"):
		s = strings.TrimSuffix(s, "em")
		mult = fontPx
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	res := v * mult
	if !finiteF32(res) {
		return 0, false
	}
	return res, true
}

func parseNumberOrPct(s string) (val float64, isPct bool, ok bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false, false
	}
	if strings.HasSuffix(s, "%") {
		v, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(s, "%")), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false, false
		}
		res := v / 100.0
		if !finiteF32(res) {
			return 0, false, false
		}
		return res, true, true
	}
	v, ok2 := parseLength(s, 1, 16)
	return v, false, ok2
}

func parseLengthList(s string, refPx, fontPx float64) []float32 {
	s = strings.ReplaceAll(s, ",", " ")
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return nil
	}
	out := make([]float32, 0, len(fields))
	for _, f := range fields {
		if v, ok := parseLength(f, refPx, fontPx); ok {
			out = append(out, float32(v))
		}
	}
	return out
}

// All 148 CSS Color Level 3 / SVG 1.1 named colors (RGB hex 0xRRGGBB).
var namedColors = map[string]uint32{
	"aliceblue":            0xF0F8FF,
	"antiquewhite":         0xFAEBD7,
	"aqua":                 0x00FFFF,
	"aquamarine":           0x7FFFD4,
	"azure":                0xF0FFFF,
	"beige":                0xF5F5DC,
	"bisque":               0xFFE4C4,
	"black":                0x000000,
	"blanchedalmond":       0xFFEBCD,
	"blue":                 0x0000FF,
	"blueviolet":           0x8A2BE2,
	"brown":                0xA52A2A,
	"burlywood":            0xDEB887,
	"cadetblue":            0x5F9EA0,
	"chartreuse":           0x7FFF00,
	"chocolate":            0xD2691E,
	"coral":                0xFF7F50,
	"cornflowerblue":       0x6495ED,
	"cornsilk":             0xFFF8DC,
	"crimson":              0xDC143C,
	"cyan":                 0x00FFFF,
	"darkblue":             0x00008B,
	"darkcyan":             0x008B8B,
	"darkgoldenrod":        0xB8860B,
	"darkgray":             0xA9A9A9,
	"darkgreen":            0x006400,
	"darkgrey":             0xA9A9A9,
	"darkkhaki":            0xBDB76B,
	"darkmagenta":          0x8B008B,
	"darkolivegreen":       0x556B2F,
	"darkorange":           0xFF8C00,
	"darkorchid":           0x9932CC,
	"darkred":              0x8B0000,
	"darksalmon":           0xE9967A,
	"darkseagreen":         0x8FBC8F,
	"darkslateblue":        0x483D8B,
	"darkslategray":        0x2F4F4F,
	"darkslategrey":        0x2F4F4F,
	"darkturquoise":        0x00CED1,
	"darkviolet":           0x9400D3,
	"deeppink":             0xFF1493,
	"deepskyblue":          0x00BFFF,
	"dimgray":              0x696969,
	"dimgrey":              0x696969,
	"dodgerblue":           0x1E90FF,
	"firebrick":            0xB22222,
	"floralwhite":          0xFFFAF0,
	"forestgreen":          0x228B22,
	"fuchsia":              0xFF00FF,
	"gainsboro":            0xDCDCDC,
	"ghostwhite":           0xF8F8FF,
	"gold":                 0xFFD700,
	"goldenrod":            0xDAA520,
	"gray":                 0x808080,
	"green":                0x008000,
	"greenyellow":          0xADFF2F,
	"grey":                 0x808080,
	"honeydew":             0xF0FFF0,
	"hotpink":              0xFF69B4,
	"indianred":            0xCD5C5C,
	"indigo":               0x4B0082,
	"ivory":                0xFFFFF0,
	"khaki":                0xF0E68C,
	"lavender":             0xE6E6FA,
	"lavenderblush":        0xFFF0F5,
	"lawngreen":            0x7CFC00,
	"lemonchiffon":         0xFFFACD,
	"lightblue":            0xADD8E6,
	"lightcoral":           0xF08080,
	"lightcyan":            0xE0FFFF,
	"lightgoldenrodyellow": 0xFAFAD2,
	"lightgray":            0xD3D3D3,
	"lightgreen":           0x90EE90,
	"lightgrey":            0xD3D3D3,
	"lightpink":            0xFFB6C1,
	"lightsalmon":          0xFFA07A,
	"lightseagreen":        0x20B2AA,
	"lightskyblue":         0x87CEFA,
	"lightslategray":       0x778899,
	"lightslategrey":       0x778899,
	"lightsteelblue":       0xB0C4DE,
	"lightyellow":          0xFFFFE0,
	"lime":                 0x00FF00,
	"limegreen":            0x32CD32,
	"linen":                0xFAF0E6,
	"magenta":              0xFF00FF,
	"maroon":               0x800000,
	"mediumaquamarine":     0x66CDAA,
	"mediumblue":           0x0000CD,
	"mediumorchid":         0xBA55D3,
	"mediumpurple":         0x9370DB,
	"mediumseagreen":       0x3CB371,
	"mediumslateblue":      0x7B68EE,
	"mediumspringgreen":    0x00FA9A,
	"mediumturquoise":      0x48D1CC,
	"mediumvioletred":      0xC71585,
	"midnightblue":         0x191970,
	"mintcream":            0xF5FFFA,
	"mistyrose":            0xFFE4E1,
	"moccasin":             0xFFE4B5,
	"navajowhite":          0xFFDEAD,
	"navy":                 0x000080,
	"oldlace":              0xFDF5E6,
	"olive":                0x808000,
	"olivedrab":            0x6B8E23,
	"orange":               0xFFA500,
	"orangered":            0xFF4500,
	"orchid":               0xDA70D6,
	"palegoldenrod":        0xEEE8AA,
	"palegreen":            0x98FB98,
	"paleturquoise":        0xAFEEEE,
	"palevioletred":        0xDB7093,
	"papayawhip":           0xFFEFD5,
	"peachpuff":            0xFFDAB9,
	"peru":                 0xCD853F,
	"pink":                 0xFFC0CB,
	"plum":                 0xDDA0DD,
	"powderblue":           0xB0E0E6,
	"purple":               0x800080,
	"rebeccapurple":        0x663399,
	"red":                  0xFF0000,
	"rosybrown":            0xBC8F8F,
	"royalblue":            0x4169E1,
	"saddlebrown":          0x8B4513,
	"salmon":               0xFA8072,
	"sandybrown":           0xF4A460,
	"seagreen":             0x2E8B57,
	"seashell":             0xFFF5EE,
	"sienna":               0xA0522D,
	"silver":               0xC0C0C0,
	"skyblue":              0x87CEEB,
	"slateblue":            0x6A5ACD,
	"slategray":            0x708090,
	"slategrey":            0x708090,
	"snow":                 0xFFFAFA,
	"springgreen":          0x00FF7F,
	"steelblue":            0x4682B4,
	"tan":                  0xD2B48C,
	"teal":                 0x008080,
	"thistle":              0xD8BFD8,
	"tomato":               0xFF6347,
	"turquoise":            0x40E0D0,
	"violet":               0xEE82EE,
	"wheat":                0xF5DEB3,
	"white":                0xFFFFFF,
	"whitesmoke":           0xF5F5F5,
	"yellow":               0xFFFF00,
	"yellowgreen":          0x9ACD32,
}

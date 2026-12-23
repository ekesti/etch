package svg

import (
	"fmt"
	"math"
	"strings"

	"ekesti.dev/etch/gfx/geom"
)

// Align specifies viewBox alignment within its destination viewport.
type Align uint8

const (
	AlignXMidYMid Align = iota
	AlignNone
	AlignXMinYMin
	AlignXMidYMin
	AlignXMaxYMin
	AlignXMinYMid
	AlignXMaxYMid
	AlignXMinYMax
	AlignXMidYMax
	AlignXMaxYMax
)

// MeetOrSlice controls aspect-preserving fitting inside a viewport.
type MeetOrSlice uint8

const (
	AspectMeet MeetOrSlice = iota
	AspectSlice
)

// ParsePreserveAspectRatio parses an SVG preserveAspectRatio attribute value.
func ParsePreserveAspectRatio(s string) (Align, MeetOrSlice, bool) {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return AlignXMidYMid, AspectMeet, false
	}
	idx := 0
	if fields[idx] == "defer" {
		idx++
		if idx >= len(fields) {
			return AlignXMidYMid, AspectMeet, false
		}
	}
	var align Align
	switch fields[idx] {
	case "none":
		return AlignNone, AspectMeet, true
	case "xMinYMin":
		align = AlignXMinYMin
	case "xMidYMin":
		align = AlignXMidYMin
	case "xMaxYMin":
		align = AlignXMaxYMin
	case "xMinYMid":
		align = AlignXMinYMid
	case "xMidYMid":
		align = AlignXMidYMid
	case "xMaxYMid":
		align = AlignXMaxYMid
	case "xMinYMax":
		align = AlignXMinYMax
	case "xMidYMax":
		align = AlignXMidYMax
	case "xMaxYMax":
		align = AlignXMaxYMax
	default:
		return AlignXMidYMid, AspectMeet, false
	}
	mos := AspectMeet
	if idx+1 < len(fields) && fields[idx+1] == "slice" {
		mos = AspectSlice
	}
	return align, mos, true
}

// ViewBoxTransform computes the 2D affine matrix mapping vb into dst according
// to align and mos.
func ViewBoxTransform(vb, dst geom.RectF, align Align, mos MeetOrSlice) geom.Transform2D {
	if vb.W <= 0 || vb.H <= 0 || dst.W <= 0 || dst.H <= 0 {
		return geom.Identity()
	}
	sx := float32(dst.W / vb.W)
	sy := float32(dst.H / vb.H)
	if align == AlignNone {
		tx := float32(dst.X) - float32(vb.X)*sx
		ty := float32(dst.Y) - float32(vb.Y)*sy
		return geom.Transform2D{sx, 0, 0, sy, tx, ty}
	}
	scale := min(sx, sy)
	if mos == AspectSlice {
		scale = max(sx, sy)
	}
	ax, ay := alignFactors(align)
	ox := float32(dst.X) + (float32(dst.W)-float32(vb.W)*scale)*ax - float32(vb.X)*scale
	oy := float32(dst.Y) + (float32(dst.H)-float32(vb.H)*scale)*ay - float32(vb.Y)*scale
	return geom.Transform2D{scale, 0, 0, scale, ox, oy}
}

func alignFactors(a Align) (float32, float32) {
	switch a {
	case AlignXMinYMin:
		return 0, 0
	case AlignXMidYMin:
		return 0.5, 0
	case AlignXMaxYMin:
		return 1, 0
	case AlignXMinYMid:
		return 0, 0.5
	case AlignXMaxYMid:
		return 1, 0.5
	case AlignXMinYMax:
		return 0, 1
	case AlignXMidYMax:
		return 0.5, 1
	case AlignXMaxYMax:
		return 1, 1
	default:
		return 0.5, 0.5
	}
}

func scaleTransform(sx, sy float32) geom.Transform2D {
	return geom.Transform2D{sx, 0, 0, sy, 0, 0}
}

func rotateTransform(rad float32) geom.Transform2D {
	s, c := math.Sincos(float64(rad))
	return geom.Transform2D{float32(c), float32(s), float32(-s), float32(c), 0, 0}
}

func applyTransformPt(m geom.Transform2D, x, y float32) (float32, float32) {
	return m[0]*x + m[2]*y + m[4], m[1]*x + m[3]*y + m[5]
}

func isIdentityTransform(m geom.Transform2D) bool {
	return m == geom.Transform2D{1, 0, 0, 1, 0, 0} || m == (geom.Transform2D{})
}

func isFiniteTransform(m geom.Transform2D) bool {
	for _, v := range m {
		if !finiteF32(float64(v)) {
			return false
		}
	}
	return true
}

func transformScale(m geom.Transform2D) float32 {
	sx := float32(math.Hypot(float64(m[0]), float64(m[1])))
	sy := float32(math.Hypot(float64(m[2]), float64(m[3])))
	avg := 0.5 * (sx + sy)
	if avg <= 1e-4 {
		return 1
	}
	return avg
}

// ParseTransform parses an SVG transform attribute string such as
// "translate(10 20) rotate(45 12 12) scale(2)".
func ParseTransform(s string) (geom.Transform2D, error) {
	out := geom.Identity()
	p := svgParser{s: s}
	for {
		p.skipArgSep(true)
		if p.pos >= len(p.s) {
			break
		}
		nameStart := p.pos
		for p.pos < len(p.s) {
			ch := p.s[p.pos]
			if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') {
				p.pos++
			} else {
				break
			}
		}
		if p.pos == nameStart {
			return geom.Identity(), fmt.Errorf("svg transform: unexpected %q at offset %d", p.s[p.pos], p.pos)
		}
		name := p.s[nameStart:p.pos]
		p.skipWSP()
		if p.pos >= len(p.s) || p.s[p.pos] != '(' {
			return geom.Identity(), fmt.Errorf("svg transform: expected '(' after %q at offset %d", name, p.pos)
		}
		p.pos++

		var args [6]float64
		n := 0
		for {
			p.skipWSP()
			if p.pos >= len(p.s) {
				return geom.Identity(), fmt.Errorf("svg transform: unterminated %s(", name)
			}
			if p.s[p.pos] == ')' {
				p.pos++
				break
			}
			if n >= len(args) {
				return geom.Identity(), fmt.Errorf("svg transform: too many args in %s()", name)
			}
			v, err := p.readFloat(n > 0)
			if err != nil {
				return geom.Identity(), err
			}
			args[n] = v
			n++
		}

		var m geom.Transform2D
		switch name {
		case "matrix":
			if n != 6 {
				return geom.Identity(), fmt.Errorf("svg transform: matrix expects 6 args, got %d", n)
			}
			m = geom.Transform2D{float32(args[0]), float32(args[1]), float32(args[2]), float32(args[3]), float32(args[4]), float32(args[5])}
		case "translate":
			if n != 1 && n != 2 {
				return geom.Identity(), fmt.Errorf("svg transform: translate expects 1..2 args, got %d", n)
			}
			ty := float32(0)
			if n == 2 {
				ty = float32(args[1])
			}
			m = geom.Translate(float32(args[0]), ty)
		case "scale":
			if n != 1 && n != 2 {
				return geom.Identity(), fmt.Errorf("svg transform: scale expects 1..2 args, got %d", n)
			}
			sx := float32(args[0])
			sy := sx
			if n == 2 {
				sy = float32(args[1])
			}
			m = scaleTransform(sx, sy)
		case "rotate":
			if n != 1 && n != 3 {
				return geom.Identity(), fmt.Errorf("svg transform: rotate expects 1 or 3 args, got %d", n)
			}
			rad := float32(math.Mod(args[0], 360.0) * math.Pi / 180.0)
			m = rotateTransform(rad)
			if n == 3 {
				cx, cy := float32(args[1]), float32(args[2])
				m = geom.Translate(cx, cy).Mul(m.Mul(geom.Translate(-cx, -cy)))
			}
		case "skewX":
			if n != 1 {
				return geom.Identity(), fmt.Errorf("svg transform: skewX expects 1 arg, got %d", n)
			}
			t := math.Tan(math.Mod(args[0], 360.0) * math.Pi / 180.0)
			if !finiteF32(t) {
				return geom.Identity(), fmt.Errorf("svg transform: non-finite skewX(%v)", args[0])
			}
			m = geom.Transform2D{1, 0, float32(t), 1, 0, 0}
		case "skewY":
			if n != 1 {
				return geom.Identity(), fmt.Errorf("svg transform: skewY expects 1 arg, got %d", n)
			}
			t := math.Tan(math.Mod(args[0], 360.0) * math.Pi / 180.0)
			if !finiteF32(t) {
				return geom.Identity(), fmt.Errorf("svg transform: non-finite skewY(%v)", args[0])
			}
			m = geom.Transform2D{1, float32(t), 0, 1, 0, 0}
		default:
			return geom.Identity(), fmt.Errorf("svg transform: unknown function %q", name)
		}
		if !isFiniteTransform(m) {
			return geom.Identity(), fmt.Errorf("svg transform: non-finite %s()", name)
		}
		next := out.Mul(m)
		if !isFiniteTransform(next) {
			return geom.Identity(), fmt.Errorf("svg transform: matrix overflow after %s()", name)
		}
		out = next
	}
	return out, nil
}

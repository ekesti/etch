// Package svg implements a pure-Go, zero-dependency SVG parser and compiler
// targeting Etch's L0 vector pipeline (gfx/geom, gfx/text).
package svg

import (
	"fmt"
	"math"
	"strconv"

	"ekesti.dev/etch/gfx/geom"
)

// PathOp identifies an SVG/vector path command.
type PathOp uint8

const (
	PathMove PathOp = iota
	PathLine
	PathQuad
	PathCubic
	PathClose
)

// PathCmd is one path segment in local DIPs.
type PathCmd struct {
	Op     PathOp
	X0, Y0 float32
	X1, Y1 float32
	X2, Y2 float32
}

// FillRule selects non-zero winding vs even-odd fill coverage.
type FillRule uint8

const (
	FillNonZero FillRule = iota
	FillEvenOdd
)

// Path stores immutable compiled vector path commands, tight local bounds, and a 64-bit
// geometric hash for O(1) curve-table interning.
type Path struct {
	cmds   []PathCmd
	bounds geom.RectF
	hash   uint64
}

// Empty reports whether p contains no path commands.
func (p Path) Empty() bool { return len(p.cmds) == 0 }

// Len returns the number of path commands in p.
func (p Path) Len() int { return len(p.cmds) }

// At returns the i-th path command in p.
func (p Path) At(i int) PathCmd { return p.cmds[i] }

// Bounds returns the tight control-point bounding box of p in local DIPs.
func (p Path) Bounds() geom.RectF { return p.bounds }

// Hash returns the 64-bit geometric content hash of p for curve-table interning.
func (p Path) Hash() uint64 { return p.hash }

// ExpandStroke expands a stroked Path into a filled contour Path.
func (p Path) ExpandStroke(st StrokeStyle) Path {
	if len(p.cmds) == 0 {
		return Path{}
	}
	cmds := ExpandStroke(p.cmds, st)
	if len(cmds) == 0 {
		return Path{}
	}
	return WrapPath(cmds)
}

// WrapPath constructs an immutable Path with precomputed bounds and geometric hash.
func WrapPath(cmds []PathCmd) Path {
	if len(cmds) == 0 {
		return Path{}
	}
	return Path{
		cmds:   cmds,
		bounds: PathBounds(cmds),
		hash:   hashPathCmds(cmds),
	}
}

func hashPathCmds(cmds []PathCmd) uint64 {
	const (
		offset = uint64(14695981039346656037)
		prime  = uint64(1099511628211)
	)
	h := offset ^ uint64(len(cmds))
	mix := func(v uint32) {
		h ^= uint64(v)
		h *= prime
	}
	for _, c := range cmds {
		mix(uint32(c.Op))
		switch c.Op {
		case PathMove, PathLine:
			mix(math.Float32bits(c.X0))
			mix(math.Float32bits(c.Y0))
		case PathQuad:
			mix(math.Float32bits(c.X0))
			mix(math.Float32bits(c.Y0))
			mix(math.Float32bits(c.X1))
			mix(math.Float32bits(c.Y1))
		case PathCubic:
			mix(math.Float32bits(c.X0))
			mix(math.Float32bits(c.Y0))
			mix(math.Float32bits(c.X1))
			mix(math.Float32bits(c.Y1))
			mix(math.Float32bits(c.X2))
			mix(math.Float32bits(c.Y2))
		}
	}
	if h == 0 {
		h = 1
	}
	return h
}

func finiteF32(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && math.Abs(v) <= math.MaxFloat32
}

// PathBounds returns the tight control-point bounding box of cmds.
func PathBounds(cmds []PathCmd) geom.RectF {
	if len(cmds) == 0 {
		return geom.RectF{}
	}
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	addPt := func(x, y float32) {
		fx, fy := float64(x), float64(y)
		if math.IsNaN(fx) || math.IsInf(fx, 0) || math.IsNaN(fy) || math.IsInf(fy, 0) {
			return
		}
		if fx < minX {
			minX = fx
		}
		if fx > maxX {
			maxX = fx
		}
		if fy < minY {
			minY = fy
		}
		if fy > maxY {
			maxY = fy
		}
	}
	for _, c := range cmds {
		switch c.Op {
		case PathMove, PathLine:
			addPt(c.X0, c.Y0)
		case PathQuad:
			addPt(c.X0, c.Y0)
			addPt(c.X1, c.Y1)
		case PathCubic:
			addPt(c.X0, c.Y0)
			addPt(c.X1, c.Y1)
			addPt(c.X2, c.Y2)
		}
	}
	if math.IsInf(minX, 1) {
		return geom.RectF{}
	}
	return geom.RectF{X: minX, Y: minY, W: maxX - minX, H: maxY - minY}
}

// PathBuilder accumulates vector PathCmds.
type PathBuilder struct {
	cmds []PathCmd
}

func (b *PathBuilder) MoveTo(x, y float32) {
	b.cmds = append(b.cmds, PathCmd{Op: PathMove, X0: x, Y0: y})
}

func (b *PathBuilder) LineTo(x, y float32) {
	b.cmds = append(b.cmds, PathCmd{Op: PathLine, X0: x, Y0: y})
}

func (b *PathBuilder) QuadTo(cx, cy, x, y float32) {
	b.cmds = append(b.cmds, PathCmd{Op: PathQuad, X0: cx, Y0: cy, X1: x, Y1: y})
}

func (b *PathBuilder) CubicTo(c1x, c1y, c2x, c2y, x, y float32) {
	b.cmds = append(b.cmds, PathCmd{Op: PathCubic, X0: c1x, Y0: c1y, X1: c2x, Y1: c2y, X2: x, Y2: y})
}

func (b *PathBuilder) Close() {
	b.cmds = append(b.cmds, PathCmd{Op: PathClose})
}

func (b *PathBuilder) Rect(x, y, w, h float32) {
	if w <= 0 || h <= 0 {
		return
	}
	b.MoveTo(x, y)
	b.LineTo(x+w, y)
	b.LineTo(x+w, y+h)
	b.LineTo(x, y+h)
	b.Close()
}

func (b *PathBuilder) Circle(cx, cy, r float32) {
	if r <= 0 {
		return
	}
	const k = float32(0.5522847498)
	kr := k * r
	b.MoveTo(cx+r, cy)
	b.CubicTo(cx+r, cy+kr, cx+kr, cy+r, cx, cy+r)
	b.CubicTo(cx-kr, cy+r, cx-r, cy+kr, cx-r, cy)
	b.CubicTo(cx-r, cy-kr, cx-kr, cy-r, cx, cy-r)
	b.CubicTo(cx+kr, cy-r, cx+r, cy-kr, cx+r, cy)
	b.Close()
}

func (b *PathBuilder) Commands() []PathCmd { return b.cmds }

// Build returns an immutable Path containing the accumulated commands.
func (b *PathBuilder) Build() Path { return WrapPath(b.cmds) }

// ParsePath parses an SVG 1.1 path data string (d attribute) into PathCmds.
func ParsePath(d string) ([]PathCmd, error) {
	p := svgParser{s: d}
	p.skipWSP()
	if p.pos >= len(p.s) {
		return nil, nil
	}

	var pb PathBuilder
	var curX, curY float64
	var startX, startY float64
	var lastCX, lastCY float64
	var lastCmd byte
	hasStart := false
	justClosed := false
	ensureSubpath := func() {
		if justClosed {
			pb.MoveTo(float32(startX), float32(startY))
			justClosed = false
		}
	}

	for {
		p.skipWSP()
		if p.pos >= len(p.s) {
			break
		}
		cmd := p.s[p.pos]
		if !isSVGCommand(cmd) {
			return nil, fmt.Errorf("svg path: unexpected character %q at offset %d", cmd, p.pos)
		}
		p.pos++

		if !hasStart && cmd != 'M' && cmd != 'm' {
			return nil, fmt.Errorf("svg path: path must begin with M or m (got %q at offset %d)", cmd, p.pos-1)
		}

		switch cmd {
		case 'Z', 'z':
			p.skipWSP()
			if p.pos < len(p.s) && !isSVGCommand(p.s[p.pos]) {
				return nil, fmt.Errorf("svg path: unexpected token %q after %c at offset %d", p.s[p.pos], cmd, p.pos)
			}
			if !justClosed {
				pb.Close()
				curX, curY = startX, startY
				justClosed = true
			}
			lastCmd = 'Z'

		case 'M', 'm':
			rel := cmd == 'm'
			x, err := p.readFloat(false)
			if err != nil {
				return nil, err
			}
			y, err := p.readFloat(true)
			if err != nil {
				return nil, err
			}
			if rel && hasStart {
				x += curX
				y += curY
			}
			if !finiteF32(x) || !finiteF32(y) {
				return nil, fmt.Errorf("svg path: coordinate overflow in %c", cmd)
			}
			justClosed = false
			pb.MoveTo(float32(x), float32(y))
			curX, curY = x, y
			startX, startY = x, y
			hasStart = true
			lastCmd = 'M'

			for {
				more, err := p.moreNumbers()
				if err != nil {
					return nil, err
				}
				if !more {
					break
				}
				lx, err := p.readFloat(false)
				if err != nil {
					return nil, err
				}
				ly, err := p.readFloat(true)
				if err != nil {
					return nil, err
				}
				if rel {
					lx += curX
					ly += curY
				}
				if !finiteF32(lx) || !finiteF32(ly) {
					return nil, fmt.Errorf("svg path: coordinate overflow in %c", cmd)
				}
				pb.LineTo(float32(lx), float32(ly))
				curX, curY = lx, ly
				lastCmd = 'L'
			}

		case 'L', 'l':
			rel := cmd == 'l'
			first := true
			for {
				if !first {
					more, err := p.moreNumbers()
					if err != nil {
						return nil, err
					}
					if !more {
						break
					}
				}
				x, err := p.readFloat(!first)
				if err != nil {
					return nil, err
				}
				y, err := p.readFloat(true)
				if err != nil {
					return nil, err
				}
				if rel {
					x += curX
					y += curY
				}
				if !finiteF32(x) || !finiteF32(y) {
					return nil, fmt.Errorf("svg path: coordinate overflow in %c", cmd)
				}
				ensureSubpath()
				pb.LineTo(float32(x), float32(y))
				curX, curY = x, y
				lastCmd = 'L'
				first = false
			}

		case 'H', 'h':
			rel := cmd == 'h'
			first := true
			for {
				if !first {
					more, err := p.moreNumbers()
					if err != nil {
						return nil, err
					}
					if !more {
						break
					}
				}
				x, err := p.readFloat(!first)
				if err != nil {
					return nil, err
				}
				if rel {
					x += curX
				}
				if !finiteF32(x) {
					return nil, fmt.Errorf("svg path: coordinate overflow in %c", cmd)
				}
				ensureSubpath()
				pb.LineTo(float32(x), float32(curY))
				curX = x
				lastCmd = 'H'
				first = false
			}

		case 'V', 'v':
			rel := cmd == 'v'
			first := true
			for {
				if !first {
					more, err := p.moreNumbers()
					if err != nil {
						return nil, err
					}
					if !more {
						break
					}
				}
				y, err := p.readFloat(!first)
				if err != nil {
					return nil, err
				}
				if rel {
					y += curY
				}
				if !finiteF32(y) {
					return nil, fmt.Errorf("svg path: coordinate overflow in %c", cmd)
				}
				ensureSubpath()
				pb.LineTo(float32(curX), float32(y))
				curY = y
				lastCmd = 'V'
				first = false
			}

		case 'C', 'c':
			rel := cmd == 'c'
			first := true
			for {
				if !first {
					more, err := p.moreNumbers()
					if err != nil {
						return nil, err
					}
					if !more {
						break
					}
				}
				c1x, err := p.readFloat(!first)
				if err != nil {
					return nil, err
				}
				c1y, err := p.readFloat(true)
				if err != nil {
					return nil, err
				}
				c2x, err := p.readFloat(true)
				if err != nil {
					return nil, err
				}
				c2y, err := p.readFloat(true)
				if err != nil {
					return nil, err
				}
				x, err := p.readFloat(true)
				if err != nil {
					return nil, err
				}
				y, err := p.readFloat(true)
				if err != nil {
					return nil, err
				}
				if rel {
					c1x += curX
					c1y += curY
					c2x += curX
					c2y += curY
					x += curX
					y += curY
				}
				if !finiteF32(c1x) || !finiteF32(c1y) || !finiteF32(c2x) || !finiteF32(c2y) || !finiteF32(x) || !finiteF32(y) {
					return nil, fmt.Errorf("svg path: coordinate overflow in %c", cmd)
				}
				ensureSubpath()
				pb.CubicTo(float32(c1x), float32(c1y), float32(c2x), float32(c2y), float32(x), float32(y))
				lastCX, lastCY = c2x, c2y
				curX, curY = x, y
				lastCmd = 'C'
				first = false
			}

		case 'S', 's':
			rel := cmd == 's'
			first := true
			for {
				if !first {
					more, err := p.moreNumbers()
					if err != nil {
						return nil, err
					}
					if !more {
						break
					}
				}
				c2x, err := p.readFloat(!first)
				if err != nil {
					return nil, err
				}
				c2y, err := p.readFloat(true)
				if err != nil {
					return nil, err
				}
				x, err := p.readFloat(true)
				if err != nil {
					return nil, err
				}
				y, err := p.readFloat(true)
				if err != nil {
					return nil, err
				}
				c1x, c1y := curX, curY
				if lastCmd == 'C' || lastCmd == 'S' {
					c1x = 2*curX - lastCX
					c1y = 2*curY - lastCY
				}
				if rel {
					c2x += curX
					c2y += curY
					x += curX
					y += curY
				}
				if !finiteF32(c1x) || !finiteF32(c1y) || !finiteF32(c2x) || !finiteF32(c2y) || !finiteF32(x) || !finiteF32(y) {
					return nil, fmt.Errorf("svg path: coordinate overflow in %c", cmd)
				}
				ensureSubpath()
				pb.CubicTo(float32(c1x), float32(c1y), float32(c2x), float32(c2y), float32(x), float32(y))
				lastCX, lastCY = c2x, c2y
				curX, curY = x, y
				lastCmd = 'S'
				first = false
			}

		case 'Q', 'q':
			rel := cmd == 'q'
			first := true
			for {
				if !first {
					more, err := p.moreNumbers()
					if err != nil {
						return nil, err
					}
					if !more {
						break
					}
				}
				cx, err := p.readFloat(!first)
				if err != nil {
					return nil, err
				}
				cy, err := p.readFloat(true)
				if err != nil {
					return nil, err
				}
				x, err := p.readFloat(true)
				if err != nil {
					return nil, err
				}
				y, err := p.readFloat(true)
				if err != nil {
					return nil, err
				}
				if rel {
					cx += curX
					cy += curY
					x += curX
					y += curY
				}
				if !finiteF32(cx) || !finiteF32(cy) || !finiteF32(x) || !finiteF32(y) {
					return nil, fmt.Errorf("svg path: coordinate overflow in %c", cmd)
				}
				ensureSubpath()
				pb.QuadTo(float32(cx), float32(cy), float32(x), float32(y))
				lastCX, lastCY = cx, cy
				curX, curY = x, y
				lastCmd = 'Q'
				first = false
			}

		case 'T', 't':
			rel := cmd == 't'
			first := true
			for {
				if !first {
					more, err := p.moreNumbers()
					if err != nil {
						return nil, err
					}
					if !more {
						break
					}
				}
				x, err := p.readFloat(!first)
				if err != nil {
					return nil, err
				}
				y, err := p.readFloat(true)
				if err != nil {
					return nil, err
				}
				cx, cy := curX, curY
				if lastCmd == 'Q' || lastCmd == 'T' {
					cx = 2*curX - lastCX
					cy = 2*curY - lastCY
				}
				if rel {
					x += curX
					y += curY
				}
				if !finiteF32(cx) || !finiteF32(cy) || !finiteF32(x) || !finiteF32(y) {
					return nil, fmt.Errorf("svg path: coordinate overflow in %c", cmd)
				}
				ensureSubpath()
				pb.QuadTo(float32(cx), float32(cy), float32(x), float32(y))
				lastCX, lastCY = cx, cy
				curX, curY = x, y
				lastCmd = 'T'
				first = false
			}

		case 'A', 'a':
			rel := cmd == 'a'
			first := true
			for {
				if !first {
					more, err := p.moreNumbers()
					if err != nil {
						return nil, err
					}
					if !more {
						break
					}
				}
				rx, err := p.readFloat(!first)
				if err != nil {
					return nil, err
				}
				ry, err := p.readFloat(true)
				if err != nil {
					return nil, err
				}
				rotDeg, err := p.readFloat(true)
				if err != nil {
					return nil, err
				}
				largeArc, err := p.readFlag(true)
				if err != nil {
					return nil, err
				}
				sweep, err := p.readFlag(true)
				if err != nil {
					return nil, err
				}
				x, err := p.readFloat(true)
				if err != nil {
					return nil, err
				}
				y, err := p.readFloat(true)
				if err != nil {
					return nil, err
				}
				if rel {
					x += curX
					y += curY
				}
				if !finiteF32(x) || !finiteF32(y) {
					return nil, fmt.Errorf("svg path: coordinate overflow in %c", cmd)
				}
				if x != curX || y != curY {
					ensureSubpath()
					arcToCubics(&pb, curX, curY, rx, ry, rotDeg, largeArc, sweep, x, y)
				}
				curX, curY = x, y
				lastCmd = 'A'
				first = false
			}
		}
	}

	cmds := pb.Commands()
	if len(cmds) == 0 {
		return nil, nil
	}
	return cmds, nil
}

// MustParsePath parses d with ParsePath and panics if d is invalid.
func MustParsePath(d string) []PathCmd {
	cmds, err := ParsePath(d)
	if err != nil {
		panic(fmt.Sprintf("svg.MustParsePath: %v", err))
	}
	return cmds
}

// RectPath converts an SVG <rect> with optional corner radii into PathCmds.
func RectPath(x, y, w, h, rx, ry float32) []PathCmd {
	if w <= 0 || h <= 0 {
		return nil
	}
	if rx < 0 && ry < 0 {
		rx, ry = 0, 0
	} else if rx < 0 {
		rx = max(ry, 0)
	} else if ry < 0 {
		ry = max(rx, 0)
	}
	rx = min(max(rx, 0), w*0.5)
	ry = min(max(ry, 0), h*0.5)

	var pb PathBuilder
	if rx == 0 || ry == 0 {
		pb.Rect(x, y, w, h)
		return pb.Commands()
	}

	const k = float32(0.5522847498)
	kx, ky := k*rx, k*ry
	pb.MoveTo(x+rx, y)
	pb.LineTo(x+w-rx, y)
	pb.CubicTo(x+w-rx+kx, y, x+w, y+ry-ky, x+w, y+ry)
	pb.LineTo(x+w, y+h-ry)
	pb.CubicTo(x+w, y+h-ry+ky, x+w-rx+kx, y+h, x+w-rx, y+h)
	pb.LineTo(x+rx, y+h)
	pb.CubicTo(x+rx-kx, y+h, x, y+h-ry+ky, x, y+h-ry)
	pb.LineTo(x, y+ry)
	pb.CubicTo(x, y+ry-ky, x+rx-kx, y, x+rx, y)
	pb.Close()
	return pb.Commands()
}

// CirclePath converts an SVG <circle> into 4 cubic Bezier segments.
func CirclePath(cx, cy, r float32) []PathCmd {
	if r <= 0 {
		return nil
	}
	var pb PathBuilder
	pb.Circle(cx, cy, r)
	return pb.Commands()
}

// EllipsePath converts an SVG <ellipse> into 4 cubic Bezier segments.
func EllipsePath(cx, cy, rx, ry float32) []PathCmd {
	if rx <= 0 || ry <= 0 {
		return nil
	}
	const k = float32(0.5522847498)
	kx, ky := k*rx, k*ry
	var pb PathBuilder
	pb.MoveTo(cx+rx, cy)
	pb.CubicTo(cx+rx, cy+ky, cx+kx, cy+ry, cx, cy+ry)
	pb.CubicTo(cx-kx, cy+ry, cx-rx, cy+ky, cx-rx, cy)
	pb.CubicTo(cx-rx, cy-ky, cx-kx, cy-ry, cx, cy-ry)
	pb.CubicTo(cx+kx, cy-ry, cx+rx, cy-ky, cx+rx, cy)
	pb.Close()
	return pb.Commands()
}

// LinePath converts an SVG <line> into MoveTo + LineTo.
func LinePath(x1, y1, x2, y2 float32) []PathCmd {
	var pb PathBuilder
	pb.MoveTo(x1, y1)
	pb.LineTo(x2, y2)
	return pb.Commands()
}

// PolyPath converts an SVG <polyline> (closed=false) or <polygon> (closed=true) points list.
func PolyPath(points string, closed bool) ([]PathCmd, error) {
	p := svgParser{s: points}
	var pb PathBuilder
	count := 0
	for {
		p.skipArgSep(count > 0)
		if p.pos >= len(p.s) {
			break
		}
		x, err := p.readFloat(false)
		if err != nil {
			return nil, err
		}
		y, err := p.readFloat(true)
		if err != nil {
			return nil, err
		}
		if count == 0 {
			pb.MoveTo(float32(x), float32(y))
		} else {
			pb.LineTo(float32(x), float32(y))
		}
		count++
	}
	if count == 0 {
		return nil, nil
	}
	if closed {
		pb.Close()
	}
	return pb.Commands(), nil
}

type svgParser struct {
	s   string
	pos int
}

func (p *svgParser) skipWSP() {
	for p.pos < len(p.s) {
		switch p.s[p.pos] {
		case ' ', '\t', '\r', '\n', '\f', '\v':
			p.pos++
		default:
			return
		}
	}
}

func (p *svgParser) skipArgSep(allowComma bool) {
	p.skipWSP()
	if allowComma && p.pos < len(p.s) && p.s[p.pos] == ',' {
		p.pos++
		p.skipWSP()
	}
}

func (p *svgParser) moreNumbers() (bool, error) {
	p.skipWSP()
	if p.pos >= len(p.s) {
		return false, nil
	}
	if p.s[p.pos] == ',' {
		p.pos++
		p.skipWSP()
		if p.pos >= len(p.s) || !isNumberStart(p.s[p.pos]) {
			return false, fmt.Errorf("svg path: expected number after ',' at offset %d", p.pos)
		}
		return true, nil
	}
	return isNumberStart(p.s[p.pos]), nil
}

func (p *svgParser) readFlag(allowComma bool) (bool, error) {
	p.skipArgSep(allowComma)
	if p.pos >= len(p.s) {
		return false, fmt.Errorf("svg path: unexpected end of input expecting arc flag at offset %d", p.pos)
	}
	switch p.s[p.pos] {
	case '0':
		p.pos++
		return false, nil
	case '1':
		p.pos++
		return true, nil
	default:
		return false, fmt.Errorf("svg path: invalid arc flag %q at offset %d", p.s[p.pos], p.pos)
	}
}

func (p *svgParser) readFloat(allowComma bool) (float64, error) {
	p.skipArgSep(allowComma)
	if p.pos >= len(p.s) {
		return 0, fmt.Errorf("svg path: unexpected end of input expecting number at offset %d", p.pos)
	}
	start := p.pos
	if p.s[p.pos] == '+' || p.s[p.pos] == '-' {
		p.pos++
	}
	hasDigits := false
	for p.pos < len(p.s) && p.s[p.pos] >= '0' && p.s[p.pos] <= '9' {
		p.pos++
		hasDigits = true
	}
	if p.pos < len(p.s) && p.s[p.pos] == '.' {
		p.pos++
		for p.pos < len(p.s) && p.s[p.pos] >= '0' && p.s[p.pos] <= '9' {
			p.pos++
			hasDigits = true
		}
	}
	if !hasDigits {
		return 0, fmt.Errorf("svg path: expected number at offset %d", start)
	}
	if p.pos < len(p.s) && (p.s[p.pos] == 'e' || p.s[p.pos] == 'E') {
		p.pos++
		if p.pos < len(p.s) && (p.s[p.pos] == '+' || p.s[p.pos] == '-') {
			p.pos++
		}
		expStart := p.pos
		for p.pos < len(p.s) && p.s[p.pos] >= '0' && p.s[p.pos] <= '9' {
			p.pos++
		}
		if p.pos == expStart {
			return 0, fmt.Errorf("svg path: invalid exponent in number at offset %d", start)
		}
	}
	v, err := strconv.ParseFloat(p.s[start:p.pos], 64)
	if err != nil || !finiteF32(v) {
		return 0, fmt.Errorf("svg path: invalid number %q at offset %d", p.s[start:p.pos], start)
	}
	return v, nil
}

func isNumberStart(b byte) bool {
	return (b >= '0' && b <= '9') || b == '+' || b == '-' || b == '.'
}

func isSVGCommand(b byte) bool {
	switch b {
	case 'M', 'm', 'L', 'l', 'H', 'h', 'V', 'v',
		'C', 'c', 'S', 's', 'Q', 'q', 'T', 't',
		'A', 'a', 'Z', 'z':
		return true
	default:
		return false
	}
}

func arcToCubics(pb *PathBuilder, x1, y1, rx, ry, rotDeg float64, largeArc, sweep bool, x2, y2 float64) {
	if x1 == x2 && y1 == y2 {
		return
	}
	if !finiteF32(x1) || !finiteF32(y1) || !finiteF32(x2) || !finiteF32(y2) {
		return
	}
	if math.IsNaN(rx) || math.IsInf(rx, 0) || math.IsNaN(ry) || math.IsInf(ry, 0) || math.IsNaN(rotDeg) || math.IsInf(rotDeg, 0) {
		pb.LineTo(float32(x2), float32(y2))
		return
	}
	rx = math.Abs(rx)
	ry = math.Abs(ry)
	if rx <= 1e-12 || ry <= 1e-12 {
		pb.LineTo(float32(x2), float32(y2))
		return
	}

	phi := math.Mod(rotDeg, 360.0) * (math.Pi / 180.0)
	sinPhi, cosPhi := math.Sincos(phi)

	dx2 := (x1 - x2) * 0.5
	dy2 := (y1 - y2) * 0.5
	x1p := cosPhi*dx2 + sinPhi*dy2
	y1p := -sinPhi*dx2 + cosPhi*dy2

	// Normalize by radii before squaring so extreme rx/ry never overflow/underflow rx^2*ry^2.
	u := x1p / rx
	v := y1p / ry
	r2 := u*u + v*v
	if math.IsNaN(r2) || math.IsInf(r2, 0) || r2 == 0 {
		pb.LineTo(float32(x2), float32(y2))
		return
	}
	if r2 > 1 {
		s := math.Sqrt(r2)
		rx *= s
		ry *= s
		if math.IsNaN(rx) || math.IsInf(rx, 0) || math.IsNaN(ry) || math.IsInf(ry, 0) {
			pb.LineTo(float32(x2), float32(y2))
			return
		}
		u /= s
		v /= s
		r2 = 1
	}

	kSq := (1.0 - r2) / r2
	if kSq < 0 {
		kSq = 0
	}
	k := math.Sqrt(kSq)
	if largeArc == sweep {
		k = -k
	}
	cxp := k * (rx * v)
	cyp := -k * (ry * u)

	cx := cosPhi*cxp - sinPhi*cyp + (x1+x2)*0.5
	cy := sinPhi*cxp + cosPhi*cyp + (y1+y2)*0.5
	if math.IsNaN(cx) || math.IsInf(cx, 0) || math.IsNaN(cy) || math.IsInf(cy, 0) {
		pb.LineTo(float32(x2), float32(y2))
		return
	}

	v1x := (x1p - cxp) / rx
	v1y := (y1p - cyp) / ry
	v2x := (-x1p - cxp) / rx
	v2y := (-y1p - cyp) / ry

	theta1 := math.Atan2(v1y, v1x)
	dTheta := math.Atan2(v1x*v2y-v1y*v2x, v1x*v2x+v1y*v2y)
	if !sweep && dTheta > 0 {
		dTheta -= 2 * math.Pi
	} else if sweep && dTheta < 0 {
		dTheta += 2 * math.Pi
	}

	segs := int(math.Ceil(math.Abs(dTheta) / (math.Pi * 0.5)))
	if segs < 1 {
		segs = 1
	}
	delta := dTheta / float64(segs)
	alpha := (4.0 / 3.0) * math.Tan(delta*0.25)

	var cubics [4]PathCmd
	for i := range segs {
		t1 := theta1 + float64(i)*delta
		t2 := t1 + delta
		sin1, cos1 := math.Sincos(t1)
		sin2, cos2 := math.Sincos(t2)

		q1x := cos1 - alpha*sin1
		q1y := sin1 + alpha*cos1
		q2x := cos2 + alpha*sin2
		q2y := sin2 - alpha*cos2

		c1x := cx + cosPhi*(rx*q1x) - sinPhi*(ry*q1y)
		c1y := cy + sinPhi*(rx*q1x) + cosPhi*(ry*q1y)
		c2x := cx + cosPhi*(rx*q2x) - sinPhi*(ry*q2y)
		c2y := cy + sinPhi*(rx*q2x) + cosPhi*(ry*q2y)

		ex, ey := x2, y2
		if i < segs-1 {
			ex = cx + cosPhi*(rx*cos2) - sinPhi*(ry*sin2)
			ey = cy + sinPhi*(rx*cos2) + cosPhi*(ry*sin2)
		}
		if !finiteF32(c1x) || !finiteF32(c1y) || !finiteF32(c2x) || !finiteF32(c2y) || !finiteF32(ex) || !finiteF32(ey) {
			pb.LineTo(float32(x2), float32(y2))
			return
		}
		cubics[i] = PathCmd{
			Op: PathCubic,
			X0: float32(c1x), Y0: float32(c1y),
			X1: float32(c2x), Y1: float32(c2y),
			X2: float32(ex), Y2: float32(ey),
		}
	}
	for i := range segs {
		c := cubics[i]
		pb.CubicTo(c.X0, c.Y0, c.X1, c.Y1, c.X2, c.Y2)
	}
}

package svg

import (
	"math"
)

// LineCap selects how open stroke endpoints are terminated.
type LineCap uint8

const (
	CapButt LineCap = iota
	CapRound
	CapSquare
)

// LineJoin selects how stroke polyline corners are joined.
type LineJoin uint8

const (
	JoinMiter LineJoin = iota
	JoinRound
	JoinBevel
)

// StrokeStyle configures SVG stroke geometry expansion.
type StrokeStyle struct {
	Width      float32
	MiterLimit float32
	Cap        LineCap
	Join       LineJoin
	DashArray  []float32
	DashOffset float32
}

// NeedsStrokeExpansion reports whether st requires compile-time stroke-to-fill
// expansion instead of L0's native analytical distance-field round stroke.
func NeedsStrokeExpansion(st StrokeStyle) bool {
	if st.Width <= 0 {
		return false
	}
	if len(normalizeDashArray(st.DashArray)) > 0 {
		return true
	}
	return st.Cap != CapRound || st.Join != JoinRound
}

// ExpandStroke expands a stroked vector path into filled contour PathCmds
// supporting butt/round/square caps, miter/round/bevel joins, and dashed strokes.
func ExpandStroke(cmds []PathCmd, st StrokeStyle) []PathCmd {
	if st.Width <= 0 || len(cmds) == 0 {
		return nil
	}
	hw := float64(st.Width) * 0.5
	miterLimit := float64(st.MiterLimit)
	if miterLimit < 1 {
		miterLimit = 4
	}
	tol := min(max(hw*0.15, 0.05), 0.35)

	var subs []flatSubpath
	var cur flatSubpath
	var curPt, startPt vec2
	hasCur := false
	hasStart := false

	flushSub := func() {
		if len(cur.pts) == 1 {
			cur.degenerate = true
		}
		if len(cur.pts) > 0 {
			subs = append(subs, cur)
		}
		cur = flatSubpath{}
		hasCur = false
	}

	addPt := func(p vec2) {
		if math.IsNaN(p.x) || math.IsNaN(p.y) || math.IsInf(p.x, 0) || math.IsInf(p.y, 0) {
			return
		}
		if len(cur.pts) == 0 || p.sub(cur.pts[len(cur.pts)-1]).len() >= 1e-6 {
			cur.pts = append(cur.pts, p)
		}
		curPt = p
	}

	for _, c := range cmds {
		switch c.Op {
		case PathMove:
			if !finiteF32(float64(c.X0)) || !finiteF32(float64(c.Y0)) {
				continue
			}
			flushSub()
			startPt = vec2{float64(c.X0), float64(c.Y0)}
			curPt = startPt
			cur.pts = []vec2{startPt}
			hasCur = true
			hasStart = true
		case PathLine:
			if !finiteF32(float64(c.X0)) || !finiteF32(float64(c.Y0)) {
				continue
			}
			if !hasCur {
				if hasStart {
					curPt = startPt
					cur.pts = []vec2{startPt}
					hasCur = true
				} else {
					startPt = vec2{float64(c.X0), float64(c.Y0)}
					curPt = startPt
					cur.pts = []vec2{startPt}
					hasCur = true
					hasStart = true
					continue
				}
			}
			addPt(vec2{float64(c.X0), float64(c.Y0)})
		case PathQuad:
			if !finiteF32(float64(c.X0)) || !finiteF32(float64(c.Y0)) ||
				!finiteF32(float64(c.X1)) || !finiteF32(float64(c.Y1)) {
				continue
			}
			if !hasCur {
				if hasStart {
					curPt = startPt
					cur.pts = []vec2{startPt}
					hasCur = true
				} else {
					startPt = vec2{float64(c.X0), float64(c.Y0)}
					curPt = startPt
					cur.pts = []vec2{startPt}
					hasCur = true
					hasStart = true
				}
			}
			p1 := vec2{float64(c.X0), float64(c.Y0)}
			p2 := vec2{float64(c.X1), float64(c.Y1)}
			flattenQuad(curPt, p1, p2, tol, 0, addPt)
		case PathCubic:
			if !finiteF32(float64(c.X0)) || !finiteF32(float64(c.Y0)) ||
				!finiteF32(float64(c.X1)) || !finiteF32(float64(c.Y1)) ||
				!finiteF32(float64(c.X2)) || !finiteF32(float64(c.Y2)) {
				continue
			}
			if !hasCur {
				if hasStart {
					curPt = startPt
					cur.pts = []vec2{startPt}
					hasCur = true
				} else {
					startPt = vec2{float64(c.X0), float64(c.Y0)}
					curPt = startPt
					cur.pts = []vec2{startPt}
					hasCur = true
					hasStart = true
				}
			}
			p1 := vec2{float64(c.X0), float64(c.Y0)}
			p2 := vec2{float64(c.X1), float64(c.Y1)}
			p3 := vec2{float64(c.X2), float64(c.Y2)}
			flattenCubic(curPt, p1, p2, p3, tol, 0, addPt)
		case PathClose:
			if hasCur {
				if len(cur.pts) > 1 && cur.pts[len(cur.pts)-1].sub(startPt).len() < 1e-6 {
					cur.pts = cur.pts[:len(cur.pts)-1]
				}
				cur.closed = true
				flushSub()
			}
		}
	}
	flushSub()

	if len(subs) == 0 {
		return nil
	}

	if dashes := normalizeDashArray(st.DashArray); len(dashes) > 0 {
		subs = applyDashing(subs, dashes, float64(st.DashOffset))
	}

	var pb PathBuilder
	for _, sub := range subs {
		expandSubpath(&pb, sub, hw, miterLimit, st.Cap, st.Join)
	}
	return pb.Commands()
}

type vec2 struct {
	x, y float64
}

func (a vec2) add(b vec2) vec2 { return vec2{a.x + b.x, a.y + b.y} }
func (a vec2) sub(b vec2) vec2 { return vec2{a.x - b.x, a.y - b.y} }
func (a vec2) mul(s float64) vec2 {
	return vec2{a.x * s, a.y * s}
}
func (a vec2) dot(b vec2) float64   { return a.x*b.x + a.y*b.y }
func (a vec2) cross(b vec2) float64 { return a.x*b.y - a.y*b.x }
func (a vec2) len() float64         { return math.Hypot(a.x, a.y) }

type flatSubpath struct {
	pts        []vec2
	closed     bool
	degenerate bool
}

func flattenQuad(p0, p1, p2 vec2, tol float64, depth int, emit func(vec2)) {
	d := pointLineDist(p1, p0, p2)
	if d <= tol || depth >= 10 {
		emit(p2)
		return
	}
	m01 := p0.add(p1).mul(0.5)
	m12 := p1.add(p2).mul(0.5)
	m := m01.add(m12).mul(0.5)
	flattenQuad(p0, m01, m, tol, depth+1, emit)
	flattenQuad(m, m12, p2, tol, depth+1, emit)
}

func flattenCubic(p0, p1, p2, p3 vec2, tol float64, depth int, emit func(vec2)) {
	d1 := pointLineDist(p1, p0, p3)
	d2 := pointLineDist(p2, p0, p3)
	if max(d1, d2) <= tol || depth >= 10 {
		emit(p3)
		return
	}
	m01 := p0.add(p1).mul(0.5)
	m12 := p1.add(p2).mul(0.5)
	m23 := p2.add(p3).mul(0.5)
	m012 := m01.add(m12).mul(0.5)
	m123 := m12.add(m23).mul(0.5)
	m := m012.add(m123).mul(0.5)
	flattenCubic(p0, m01, m012, m, tol, depth+1, emit)
	flattenCubic(m, m123, m23, p3, tol, depth+1, emit)
}

func pointLineDist(p, a, b vec2) float64 {
	ab := b.sub(a)
	l := ab.len()
	if l < 1e-9 {
		return p.sub(a).len()
	}
	return math.Abs(p.sub(a).cross(ab)) / l
}

const (
	maxDashEntries  = 1024
	minDashPeriod   = 1e-4
	minMaxDashEntry = 1e-9
	maxDashSegments = 65536
)

func normalizeDashArray(in []float32) []float64 {
	if len(in) == 0 || len(in) > maxDashEntries {
		return nil
	}
	var total, maxDash float64
	out := make([]float64, 0, len(in)*2)
	for _, v := range in {
		fv := float64(v)
		if math.IsNaN(fv) || math.IsInf(fv, 0) || fv < 0 {
			return nil
		}
		out = append(out, fv)
		total += fv
		if fv > maxDash {
			maxDash = fv
		}
	}
	if total <= minDashPeriod || maxDash <= minMaxDashEntry {
		return nil
	}
	if len(out)%2 == 1 {
		out = append(out, out...)
	}
	return out
}

func applyDashing(subs []flatSubpath, dashes []float64, offset float64) []flatSubpath {
	if len(dashes) == 0 || len(dashes) > maxDashEntries*2 {
		return subs
	}
	var period, maxDash float64
	for _, d := range dashes {
		if math.IsNaN(d) || math.IsInf(d, 0) || d < 0 {
			return subs
		}
		period += d
		if d > maxDash {
			maxDash = d
		}
	}
	if period <= minDashPeriod || maxDash <= minMaxDashEntry || math.IsInf(period, 0) {
		return subs
	}
	if math.IsNaN(offset) || math.IsInf(offset, 0) {
		offset = 0
	}

	// Reject pathological totalPathLen / period ratios before allocating dash subpaths.
	var totalPathLen float64
	for _, sub := range subs {
		if len(sub.pts) < 2 {
			continue
		}
		segCount := len(sub.pts) - 1
		if sub.closed {
			segCount = len(sub.pts)
		}
		for si := range segCount {
			segLen := sub.pts[(si+1)%len(sub.pts)].sub(sub.pts[si]).len()
			if math.IsNaN(segLen) || math.IsInf(segLen, 0) {
				return subs
			}
			totalPathLen += segLen
		}
	}
	estPairs := float64(max(len(dashes)/2, 1))
	if math.IsInf(totalPathLen, 0) || (totalPathLen/period)*estPairs > maxDashSegments {
		return subs
	}

	off := math.Mod(offset, period)
	if off < 0 {
		off += period
	}

	var out []flatSubpath
	for _, sub := range subs {
		if len(sub.pts) < 2 {
			continue
		}
		idx := 0
		rem := dashes[0]
		t := off
		for steps := 0; t > 0 && steps <= len(dashes); steps++ {
			if t < rem {
				rem -= t
				t = 0
				break
			}
			t -= rem
			idx = (idx + 1) % len(dashes)
			rem = dashes[idx]
		}
		drawing := idx%2 == 0
		firstStartedAtOrigin := drawing

		segCount := len(sub.pts) - 1
		if sub.closed {
			segCount = len(sub.pts)
		}

		var subDashes []flatSubpath
		var cur flatSubpath
		overflow := false
		advanceDash := func(pos vec2) {
			if drawing && len(cur.pts) > 0 {
				if len(cur.pts) == 1 {
					cur.degenerate = true
				}
				subDashes = append(subDashes, cur)
				cur = flatSubpath{}
				if len(out)+len(subDashes) > maxDashSegments {
					overflow = true
				}
			}
			idx = (idx + 1) % len(dashes)
			rem = dashes[idx]
			drawing = idx%2 == 0
			if drawing {
				cur.pts = []vec2{pos}
			}
		}

		if drawing {
			cur.pts = []vec2{sub.pts[0]}
		}

		for si := range segCount {
			a := sub.pts[si]
			b := sub.pts[(si+1)%len(sub.pts)]
			segLen := b.sub(a).len()
			if segLen < 1e-9 || math.IsNaN(segLen) || math.IsInf(segLen, 0) {
				continue
			}
			dir := b.sub(a).mul(1.0 / segLen)
			prog := 0.0
			zeroSteps := 0
			for prog < segLen-1e-9 {
				if overflow {
					return subs
				}
				if rem <= 1e-9 {
					zeroSteps++
					if zeroSteps > len(dashes) {
						return subs
					}
					pos := a.add(dir.mul(prog))
					if drawing && len(cur.pts) == 0 {
						cur.pts = []vec2{pos}
					}
					advanceDash(pos)
					continue
				}
				zeroSteps = 0
				avail := segLen - prog
				step := min(rem, avail)
				prog += step
				rem -= step
				pos := a.add(dir.mul(prog))
				if drawing {
					if len(cur.pts) == 0 {
						cur.pts = append(cur.pts, a.add(dir.mul(prog-step)))
					}
					if pos.sub(cur.pts[len(cur.pts)-1]).len() >= 1e-6 || len(cur.pts) == 1 {
						cur.pts = append(cur.pts, pos)
					}
				}
				if rem <= 1e-9 && prog < segLen-1e-9 {
					advanceDash(pos)
				}
			}
		}
		if overflow {
			return subs
		}
		if drawing && len(cur.pts) > 0 {
			if sub.closed && firstStartedAtOrigin {
				if len(subDashes) == 0 {
					if len(cur.pts) > 1 && cur.pts[len(cur.pts)-1].sub(cur.pts[0]).len() < 1e-6 {
						cur.pts = cur.pts[:len(cur.pts)-1]
					}
					cur.closed = true
					subDashes = append(subDashes, cur)
				} else if len(subDashes[0].pts) > 1 {
					// Seamlessly merge trailing dash across vertex 0 onto subDashes[0] so
					// closed dashed shapes get an interior join instead of split caps.
					cur.pts = append(cur.pts, subDashes[0].pts[1:]...)
					subDashes[0] = cur
				} else {
					subDashes = append(subDashes, cur)
				}
			} else {
				if len(cur.pts) == 1 {
					cur.degenerate = true
				}
				subDashes = append(subDashes, cur)
			}
		}
		out = append(out, subDashes...)
	}
	return out
}

type segInfo struct {
	a, b   vec2
	dir    vec2
	norm   vec2 // outward-left in Y-down: (dir.y, -dir.x)
	length float64
}

func offsetCorner(p, n0, n1 vec2, hw float64) (off vec2, miterT float64, ok bool) {
	sum := n0.add(n1)
	denom := sum.dot(n0)
	if denom < 1e-6 {
		return vec2{}, 0, false
	}
	off = sum.mul(hw / denom)
	miterT = hw * math.Abs(n0.cross(n1)) / denom
	return off, miterT, true
}

func canJoinSmooth(s0, s1 segInfo, hw, smoothCos float64) (off vec2, ok bool) {
	if s0.norm.dot(s1.norm) < smoothCos {
		return vec2{}, false
	}
	off, miterT, valid := offsetCorner(s0.b, s0.norm, s1.norm, hw)
	if !valid || miterT >= 0.45*min(s0.length, s1.length) {
		return vec2{}, false
	}
	return off, true
}

func tryEmitClosedConvexRing(pb *PathBuilder, segs []segInfo, hw, smoothCos float64) bool {
	n := len(segs)
	if n < 3 {
		return false
	}
	left := make([]vec2, n)
	right := make([]vec2, n)
	sign := 0
	for i := range n {
		prev := segs[(i+n-1)%n]
		cur := segs[i]
		if c := prev.dir.cross(cur.dir); math.Abs(c) > 1e-6 {
			s := 1
			if c < 0 {
				s = -1
			}
			if sign == 0 {
				sign = s
			} else if sign != s {
				return false
			}
		}
		off, ok := canJoinSmooth(prev, cur, hw, smoothCos)
		if !ok {
			return false
		}
		left[i] = cur.a.add(off)
		right[i] = cur.a.sub(off)
	}
	// Verify neither offset contour inverted (e.g. tiny circle r <= hw or thin pill).
	for i := range n {
		nxt := (i + 1) % n
		if left[nxt].sub(left[i]).dot(segs[i].dir) <= 1e-6 ||
			right[nxt].sub(right[i]).dot(segs[i].dir) <= 1e-6 {
			return false
		}
	}
	pb.MoveTo(float32(left[0].x), float32(left[0].y))
	for i := 1; i < n; i++ {
		pb.LineTo(float32(left[i].x), float32(left[i].y))
	}
	pb.Close()

	pb.MoveTo(float32(right[n-1].x), float32(right[n-1].y))
	for i := n - 2; i >= 0; i-- {
		pb.LineTo(float32(right[i].x), float32(right[i].y))
	}
	pb.Close()
	return true
}

func emitEndCapIntoPath(pb *PathBuilder, p, outDir, sideNorm vec2, hw float64, capStyle LineCap) {
	switch capStyle {
	case CapSquare:
		lEnd := p.add(sideNorm.mul(hw)).add(outDir.mul(hw))
		rEnd := p.sub(sideNorm.mul(hw)).add(outDir.mul(hw))
		pb.LineTo(float32(lEnd.x), float32(lEnd.y))
		pb.LineTo(float32(rEnd.x), float32(rEnd.y))
	case CapRound:
		appendArcQuads(pb, p, sideNorm, sideNorm.mul(-1), hw)
	}
}

func expandSubpath(pb *PathBuilder, sub flatSubpath, hw, miterLimit float64, capStyle LineCap, joinStyle LineJoin) {
	if len(sub.pts) == 0 {
		return
	}
	if len(sub.pts) == 1 {
		emitDegenerateCap(pb, sub.pts[0], hw, capStyle)
		return
	}

	n := len(sub.pts)
	segCount := n - 1
	if sub.closed {
		segCount = n
	}

	segs := make([]segInfo, 0, segCount)
	for i := range segCount {
		a := sub.pts[i]
		b := sub.pts[(i+1)%n]
		d := b.sub(a)
		l := d.len()
		if l < 1e-9 {
			continue
		}
		dir := d.mul(1.0 / l)
		norm := vec2{dir.y, -dir.x}
		segs = append(segs, segInfo{a: a, b: b, dir: dir, norm: norm, length: l})
	}
	if len(segs) == 0 {
		emitDegenerateCap(pb, sub.pts[0], hw, capStyle)
		return
	}

	// Keep radial approximation error under ~2% of half-width (~0.02px on 24px icons)
	// while merging flattened curve runs into continuous ribbons instead of per-segment quads.
	smoothCos := 0.90 // <= 25.8 deg for Round/Miter
	if joinStyle == JoinBevel {
		smoothCos = 0.985 // <= 9.9 deg so real bevels stay visibly beveled
	}

	if sub.closed && tryEmitClosedConvexRing(pb, segs, hw, smoothCos) {
		return
	}

	// For closed subpaths with at least one sharp corner, rotate so chain 0 starts at a sharp corner.
	if sub.closed && len(segs) > 1 {
		for i := range segs {
			prev := segs[(i+len(segs)-1)%len(segs)]
			if _, ok := canJoinSmooth(prev, segs[i], hw, smoothCos); !ok {
				if i > 0 {
					rot := make([]segInfo, len(segs))
					copy(rot, segs[i:])
					copy(rot[len(segs)-i:], segs[:i])
					segs = rot
				}
				break
			}
		}
	}

	// Emit maximal smooth-bend chains as single continuous positive-winding ribbons,
	// and emit corner joins only at actual sharp corners between chains.
	var leftPts, rightPts []vec2
	for start := 0; start < len(segs); {
		end := start + 1
		leftPts = append(leftPts[:0], segs[start].a.add(segs[start].norm.mul(hw)))
		rightPts = append(rightPts[:0], segs[start].a.sub(segs[start].norm.mul(hw)))
		for end < len(segs) {
			off, ok := canJoinSmooth(segs[end-1], segs[end], hw, smoothCos)
			if !ok {
				break
			}
			leftPts = append(leftPts, segs[end].a.add(off))
			rightPts = append(rightPts, segs[end].a.sub(off))
			end++
		}
		last := segs[end-1]
		leftPts = append(leftPts, last.b.add(last.norm.mul(hw)))
		rightPts = append(rightPts, last.b.sub(last.norm.mul(hw)))

		pb.MoveTo(float32(leftPts[0].x), float32(leftPts[0].y))
		for i := 1; i < len(leftPts); i++ {
			pb.LineTo(float32(leftPts[i].x), float32(leftPts[i].y))
		}
		if !sub.closed && end == len(segs) {
			emitEndCapIntoPath(pb, last.b, last.dir, last.norm, hw, capStyle)
			if capStyle != CapRound {
				pb.LineTo(float32(rightPts[len(rightPts)-1].x), float32(rightPts[len(rightPts)-1].y))
			}
		} else {
			pb.LineTo(float32(rightPts[len(rightPts)-1].x), float32(rightPts[len(rightPts)-1].y))
		}
		for i := len(rightPts) - 2; i >= 0; i-- {
			pb.LineTo(float32(rightPts[i].x), float32(rightPts[i].y))
		}
		if !sub.closed && start == 0 {
			first := segs[0]
			emitEndCapIntoPath(pb, first.a, first.dir.mul(-1), first.norm.mul(-1), hw, capStyle)
		}
		pb.Close()

		if end < len(segs) {
			s0 := segs[end-1]
			s1 := segs[end]
			emitJoin(pb, s0.b, s0.dir, s1.dir, s0.norm, s1.norm, hw, miterLimit, joinStyle)
		} else if sub.closed && len(segs) > 1 {
			s0 := segs[len(segs)-1]
			s1 := segs[0]
			emitJoin(pb, s0.b, s0.dir, s1.dir, s0.norm, s1.norm, hw, miterLimit, joinStyle)
		}
		start = end
	}
}

func emitDegenerateCap(pb *PathBuilder, p vec2, hw float64, capStyle LineCap) {
	switch capStyle {
	case CapSquare:
		pb.Rect(float32(p.x-hw), float32(p.y-hw), float32(2*hw), float32(2*hw))
	case CapRound:
		pb.Circle(float32(p.x), float32(p.y), float32(hw))
	}
}

func emitJoin(pb *PathBuilder, pivot, u0, u1, n0, n1 vec2, hw, miterLimit float64, joinStyle LineJoin) {
	cross := u0.cross(u1)
	if math.Abs(cross) < 1e-6 && u0.dot(u1) > 0 {
		return // collinear forward
	}

	var nA, nB vec2
	var p1, p2 vec2
	if cross >= 0 {
		nA, nB = n0, n1
		p1 = pivot.add(nA.mul(hw))
		p2 = pivot.add(nB.mul(hw))
	} else {
		nA, nB = n1.mul(-1), n0.mul(-1)
		p1 = pivot.add(nA.mul(hw))
		p2 = pivot.add(nB.mul(hw))
	}

	switch joinStyle {
	case JoinBevel:
		emitTri(pb, pivot, p1, p2)
	case JoinRound:
		theta := math.Acos(min(max(nA.dot(nB), -1.0), 1.0))
		if theta < 1e-4 {
			return
		}
		pb.MoveTo(float32(pivot.x), float32(pivot.y))
		pb.LineTo(float32(p1.x), float32(p1.y))
		appendArcQuads(pb, pivot, nA, nB, hw)
		pb.Close()
	case JoinMiter:
		sinHalf := math.Sqrt(max(0, 0.5*(1.0+u0.dot(u1))))
		if sinHalf < 1e-6 || (1.0/sinHalf) > miterLimit {
			emitTri(pb, pivot, p1, p2)
			return
		}
		sum := nA.add(nB)
		denom := sum.dot(nA)
		if math.Abs(denom) < 1e-9 {
			emitTri(pb, pivot, p1, p2)
			return
		}
		apex := pivot.add(sum.mul(hw / denom))
		emitQuadCCWNormalized(pb, pivot, p1, apex, p2)
	}
}

// appendArcQuads sweeps a clockwise circular arc (in Y-down) from unit normal nA to nB
// at radius r using exact tangent-intersection quadratic Beziers (<= 45 deg per segment,
// <0.31% radial error), avoiding CubicTo subdivision in CurveBuilder.
func appendArcQuads(pb *PathBuilder, center, nA, nB vec2, r float64) {
	a0 := math.Atan2(nA.y, nA.x)
	a1 := math.Atan2(nB.y, nB.x)
	da := a1 - a0
	for da < 0 {
		da += 2 * math.Pi
	}
	for da > 2*math.Pi {
		da -= 2 * math.Pi
	}
	if da < 1e-4 {
		pEnd := center.add(nB.mul(r))
		pb.LineTo(float32(pEnd.x), float32(pEnd.y))
		return
	}
	segs := max(int(math.Ceil(da/(math.Pi*0.25))), 1)
	step := da / float64(segs)
	ctrlR := r / math.Cos(step*0.5)
	for i := range segs {
		tMid := a0 + (float64(i)+0.5)*step
		sm, cm := math.Sincos(tMid)
		cp := vec2{center.x + ctrlR*cm, center.y + ctrlR*sm}
		var end vec2
		if i == segs-1 {
			end = center.add(nB.mul(r))
		} else {
			t2 := a0 + float64(i+1)*step
			s2, c2 := math.Sincos(t2)
			end = vec2{center.x + r*c2, center.y + r*s2}
		}
		pb.QuadTo(float32(cp.x), float32(cp.y), float32(end.x), float32(end.y))
	}
}

func emitTri(pb *PathBuilder, a, b, c vec2) {
	if math.Abs(b.sub(a).cross(c.sub(a))) < 1e-6 {
		return
	}
	pb.MoveTo(float32(a.x), float32(a.y))
	pb.LineTo(float32(b.x), float32(b.y))
	pb.LineTo(float32(c.x), float32(c.y))
	pb.Close()
}

func emitQuadCCWNormalized(pb *PathBuilder, a, b, c, d vec2) {
	pb.MoveTo(float32(a.x), float32(a.y))
	pb.LineTo(float32(b.x), float32(b.y))
	pb.LineTo(float32(c.x), float32(c.y))
	pb.LineTo(float32(d.x), float32(d.y))
	pb.Close()
}

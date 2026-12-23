package svg

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"ekesti.dev/etch/gfx/geom"
)

func (c *compiler) resolveProp(n *xmlNode, override map[string]string, key string) string {
	if len(override) > 0 {
		if n != nil && n.own[key] {
			if v, ok := n.resolved[key]; ok {
				return v
			}
		}
		if v, ok := override[key]; ok {
			return v
		}
	}
	if n != nil && len(n.resolved) > 0 {
		if v, ok := n.resolved[key]; ok {
			return v
		}
	}
	return ""
}

func (c *compiler) compilePaint(val string, alpha float32, bbox, vp geom.RectF, inheritedColor string) compiledPaint {
	if alpha <= 0 {
		return compiledPaint{}
	}
	val = strings.TrimSpace(val)
	if id, fallback, ok := parseURLRef(val); ok {
		if gp := c.compileGradientRef(id, alpha, bbox, vp, inheritedColor); gp.hasGrad {
			return gp
		}
		if fallback == "" {
			return compiledPaint{}
		}
		val = fallback
	}
	col, isCur, isNone, ok := parseCSSColor(val)
	if !ok || isNone {
		return compiledPaint{}
	}
	if isCur {
		if inheritedColor != "" {
			if c2, ic2, in2, ok2 := parseCSSColor(inheritedColor); ok2 && !ic2 && !in2 {
				return compiledPaint{hasColor: true, color: c2.premul(alpha)}
			}
		}
		c.usesCurrent = true
		return compiledPaint{
			hasColor:  true,
			isCurrent: true,
			color:     [4]float32{0, 0, 0, clampUnit(alpha)},
		}
	}
	return compiledPaint{
		hasColor: true,
		color:    col.premul(alpha),
	}
}

func (c *compiler) compileGradientRef(id string, alpha float32, bbox, vp geom.RectF, inheritedColor string) compiledPaint {
	node := c.xd.ids[id]
	if node == nil || (node.name != "lineargradient" && node.name != "radialgradient") {
		return compiledPaint{}
	}

	// Collect href inheritance chain root-most last so children override defaults.
	chain := []*xmlNode{node}
	cur := node
	for step := 0; step < maxGradientChain; step++ {
		href, ok := cur.href()
		if !ok || !strings.HasPrefix(href, "#") {
			break
		}
		tid := strings.TrimPrefix(href, "#")
		next := c.xd.ids[tid]
		if next == nil || slices.Contains(chain, next) || (next.name != "lineargradient" && next.name != "radialgradient") {
			break
		}
		chain = append(chain, next)
		cur = next
	}

	mergedAttr := func(key string) (string, bool) {
		for _, g := range chain {
			if v, ok := g.attr(key); ok {
				return v, true
			}
		}
		return "", false
	}

	var stopNode *xmlNode
	for _, g := range chain {
		for _, ch := range g.children {
			if ch.name == "stop" {
				stopNode = g
				break
			}
		}
		if stopNode != nil {
			break
		}
	}
	if stopNode == nil {
		return compiledPaint{}
	}

	var stops []gradStop
	var maxOff float32
	for _, ch := range stopNode.children {
		if ch.name != "stop" {
			continue
		}
		off := maxOff
		if offStr, ok := ch.attr("offset"); ok {
			if v, _, okO := parseNumberOrPct(offStr); okO {
				off = clampUnit(float32(v))
			}
		}
		if off < maxOff {
			off = maxOff
		}
		maxOff = off

		scStr := c.resolveProp(ch, nil, "stop-color")
		if scStr == "" {
			scStr = "black"
		}
		soStr := c.resolveProp(ch, nil, "stop-opacity")
		stopOp := alpha
		if soStr != "" {
			if v, okO := parseUnitFloat(soStr); okO {
				stopOp *= v
			}
		}
		col, isCur, isNone, okC := parseCSSColor(scStr)
		if !okC || isNone {
			col = rgbaColor{}
			isCur = false
		} else if isCur {
			if inheritedColor != "" {
				if c2, ic2, in2, ok2 := parseCSSColor(inheritedColor); ok2 && !ic2 && !in2 {
					col = c2
					isCur = false
				}
			}
			if isCur {
				c.usesCurrent = true
			}
		}
		stops = append(stops, gradStop{
			offset:    off,
			color:     col.premul(stopOp),
			opacity:   clampUnit(stopOp),
			isCurrent: isCur,
		})
	}
	if len(stops) == 0 {
		return compiledPaint{}
	}
	if len(stops) > maxCompiledGradientStops {
		sampled := make([]gradStop, maxCompiledGradientStops)
		last := len(stops) - 1
		for k := range maxCompiledGradientStops {
			sampled[k] = stops[(k*last)/(maxCompiledGradientStops-1)]
		}
		stops = sampled
	}

	userSpace := false
	if gu, ok := mergedAttr("gradientunits"); ok && strings.EqualFold(strings.TrimSpace(gu), "userspaceonuse") {
		userSpace = true
	}

	spread := SpreadPad
	if sm, ok := mergedAttr("spreadmethod"); ok {
		switch strings.ToLower(strings.TrimSpace(sm)) {
		case "repeat":
			spread = SpreadRepeat
		case "reflect":
			spread = SpreadReflect
		}
	}

	interp := InterpSRGB
	if ci, ok := mergedAttr("color-interpolation"); ok && strings.EqualFold(strings.TrimSpace(ci), "linearrgb") {
		interp = InterpLinearRGB
	}

	gradTransform := geom.Identity()
	if gt, ok := mergedAttr("gradienttransform"); ok {
		if m, err := ParseTransform(gt); err == nil {
			gradTransform = m
		}
	}

	brushMat := gradTransform
	if !userSpace {
		if bbox.W <= 0 && bbox.H <= 0 {
			return compiledPaint{}
		}
		bw := float32(bbox.W)
		bh := float32(bbox.H)
		if bw <= 0 {
			bw = 1
		}
		if bh <= 0 {
			bh = 1
		}
		bboxMat := geom.Translate(float32(bbox.X), float32(bbox.Y)).Mul(scaleTransform(bw, bh))
		brushMat = bboxMat.Mul(gradTransform)
	}

	hasCurStop := false
	staticStops := make([]PaintStop, len(stops))
	for i, s := range stops {
		if s.isCurrent {
			hasCurStop = true
		}
		staticStops[i] = PaintStop{Offset: s.offset, Color: s.color}
	}

	cp := compiledPaint{
		hasGrad:        true,
		spread:         spread,
		interp:         interp,
		userSpace:      userSpace,
		gradMat:        brushMat,
		stops:          stops,
		staticStops:    staticStops,
		hasCurrentStop: hasCurStop,
	}

	refW, refH := 1.0, 1.0
	if userSpace {
		refW, refH = max(vp.W, 1), max(vp.H, 1)
	}
	coord := func(key string, ref, defFrac, defUnit float64) float32 {
		s, ok := mergedAttr(key)
		if !ok {
			if userSpace {
				return float32(defFrac * ref)
			}
			return float32(defUnit)
		}
		v, isPct, okV := parseNumberOrPct(s)
		if !okV {
			if userSpace {
				return float32(defFrac * ref)
			}
			return float32(defUnit)
		}
		if userSpace && isPct {
			return float32(v * ref)
		}
		return float32(v)
	}

	if node.name == "lineargradient" {
		cp.gradKind = PaintLinearGradient
		cp.p0 = [2]float32{coord("x1", refW, 0, 0), coord("y1", refH, 0, 0)}
		cp.p1 = [2]float32{coord("x2", refW, 1, 1), coord("y2", refH, 0, 0)}
	} else {
		diagRef := math.Hypot(refW, refH) / math.Sqrt2
		cp.gradKind = PaintRadialGradient
		cp.p0 = [2]float32{coord("cx", refW, 0.5, 0.5), coord("cy", refH, 0.5, 0.5)}
		cp.radius = coord("r", diagRef, 0.5, 0.5)
		cp.innerR = 0
		if fr, ok := mergedAttr("fr"); ok {
			if v, isPct, okV := parseNumberOrPct(fr); okV {
				if userSpace && isPct {
					v *= diagRef
				}
				cp.innerR = float32(max(v, 0))
			}
		}
	}
	return cp
}

func (c *compiler) emitClipPath(cp *xmlNode, vp geom.RectF, fontPx float64) bool {
	if cpu, ok := cp.attr("clippathunits"); ok && strings.EqualFold(strings.TrimSpace(cpu), "objectboundingbox") {
		c.rep.add("clip-path-objectBoundingBox")
	}
	var children []*xmlNode
	for _, ch := range cp.children {
		if ch.name != "#text" {
			children = append(children, ch)
		}
	}
	if len(children) == 0 {
		return false
	}

	if len(children) == 1 {
		ch := children[0]
		mat := geom.Identity()
		if tf, ok := ch.attr("transform"); ok {
			if m, err := ParseTransform(tf); err == nil {
				mat = m
			}
		}
		if mat.IsAxisAligned() {
			switch ch.name {
			case "rect":
				x := attrLen(ch, "x", vp.W, fontPx, 0)
				y := attrLen(ch, "y", vp.H, fontPx, 0)
				w := attrLen(ch, "width", vp.W, fontPx, 0)
				h := attrLen(ch, "height", vp.H, fontPx, 0)
				rx := float32(attrLen(ch, "rx", vp.W, fontPx, -1))
				ry := float32(attrLen(ch, "ry", vp.H, fontPx, -1))
				if rx < 0 {
					rx = max(ry, 0)
				}
				if ry < 0 {
					ry = max(rx, 0)
				}
				r := min(rx, ry)
				tr := mat.TransformRect(geom.RectF{X: x, Y: y, W: w, H: h})
				if r > 0 {
					sr := r * min(mat[0], mat[3])
					c.ops = append(c.ops, drawOp{kind: opPushClipRounded, rect: tr, radii: [4]float32{sr, sr, sr, sr}})
				} else {
					c.ops = append(c.ops, drawOp{kind: opPushClipRect, rect: tr})
				}
				return true
			case "circle":
				cx := attrLen(ch, "cx", vp.W, fontPx, 0)
				cy := attrLen(ch, "cy", vp.H, fontPx, 0)
				r := attrLen(ch, "r", math.Hypot(vp.W, vp.H)/math.Sqrt2, fontPx, 0)
				if r > 0 && math.Abs(float64(mat[0]-mat[3])) < 1e-4 {
					tr := mat.TransformRect(geom.RectF{X: cx - r, Y: cy - r, W: 2 * r, H: 2 * r})
					rad := float32(tr.W * 0.5)
					c.ops = append(c.ops, drawOp{kind: opPushClipRounded, rect: tr, radii: [4]float32{rad, rad, rad, rad}})
					return true
				}
			}
		}
	}

	var union geom.RectF
	hasBounds := false
	for _, ch := range children {
		cmds := buildShapeCommands(ch, vp, fontPx)
		if len(cmds) == 0 {
			continue
		}
		bb := PathBounds(cmds)
		if tf, ok := ch.attr("transform"); ok {
			if m, err := ParseTransform(tf); err == nil {
				bb = m.TransformRect(bb)
			}
		}
		if !hasBounds {
			union = bb
			hasBounds = true
		} else {
			x0 := min(union.X, bb.X)
			y0 := min(union.Y, bb.Y)
			x1 := max(union.X+union.W, bb.X+bb.W)
			y1 := max(union.Y+union.H, bb.Y+bb.H)
			union = geom.RectF{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
		}
	}
	if !hasBounds {
		return false
	}
	c.rep.add("clip-path-shape")
	c.ops = append(c.ops, drawOp{kind: opPushClipRect, rect: union})
	return true
}

func (c *compiler) emitMarkersForShape(n *xmlNode, cmds []PathCmd, strokeW float32, vp geom.RectF, fontPx float64, override map[string]string) {
	if c.budgetExceeded() {
		return
	}
	ms := c.resolveProp(n, override, "marker-start")
	mm := c.resolveProp(n, override, "marker-mid")
	me := c.resolveProp(n, override, "marker-end")
	if (ms == "" || ms == "none") && (mm == "" || mm == "none") && (me == "" || me == "none") {
		return
	}
	verts := extractMarkerVertices(cmds)
	if len(verts) == 0 {
		return
	}
	for i, v := range verts {
		if c.budgetExceeded() {
			return
		}
		var ref string
		isStart := i == 0
		isEnd := i == len(verts)-1
		if isStart && ms != "" && ms != "none" {
			ref = ms
		} else if isEnd && me != "" && me != "none" {
			ref = me
		} else if !isStart && !isEnd && mm != "" && mm != "none" {
			ref = mm
		}
		if ref == "" {
			continue
		}
		id, _, ok := parseURLRef(ref)
		if !ok {
			continue
		}
		mk := c.xd.ids[id]
		if mk == nil || mk.name != "marker" {
			continue
		}
		c.emitSingleMarker(mk, id, v, isStart, strokeW, fontPx, override)
	}
}

type markerVertex struct {
	x, y  float64
	angle float64
}

func extractMarkerVertices(cmds []PathCmd) []markerVertex {
	var pts []vec2
	var cur, subStart vec2
	hasSubStart := false
	for _, cm := range cmds {
		switch cm.Op {
		case PathMove:
			cur = vec2{float64(cm.X0), float64(cm.Y0)}
			subStart = cur
			hasSubStart = true
			pts = append(pts, cur)
		case PathLine:
			cur = vec2{float64(cm.X0), float64(cm.Y0)}
			pts = append(pts, cur)
		case PathQuad:
			cur = vec2{float64(cm.X1), float64(cm.Y1)}
			pts = append(pts, cur)
		case PathCubic:
			cur = vec2{float64(cm.X2), float64(cm.Y2)}
			pts = append(pts, cur)
		case PathClose:
			if hasSubStart && len(pts) > 1 {
				pts = append(pts, subStart)
				cur = subStart
			}
		}
	}
	if len(pts) < 2 {
		return nil
	}
	out := make([]markerVertex, len(pts))
	for i, p := range pts {
		var inDir, outDir vec2
		hasIn, hasOut := false, false
		if i > 0 {
			d := p.sub(pts[i-1])
			if l := d.len(); l > 1e-6 {
				inDir = d.mul(1 / l)
				hasIn = true
			}
		}
		if i+1 < len(pts) {
			d := pts[i+1].sub(p)
			if l := d.len(); l > 1e-6 {
				outDir = d.mul(1 / l)
				hasOut = true
			}
		}
		var dir vec2
		switch {
		case hasIn && hasOut:
			sum := inDir.add(outDir)
			if sum.len() > 1e-6 {
				dir = sum
			} else {
				dir = outDir
			}
		case hasOut:
			dir = outDir
		case hasIn:
			dir = inDir
		}
		out[i] = markerVertex{x: p.x, y: p.y, angle: math.Atan2(dir.y, dir.x)}
	}
	return out
}

func (c *compiler) emitSingleMarker(mk *xmlNode, id string, v markerVertex, isStart bool, strokeW float32, fontPx float64, override map[string]string) {
	if c.budgetExceeded() {
		return
	}
	if len(c.markerStack) >= maxMarkerDepth {
		c.rep.add("marker-depth-limit")
		return
	}
	if slices.Contains(c.markerStack, id) {
		c.rep.add("marker-cycle")
		return
	}
	mw := attrLen(mk, "markerwidth", 3, fontPx, 3)
	mh := attrLen(mk, "markerheight", 3, fontPx, 3)
	if mw <= 0 || mh <= 0 {
		return
	}
	vb := geom.RectF{X: 0, Y: 0, W: mw, H: mh}
	if vbStr, ok := mk.attr("viewbox"); ok {
		if pvb, valid := parseViewBoxAttr(vbStr); valid {
			vb = pvb
		}
	}
	refX := attrLen(mk, "refx", vb.W, fontPx, 0)
	refY := attrLen(mk, "refy", vb.H, fontPx, 0)

	unitScale := float32(1)
	if mu, ok := mk.attr("markerunits"); !ok || !strings.EqualFold(strings.TrimSpace(mu), "userspaceonuse") {
		if strokeW > 0 {
			unitScale = strokeW
		}
	}

	var angleRad float32
	if orStr, ok := mk.attr("orient"); ok {
		switch strings.ToLower(strings.TrimSpace(orStr)) {
		case "auto":
			angleRad = float32(v.angle)
		case "auto-start-reverse":
			angleRad = float32(v.angle)
			if isStart {
				angleRad += float32(math.Pi)
			}
		default:
			if deg, okA := parseAngleDeg(strings.TrimSpace(orStr)); okA {
				angleRad = float32(math.Mod(deg, 360.0) * math.Pi / 180.0)
			}
		}
	}

	align, mos := AlignXMidYMid, AspectMeet
	if parStr, okP := mk.attr("preserveaspectratio"); okP {
		if a, m, valid := ParsePreserveAspectRatio(parStr); valid {
			align, mos = a, m
		}
	}
	vbMat := ViewBoxTransform(vb, geom.RectF{W: mw, H: mh}, align, mos)
	rx, ry := applyTransformPt(vbMat, float32(refX), float32(refY))

	m := geom.Translate(float32(v.x), float32(v.y))
	if angleRad != 0 {
		m = m.Mul(rotateTransform(angleRad))
	}
	if unitScale != 1 {
		m = m.Mul(scaleTransform(unitScale, unitScale))
	}
	m = m.Mul(geom.Translate(-rx, -ry))
	m = m.Mul(vbMat)
	if !isFiniteTransform(m) {
		return
	}

	c.markerStack = append(c.markerStack, id)
	defer func() {
		c.markerStack = c.markerStack[:len(c.markerStack)-1]
	}()

	startLen := len(c.ops)
	c.ops = append(c.ops, drawOp{kind: opPushTransform, mat: m})
	bodyStart := len(c.ops)
	for _, ch := range mk.children {
		c.compileNode(ch, vb, fontPx, override)
	}
	if len(c.ops) == bodyStart {
		c.ops = c.ops[:startLen]
		return
	}
	c.ops = append(c.ops, drawOp{kind: opPopTransform})
}

func parseURLRef(val string) (string, string, bool) {
	val = strings.TrimSpace(val)
	if len(val) < 6 {
		return "", "", false
	}
	lower := strings.ToLower(val)
	if !strings.HasPrefix(lower, "url(") {
		return "", "", false
	}
	closeParen := strings.IndexByte(val, ')')
	if closeParen < 0 {
		return "", "", false
	}
	inner := strings.TrimSpace(val[4:closeParen])
	inner = strings.Trim(inner, `"'`)
	if !strings.HasPrefix(inner, "#") || len(inner) < 2 {
		return "", "", false
	}
	fallback := strings.TrimSpace(val[closeParen+1:])
	return inner[1:], fallback, true
}

func parseUnitFloat(s string) (float32, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return clampUnit(float32(v)), true
}

func parseLineCap(s string) LineCap {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "round":
		return CapRound
	case "square":
		return CapSquare
	default:
		return CapButt
	}
}

func parseLineJoin(s string) LineJoin {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "round":
		return JoinRound
	case "bevel":
		return JoinBevel
	default:
		return JoinMiter
	}
}

func parseTextAnchor(s string) textAnchor {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "middle":
		return anchorMiddle
	case "end":
		return anchorEnd
	default:
		return anchorStart
	}
}

func pathHasJoins(cmds []PathCmd) bool {
	segsInSubpath := 0
	for _, c := range cmds {
		switch c.Op {
		case PathMove:
			segsInSubpath = 0
		case PathLine, PathQuad, PathCubic:
			segsInSubpath++
			if segsInSubpath > 1 {
				return true
			}
		case PathClose:
			if segsInSubpath > 0 {
				return true
			}
		}
	}
	return false
}

func parsePaintOrder(s string) [3]string {
	def := [3]string{"fill", "stroke", "markers"}
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(s)))
	if len(fields) == 0 || (len(fields) == 1 && fields[0] == "normal") {
		return def
	}
	var out [3]string
	n := 0
	var seen [3]bool
	for _, f := range fields {
		switch f {
		case "fill":
			if !seen[0] {
				seen[0] = true
				out[n] = "fill"
				n++
			}
		case "stroke":
			if !seen[1] {
				seen[1] = true
				out[n] = "stroke"
				n++
			}
		case "markers":
			if !seen[2] {
				seen[2] = true
				out[n] = "markers"
				n++
			}
		}
	}
	for i, k := range def {
		if !seen[i] && n < 3 {
			out[n] = k
			n++
		}
	}
	return out
}

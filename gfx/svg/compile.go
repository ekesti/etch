package svg

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"ekesti.dev/etch/gfx/geom"
)

const (
	maxUseDepth              = 16
	maxMarkerDepth           = 8
	maxGradientChain         = 8
	maxCompiledOps           = 100000
	maxCompileVisits         = 200000
	maxCompiledGradientStops = 1024
)

var unsupportedElements = map[string]bool{
	"filter":        true,
	"mask":          true,
	"pattern":       true,
	"foreignobject": true,
	"image":         true,
	"textpath":      true,
	"switch":        true,
	"a":             false,
}

func parseSVG(data []byte, basic bool) (*Doc, error) {
	xd, err := parseXML(data)
	if err != nil {
		return nil, err
	}
	rep := &unsupportedReport{}
	var sh styleSheet
	if !basic {
		sh = collectStyleSheets(xd.root, rep)
	} else {
		scanBasicAttrs(xd.root, rep)
	}

	if !basic {
		cascadeStyles(xd.root, sh, false)
	} else {
		cascadeBasicStyles(xd.root)
	}

	doc := &Doc{}
	rootVB, hasVB, rw, rh, align, mos := parseSVGDimensions(xd.root)
	doc.viewBox = rootVB
	doc.hasViewBox = hasVB
	doc.w = rw
	doc.h = rh
	doc.align = align
	doc.meetOrSlice = mos

	c := &compiler{
		xd:    xd,
		rep:   rep,
		basic: basic,
	}
	doc.ops = c.compileRoot(xd.root, rootVB)
	doc.pathCount = c.pathCount
	doc.textCount = c.textCount
	doc.usesCurrentColor = c.usesCurrent

	if !basic && sh.hasScheme {
		cascadeStyles(xd.root, sh, true)
		cd := &compiler{
			xd:    xd,
			rep:   rep,
			basic: basic,
		}
		doc.darkOps = cd.compileRoot(xd.root, rootVB)
		doc.usesCurrentColor = doc.usesCurrentColor || cd.usesCurrent
	}

	reportUnsupportedNodes(xd.root, rep, basic)
	doc.unsupported = rep.sorted()
	return doc, nil
}

func scanBasicAttrs(n *xmlNode, rep *unsupportedReport) {
	if n == nil || n.name == "#text" {
		return
	}
	for k, v := range n.attrs {
		if svgProperties[k] {
			n.props = append(n.props, cssDecl{name: k, val: strings.TrimSpace(v)})
		}
	}
	if s, ok := n.attr("style"); ok {
		for _, d := range parseCSSDecls(s) {
			if strings.Contains(d.val, "var(") {
				rep.add("var()")
				continue
			}
			n.props = append(n.props, d)
		}
	}
	for _, ch := range n.children {
		scanBasicAttrs(ch, rep)
	}
}

func cascadeBasicStyles(n *xmlNode) {
	if n == nil || n.name == "#text" {
		return
	}
	n.resolved = make(map[string]string, len(n.props)+8)
	n.own = make(map[string]bool, len(n.props))
	for _, d := range n.props {
		n.resolved[d.name] = d.val
		n.own[d.name] = true
	}
	if n.parent != nil {
		for k, pv := range n.parent.resolved {
			if inheritedProperties[k] {
				if _, set := n.resolved[k]; !set {
					n.resolved[k] = pv
				}
			}
		}
	}
	for _, ch := range n.children {
		cascadeBasicStyles(ch)
	}
}

func reportUnsupportedNodes(n *xmlNode, rep *unsupportedReport, basic bool) {
	if n == nil || n.name == "#text" {
		return
	}
	if unsupportedElements[n.name] {
		rep.add("<" + n.name + ">")
	}
	for _, prop := range []string{"mask", "filter"} {
		if v, ok := n.attr(prop); ok {
			if lv := strings.ToLower(strings.TrimSpace(v)); lv != "" && lv != "none" {
				rep.add(prop)
			}
		}
		if !basic {
			if v, ok := n.resolved[prop]; ok {
				if lv := strings.ToLower(strings.TrimSpace(v)); lv != "" && lv != "none" {
					rep.add(prop)
				}
			}
		}
	}
	for _, ch := range n.children {
		reportUnsupportedNodes(ch, rep, basic)
	}
}

func parseSVGDimensions(root *xmlNode) (vb geom.RectF, hasVB bool, w, h float32, align Align, mos MeetOrSlice) {
	align = AlignXMidYMid
	mos = AspectMeet
	if parStr, ok := root.attr("preserveaspectratio"); ok {
		if a, m, valid := ParsePreserveAspectRatio(parStr); valid {
			align, mos = a, m
		}
	}

	if vbStr, ok := root.attr("viewbox"); ok {
		if parsed, okVB := parseViewBoxAttr(vbStr); okVB {
			vb = parsed
			hasVB = true
		}
	}

	var wVal, hVal float64
	var hasW, hasH bool
	if ws, ok := root.attr("width"); ok && !strings.HasSuffix(strings.TrimSpace(ws), "%") {
		if v, okL := parseLength(ws, 300, 16); okL && v > 0 {
			wVal, hasW = v, true
		}
	}
	if hs, ok := root.attr("height"); ok && !strings.HasSuffix(strings.TrimSpace(hs), "%") {
		if v, okL := parseLength(hs, 150, 16); okL && v > 0 {
			hVal, hasH = v, true
		}
	}

	switch {
	case hasW && hasH:
		w, h = float32(wVal), float32(hVal)
	case hasW && hasVB && vb.W > 0:
		w = float32(wVal)
		h = float32(wVal * vb.H / vb.W)
	case hasH && hasVB && vb.H > 0:
		h = float32(hVal)
		w = float32(hVal * vb.W / vb.H)
	case hasVB:
		w, h = float32(vb.W), float32(vb.H)
	case hasW:
		w, h = float32(wVal), 150
	case hasH:
		w, h = 300, float32(hVal)
	default:
		w, h = 300, 150
	}

	if !hasVB {
		vb = geom.RectF{X: 0, Y: 0, W: float64(w), H: float64(h)}
	}
	return vb, hasVB, w, h, align, mos
}

func parseViewBoxAttr(s string) (geom.RectF, bool) {
	vals := parseLengthList(s, 1, 16)
	if len(vals) != 4 || vals[2] <= 0 || vals[3] <= 0 {
		return geom.RectF{}, false
	}
	for _, v := range vals {
		if !finiteF32(float64(v)) {
			return geom.RectF{}, false
		}
	}
	return geom.RectF{X: float64(vals[0]), Y: float64(vals[1]), W: float64(vals[2]), H: float64(vals[3])}, true
}

type compiler struct {
	xd          *xmlDoc
	rep         *unsupportedReport
	basic       bool
	ops         []drawOp
	pathCount   int
	textCount   int
	usesCurrent bool
	useStack    []string
	markerStack []string
	visitCount  int
}

func (c *compiler) budgetExceeded() bool {
	if len(c.ops) >= maxCompiledOps || c.visitCount >= maxCompileVisits {
		c.rep.add("compile-budget-limit")
		return true
	}
	return false
}

func (c *compiler) compileRoot(root *xmlNode, vb geom.RectF) []drawOp {
	c.ops = make([]drawOp, 0, 16)
	for _, ch := range root.children {
		if c.budgetExceeded() {
			break
		}
		c.compileNode(ch, vb, 16, nil)
	}
	return c.ops
}

func (c *compiler) compileNode(n *xmlNode, vp geom.RectF, fontPx float64, override map[string]string) {
	if n == nil || n.name == "#text" || c.budgetExceeded() {
		return
	}
	c.visitCount++
	switch n.name {
	case "defs", "style", "symbol", "lineargradient", "radialgradient",
		"clippath", "marker", "title", "desc", "metadata", "filter", "mask", "pattern":
		return
	}
	if strings.EqualFold(c.resolveProp(n, override, "display"), "none") {
		return
	}

	startLen := len(c.ops)

	pushedTransform := false
	if tfStr, ok := n.attr("transform"); ok && strings.TrimSpace(tfStr) != "" {
		if m, err := ParseTransform(tfStr); err == nil && !isIdentityTransform(m) {
			c.ops = append(c.ops, drawOp{kind: opPushTransform, mat: m})
			pushedTransform = true
		}
	}

	pushedOpacity := false
	if opStr := c.resolveProp(n, override, "opacity"); opStr != "" {
		if opv, ok := parseUnitFloat(opStr); ok && opv < 1 {
			if opv <= 0 {
				c.ops = c.ops[:startLen]
				return
			}
			c.ops = append(c.ops, drawOp{kind: opPushOpacity, opacity: opv})
			pushedOpacity = true
		}
	}

	pushedClip := false
	if cpVal := c.resolveProp(n, override, "clip-path"); cpVal != "" && !strings.EqualFold(cpVal, "none") {
		if id, _, ok := parseURLRef(cpVal); ok {
			if cpNode := c.xd.ids[id]; cpNode != nil && cpNode.name == "clippath" {
				pushedClip = c.emitClipPath(cpNode, vp, fontPx)
			}
		}
	}

	bodyStart := len(c.ops)

	curFontPx := fontPx
	if fs := c.resolveProp(n, override, "font-size"); fs != "" {
		if v, ok := parseLength(fs, fontPx, fontPx); ok && v > 0 {
			curFontPx = v
		}
	}

	hidden := strings.EqualFold(c.resolveProp(n, override, "visibility"), "hidden") ||
		strings.EqualFold(c.resolveProp(n, override, "visibility"), "collapse")

	switch n.name {
	case "g", "a":
		for _, ch := range n.children {
			c.compileNode(ch, vp, curFontPx, override)
		}
	case "svg":
		c.compileNestedSVG(n, vp, curFontPx, override)
	case "use":
		c.compileUse(n, vp, curFontPx, override)
	case "path", "rect", "circle", "ellipse", "line", "polyline", "polygon":
		if !hidden {
			c.compileShape(n, vp, curFontPx, override)
		}
	case "text":
		if !hidden && !c.basic {
			c.compileText(n, vp, curFontPx, override)
		}
	}

	if len(c.ops) == bodyStart {
		c.ops = c.ops[:startLen]
		return
	}

	if pushedClip {
		c.ops = append(c.ops, drawOp{kind: opPopClip})
	}
	if pushedOpacity {
		c.ops = append(c.ops, drawOp{kind: opPopOpacity})
	}
	if pushedTransform {
		c.ops = append(c.ops, drawOp{kind: opPopTransform})
	}
}

func (c *compiler) compileNestedSVG(n *xmlNode, vp geom.RectF, fontPx float64, override map[string]string) {
	if c.budgetExceeded() {
		return
	}
	x := attrLen(n, "x", vp.W, fontPx, 0)
	y := attrLen(n, "y", vp.H, fontPx, 0)
	w := attrLen(n, "width", vp.W, fontPx, vp.W)
	h := attrLen(n, "height", vp.H, fontPx, vp.H)
	if w <= 0 || h <= 0 {
		return
	}
	childVP := geom.RectF{X: 0, Y: 0, W: w, H: h}
	dst := geom.RectF{X: x, Y: y, W: w, H: h}

	clipRect := dst
	pushedClip := false
	if ov, ok := n.attr("overflow"); !ok || (ov != "visible" && ov != "scroll") {
		c.ops = append(c.ops, drawOp{kind: opPushClipRect, rect: clipRect})
		pushedClip = true
	}

	pushedMat := false
	if vbStr, ok := n.attr("viewbox"); ok {
		if vb, okVB := parseViewBoxAttr(vbStr); okVB {
			align, mos := AlignXMidYMid, AspectMeet
			if parStr, okP := n.attr("preserveaspectratio"); okP {
				if a, m, valid := ParsePreserveAspectRatio(parStr); valid {
					align, mos = a, m
				}
			}
			mat := ViewBoxTransform(vb, dst, align, mos)
			c.ops = append(c.ops, drawOp{kind: opPushTransform, mat: mat})
			pushedMat = true
			childVP = vb
		}
	} else if x != 0 || y != 0 {
		c.ops = append(c.ops, drawOp{kind: opPushTransform, mat: geom.Translate(float32(x), float32(y))})
		pushedMat = true
	}

	for _, ch := range n.children {
		c.compileNode(ch, childVP, fontPx, override)
	}

	if pushedMat {
		c.ops = append(c.ops, drawOp{kind: opPopTransform})
	}
	if pushedClip {
		c.ops = append(c.ops, drawOp{kind: opPopClip})
	}
}

func (c *compiler) compileUse(n *xmlNode, vp geom.RectF, fontPx float64, parentOverride map[string]string) {
	if c.budgetExceeded() {
		return
	}
	if len(c.useStack) >= maxUseDepth {
		c.rep.add("use-depth-limit")
		return
	}
	href, ok := n.href()
	if !ok || !strings.HasPrefix(href, "#") {
		return
	}
	id := strings.TrimPrefix(href, "#")
	if id == "" || slices.Contains(c.useStack, id) {
		return
	}
	target := c.xd.ids[id]
	if target == nil {
		return
	}

	x := attrLen(n, "x", vp.W, fontPx, 0)
	y := attrLen(n, "y", vp.H, fontPx, 0)

	merged := make(map[string]string, len(parentOverride)+len(n.resolved))
	for k, v := range parentOverride {
		merged[k] = v
	}
	for k, v := range n.resolved {
		if inheritedProperties[k] {
			merged[k] = v
		}
	}

	c.useStack = append(c.useStack, id)
	defer func() {
		c.useStack = c.useStack[:len(c.useStack)-1]
	}()

	pushedTrans := false
	if x != 0 || y != 0 {
		c.ops = append(c.ops, drawOp{kind: opPushTransform, mat: geom.Translate(float32(x), float32(y))})
		pushedTrans = true
	}

	if target.name == "symbol" {
		w := attrLen(n, "width", vp.W, fontPx, vp.W)
		h := attrLen(n, "height", vp.H, fontPx, vp.H)
		if w > 0 && h > 0 {
			childVP := geom.RectF{X: 0, Y: 0, W: w, H: h}
			pushedMat := false
			if vbStr, okVB := target.attr("viewbox"); okVB {
				if vb, valid := parseViewBoxAttr(vbStr); valid {
					align, mos := AlignXMidYMid, AspectMeet
					if parStr, okP := target.attr("preserveaspectratio"); okP {
						if a, m, okPAR := ParsePreserveAspectRatio(parStr); okPAR {
							align, mos = a, m
						}
					}
					mat := ViewBoxTransform(vb, childVP, align, mos)
					c.ops = append(c.ops, drawOp{kind: opPushTransform, mat: mat})
					pushedMat = true
					childVP = vb
				}
			}
			for _, ch := range target.children {
				c.compileNode(ch, childVP, fontPx, merged)
			}
			if pushedMat {
				c.ops = append(c.ops, drawOp{kind: opPopTransform})
			}
		}
	} else {
		c.compileNode(target, vp, fontPx, merged)
	}

	if pushedTrans {
		c.ops = append(c.ops, drawOp{kind: opPopTransform})
	}
}

func (c *compiler) compileShape(n *xmlNode, vp geom.RectF, fontPx float64, override map[string]string) {
	if c.budgetExceeded() {
		return
	}
	cmds := buildShapeCommands(n, vp, fontPx)
	if len(cmds) == 0 {
		return
	}
	compiledPath := WrapPath(cmds)
	bbox := compiledPath.bounds

	fillRule := FillNonZero
	if strings.EqualFold(c.resolveProp(n, override, "fill-rule"), "evenodd") {
		fillRule = FillEvenOdd
	}

	fillVal := c.resolveProp(n, override, "fill")
	if fillVal == "" {
		fillVal = "black"
	}
	fillOpacity := float32(1)
	if fo := c.resolveProp(n, override, "fill-opacity"); fo != "" {
		if v, ok := parseUnitFloat(fo); ok {
			fillOpacity = v
		}
	}
	fillPaint := c.compilePaint(fillVal, fillOpacity, bbox, vp, c.resolveProp(n, override, "color"))

	strokeVal := c.resolveProp(n, override, "stroke")
	strokeOpacity := float32(1)
	if so := c.resolveProp(n, override, "stroke-opacity"); so != "" {
		if v, ok := parseUnitFloat(so); ok {
			strokeOpacity = v
		}
	}
	var strokePaint compiledPaint
	var strokeStyle StrokeStyle
	var nonScaling bool
	if strokeVal != "" && !strings.EqualFold(strokeVal, "none") {
		diag := math.Hypot(vp.W, vp.H) / math.Sqrt2
		sw := float32(1)
		if swStr := c.resolveProp(n, override, "stroke-width"); swStr != "" {
			if v, ok := parseLength(swStr, diag, fontPx); ok {
				sw = float32(v)
			}
		}
		if sw > 0 {
			strokePaint = c.compilePaint(strokeVal, strokeOpacity, bbox, vp, c.resolveProp(n, override, "color"))
			if strokePaint.hasColor || strokePaint.hasGrad {
				strokeStyle = StrokeStyle{
					Width:      sw,
					MiterLimit: 4,
					Cap:        parseLineCap(c.resolveProp(n, override, "stroke-linecap")),
					Join:       parseLineJoin(c.resolveProp(n, override, "stroke-linejoin")),
				}
				if ml := c.resolveProp(n, override, "stroke-miterlimit"); ml != "" {
					if v, err := strconv.ParseFloat(strings.TrimSpace(ml), 64); err == nil && v >= 1 {
						strokeStyle.MiterLimit = float32(v)
					}
				}
				if da := c.resolveProp(n, override, "stroke-dasharray"); da != "" && !strings.EqualFold(da, "none") {
					strokeStyle.DashArray = parseLengthList(da, diag, fontPx)
				}
				if do := c.resolveProp(n, override, "stroke-dashoffset"); do != "" {
					if v, ok := parseLength(do, diag, fontPx); ok {
						strokeStyle.DashOffset = float32(v)
					}
				}
				nonScaling = strings.EqualFold(c.resolveProp(n, override, "vector-effect"), "non-scaling-stroke")
			}
		}
	}

	var expandedStrokePath Path
	hasStroke := (strokePaint.hasColor || strokePaint.hasGrad) && strokeStyle.Width > 0
	useExpanded := hasStroke && NeedsStrokeExpansion(strokeStyle)
	if useExpanded && len(normalizeDashArray(strokeStyle.DashArray)) == 0 &&
		((strokeStyle.Cap == CapRound && !pathHasJoins(cmds)) || nonScaling) {
		useExpanded = false
	}
	if useExpanded {
		exp := ExpandStroke(cmds, strokeStyle)
		if len(exp) == 0 {
			hasStroke = false
		} else {
			expandedStrokePath = WrapPath(exp)
		}
	}

	order := parsePaintOrder(c.resolveProp(n, override, "paint-order"))
	for _, stage := range order {
		switch stage {
		case "fill":
			if fillPaint.hasColor || fillPaint.hasGrad {
				c.ops = append(c.ops, drawOp{
					kind:     opFillPath,
					path:     compiledPath,
					fillRule: fillRule,
					paint:    fillPaint,
				})
				c.pathCount++
			}
		case "stroke":
			if !hasStroke {
				continue
			}
			if !expandedStrokePath.Empty() {
				c.ops = append(c.ops, drawOp{
					kind:         opFillPath,
					path:         expandedStrokePath,
					strokeSource: compiledPath,
					fillRule:     FillNonZero,
					stroke:       strokeStyle,
					paint:        strokePaint,
				})
				c.pathCount++
			} else {
				c.ops = append(c.ops, drawOp{
					kind:       opStrokePath,
					path:       compiledPath,
					stroke:     strokeStyle,
					nonScaling: nonScaling,
					paint:      strokePaint,
				})
				c.pathCount++
			}
		case "markers":
			if !c.basic {
				c.emitMarkersForShape(n, cmds, strokeStyle.Width, vp, fontPx, override)
			}
		}
	}
}

func buildShapeCommands(n *xmlNode, vp geom.RectF, fontPx float64) []PathCmd {
	switch n.name {
	case "path":
		d, ok := n.attr("d")
		if !ok {
			return nil
		}
		cmds, err := ParsePath(d)
		if err != nil {
			return cmds
		}
		return cmds
	case "rect":
		x := float32(attrLen(n, "x", vp.W, fontPx, 0))
		y := float32(attrLen(n, "y", vp.H, fontPx, 0))
		w := float32(attrLen(n, "width", vp.W, fontPx, 0))
		h := float32(attrLen(n, "height", vp.H, fontPx, 0))
		rx := float32(attrLen(n, "rx", vp.W, fontPx, -1))
		ry := float32(attrLen(n, "ry", vp.H, fontPx, -1))
		return RectPath(x, y, w, h, rx, ry)
	case "circle":
		cx := float32(attrLen(n, "cx", vp.W, fontPx, 0))
		cy := float32(attrLen(n, "cy", vp.H, fontPx, 0))
		diag := math.Hypot(vp.W, vp.H) / math.Sqrt2
		r := float32(attrLen(n, "r", diag, fontPx, 0))
		return CirclePath(cx, cy, r)
	case "ellipse":
		cx := float32(attrLen(n, "cx", vp.W, fontPx, 0))
		cy := float32(attrLen(n, "cy", vp.H, fontPx, 0))
		rx := float32(attrLen(n, "rx", vp.W, fontPx, 0))
		ry := float32(attrLen(n, "ry", vp.H, fontPx, 0))
		return EllipsePath(cx, cy, rx, ry)
	case "line":
		x1 := float32(attrLen(n, "x1", vp.W, fontPx, 0))
		y1 := float32(attrLen(n, "y1", vp.H, fontPx, 0))
		x2 := float32(attrLen(n, "x2", vp.W, fontPx, 0))
		y2 := float32(attrLen(n, "y2", vp.H, fontPx, 0))
		return LinePath(x1, y1, x2, y2)
	case "polyline":
		pts, _ := n.attr("points")
		cmds, _ := PolyPath(pts, false)
		return cmds
	case "polygon":
		pts, _ := n.attr("points")
		cmds, _ := PolyPath(pts, true)
		return cmds
	default:
		return nil
	}
}

func (c *compiler) compileText(n *xmlNode, vp geom.RectF, fontPx float64, override map[string]string) {
	if c.budgetExceeded() {
		return
	}
	baseX := float32(attrLen(n, "x", vp.W, fontPx, 0) + attrLen(n, "dx", vp.W, fontPx, 0))
	baseY := float32(attrLen(n, "y", vp.H, fontPx, 0) + attrLen(n, "dy", vp.H, fontPx, 0))

	var emitRun func(node *xmlNode, x, y float32, anc textAnchor)
	curX, curY := baseX, baseY

	emitRun = func(node *xmlNode, rx, ry float32, anc textAnchor) {
		for _, ch := range node.children {
			if ch.name == "#text" {
				txt := strings.Join(strings.Fields(ch.text), " ")
				if txt == "" {
					continue
				}
				fillVal := c.resolveProp(node, override, "fill")
				if fillVal == "" {
					fillVal = "black"
				}
				fillOp := float32(1)
				if fo := c.resolveProp(node, override, "fill-opacity"); fo != "" {
					if v, ok := parseUnitFloat(fo); ok {
						fillOp = v
					}
				}
				p := c.compilePaint(fillVal, fillOp, geom.RectF{X: float64(rx), Y: float64(ry), W: fontPx, H: fontPx}, vp, c.resolveProp(node, override, "color"))
				if !p.hasColor && !p.hasGrad {
					continue
				}
				st := TextStyle{
					Family: c.resolveProp(node, override, "font-family"),
					Size:   float32(fontPx),
				}
				if fs := c.resolveProp(node, override, "font-size"); fs != "" {
					if v, ok := parseLength(fs, fontPx, fontPx); ok && v > 0 {
						st.Size = float32(v)
					}
				}
				switch strings.ToLower(strings.TrimSpace(c.resolveProp(node, override, "font-weight"))) {
				case "bold", "700", "800", "900":
					st.Weight = 700
				case "medium", "500":
					st.Weight = 500
				case "semibold", "600":
					st.Weight = 600
				}
				if strings.EqualFold(c.resolveProp(node, override, "font-style"), "italic") {
					st.Italic = true
				}
				if ls := c.resolveProp(node, override, "letter-spacing"); ls != "" {
					if v, ok := parseLength(ls, float64(st.Size), float64(st.Size)); ok {
						st.LetterSpacing = float32(v)
					}
				}
				c.ops = append(c.ops, drawOp{
					kind:       opText,
					textStr:    txt,
					textPos:    [2]float32{rx, ry},
					textStyle:  st,
					textAnchor: anc,
					paint:      p,
				})
				c.textCount++
				rx += float32(len(txt)) * st.Size * 0.52
				curX, curY = rx, ry
				continue
			}
			if ch.name == "tspan" {
				tx := curX
				ty := curY
				if _, ok := ch.attr("x"); ok {
					tx = float32(attrLen(ch, "x", vp.W, fontPx, 0))
				}
				if _, ok := ch.attr("y"); ok {
					ty = float32(attrLen(ch, "y", vp.H, fontPx, 0))
				}
				tx += float32(attrLen(ch, "dx", vp.W, fontPx, 0))
				ty += float32(attrLen(ch, "dy", vp.H, fontPx, 0))
				subAnc := anc
				if ta := c.resolveProp(ch, override, "text-anchor"); ta != "" {
					subAnc = parseTextAnchor(ta)
				}
				emitRun(ch, tx, ty, subAnc)
			}
		}
	}

	anc := parseTextAnchor(c.resolveProp(n, override, "text-anchor"))
	emitRun(n, curX, curY, anc)
}

func attrLen(n *xmlNode, key string, refPx, fontPx, def float64) float64 {
	if n == nil {
		return def
	}
	v, ok := n.attr(key)
	if !ok {
		return def
	}
	res, okL := parseLength(v, refPx, fontPx)
	if !okL {
		return def
	}
	return res
}

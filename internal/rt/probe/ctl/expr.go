package ctl

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"ekesti.dev/etch/internal/rt/probe"
)

type exprTokKind uint8

const (
	tokEOF exprTokKind = iota
	tokIdent
	tokString
	tokNumber
	tokLParen
	tokRParen
	tokNot
	tokAnd
	tokOr
	tokEq
	tokNe
	tokGt
	tokGe
	tokLt
	tokLe
	tokContains // ~=
	tokMod      // %
)

type exprTok struct {
	kind exprTokKind
	text string
	num  float64
	unit string // "", "ns", "us", "ms", "s"
}

func lexExpr(src string) ([]exprTok, error) {
	var out []exprTok
	i := 0
	n := len(src)
	for i < n {
		ch := src[i]
		if unicode.IsSpace(rune(ch)) {
			i++
			continue
		}
		switch ch {
		case '(':
			out = append(out, exprTok{kind: tokLParen, text: "("})
			i++
		case ')':
			out = append(out, exprTok{kind: tokRParen, text: ")"})
			i++
		case '%':
			out = append(out, exprTok{kind: tokMod, text: "%"})
			i++
		case '!':
			if i+1 < n && src[i+1] == '=' {
				out = append(out, exprTok{kind: tokNe, text: "!="})
				i += 2
			} else {
				out = append(out, exprTok{kind: tokNot, text: "!"})
				i++
			}
		case '&':
			if i+1 < n && src[i+1] == '&' {
				out = append(out, exprTok{kind: tokAnd, text: "&&"})
				i += 2
			} else {
				return nil, fmt.Errorf("expr: unexpected '&' at offset %d", i)
			}
		case '|':
			if i+1 < n && src[i+1] == '|' {
				out = append(out, exprTok{kind: tokOr, text: "||"})
				i += 2
			} else {
				return nil, fmt.Errorf("expr: unexpected '|' at offset %d", i)
			}
		case '=':
			if i+1 < n && src[i+1] == '=' {
				out = append(out, exprTok{kind: tokEq, text: "=="})
				i += 2
			} else {
				return nil, fmt.Errorf("expr: expected '==' at offset %d", i)
			}
		case '>':
			if i+1 < n && src[i+1] == '=' {
				out = append(out, exprTok{kind: tokGe, text: ">="})
				i += 2
			} else {
				out = append(out, exprTok{kind: tokGt, text: ">"})
				i++
			}
		case '<':
			if i+1 < n && src[i+1] == '=' {
				out = append(out, exprTok{kind: tokLe, text: "<="})
				i += 2
			} else {
				out = append(out, exprTok{kind: tokLt, text: "<"})
				i++
			}
		case '~':
			if i+1 < n && src[i+1] == '=' {
				out = append(out, exprTok{kind: tokContains, text: "~="})
				i += 2
			} else {
				return nil, fmt.Errorf("expr: expected '~=' at offset %d", i)
			}
		case '"', '\'':
			q := ch
			i++
			var sb strings.Builder
			closed := false
			for i < n {
				c := src[i]
				if c == '\\' && i+1 < n {
					i++
					switch src[i] {
					case 'n':
						sb.WriteByte('\n')
					case 't':
						sb.WriteByte('\t')
					default:
						sb.WriteByte(src[i])
					}
					i++
					continue
				}
				if c == q {
					closed = true
					i++
					break
				}
				sb.WriteByte(c)
				i++
			}
			if !closed {
				return nil, errors.New("expr: unterminated string literal")
			}
			out = append(out, exprTok{kind: tokString, text: sb.String()})
		default:
			if (ch >= '0' && ch <= '9') || (ch == '-' && i+1 < n && ((src[i+1] >= '0' && src[i+1] <= '9') || src[i+1] == '.')) {
				start := i
				if ch == '-' {
					i++
				}
				seenDot := false
				for i < n {
					c := src[i]
					if c >= '0' && c <= '9' {
						i++
						continue
					}
					if c == '.' && !seenDot {
						seenDot = true
						i++
						continue
					}
					break
				}
				numStr := src[start:i]
				val, err := strconv.ParseFloat(numStr, 64)
				if err != nil {
					return nil, fmt.Errorf("expr: invalid number %q: %w", numStr, err)
				}
				unitStart := i
				for i < n && ((src[i] >= 'a' && src[i] <= 'z') || (src[i] >= 'A' && src[i] <= 'Z')) {
					i++
				}
				unit := strings.ToLower(src[unitStart:i])
				switch unit {
				case "", "ns", "us", "ms", "s":
				default:
					return nil, fmt.Errorf("expr: unknown numeric suffix %q", unit)
				}
				out = append(out, exprTok{kind: tokNumber, text: numStr + unit, num: val, unit: unit})
				continue
			}
			if isIdentStart(ch) {
				start := i
				for i < n && isIdentCont(src[i]) {
					i++
				}
				ident := src[start:i]
				switch strings.ToLower(ident) {
				case "and":
					out = append(out, exprTok{kind: tokAnd, text: ident})
				case "or":
					out = append(out, exprTok{kind: tokOr, text: ident})
				case "not":
					out = append(out, exprTok{kind: tokNot, text: ident})
				default:
					out = append(out, exprTok{kind: tokIdent, text: ident})
				}
				continue
			}
			return nil, fmt.Errorf("expr: unexpected character %q at offset %d", ch, i)
		}
	}
	out = append(out, exprTok{kind: tokEOF})
	return out, nil
}

func isIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isIdentCont(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9') || c == '.' || c == '-'
}

type astKind uint8

const (
	astOr astKind = iota
	astAnd
	astNot
	astCmp
	astTruthy
	astEvery
	astModCmp
)

type astValKind uint8

const (
	valNull astValKind = iota
	valBool
	valNum
	valStr
	valIdent
)

type astVal struct {
	kind astValKind
	b    bool
	num  float64
	unit string
	str  string
}

type astNode struct {
	kind  astKind
	op    exprTokKind
	left  *astNode
	right *astNode
	field string
	mod   int64
	rhs   astVal
}

type exprParser struct {
	toks []exprTok
	pos  int
}

func (p *exprParser) peek() exprTok {
	if p.pos >= len(p.toks) {
		return exprTok{kind: tokEOF}
	}
	return p.toks[p.pos]
}

func (p *exprParser) next() exprTok {
	t := p.peek()
	if p.pos < len(p.toks) {
		p.pos++
	}
	return t
}

func parseExprAST(src string) (*astNode, error) {
	toks, err := lexExpr(src)
	if err != nil {
		return nil, err
	}
	if len(toks) == 1 && toks[0].kind == tokEOF {
		return nil, errors.New("expr: empty predicate")
	}
	p := &exprParser{toks: toks}
	node, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tokEOF {
		return nil, fmt.Errorf("expr: unexpected token %q", p.peek().text)
	}
	return node, nil
}

func (p *exprParser) parseOr() (*astNode, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokOr {
		p.next()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &astNode{kind: astOr, left: left, right: right}
	}
	return left, nil
}

func (p *exprParser) parseAnd() (*astNode, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokAnd {
		p.next()
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		left = &astNode{kind: astAnd, left: left, right: right}
	}
	return left, nil
}

func (p *exprParser) parseUnary() (*astNode, error) {
	if p.peek().kind == tokNot {
		p.next()
		sub, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &astNode{kind: astNot, left: sub}, nil
	}
	return p.parsePrimary()
}

func (p *exprParser) parsePrimary() (*astNode, error) {
	if p.peek().kind == tokLParen {
		p.next()
		inner, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if p.next().kind != tokRParen {
			return nil, errors.New("expr: missing closing ')'")
		}
		return inner, nil
	}
	t := p.next()
	if t.kind != tokIdent {
		return nil, fmt.Errorf("expr: expected field identifier, got %q", t.text)
	}
	lower := strings.ToLower(t.text)
	// Support "every N" or "frame.every N".
	if (lower == "every" || lower == "frame.every") && p.peek().kind == tokNumber {
		nt := p.next()
		n := int64(nt.num)
		if n <= 0 || float64(n) != nt.num {
			return nil, fmt.Errorf("expr: every requires positive integer, got %q", nt.text)
		}
		return &astNode{kind: astEvery, field: lower, mod: n}, nil
	}

	// Support "field % N == M" (or !=, >, etc.).
	if p.peek().kind == tokMod {
		p.next()
		nt := p.next()
		if nt.kind != tokNumber {
			return nil, fmt.Errorf("expr: expected modulo divisor, got %q", nt.text)
		}
		m := int64(nt.num)
		if m <= 0 || float64(m) != nt.num {
			return nil, fmt.Errorf("expr: modulo requires positive integer divisor, got %q", nt.text)
		}
		op := p.next()
		if op.kind < tokEq || op.kind > tokLe {
			return nil, fmt.Errorf("expr: expected comparison operator after modulo, got %q", op.text)
		}
		rhs, err := p.parseVal()
		if err != nil {
			return nil, err
		}
		if rhs.kind != valNum {
			return nil, errors.New("expr: modulo comparison expects numeric RHS")
		}
		return &astNode{kind: astModCmp, op: op.kind, field: t.text, mod: m, rhs: rhs}, nil
	}

	nt := p.peek()
	if nt.kind >= tokEq && nt.kind <= tokContains {
		p.next()
		rhs, err := p.parseVal()
		if err != nil {
			return nil, err
		}
		return &astNode{kind: astCmp, op: nt.kind, field: t.text, rhs: rhs}, nil
	}
	return &astNode{kind: astTruthy, field: t.text}, nil
}

func (p *exprParser) parseVal() (astVal, error) {
	t := p.next()
	switch t.kind {
	case tokNumber:
		return astVal{kind: valNum, num: t.num, unit: t.unit, str: t.text}, nil
	case tokString:
		return astVal{kind: valStr, str: t.text}, nil
	case tokIdent:
		switch strings.ToLower(t.text) {
		case "true":
			return astVal{kind: valBool, b: true, str: t.text}, nil
		case "false":
			return astVal{kind: valBool, b: false, str: t.text}, nil
		case "null", "nil":
			return astVal{kind: valNull, str: t.text}, nil
		default:
			return astVal{kind: valIdent, str: t.text}, nil
		}
	default:
		return astVal{}, fmt.Errorf("expr: expected literal value, got %q", t.text)
	}
}

// ---------- Flat Compiled Rule Predicate Engine (0 allocs on Eval) ----------

type ruleFieldID uint8

const (
	rfNone ruleFieldID = iota
	// Frame fields
	rfFrameNum
	rfFrameSeq
	rfFrameTotalMS
	rfFrameBudgetMS
	rfFrameJank
	rfFrameRootRebuild
	rfFrameFullDamage
	rfFrameSkipped
	rfFrameColdResume
	rfFrameOverlayActive
	rfFrameDraws
	rfFrameInstances
	rfFrameRebuiltScopes
	rfFrameUploadBytes
	rfFrameDamageRects
	rfFrameBlurPasses
	rfFrameDirtyMask
	rfFrameResidencyTier
	rfFrameWake
	rfFrameEvery
	rfFrameItemCount
	rfFrameParamCount
	rfFrameTransformCount
	rfFrameClipCount
	rfFrameGlyphRunCount
	rfFrameActiveChannels
	rfFrameActiveInteractiveLeases
	rfFrameBufferAgeHits
	rfFrameCullMode
	rfFrameMemorylessDepth
	rfFrameScratchRTBytes
	rfFrameSnapshotBuildNS
	rfPhaseInputMS
	rfPhaseAnimateMS
	rfPhaseBuildMS
	rfPhaseLayoutMS
	rfPhaseCompileMS
	rfPhaseGPUEncodeMS
	rfPhaseGPUPresentMS
	rfPhaseRenderMS
	rfPhaseAccessMS
	// Input fields
	rfInputSeq
	rfInputDurationMS
	rfInputKind
	rfInputOutcome
	rfInputX
	rfInputY
	rfInputHitNode
	rfInputLayerID
	rfInputZOrder
	rfInputHasHit
	rfInputNeedsL2
	rfInputHoverChanged
	rfInputPressChanged
	rfInputFocusChanged
	// Scope fields
	rfScopeSeq
	rfScopeFrame
	rfScopeID
	rfScopeReason
)

type compiledOpKind uint8

const (
	opConstTrue compiledOpKind = iota
	opAnd
	opOr
	opNot
	opTruthy
	opCmp
	opEvery
	opModCmp
)

type compiledNode struct {
	kind  compiledOpKind
	op    exprTokKind
	left  int16
	right int16
	field ruleFieldID
	mod   int64
	vkind astValKind
	bval  bool
	fval  float64
	enum  int64
	sval  string // lowercased identifier / literal for ~=
}

// CompiledRulePred evaluates compiled event predicates against probe telemetry
// records without reflection, maps, or heap allocations.
type CompiledRulePred struct {
	event    string
	needMask probe.Mask
	nodes    []compiledNode // root is len(nodes)-1 when > 0
	jsonPred *CompiledJSONPred
	pollSrc  string
}

// EventKind returns "frame", "input", "scope", "poll", or "manual".
func (p *CompiledRulePred) EventKind() string {
	if p == nil || p.event == "" {
		return "frame"
	}
	return p.event
}

// RequiredMask returns the minimal probe.Mask required by fields in p.
func (p *CompiledRulePred) RequiredMask() probe.Mask {
	if p == nil {
		return probe.MaskOff
	}
	return p.needMask
}

// CompileRulePred validates and compiles a rule predicate expression once.
func CompileRulePred(eventHint, expr string) (*CompiledRulePred, error) {
	ev := strings.ToLower(strings.TrimSpace(eventHint))
	src := strings.TrimSpace(expr)

	switch ev {
	case "", "auto", "frame", "input", "scope", "poll", "manual":
	default:
		return nil, fmt.Errorf("rule: unknown event kind %q (expected frame|input|scope|poll|manual)", eventHint)
	}

	if ev == "manual" {
		if src != "" {
			return nil, errors.New("rule: manual event cannot combine with a telemetry predicate")
		}
		return &CompiledRulePred{
			event: "manual",
			nodes: []compiledNode{{kind: opConstTrue}},
		}, nil
	}

	if ev == "poll" {
		if src == "" {
			return &CompiledRulePred{
				event:   "poll",
				pollSrc: "true",
			}, nil
		}
		jp, err := CompileJSONPred(src)
		if err != nil {
			return nil, err
		}
		return &CompiledRulePred{
			event:    "poll",
			jsonPred: jp,
			pollSrc:  src,
		}, nil
	}

	if src == "" {
		switch ev {
		case "", "auto", "frame":
			return &CompiledRulePred{
				event:    "frame",
				needMask: probe.MaskFrame,
				nodes:    []compiledNode{{kind: opConstTrue}},
			}, nil
		case "input":
			return &CompiledRulePred{
				event:    "input",
				needMask: probe.MaskInput,
				nodes:    []compiledNode{{kind: opConstTrue}},
			}, nil
		case "scope":
			return &CompiledRulePred{
				event:    "scope",
				needMask: probe.MaskAttribution,
				nodes:    []compiledNode{{kind: opConstTrue}},
			}, nil
		}
	}

	ast, err := parseExprAST(src)
	if err != nil {
		return nil, err
	}

	detectedEv := ev
	if detectedEv == "auto" {
		detectedEv = ""
	}
	var nodes []compiledNode
	var mask probe.Mask
	var compileNode func(n *astNode) (int16, error)
	compileNode = func(n *astNode) (int16, error) {
		switch n.kind {
		case astOr, astAnd:
			l, err := compileNode(n.left)
			if err != nil {
				return 0, err
			}
			r, err := compileNode(n.right)
			if err != nil {
				return 0, err
			}
			kind := opAnd
			if n.kind == astOr {
				kind = opOr
			}
			nodes = append(nodes, compiledNode{kind: kind, left: l, right: r})
			return int16(len(nodes) - 1), nil
		case astNot:
			l, err := compileNode(n.left)
			if err != nil {
				return 0, err
			}
			nodes = append(nodes, compiledNode{kind: opNot, left: l})
			return int16(len(nodes) - 1), nil
		case astEvery:
			if detectedEv != "" && detectedEv != "frame" {
				return 0, fmt.Errorf("rule: %q is only valid for frame rules", n.field)
			}
			detectedEv = "frame"
			mask |= probe.MaskFrame
			nodes = append(nodes, compiledNode{kind: opEvery, field: rfFrameEvery, mod: n.mod})
			return int16(len(nodes) - 1), nil
		case astTruthy, astCmp, astModCmp:
			rf, fEv, fMask, err := resolveRuleField(n.field)
			if err != nil {
				return 0, err
			}
			if detectedEv == "" {
				detectedEv = fEv
			} else if detectedEv != fEv {
				return 0, fmt.Errorf("rule: cannot mix %s field %q in %s predicate", fEv, n.field, detectedEv)
			}
			mask |= fMask
			cn := compiledNode{
				op:    n.op,
				field: rf,
				mod:   n.mod,
				enum:  -1,
			}
			switch n.kind {
			case astTruthy:
				cn.kind = opTruthy
			case astModCmp:
				cn.kind = opModCmp
				cn.vkind = valNum
				cn.fval = n.rhs.num
			case astCmp:
				cn.kind = opCmp
				cn.vkind = n.rhs.kind
				cn.bval = n.rhs.b
				cn.sval = n.rhs.str
				cn.fval = scaleNumberForField(rf, n.rhs.num, n.rhs.unit)
				if n.rhs.kind == valIdent || n.rhs.kind == valStr {
					if enumVal, ok := resolveEnumLiteral(rf, n.rhs.str); ok {
						cn.enum = enumVal
					}
				}
			}
			nodes = append(nodes, cn)
			return int16(len(nodes) - 1), nil
		default:
			return 0, errors.New("rule: unsupported predicate AST node")
		}
	}

	if _, err := compileNode(ast); err != nil {
		return nil, err
	}
	if detectedEv == "" {
		detectedEv = "frame"
	}
	return &CompiledRulePred{
		event:    detectedEv,
		needMask: mask,
		nodes:    nodes,
	}, nil
}

func scaleNumberForField(rf ruleFieldID, num float64, unit string) float64 {
	if unit == "" {
		return num
	}
	if rf == rfFrameSnapshotBuildNS {
		switch unit {
		case "ns":
			return num
		case "us":
			return num * 1e3
		case "ms":
			return num * 1e6
		case "s":
			return num * 1e9
		default:
			return num
		}
	}
	// All other compiled timing fields expose milliseconds cleanly.
	switch unit {
	case "ns":
		return num / 1e6
	case "us":
		return num / 1e3
	case "ms":
		return num
	case "s":
		return num * 1000.0
	default:
		return num
	}
}

type ruleFieldMeta struct {
	id   ruleFieldID
	ev   string
	mask probe.Mask
}

var ruleFieldTable = map[string]ruleFieldMeta{
	"frame.frame": {rfFrameNum, "frame", probe.MaskFrame}, "frame.num": {rfFrameNum, "frame", probe.MaskFrame},
	"seq": {rfFrameSeq, "frame", probe.MaskFrame}, "total_ms": {rfFrameTotalMS, "frame", probe.MaskFrame},
	"budget_ms": {rfFrameBudgetMS, "frame", probe.MaskFrame}, "jank": {rfFrameJank, "frame", probe.MaskFrame | probe.MaskJank},
	"root_rebuild": {rfFrameRootRebuild, "frame", probe.MaskFrame | probe.MaskAttribution},
	"full_damage":  {rfFrameFullDamage, "frame", probe.MaskFrame}, "skipped": {rfFrameSkipped, "frame", probe.MaskFrame},
	"cold_resume": {rfFrameColdResume, "frame", probe.MaskFrame}, "overlay_active": {rfFrameOverlayActive, "frame", probe.MaskFrame},
	"draws": {rfFrameDraws, "frame", probe.MaskFrame}, "instances": {rfFrameInstances, "frame", probe.MaskFrame},
	"rebuilt_scopes": {rfFrameRebuiltScopes, "frame", probe.MaskFrame | probe.MaskAttribution},
	"upload_bytes":   {rfFrameUploadBytes, "frame", probe.MaskFrame}, "uploaded_bytes": {rfFrameUploadBytes, "frame", probe.MaskFrame},
	"damage_rects": {rfFrameDamageRects, "frame", probe.MaskFrame}, "blur_passes": {rfFrameBlurPasses, "frame", probe.MaskGPU},
	"dirty_mask": {rfFrameDirtyMask, "frame", probe.MaskFrame}, "residency_tier": {rfFrameResidencyTier, "frame", probe.MaskFrame},
	"wake": {rfFrameWake, "frame", probe.MaskFrame}, "item_count": {rfFrameItemCount, "frame", probe.MaskGPU},
	"param_count": {rfFrameParamCount, "frame", probe.MaskGPU}, "transform_count": {rfFrameTransformCount, "frame", probe.MaskGPU},
	"clip_count": {rfFrameClipCount, "frame", probe.MaskGPU}, "glyph_run_count": {rfFrameGlyphRunCount, "frame", probe.MaskGPU},
	"active_channels": {rfFrameActiveChannels, "frame", probe.MaskGPU}, "active_interactive_leases": {rfFrameActiveInteractiveLeases, "frame", probe.MaskGPU},
	"buffer_age_hits": {rfFrameBufferAgeHits, "frame", probe.MaskGPU}, "cull_mode": {rfFrameCullMode, "frame", probe.MaskGPU},
	"memoryless_depth": {rfFrameMemorylessDepth, "frame", probe.MaskGPU}, "scratch_rt_bytes": {rfFrameScratchRTBytes, "frame", probe.MaskGPU},
	"snapshot_build_ns": {rfFrameSnapshotBuildNS, "frame", probe.MaskGPU},
	"phase.input_ms":    {rfPhaseInputMS, "frame", probe.MaskPhases}, "phase.animate_ms": {rfPhaseAnimateMS, "frame", probe.MaskPhases},
	"phase.build_ms": {rfPhaseBuildMS, "frame", probe.MaskPhases}, "phase.layout_ms": {rfPhaseLayoutMS, "frame", probe.MaskPhases},
	"phase.compile_ms": {rfPhaseCompileMS, "frame", probe.MaskPhases}, "phase.gpu_encode_ms": {rfPhaseGPUEncodeMS, "frame", probe.MaskPhases},
	"phase.gpu_present_ms": {rfPhaseGPUPresentMS, "frame", probe.MaskPhases}, "phase.render_ms": {rfPhaseRenderMS, "frame", probe.MaskPhases},
	"phase.access_ms": {rfPhaseAccessMS, "frame", probe.MaskPhases},
	"input.seq":       {rfInputSeq, "input", probe.MaskInput}, "input.duration_ms": {rfInputDurationMS, "input", probe.MaskInput},
	"input.kind": {rfInputKind, "input", probe.MaskInput}, "input.outcome": {rfInputOutcome, "input", probe.MaskInput},
	"input.x": {rfInputX, "input", probe.MaskInput}, "input.y": {rfInputY, "input", probe.MaskInput},
	"input.hit_node": {rfInputHitNode, "input", probe.MaskInput}, "input.layer_id": {rfInputLayerID, "input", probe.MaskInput},
	"input.z_order": {rfInputZOrder, "input", probe.MaskInput}, "input.has_hit": {rfInputHasHit, "input", probe.MaskInput},
	"input.needs_l2": {rfInputNeedsL2, "input", probe.MaskInput}, "input.hover_changed": {rfInputHoverChanged, "input", probe.MaskInput},
	"input.press_changed": {rfInputPressChanged, "input", probe.MaskInput}, "input.focus_changed": {rfInputFocusChanged, "input", probe.MaskInput},
	"scope.seq": {rfScopeSeq, "scope", probe.MaskAttribution}, "scope.frame": {rfScopeFrame, "scope", probe.MaskAttribution},
	"scope.id": {rfScopeID, "scope", probe.MaskAttribution}, "scope.reason": {rfScopeReason, "scope", probe.MaskAttribution},
}

func resolveRuleField(raw string) (rf ruleFieldID, ev string, mask probe.Mask, err error) {
	f := strings.ToLower(strings.TrimSpace(raw))
	if f == "frame" {
		f = "frame.frame"
	} else if f != "frame.frame" && f != "frame.num" {
		f = strings.TrimPrefix(f, "frame.")
	}
	if m, ok := ruleFieldTable[f]; ok {
		return m.id, m.ev, m.mask, nil
	}
	return rfNone, "", probe.MaskOff, fmt.Errorf("rule: unknown field %q", raw)
}

var (
	wakeEnumLiterals = map[string]int64{
		"none": int64(probe.WakeNone), "input": int64(probe.WakeInput), "motion": int64(probe.WakeMotion),
		"dirty": int64(probe.WakeDirty), "env": int64(probe.WakeEnv), "resize": int64(probe.WakeResize), "explicit": int64(probe.WakeExplicit),
	}
	scopeReasonEnumLiterals = map[string]int64{
		"dirty_scope": int64(probe.ReasonDirtyScope), "dirty-scope": int64(probe.ReasonDirtyScope), "dirty": int64(probe.ReasonDirtyScope),
		"env_change": int64(probe.ReasonEnvChange), "env-change": int64(probe.ReasonEnvChange), "env": int64(probe.ReasonEnvChange),
		"state_mutation": int64(probe.ReasonStateMutation), "state-mutation": int64(probe.ReasonStateMutation), "state": int64(probe.ReasonStateMutation),
		"structural_watch": int64(probe.ReasonStructuralWatch), "structural-watch": int64(probe.ReasonStructuralWatch), "structural": int64(probe.ReasonStructuralWatch),
		"root_fallback": int64(probe.ReasonRootFallback), "root-fallback": int64(probe.ReasonRootFallback), "root": int64(probe.ReasonRootFallback),
	}
)

func resolveEnumLiteral(rf ruleFieldID, lit string) (int64, bool) {
	s := strings.ToLower(strings.TrimSpace(lit))
	switch rf {
	case rfFrameWake:
		v, ok := wakeEnumLiterals[s]
		return v, ok
	case rfScopeReason:
		v, ok := scopeReasonEnumLiterals[s]
		return v, ok
	}
	return -1, false
}

// EvalFrame evaluates p against rec cleanly with zero heap allocations.
func (p *CompiledRulePred) EvalFrame(rec *probe.FrameRecord) bool {
	if p == nil || len(p.nodes) == 0 || rec == nil {
		return false
	}
	return p.evalFrameAt(len(p.nodes)-1, rec)
}

func (p *CompiledRulePred) evalFrameAt(idx int, rec *probe.FrameRecord) bool {
	cn := &p.nodes[idx]
	switch cn.kind {
	case opConstTrue:
		return true
	case opAnd:
		return p.evalFrameAt(int(cn.left), rec) && p.evalFrameAt(int(cn.right), rec)
	case opOr:
		return p.evalFrameAt(int(cn.left), rec) || p.evalFrameAt(int(cn.right), rec)
	case opNot:
		return !p.evalFrameAt(int(cn.left), rec)
	case opEvery:
		return cn.mod > 0 && rec.Frame > 0 && rec.Frame%uint64(cn.mod) == 0
	case opModCmp:
		num, ok := frameFieldNumber(cn.field, rec)
		if !ok || cn.mod <= 0 {
			return false
		}
		rem := float64(int64(num) % cn.mod)
		return cmpNumbers(cn.op, rem, cn.fval)
	case opTruthy:
		if b, ok := frameFieldBool(cn.field, rec); ok {
			return b
		}
		if num, ok := frameFieldNumber(cn.field, rec); ok {
			return num != 0
		}
		return false
	case opCmp:
		if b, ok := frameFieldBool(cn.field, rec); ok {
			if cn.vkind != valBool {
				return false
			}
			switch cn.op {
			case tokEq:
				return b == cn.bval
			case tokNe:
				return b != cn.bval
			default:
				return false
			}
		}
		if cn.enum >= 0 && (cn.field == rfFrameWake) {
			v := int64(rec.Wake)
			switch cn.op {
			case tokEq:
				return v == cn.enum
			case tokNe:
				return v != cn.enum
			default:
				return false
			}
		}
		if num, ok := frameFieldNumber(cn.field, rec); ok {
			if cn.vkind != valNum {
				return false
			}
			return cmpNumbers(cn.op, num, cn.fval)
		}
		return false
	default:
		return false
	}
}

func frameFieldBool(rf ruleFieldID, rec *probe.FrameRecord) (bool, bool) {
	switch rf {
	case rfFrameJank:
		return rec.Flags&probe.FrameFlagJank != 0, true
	case rfFrameRootRebuild:
		return rec.RootRebuild, true
	case rfFrameFullDamage:
		return rec.FullDamage, true
	case rfFrameSkipped:
		return rec.Skipped, true
	case rfFrameColdResume:
		return rec.Flags&probe.FrameFlagColdResume != 0, true
	case rfFrameOverlayActive:
		return rec.Flags&probe.FrameFlagOverlayActive != 0, true
	default:
		return false, false
	}
}

func frameFieldNumber(rf ruleFieldID, rec *probe.FrameRecord) (float64, bool) {
	switch rf {
	case rfFrameNum:
		return float64(rec.Frame), true
	case rfFrameSeq:
		return float64(rec.Seq), true
	case rfFrameTotalMS:
		return float64(rec.Total) / 1e6, true
	case rfFrameBudgetMS:
		return float64(rec.FrameBudget) / 1e6, true
	case rfFrameDraws:
		return float64(rec.Draws), true
	case rfFrameInstances:
		return float64(rec.Instances), true
	case rfFrameRebuiltScopes:
		return float64(rec.RebuiltScopes), true
	case rfFrameUploadBytes:
		return float64(rec.UploadedBytes), true
	case rfFrameDamageRects:
		return float64(rec.DamageRects), true
	case rfFrameBlurPasses:
		return float64(rec.BlurPasses), true
	case rfFrameDirtyMask:
		return float64(rec.DirtyMask), true
	case rfFrameResidencyTier:
		return float64(rec.ResidencyTier), true
	case rfFrameWake:
		return float64(rec.Wake), true
	case rfFrameItemCount:
		return float64(rec.ItemCount), true
	case rfFrameParamCount:
		return float64(rec.ParamCount), true
	case rfFrameTransformCount:
		return float64(rec.TransformCount), true
	case rfFrameClipCount:
		return float64(rec.ClipCount), true
	case rfFrameGlyphRunCount:
		return float64(rec.GlyphRunCount), true
	case rfFrameActiveChannels:
		return float64(rec.ActiveChannels), true
	case rfFrameActiveInteractiveLeases:
		return float64(rec.ActiveInteractiveLeases), true
	case rfFrameBufferAgeHits:
		return float64(rec.BufferAgeHits), true
	case rfFrameCullMode:
		return float64(rec.CullMode), true
	case rfFrameMemorylessDepth:
		return float64(rec.MemorylessDepth), true
	case rfFrameScratchRTBytes:
		return float64(rec.ScratchRTBytes), true
	case rfFrameSnapshotBuildNS:
		return float64(rec.SnapshotBuildNS), true
	case rfPhaseInputMS:
		return float64(rec.Phases[probe.PhaseInput]) / 1e6, true
	case rfPhaseAnimateMS:
		return float64(rec.Phases[probe.PhaseAnimate]) / 1e6, true
	case rfPhaseBuildMS:
		return float64(rec.Phases[probe.PhaseBuild]) / 1e6, true
	case rfPhaseLayoutMS:
		return float64(rec.Phases[probe.PhaseLayout]) / 1e6, true
	case rfPhaseCompileMS:
		return float64(rec.Phases[probe.PhaseCompile]) / 1e6, true
	case rfPhaseGPUEncodeMS:
		return float64(rec.Phases[probe.PhaseGPUEncode]) / 1e6, true
	case rfPhaseGPUPresentMS:
		return float64(rec.Phases[probe.PhaseGPUPresent]) / 1e6, true
	case rfPhaseRenderMS:
		return float64(rec.Phases[probe.PhaseGPUEncode]+rec.Phases[probe.PhaseGPUPresent]) / 1e6, true
	case rfPhaseAccessMS:
		return float64(rec.Phases[probe.PhaseAccess]) / 1e6, true
	default:
		return 0, false
	}
}

// EvalInput evaluates p against rec cleanly with zero heap allocations.
func (p *CompiledRulePred) EvalInput(rec *probe.InputRecord) bool {
	if p == nil || len(p.nodes) == 0 || rec == nil {
		return false
	}
	return p.evalInputAt(len(p.nodes)-1, rec)
}

func (p *CompiledRulePred) evalInputAt(idx int, rec *probe.InputRecord) bool {
	cn := &p.nodes[idx]
	switch cn.kind {
	case opConstTrue:
		return true
	case opAnd:
		return p.evalInputAt(int(cn.left), rec) && p.evalInputAt(int(cn.right), rec)
	case opOr:
		return p.evalInputAt(int(cn.left), rec) || p.evalInputAt(int(cn.right), rec)
	case opNot:
		return !p.evalInputAt(int(cn.left), rec)
	case opModCmp:
		num, ok := inputFieldNumber(cn.field, rec)
		if !ok || cn.mod <= 0 {
			return false
		}
		return cmpNumbers(cn.op, float64(int64(num)%cn.mod), cn.fval)
	case opTruthy:
		if b, ok := inputFieldBool(cn.field, rec); ok {
			return b
		}
		if num, ok := inputFieldNumber(cn.field, rec); ok {
			return num != 0
		}
		return false
	case opCmp:
		if b, ok := inputFieldBool(cn.field, rec); ok {
			if cn.vkind != valBool {
				return false
			}
			switch cn.op {
			case tokEq:
				return b == cn.bval
			case tokNe:
				return b != cn.bval
			default:
				return false
			}
		}
		if num, ok := inputFieldNumber(cn.field, rec); ok {
			if cn.vkind != valNum {
				return false
			}
			return cmpNumbers(cn.op, num, cn.fval)
		}
		return false
	default:
		return false
	}
}

func inputFieldBool(rf ruleFieldID, rec *probe.InputRecord) (bool, bool) {
	switch rf {
	case rfInputHasHit:
		return rec.Flags&probe.InputFlagHasHit != 0, true
	case rfInputNeedsL2:
		return rec.Flags&probe.InputFlagNeedsL2 != 0, true
	case rfInputHoverChanged:
		return rec.Flags&probe.InputFlagHoverChanged != 0, true
	case rfInputPressChanged:
		return rec.Flags&probe.InputFlagPressChanged != 0, true
	case rfInputFocusChanged:
		return rec.Flags&probe.InputFlagFocusChanged != 0, true
	default:
		return false, false
	}
}

func inputFieldNumber(rf ruleFieldID, rec *probe.InputRecord) (float64, bool) {
	switch rf {
	case rfInputSeq:
		return float64(rec.Seq), true
	case rfInputDurationMS:
		return float64(rec.Duration) / 1e6, true
	case rfInputKind:
		return float64(rec.Kind), true
	case rfInputOutcome:
		return float64(rec.Outcome), true
	case rfInputX:
		return float64(rec.X), true
	case rfInputY:
		return float64(rec.Y), true
	case rfInputHitNode:
		return float64(rec.HitNodeID), true
	case rfInputLayerID:
		return float64(rec.LayerID), true
	case rfInputZOrder:
		return float64(rec.ZOrder), true
	default:
		return 0, false
	}
}

// EvalScope evaluates p against attr cleanly with zero heap allocations.
func (p *CompiledRulePred) EvalScope(attr *probe.ScopeAttribution) bool {
	if p == nil || len(p.nodes) == 0 || attr == nil {
		return false
	}
	return p.evalScopeAt(len(p.nodes)-1, attr)
}

func (p *CompiledRulePred) evalScopeAt(idx int, attr *probe.ScopeAttribution) bool {
	cn := &p.nodes[idx]
	switch cn.kind {
	case opConstTrue:
		return true
	case opAnd:
		return p.evalScopeAt(int(cn.left), attr) && p.evalScopeAt(int(cn.right), attr)
	case opOr:
		return p.evalScopeAt(int(cn.left), attr) || p.evalScopeAt(int(cn.right), attr)
	case opNot:
		return !p.evalScopeAt(int(cn.left), attr)
	case opModCmp:
		num, ok := scopeFieldNumber(cn.field, attr)
		if !ok || cn.mod <= 0 {
			return false
		}
		return cmpNumbers(cn.op, float64(int64(num)%cn.mod), cn.fval)
	case opTruthy:
		if num, ok := scopeFieldNumber(cn.field, attr); ok {
			return num != 0
		}
		return false
	case opCmp:
		if cn.field == rfScopeReason && cn.enum >= 0 {
			v := int64(attr.Reason)
			switch cn.op {
			case tokEq:
				return v == cn.enum
			case tokNe:
				return v != cn.enum
			default:
				return false
			}
		}
		if num, ok := scopeFieldNumber(cn.field, attr); ok {
			if cn.vkind != valNum {
				return false
			}
			return cmpNumbers(cn.op, num, cn.fval)
		}
		return false
	default:
		return false
	}
}

func scopeFieldNumber(rf ruleFieldID, attr *probe.ScopeAttribution) (float64, bool) {
	switch rf {
	case rfScopeSeq:
		return float64(attr.Seq), true
	case rfScopeFrame:
		return float64(attr.Frame), true
	case rfScopeID:
		return float64(attr.ScopeID), true
	case rfScopeReason:
		return float64(attr.Reason), true
	default:
		return 0, false
	}
}

// EvalPollJSON evaluates a poll rule predicate against decoded JSON response data.
func (p *CompiledRulePred) EvalPollJSON(raw jsontext.Value) bool {
	if p == nil || p.event != "poll" {
		return false
	}
	if p.jsonPred == nil {
		return true
	}
	var root any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &root)
	}
	return p.jsonPred.Eval(root)
}

func cmpNumbers(op exprTokKind, a, b float64) bool {
	switch op {
	case tokEq:
		return a == b
	case tokNe:
		return a != b
	case tokGt:
		return a > b
	case tokGe:
		return a >= b
	case tokLt:
		return a < b
	case tokLe:
		return a <= b
	default:
		return false
	}
}

// ---------- General JSON Path Predicate Engine (Chain Guards & Poll Rules) ----------

// CompiledJSONPred evaluates a compiled boolean expression against decoded JSON values.
type CompiledJSONPred struct {
	root *astNode
}

// CompileJSONPred parses and prepares a JSON path predicate expression.
func CompileJSONPred(expr string) (*CompiledJSONPred, error) {
	node, err := parseExprAST(expr)
	if err != nil {
		return nil, err
	}
	return &CompiledJSONPred{root: node}, nil
}

// Eval evaluates p against root (map[string]any, []any, or scalar JSON value).
func (p *CompiledJSONPred) Eval(root any) bool {
	if p == nil || p.root == nil {
		return false
	}
	return evalJSONAST(p.root, root)
}

// EvalJSONPred parses and evaluates expr once against root.
func EvalJSONPred(expr string, root any) (bool, error) {
	p, err := CompileJSONPred(expr)
	if err != nil {
		return false, err
	}
	return p.Eval(root), nil
}

func evalJSONAST(n *astNode, root any) bool {
	if n == nil {
		return false
	}
	switch n.kind {
	case astOr:
		return evalJSONAST(n.left, root) || evalJSONAST(n.right, root)
	case astAnd:
		return evalJSONAST(n.left, root) && evalJSONAST(n.right, root)
	case astNot:
		return !evalJSONAST(n.left, root)
	case astTruthy:
		val, ok := resolveJSONPath(root, n.field)
		return ok && jsonTruthy(val)
	case astModCmp:
		val, ok := resolveJSONPath(root, n.field)
		if !ok || n.mod <= 0 {
			return false
		}
		num, ok := jsonFloat(val)
		if !ok {
			return false
		}
		return cmpNumbers(n.op, float64(int64(num)%n.mod), n.rhs.num)
	case astCmp:
		val, ok := resolveJSONPath(root, n.field)
		if !ok {
			if n.rhs.kind == valNull {
				return n.op == tokEq
			}
			return n.op == tokNe && n.rhs.kind != valBool
		}
		return compareJSONVal(n.op, val, n.rhs)
	default:
		return false
	}
}

func resolveJSONPath(root any, path string) (any, bool) {
	if path == "" {
		return root, true
	}
	if strings.EqualFold(path, "true") {
		return true, true
	}
	if strings.EqualFold(path, "false") {
		return false, true
	}
	cur := root
	parts := strings.Split(path, ".")
	for i, seg := range parts {
		if i == len(parts)-1 && seg == "exists" {
			return cur != nil, true
		}
		if i == len(parts)-1 && seg == "len" {
			switch v := cur.(type) {
			case []any:
				return float64(len(v)), true
			case map[string]any:
				return float64(len(v)), true
			case string:
				return float64(len(v)), true
			case nil:
				return float64(0), true
			}
		}
		switch c := cur.(type) {
		case map[string]any:
			v, ok := c[seg]
			if !ok {
				// Case-insensitive fallback lookup
				for k, mv := range c {
					if strings.EqualFold(k, seg) {
						v = mv
						ok = true
						break
					}
				}
			}
			if !ok {
				return nil, false
			}
			cur = v
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(c) {
				return nil, false
			}
			cur = c[idx]
		default:
			return nil, false
		}
	}
	return cur, true
}

func jsonTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0
	case int:
		return x != 0
	case int64:
		return x != 0
	case uint64:
		return x != 0
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	default:
		return true
	}
}

func jsonFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case uint64:
		return float64(x), true
	default:
		return 0, false
	}
}

func jsonString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	case int64:
		return strconv.FormatInt(x, 10)
	case uint64:
		return strconv.FormatUint(x, 10)
	default:
		return fmt.Sprintf("%v", x)
	}
}

func compareJSONVal(op exprTokKind, lhs any, rhs astVal) bool {
	if rhs.kind == valNull {
		isNil := lhs == nil
		switch op {
		case tokEq:
			return isNil
		case tokNe:
			return !isNil
		default:
			return false
		}
	}
	if op == tokContains {
		ls := strings.ToLower(jsonString(lhs))
		rs := strings.ToLower(rhs.str)
		return strings.Contains(ls, rs)
	}
	if lb, ok := lhs.(bool); ok {
		if rhs.kind != valBool {
			return false
		}
		switch op {
		case tokEq:
			return lb == rhs.b
		case tokNe:
			return lb != rhs.b
		default:
			return false
		}
	}
	if lnum, ok := jsonFloat(lhs); ok {
		if rhs.kind != valNum {
			return false
		}
		return cmpNumbers(op, lnum, scaleNumberForJSON(rhs.num, rhs.unit))
	}
	if lstr, ok := lhs.(string); ok {
		if rhs.kind != valStr && rhs.kind != valIdent {
			return false
		}
		switch op {
		case tokEq:
			return lstr == rhs.str
		case tokNe:
			return lstr != rhs.str
		case tokGt:
			return lstr > rhs.str
		case tokGe:
			return lstr >= rhs.str
		case tokLt:
			return lstr < rhs.str
		case tokLe:
			return lstr <= rhs.str
		}
	}
	return false
}

func scaleNumberForJSON(num float64, unit string) float64 {
	return scaleNumberForField(rfNone, num, unit)
}

// ---------- Template Expansion ----------

// TemplateContext supplies built-in and step-derived variables for ExpandTemplate.
type TemplateContext struct {
	Frame   uint64
	Seq     uint64
	TSNS    int64
	RuleID  string
	Hit     uint64
	Vars    map[string]string
	Prev    any
	Steps   map[string]any
	Trigger any
}

// ExpandTemplate substitutes placeholders such as {frame}, {seq}, {ts}, {rule},
// {hit}, {vars.<k>}, {prev.<path>}, and {step.<id_or_idx>.<path>}.
func ExpandTemplate(tmpl string, ctx TemplateContext) string {
	if strings.IndexByte(tmpl, '{') < 0 {
		return tmpl
	}
	var sb strings.Builder
	sb.Grow(len(tmpl) + 16)
	for i := 0; i < len(tmpl); {
		open := strings.IndexByte(tmpl[i:], '{')
		if open < 0 {
			sb.WriteString(tmpl[i:])
			break
		}
		sb.WriteString(tmpl[i : i+open])
		start := i + open + 1
		closeRel := strings.IndexByte(tmpl[start:], '}')
		if closeRel < 0 {
			sb.WriteString(tmpl[i+open:])
			break
		}
		inner := tmpl[start : start+closeRel]
		if lastOpen := strings.LastIndexByte(inner, '{'); lastOpen >= 0 {
			sb.WriteByte('{')
			sb.WriteString(inner[:lastOpen])
			start += lastOpen + 1
			inner = inner[lastOpen+1:]
		}
		key := strings.TrimSpace(inner)
		if val, ok := lookupTemplateKey(key, ctx); ok {
			sb.WriteString(val)
		} else {
			sb.WriteByte('{')
			sb.WriteString(inner)
			sb.WriteByte('}')
		}
		i = start + len(inner) + 1
	}
	return sb.String()
}

func lookupTemplateKey(key string, ctx TemplateContext) (string, bool) {
	switch key {
	case "frame":
		return strconv.FormatUint(ctx.Frame, 10), true
	case "seq":
		return strconv.FormatUint(ctx.Seq, 10), true
	case "ts":
		return strconv.FormatInt(ctx.TSNS, 10), true
	case "ts_ms":
		return strconv.FormatInt(ctx.TSNS/1e6, 10), true
	case "rule":
		return ctx.RuleID, true
	case "hit":
		return strconv.FormatUint(ctx.Hit, 10), true
	}
	if rest, ok := strings.CutPrefix(key, "vars."); ok {
		if ctx.Vars != nil {
			v, exists := ctx.Vars[rest]
			return v, exists
		}
		return "", false
	}
	if rest, ok := strings.CutPrefix(key, "prev."); ok {
		v, exists := resolveJSONPath(ctx.Prev, rest)
		if !exists {
			return "", false
		}
		return jsonString(v), true
	}
	if rest, ok := strings.CutPrefix(key, "step."); ok {
		id, path, _ := strings.Cut(rest, ".")
		if ctx.Steps != nil {
			root, exists := ctx.Steps[id]
			if !exists {
				return "", false
			}
			v, ok := resolveJSONPath(root, path)
			if !ok {
				return "", false
			}
			return jsonString(v), true
		}
		return "", false
	}
	if rest, ok := strings.CutPrefix(key, "trigger."); ok {
		v, exists := resolveJSONPath(ctx.Trigger, rest)
		if !exists {
			return "", false
		}
		return jsonString(v), true
	}
	return "", false
}

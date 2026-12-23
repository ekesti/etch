package svg

import (
	"slices"
	"strings"
)

type cssDecl struct {
	name      string
	val       string
	important bool
}

const (
	schemeAny uint8 = iota
	schemeLight
	schemeDark
)

const (
	maxCSSMediaDepth  = 8
	maxCSSVarDepth    = 16
	maxCSSVarOutBytes = 4096
	maxCSSVarSteps    = 256
	maxSelectorParts  = 32
)

type compoundSelector struct {
	tag     string
	id      string
	classes []string
	root    bool
}

type selectorPart struct {
	sel        compoundSelector
	combinator byte // 0 for rightmost, '>' for child, ' ' for descendant
}

type selector struct {
	parts []selectorPart // rightmost part first (matching bottom-up)
	spec  [3]int         // (ids, classes, types)
}

type cssRule struct {
	sel    selector
	decls  []cssDecl
	scheme uint8
	order  int
}

type styleSheet struct {
	rules     []cssRule
	hasScheme bool
}

type unsupportedReport struct {
	seen  map[string]struct{}
	items []string
}

func (r *unsupportedReport) add(item string) {
	if r == nil || item == "" {
		return
	}
	if r.seen == nil {
		r.seen = make(map[string]struct{}, 8)
	}
	if _, ok := r.seen[item]; ok {
		return
	}
	r.seen[item] = struct{}{}
	r.items = append(r.items, item)
}

func (r *unsupportedReport) sorted() []string {
	if r == nil || len(r.items) == 0 {
		return nil
	}
	out := slices.Clone(r.items)
	slices.Sort(out)
	return out
}

// svgProperties lists presentation attributes that participate in the CSS cascade.
var svgProperties = map[string]bool{
	"color":             true,
	"fill":              true,
	"fill-opacity":      true,
	"fill-rule":         true,
	"stroke":            true,
	"stroke-width":      true,
	"stroke-opacity":    true,
	"stroke-linecap":    true,
	"stroke-linejoin":   true,
	"stroke-miterlimit": true,
	"stroke-dasharray":  true,
	"stroke-dashoffset": true,
	"opacity":           true,
	"display":           true,
	"visibility":        true,
	"clip-path":         true,
	"clip-rule":         true,
	"paint-order":       true,
	"vector-effect":     true,
	"marker-start":      true,
	"marker-mid":        true,
	"marker-end":        true,
	"font-family":       true,
	"font-size":         true,
	"font-weight":       true,
	"font-style":        true,
	"letter-spacing":    true,
	"text-anchor":       true,
	"stop-color":        true,
	"stop-opacity":      true,
	"filter":            true,
	"mask":              true,
}

var inheritedProperties = map[string]bool{
	"color":             true,
	"fill":              true,
	"fill-opacity":      true,
	"fill-rule":         true,
	"stroke":            true,
	"stroke-width":      true,
	"stroke-opacity":    true,
	"stroke-linecap":    true,
	"stroke-linejoin":   true,
	"stroke-miterlimit": true,
	"stroke-dasharray":  true,
	"stroke-dashoffset": true,
	"visibility":        true,
	"paint-order":       true,
	"marker-start":      true,
	"marker-mid":        true,
	"marker-end":        true,
	"font-family":       true,
	"font-size":         true,
	"font-weight":       true,
	"font-style":        true,
	"letter-spacing":    true,
	"text-anchor":       true,
	"clip-rule":         true,
}

func collectStyleSheets(root *xmlNode, rep *unsupportedReport) styleSheet {
	var sh styleSheet
	var walk func(*xmlNode)
	walk = func(n *xmlNode) {
		if n == nil || n.name == "#text" {
			return
		}
		if n.name == "style" {
			cssText := nodeTextContent(n)
			parseCSSBlock(cssText, schemeAny, 0, &sh, rep)
		}
		for _, ch := range n.children {
			walk(ch)
		}
	}
	walk(root)
	return sh
}

func nodeTextContent(n *xmlNode) string {
	var b strings.Builder
	for _, ch := range n.children {
		if ch.name == "#text" {
			b.WriteString(ch.text)
		} else {
			b.WriteString(nodeTextContent(ch))
		}
	}
	return b.String()
}

func stripCSSComments(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if i+1 < len(s) && s[i] == '/' && s[i+1] == '*' {
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				break
			}
			i = i + 2 + end + 2
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func parseCSSBlock(raw string, scheme uint8, depth int, sh *styleSheet, rep *unsupportedReport) {
	if depth >= maxCSSMediaDepth {
		rep.add("@media-depth-limit")
		return
	}
	s := stripCSSComments(raw)
	for i := 0; i < len(s); {
		for i < len(s) && isCSSSpace(s[i]) {
			i++
		}
		if i >= len(s) {
			break
		}
		if s[i] == '@' {
			atStart := i
			brace := findMatchingHeader(s, i)
			if brace < 0 {
				break
			}
			header := strings.TrimSpace(s[atStart:brace])
			lowerHdr := strings.ToLower(header)
			if s[brace] == ';' {
				kw := firstWord(lowerHdr)
				rep.add(kw)
				i = brace + 1
				continue
			}
			closeBrace := findClosingBrace(s, brace)
			inner := s[brace+1 : closeBrace]
			if strings.HasPrefix(lowerHdr, "@media") {
				cond := strings.TrimSpace(header[len("@media"):])
				subScheme, supported := parseMediaScheme(cond)
				if !supported {
					rep.add("@media " + cond)
				} else {
					sh.hasScheme = true
					if scheme == schemeAny || scheme == subScheme {
						parseCSSBlock(inner, subScheme, depth+1, sh, rep)
					}
				}
			} else {
				rep.add(firstWord(lowerHdr))
			}
			i = closeBrace + 1
			continue
		}

		open := strings.IndexByte(s[i:], '{')
		if open < 0 {
			break
		}
		selStr := strings.TrimSpace(s[i : i+open])
		bracePos := i + open
		closeBrace := findClosingBrace(s, bracePos)
		body := s[bracePos+1 : closeBrace]
		decls := parseCSSDecls(body)
		for _, part := range splitSelectorList(selStr) {
			sel, ok := parseSelector(part)
			if !ok {
				if p := strings.TrimSpace(part); p != "" {
					rep.add("selector " + p)
				}
				continue
			}
			sh.rules = append(sh.rules, cssRule{
				sel:    sel,
				decls:  decls,
				scheme: scheme,
				order:  len(sh.rules),
			})
		}
		i = closeBrace + 1
	}
}

func firstWord(s string) string {
	for i := 0; i < len(s); i++ {
		if isCSSSpace(s[i]) || s[i] == '(' || s[i] == '{' || s[i] == ';' {
			return s[:i]
		}
	}
	return s
}

func findMatchingHeader(s string, start int) int {
	inStr := byte(0)
	for i := start; i < len(s); i++ {
		c := s[i]
		if inStr != 0 {
			if c == inStr && (i == 0 || s[i-1] != '\\') {
				inStr = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			inStr = c
			continue
		}
		if c == '{' || c == ';' {
			return i
		}
	}
	return -1
}

func findClosingBrace(s string, open int) int {
	depth := 0
	inStr := byte(0)
	for i := open; i < len(s); i++ {
		c := s[i]
		if inStr != 0 {
			if c == inStr && (i == 0 || s[i-1] != '\\') {
				inStr = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			inStr = c
			continue
		}
		if c == '{' {
			depth++
		} else if c == '}' {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return len(s)
}

func parseMediaScheme(cond string) (uint8, bool) {
	norm := strings.ToLower(strings.Join(strings.Fields(cond), " "))
	norm = strings.ReplaceAll(norm, ": ", ":")
	norm = strings.ReplaceAll(norm, " :", ":")
	switch norm {
	case "(prefers-color-scheme:dark)", "prefers-color-scheme:dark", "screen and (prefers-color-scheme:dark)":
		return schemeDark, true
	case "(prefers-color-scheme:light)", "prefers-color-scheme:light", "screen and (prefers-color-scheme:light)":
		return schemeLight, true
	default:
		return schemeAny, false
	}
}

func splitSelectorList(s string) []string {
	var out []string
	start := 0
	paren := 0
	bracket := 0
	inStr := byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr != 0 {
			if c == inStr && (i == 0 || s[i-1] != '\\') {
				inStr = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			inStr = c
		case '(':
			paren++
		case ')':
			if paren > 0 {
				paren--
			}
		case '[':
			bracket++
		case ']':
			if bracket > 0 {
				bracket--
			}
		case ',':
			if paren == 0 && bracket == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	out = append(out, s[start:])
	return out
}

func parseSelector(s string) (selector, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return selector{}, false
	}
	// Tokenize into compound strings and combinators (' ' or '>').
	type tok struct {
		comb byte
		raw  string
	}
	var toks []tok
	i := 0
	pendingSpace := false
	for i < len(s) {
		if isCSSSpace(s[i]) {
			pendingSpace = true
			for i < len(s) && isCSSSpace(s[i]) {
				i++
			}
			continue
		}
		if s[i] == '>' {
			toks = append(toks, tok{comb: '>'})
			pendingSpace = false
			i++
			for i < len(s) && isCSSSpace(s[i]) {
				i++
			}
			continue
		}
		if s[i] == '+' || s[i] == '~' {
			return selector{}, false
		}
		if pendingSpace && len(toks) > 0 && toks[len(toks)-1].comb == 0 {
			toks = append(toks, tok{comb: ' '})
		}
		pendingSpace = false
		start := i
		for i < len(s) && !isCSSSpace(s[i]) && s[i] != '>' && s[i] != '+' && s[i] != '~' {
			i++
		}
		toks = append(toks, tok{raw: s[start:i]})
	}
	if len(toks) == 0 || toks[len(toks)-1].comb != 0 || toks[0].comb != 0 {
		return selector{}, false
	}

	var out selector
	var nextComb byte
	for ti := len(toks) - 1; ti >= 0; ti-- {
		t := toks[ti]
		if t.comb != 0 {
			if nextComb != 0 {
				return selector{}, false
			}
			nextComb = t.comb
			continue
		}
		comp, sp, ok := parseCompoundSelector(t.raw)
		if !ok {
			return selector{}, false
		}
		out.spec[0] += sp[0]
		out.spec[1] += sp[1]
		out.spec[2] += sp[2]
		out.parts = append(out.parts, selectorPart{
			sel:        comp,
			combinator: nextComb,
		})
		if len(out.parts) > maxSelectorParts {
			return selector{}, false
		}
		nextComb = 0
	}
	return out, len(out.parts) > 0
}

func parseCompoundSelector(raw string) (compoundSelector, [3]int, bool) {
	var cs compoundSelector
	var sp [3]int
	i := 0
	for i < len(raw) {
		switch raw[i] {
		case '*':
			if i != 0 || i+1 != len(raw) && raw[i+1] != '.' && raw[i+1] != '#' && raw[i+1] != ':' {
				return cs, sp, false
			}
			i++
		case '#':
			i++
			start := i
			for i < len(raw) && raw[i] != '.' && raw[i] != '#' && raw[i+0] != ':' && raw[i] != '[' {
				i++
			}
			if i == start {
				return cs, sp, false
			}
			if cs.id != "" && cs.id != raw[start:i] {
				// Impossible match (two distinct IDs) — keep parsed cleanly with second ID
				return cs, sp, false
			}
			cs.id = raw[start:i]
			sp[0]++
		case '.':
			i++
			start := i
			for i < len(raw) && raw[i] != '.' && raw[i] != '#' && raw[i] != ':' && raw[i] != '[' {
				i++
			}
			if i == start {
				return cs, sp, false
			}
			cs.classes = append(cs.classes, raw[start:i])
			sp[1]++
		case ':':
			if strings.HasPrefix(strings.ToLower(raw[i:]), ":root") {
				cs.root = true
				sp[1]++
				i += len(":root")
			} else {
				return cs, sp, false
			}
		case '[':
			return cs, sp, false
		default:
			if i != 0 {
				return cs, sp, false
			}
			start := i
			for i < len(raw) && raw[i] != '.' && raw[i] != '#' && raw[i] != ':' && raw[i] != '[' {
				i++
			}
			cs.tag = strings.ToLower(raw[start:i])
			sp[2]++
		}
	}
	return cs, sp, true
}

func parseCSSDecls(raw string) []cssDecl {
	var out []cssDecl
	start := 0
	paren := 0
	inStr := byte(0)
	flush := func(chunk string) {
		colon := strings.IndexByte(chunk, ':')
		if colon <= 0 {
			return
		}
		name := strings.TrimSpace(chunk[:colon])
		if !strings.HasPrefix(name, "--") {
			name = strings.ToLower(name)
		}
		val := strings.TrimSpace(chunk[colon+1:])
		if val == "" {
			return
		}
		important := false
		if idx := strings.LastIndex(strings.ToLower(val), "!important"); idx >= 0 {
			if strings.TrimSpace(val[idx+len("!important"):]) == "" {
				important = true
				val = strings.TrimSpace(val[:idx])
			}
		}
		out = append(out, cssDecl{name: name, val: val, important: important})
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if inStr != 0 {
			if c == inStr && (i == 0 || raw[i-1] != '\\') {
				inStr = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			inStr = c
		case '(':
			paren++
		case ')':
			if paren > 0 {
				paren--
			}
		case ';':
			if paren == 0 {
				flush(raw[start:i])
				start = i + 1
			}
		}
	}
	if start < len(raw) {
		flush(raw[start:])
	}
	return out
}

func matchesSelector(n *xmlNode, sel selector) bool {
	if len(sel.parts) == 0 || len(sel.parts) > maxSelectorParts || !matchesCompound(n, sel.parts[0].sel) {
		return false
	}
	if len(sel.parts) == 1 {
		return true
	}
	var ancestors [maxXMLDepth]*xmlNode
	ancLen := 0
	for p := n.parent; p != nil && ancLen < maxXMLDepth; p = p.parent {
		ancestors[ancLen] = p
		ancLen++
	}
	// Stack-allocated failed-state bitset indexed by (partIdx, ancestorIdx) bounds
	// backtracking strictly to O(depth * parts) <= 4096 steps with zero heap allocs.
	var failed [maxSelectorParts][2]uint64
	var matchFrom func(pi, ancIdx int) bool
	matchFrom = func(pi, ancIdx int) bool {
		if pi >= len(sel.parts) {
			return true
		}
		if ancIdx >= ancLen {
			return false
		}
		word := ancIdx >> 6
		bit := uint64(1) << (uint(ancIdx) & 63)
		if failed[pi][word]&bit != 0 {
			return false
		}
		comb := sel.parts[pi].combinator
		target := sel.parts[pi].sel
		switch comb {
		case '>':
			if matchesCompound(ancestors[ancIdx], target) && matchFrom(pi+1, ancIdx+1) {
				return true
			}
			failed[pi][word] |= bit
			return false
		case ' ':
			for k := ancIdx; k < ancLen; k++ {
				kw := k >> 6
				kb := uint64(1) << (uint(k) & 63)
				if failed[pi][kw]&kb != 0 {
					break
				}
				if matchesCompound(ancestors[k], target) && matchFrom(pi+1, k+1) {
					return true
				}
				failed[pi][kw] |= kb
			}
			return false
		default:
			failed[pi][word] |= bit
			return false
		}
	}
	return matchFrom(1, 0)
}

func matchesCompound(n *xmlNode, c compoundSelector) bool {
	if n == nil || n.name == "#text" {
		return false
	}
	if c.root && n.parent != nil {
		return false
	}
	if c.tag != "" && n.name != c.tag {
		return false
	}
	if c.id != "" && n.id != c.id {
		return false
	}
	for _, wantCls := range c.classes {
		if !slices.Contains(n.classes, wantCls) {
			return false
		}
	}
	return true
}

func cascadeStyles(root *xmlNode, sh styleSheet, dark bool) {
	wantScheme := schemeLight
	if dark {
		wantScheme = schemeDark
	}

	type matchedDecl struct {
		decl      cssDecl
		origin    uint8 // 0=attr, 1=rule, 2=inline
		important bool
		spec      [3]int
		order     int
	}

	var walk func(*xmlNode)
	walk = func(n *xmlNode) {
		if n == nil || n.name == "#text" {
			return
		}
		n.resolved = nil
		n.own = nil
		n.custom = nil
		var custom map[string]string
		if n.parent != nil && len(n.parent.custom) > 0 {
			custom = make(map[string]string, len(n.parent.custom))
			for k, v := range n.parent.custom {
				custom[k] = v
			}
		}

		var candidates []matchedDecl
		// 1. Presentation attributes (lowest precedence, origin 0).
		for k, v := range n.attrs {
			if strings.HasPrefix(k, "--") {
				candidates = append(candidates, matchedDecl{decl: cssDecl{name: k, val: strings.TrimSpace(v)}, origin: 0})
			} else if svgProperties[k] {
				candidates = append(candidates, matchedDecl{decl: cssDecl{name: k, val: strings.TrimSpace(v)}, origin: 0})
			}
		}
		// 2. Stylesheet rules (origin 1).
		for _, r := range sh.rules {
			if r.scheme != schemeAny && r.scheme != wantScheme {
				continue
			}
			if !matchesSelector(n, r.sel) {
				continue
			}
			for _, d := range r.decls {
				candidates = append(candidates, matchedDecl{
					decl:      d,
					origin:    1,
					important: d.important,
					spec:      r.sel.spec,
					order:     r.order,
				})
			}
		}
		// 3. Inline style attributes (origin 2).
		if styleStr, ok := n.attr("style"); ok {
			for idx, d := range parseCSSDecls(styleStr) {
				candidates = append(candidates, matchedDecl{
					decl:      d,
					origin:    2,
					important: d.important,
					order:     idx,
				})
			}
		}

		// Sort ascending so later winners overwrite earlier values.
		slices.SortStableFunc(candidates, func(a, b matchedDecl) int {
			if a.important != b.important {
				if a.important {
					return 1
				}
				return -1
			}
			if a.origin != b.origin {
				if a.origin > b.origin {
					return 1
				}
				return -1
			}
			if a.origin == 1 {
				for si := range 3 {
					if a.spec[si] != b.spec[si] {
						if a.spec[si] > b.spec[si] {
							return 1
						}
						return -1
					}
				}
			}
			if a.order > b.order {
				return 1
			}
			if a.order < b.order {
				return -1
			}
			return 0
		})

		rawMap := make(map[string]string, len(candidates))
		for _, c := range candidates {
			if strings.HasPrefix(c.decl.name, "--") {
				if custom == nil {
					custom = make(map[string]string, 4)
				}
				custom[c.decl.name] = c.decl.val
				continue
			}
			rawMap[c.decl.name] = c.decl.val
		}
		// Second pass to resolve var() referencing custom properties on this element.
		n.custom = custom
		if len(rawMap) > 0 || (n.parent != nil && len(n.parent.resolved) > 0) {
			n.resolved = make(map[string]string, len(rawMap))
			n.own = make(map[string]bool, len(rawMap))
			for k, v := range rawMap {
				if strings.EqualFold(v, "inherit") && n.parent != nil {
					if pv, ok := n.parent.resolved[k]; ok {
						n.resolved[k] = pv
						n.own[k] = true
					}
					continue
				}
				var budget cssVarBudget
				if res, ok := resolveCSSVars(v, custom, 0, nil, &budget); ok {
					n.resolved[k] = res
					n.own[k] = true
				}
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
		}

		for _, ch := range n.children {
			walk(ch)
		}
	}
	walk(root)
}

type cssVarBudget struct {
	steps int
	bytes int
}

func resolveCSSVars(val string, custom map[string]string, depth int, visiting map[string]bool, budget *cssVarBudget) (string, bool) {
	if !strings.Contains(val, "var(") {
		if budget != nil {
			budget.bytes += len(val)
			if budget.bytes > maxCSSVarOutBytes {
				return "", false
			}
		}
		return val, true
	}
	if depth >= maxCSSVarDepth {
		return "", false
	}
	var out strings.Builder
	i := 0
	for i < len(val) {
		idx := strings.Index(val[i:], "var(")
		if idx < 0 {
			lit := val[i:]
			if out.Len()+len(lit) > maxCSSVarOutBytes {
				return "", false
			}
			if budget != nil {
				budget.bytes += len(lit)
				if budget.bytes > maxCSSVarOutBytes {
					return "", false
				}
			}
			out.WriteString(lit)
			break
		}
		prefix := val[i : i+idx]
		if out.Len()+len(prefix) > maxCSSVarOutBytes {
			return "", false
		}
		if budget != nil {
			budget.bytes += len(prefix)
			budget.steps++
			if budget.bytes > maxCSSVarOutBytes || budget.steps > maxCSSVarSteps {
				return "", false
			}
		}
		out.WriteString(prefix)
		start := i + idx + 4
		end := findClosingParen(val, start)
		if end < 0 {
			return "", false
		}
		inner := val[start:end]
		name, fallback, hasFallback := splitVarArgs(inner)
		name = strings.TrimSpace(name)
		if !strings.HasPrefix(name, "--") {
			return "", false
		}
		if visiting != nil && visiting[name] {
			if hasFallback {
				fb, ok := resolveCSSVars(strings.TrimSpace(fallback), custom, depth+1, visiting, budget)
				if !ok || out.Len()+len(fb) > maxCSSVarOutBytes {
					return "", false
				}
				out.WriteString(fb)
				i = end + 1
				continue
			}
			return "", false
		}
		if raw, exists := custom[name]; exists && raw != "" {
			if visiting == nil {
				visiting = make(map[string]bool, 4)
			}
			visiting[name] = true
			expanded, ok := resolveCSSVars(raw, custom, depth+1, visiting, budget)
			delete(visiting, name)
			if ok && expanded != "" {
				if out.Len()+len(expanded) > maxCSSVarOutBytes {
					return "", false
				}
				out.WriteString(expanded)
				i = end + 1
				continue
			}
			if budget != nil && (budget.steps > maxCSSVarSteps || budget.bytes > maxCSSVarOutBytes) {
				return "", false
			}
		}
		if hasFallback {
			fb, ok := resolveCSSVars(strings.TrimSpace(fallback), custom, depth+1, visiting, budget)
			if !ok || out.Len()+len(fb) > maxCSSVarOutBytes {
				return "", false
			}
			out.WriteString(fb)
			i = end + 1
			continue
		}
		return "", false
	}
	return out.String(), true
}

func findClosingParen(s string, start int) int {
	depth := 1
	inStr := byte(0)
	for i := start; i < len(s); i++ {
		c := s[i]
		if inStr != 0 {
			if c == inStr && (i == 0 || s[i-1] != '\\') {
				inStr = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			inStr = c
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func splitVarArgs(s string) (name, fallback string, hasFallback bool) {
	depth := 0
	inStr := byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr != 0 {
			if c == inStr && (i == 0 || s[i-1] != '\\') {
				inStr = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			inStr = c
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				return s[:i], s[i+1:], true
			}
		}
	}
	return s, "", false
}

func isCSSSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '\f'
}

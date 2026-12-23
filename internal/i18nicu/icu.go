package i18nicu

import (
	"fmt"
	"strconv"
	"strings"

	"ekesti.dev/etch/i18n"
)

// ArgType identifies the inferred Go parameter type for an ICU message argument.
type ArgType uint8

const (
	// ArgString represents an arbitrary string argument ({name}).
	ArgString ArgType = iota
	// ArgInt represents an integer plural selector ({count, plural, ...}).
	ArgInt
	// ArgSelect represents a select branch selector ({kind, select, ...}).
	ArgSelect
)

// MessageArg describes a named placeholder discovered in an ICU message.
type MessageArg struct {
	Name string
	Type ArgType
}

// NodeKind identifies a node inside a parsed ICU MessageFormat AST.
type NodeKind uint8

const (
	NodeLiteral NodeKind = iota
	NodeArg
	NodePound
	NodePlural
	NodeSelect
)

// ICUBranch is a single case arm in a plural or select node.
type ICUBranch struct {
	Selector string
	Nodes    []ICUNode
}

// ICUNode is one element in a parsed ICU message.
type ICUNode struct {
	Kind     NodeKind
	Text     string // NodeLiteral
	Name     string // NodeArg, NodePlural, NodeSelect
	Offset   int    // NodePlural
	Branches []ICUBranch
}

// ParsedMessage holds the AST and ordered argument metadata of one ICU message.
type ParsedMessage struct {
	Nodes []ICUNode
	Args  []MessageArg
}

// ParseMessage parses an ICU MessageFormat string into its AST and argument list.
// Follows ICU's rule where an ASCII apostrophe only starts a quoted literal if
// followed by '{', '}', '#' (inside plural), or another '\''.
func ParseMessage(raw string) (*ParsedMessage, error) {
	p := icuParser{src: raw}
	nodes, err := p.parsePattern(false, false)
	if err != nil {
		return nil, err
	}
	pm := &ParsedMessage{Nodes: nodes}
	seen := make(map[string]int)
	if err := collectArgs(nodes, seen, &pm.Args); err != nil {
		return nil, err
	}
	return pm, nil
}

func collectArgs(nodes []ICUNode, seen map[string]int, out *[]MessageArg) error {
	for _, n := range nodes {
		switch n.Kind {
		case NodeArg:
			if _, ok := seen[n.Name]; !ok {
				seen[n.Name] = len(*out)
				*out = append(*out, MessageArg{Name: n.Name, Type: ArgString})
			}
		case NodePlural:
			if idx, ok := seen[n.Name]; !ok {
				seen[n.Name] = len(*out)
				*out = append(*out, MessageArg{Name: n.Name, Type: ArgInt})
			} else if (*out)[idx].Type == ArgSelect {
				return fmt.Errorf("argument %q used as both plural and select", n.Name)
			} else {
				(*out)[idx].Type = ArgInt
			}
			for _, br := range n.Branches {
				if err := collectArgs(br.Nodes, seen, out); err != nil {
					return err
				}
			}
		case NodeSelect:
			if idx, ok := seen[n.Name]; !ok {
				seen[n.Name] = len(*out)
				*out = append(*out, MessageArg{Name: n.Name, Type: ArgSelect})
			} else if (*out)[idx].Type == ArgInt {
				return fmt.Errorf("argument %q used as both plural and select", n.Name)
			} else {
				(*out)[idx].Type = ArgSelect
			}
			for _, br := range n.Branches {
				if err := collectArgs(br.Nodes, seen, out); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

type icuParser struct {
	src string
	pos int
}

func (p *icuParser) parsePattern(inBraces, inPlural bool) ([]ICUNode, error) {
	var nodes []ICUNode
	var lit strings.Builder
	flushLit := func() {
		if lit.Len() > 0 {
			nodes = append(nodes, ICUNode{Kind: NodeLiteral, Text: lit.String()})
			lit.Reset()
		}
	}

	for p.pos < len(p.src) {
		ch := p.src[p.pos]
		switch ch {
		case '\'':
			if p.pos+1 < len(p.src) {
				next := p.src[p.pos+1]
				if next == '\'' {
					lit.WriteByte('\'')
					p.pos += 2
					continue
				}
				if next == '{' || next == '}' || (inPlural && next == '#') {
					p.pos++ // skip opening quote
					for p.pos < len(p.src) {
						if p.src[p.pos] == '\'' {
							if p.pos+1 < len(p.src) && p.src[p.pos+1] == '\'' {
								lit.WriteByte('\'')
								p.pos += 2
								continue
							}
							p.pos++ // skip closing quote
							break
						}
						lit.WriteByte(p.src[p.pos])
						p.pos++
					}
					continue
				}
			}
			lit.WriteByte('\'')
			p.pos++

		case '}':
			if !inBraces {
				return nil, fmt.Errorf("unexpected '}' at byte %d in %q", p.pos, p.src)
			}
			p.pos++
			flushLit()
			return nodes, nil

		case '#':
			if inPlural {
				flushLit()
				nodes = append(nodes, ICUNode{Kind: NodePound})
				p.pos++
			} else {
				lit.WriteByte('#')
				p.pos++
			}

		case '{':
			flushLit()
			node, err := p.parsePlaceholder(inPlural)
			if err != nil {
				return nil, err
			}
			nodes = append(nodes, node)

		default:
			lit.WriteByte(ch)
			p.pos++
		}
	}

	if inBraces {
		return nil, fmt.Errorf("unterminated '{' in %q", p.src)
	}
	flushLit()
	return nodes, nil
}

func (p *icuParser) skipWS() {
	for p.pos < len(p.src) {
		switch p.src[p.pos] {
		case ' ', '\t', '\r', '\n':
			p.pos++
		default:
			return
		}
	}
}

func (p *icuParser) readToken() string {
	p.skipWS()
	start := p.pos
	for p.pos < len(p.src) {
		switch p.src[p.pos] {
		case ' ', '\t', '\r', '\n', ',', '{', '}':
			return p.src[start:p.pos]
		default:
			p.pos++
		}
	}
	return p.src[start:p.pos]
}

func isValidPluralSelector(sel string) bool {
	if strings.HasPrefix(sel, "=") {
		num := sel[1:]
		if num == "" {
			return false
		}
		start := 0
		if num[0] == '-' {
			if len(num) == 1 {
				return false
			}
			start = 1
		}
		for i := start; i < len(num); i++ {
			if num[i] < '0' || num[i] > '9' {
				return false
			}
		}
		_, err := strconv.Atoi(num)
		return err == nil
	}
	_, ok := i18n.ParsePlural(sel)
	return ok
}

func (p *icuParser) parsePlaceholder(inPlural bool) (ICUNode, error) {
	p.pos++ // skip '{'
	name := p.readToken()
	if name == "" {
		return ICUNode{}, fmt.Errorf("empty placeholder at byte %d in %q", p.pos, p.src)
	}
	p.skipWS()
	if p.pos >= len(p.src) {
		return ICUNode{}, fmt.Errorf("unterminated placeholder %q in %q", name, p.src)
	}
	if p.src[p.pos] == '}' {
		p.pos++
		return ICUNode{Kind: NodeArg, Name: name}, nil
	}
	if p.src[p.pos] != ',' {
		return ICUNode{}, fmt.Errorf("expected ',' or '}' after %q at byte %d in %q", name, p.pos, p.src)
	}
	p.pos++ // skip ','
	kindTok := p.readToken()
	switch kindTok {
	case "plural", "select":
	default:
		return ICUNode{}, fmt.Errorf("unsupported ICU format %q for %q in %q", kindTok, name, p.src)
	}
	p.skipWS()
	if p.pos >= len(p.src) || p.src[p.pos] != ',' {
		return ICUNode{}, fmt.Errorf("expected ',' after %q in %q", kindTok, p.src)
	}
	p.pos++ // skip ','

	isPlural := kindTok == "plural"
	offset := 0
	seenOffset := false
	var branches []ICUBranch
	seenSel := make(map[string]bool)
	hasOther := false
	for {
		p.skipWS()
		if p.pos >= len(p.src) {
			return ICUNode{}, fmt.Errorf("unterminated %s block for %q in %q", kindTok, name, p.src)
		}
		if p.src[p.pos] == '}' {
			p.pos++
			break
		}
		sel := p.readToken()
		if sel == "" {
			return ICUNode{}, fmt.Errorf("expected selector in %s %q at byte %d", kindTok, name, p.pos)
		}
		if isPlural && strings.HasPrefix(sel, "offset:") {
			if len(branches) > 0 {
				return ICUNode{}, fmt.Errorf("plural offset %q must appear before branches in %q", sel, p.src)
			}
			if seenOffset {
				return ICUNode{}, fmt.Errorf("duplicate plural offset %q in %q", sel, p.src)
			}
			n, err := strconv.Atoi(strings.TrimPrefix(sel, "offset:"))
			if err != nil || n < 0 {
				return ICUNode{}, fmt.Errorf("invalid plural offset %q in %q", sel, p.src)
			}
			offset = n
			seenOffset = true
			continue
		}
		if isPlural && !isValidPluralSelector(sel) {
			return ICUNode{}, fmt.Errorf("invalid plural selector %q for %q in %q", sel, name, p.src)
		}
		if seenSel[sel] {
			return ICUNode{}, fmt.Errorf("duplicate %s selector %q for %q in %q", kindTok, sel, name, p.src)
		}
		seenSel[sel] = true
		p.skipWS()
		if p.pos >= len(p.src) || p.src[p.pos] != '{' {
			return ICUNode{}, fmt.Errorf("expected '{' after selector %q in %q", sel, p.src)
		}
		p.pos++ // skip '{'
		body, err := p.parsePattern(true, inPlural || isPlural)
		if err != nil {
			return ICUNode{}, err
		}
		if sel == "other" {
			hasOther = true
		}
		branches = append(branches, ICUBranch{Selector: sel, Nodes: body})
	}
	if len(branches) == 0 || !hasOther {
		return ICUNode{}, fmt.Errorf("%s %q must contain an 'other' branch in %q", kindTok, name, p.src)
	}
	kind := NodeSelect
	if isPlural {
		kind = NodePlural
	}
	return ICUNode{Kind: kind, Name: name, Offset: offset, Branches: branches}, nil
}

// TrimPluralBranches strips plural keyword branches that locale does not use
// (while preserving exact matches like =0 and "other") and re-renders clean ICU.
func TrimPluralBranches(raw, locale string) (string, error) {
	pm, err := ParseMessage(raw)
	if err != nil {
		return "", err
	}
	allowed := make(map[string]bool, 6)
	for _, cat := range i18n.PluralCategories(locale) {
		allowed[cat.String()] = true
	}
	allowed["other"] = true
	var b strings.Builder
	writeICUNodes(&b, pm.Nodes, false, false, allowed)
	return b.String(), nil
}

func writeICUNodes(b *strings.Builder, nodes []ICUNode, inPlural, inBraces bool, allowedPlural map[string]bool) {
	for idx, n := range nodes {
		switch n.Kind {
		case NodeLiteral:
			nextIsSpecial := inBraces && idx == len(nodes)-1
			if !nextIsSpecial && idx+1 < len(nodes) {
				switch nodes[idx+1].Kind {
				case NodeArg, NodePlural, NodeSelect:
					nextIsSpecial = true
				case NodePound:
					nextIsSpecial = inPlural
				}
			}
			writeICULiteral(b, n.Text, inPlural, nextIsSpecial)
		case NodeArg:
			b.WriteByte('{')
			b.WriteString(n.Name)
			b.WriteByte('}')
		case NodePound:
			b.WriteByte('#')
		case NodePlural:
			b.WriteByte('{')
			b.WriteString(n.Name)
			b.WriteString(", plural,")
			if n.Offset > 0 {
				b.WriteString(" offset:")
				b.WriteString(strconv.Itoa(n.Offset))
			}
			for _, br := range n.Branches {
				if allowedPlural != nil && !strings.HasPrefix(br.Selector, "=") && !allowedPlural[br.Selector] {
					continue
				}
				b.WriteByte(' ')
				b.WriteString(br.Selector)
				b.WriteString(" {")
				writeICUNodes(b, br.Nodes, true, true, allowedPlural)
				b.WriteByte('}')
			}
			b.WriteByte('}')
		case NodeSelect:
			b.WriteByte('{')
			b.WriteString(n.Name)
			b.WriteString(", select,")
			for _, br := range n.Branches {
				b.WriteByte(' ')
				b.WriteString(br.Selector)
				b.WriteString(" {")
				writeICUNodes(b, br.Nodes, inPlural, true, allowedPlural)
				b.WriteByte('}')
			}
			b.WriteByte('}')
		}
	}
}

func writeICULiteral(b *strings.Builder, s string, inPlural, nextIsSpecial bool) {
	isSpecial := func(ch byte) bool {
		return ch == '{' || ch == '}' || (inPlural && ch == '#')
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case isSpecial(ch):
			// Quote the maximal contiguous run of special bytes and apostrophes
			// together so adjacent specials ("{{", "{}", "##") or an apostrophe
			// immediately following a special ("{'a") never fuse quotes into ''.
			b.WriteByte('\'')
			for {
				if s[i] == '\'' {
					b.WriteString("''")
				} else {
					b.WriteByte(s[i])
				}
				if i+1 < len(s) && (isSpecial(s[i+1]) || s[i+1] == '\'') {
					i++
					continue
				}
				break
			}
			b.WriteByte('\'')
		case ch == '\'':
			inRun := (i > 0 && s[i-1] == '\'') || (i+1 < len(s) && s[i+1] == '\'')
			beforeSpecial := (i+1 < len(s) && isSpecial(s[i+1])) || (i+1 == len(s) && nextIsSpecial)
			if inRun || beforeSpecial {
				b.WriteString("''")
			} else {
				b.WriteByte('\'')
			}
		default:
			b.WriteByte(ch)
		}
	}
}

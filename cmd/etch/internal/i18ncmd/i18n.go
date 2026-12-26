package i18ncmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"ekesti.dev/etch/i18n"
)

type catalogFile struct {
	Locale       string
	Lookup       bool
	Keys         []string
	Messages     map[string]string
	Descriptions map[string]string
	Meta         map[string]jsontext.Value
}

func readCatalogFile(path string) (*catalogFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := jsontext.NewDecoder(bytes.NewReader(data))
	tok, err := dec.ReadToken()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if tok.Kind() != '{' {
		return nil, fmt.Errorf("%s: expected JSON object", path)
	}
	cf := &catalogFile{
		Messages:     make(map[string]string),
		Descriptions: make(map[string]string),
		Meta:         make(map[string]jsontext.Value),
	}
	for dec.PeekKind() != '}' {
		kt, err := dec.ReadToken()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		k := kt.String()
		raw, err := dec.ReadValue()
		if err != nil {
			return nil, fmt.Errorf("%s: key %q: %w", path, k, err)
		}
		raw = raw.Clone()
		switch {
		case k == "@@locale":
			var s string
			if err := json.Unmarshal(raw, &s); err == nil {
				cf.Locale = s
			}
		case k == "@@lookup":
			var b bool
			if err := json.Unmarshal(raw, &b); err == nil {
				cf.Lookup = b
			}
		case strings.HasPrefix(k, "@"):
			msgKey := strings.TrimPrefix(k, "@")
			var meta struct {
				Description string `json:"description"`
			}
			if json.Unmarshal(raw, &meta) == nil && meta.Description != "" {
				cf.Descriptions[msgKey] = meta.Description
			}
			cf.Meta[k] = raw
		default:
			var s string
			if err := json.Unmarshal(raw, &s); err != nil {
				return nil, fmt.Errorf("%s: key %q must be a JSON string: %w", path, k, err)
			}
			if _, exists := cf.Messages[k]; !exists {
				cf.Keys = append(cf.Keys, k)
			}
			cf.Messages[k] = s
		}
	}
	if _, err := dec.ReadToken(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if _, err := dec.ReadToken(); err != io.EOF {
		if err == nil {
			err = fmt.Errorf("unexpected trailing JSON token")
		}
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cf, nil
}

func loadAllCatalogs(dir, source string) (srcTag string, src *catalogFile, targets map[string]*catalogFile, targetOrder []string, err error) {
	if strings.TrimSpace(dir) == "" {
		dir = "locales"
	}
	if strings.TrimSpace(source) == "" {
		source = "en"
	}
	srcTag = i18n.Normalize(source)
	if srcTag == "" {
		srcTag = source
	}
	srcPath := filepath.Join(dir, source+".json")
	src, err = readCatalogFile(srcPath)
	if err != nil {
		return "", nil, nil, nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", nil, nil, nil, err
	}
	targets = make(map[string]*catalogFile)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
			continue
		}
		lang := strings.TrimSuffix(name, ".json")
		if lang == source || i18n.Normalize(lang) == srcTag {
			continue
		}
		cf, rerr := readCatalogFile(filepath.Join(dir, name))
		if rerr != nil {
			return "", nil, nil, nil, rerr
		}
		targets[lang] = cf
		targetOrder = append(targetOrder, lang)
	}
	slices.Sort(targetOrder)
	return srcTag, src, targets, targetOrder, nil
}

func quoteJSON(s string) string {
	b, _ := jsontext.AppendQuote(nil, s)
	return string(b)
}

func hashText(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:4])
}

// exportIdent converts a catalog key (e.g. "uiFontSize", "infoCJK", "foo_bar")
// into an exported Go identifier while preserving existing uppercase acronyms.
func exportIdent(key string) string {
	var b strings.Builder
	capNext := true
	for _, r := range key {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			capNext = true
			continue
		}
		if b.Len() == 0 && unicode.IsDigit(r) {
			b.WriteString("Msg")
		}
		if capNext {
			b.WriteRune(unicode.ToUpper(r))
			capNext = false
		} else {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "Msg"
	}
	return b.String()
}

var goKeywords = map[string]bool{
	"break": true, "default": true, "func": true, "interface": true, "select": true,
	"case": true, "defer": true, "go": true, "map": true, "struct": true,
	"chan": true, "else": true, "goto": true, "package": true, "switch": true,
	"const": true, "fallthrough": true, "if": true, "range": true, "type": true,
	"continue": true, "for": true, "import": true, "return": true, "var": true,
	"string": true, "int": true, "bool": true, "error": true,
	"i18n": true, "strings": true, "slices": true, "msgs": true,
	"_b": true, "_idx": true, "_pseudo": true, "_loc": true,
}

var reservedCatalogExports = []string{
	"Languages", "Messages", "In", "Has", "Args", "Lookup", "FormatWith",
}

// assignCatalogIdents deterministically maps catalog keys to collision-free
// Go method and lazy-Text identifiers, pre-seeding reserved package exports.
// Both codegen and unused-key checking use this function so renamed keys stay
// synchronized.
func assignCatalogIdents(keys []string) (idents map[string]string, textIdents map[string]string) {
	used := make(map[string]int, len(keys)*2+len(reservedCatalogExports))
	for _, r := range reservedCatalogExports {
		used[r] = 1
	}
	idents = make(map[string]string, len(keys))
	textIdents = make(map[string]string, len(keys))
	for _, key := range keys {
		base := exportIdent(key)
		ident := base
		if n := used[base]; n > 0 {
			for {
				n++
				cand := base + strconv.Itoa(n)
				if used[cand] == 0 {
					ident = cand
					used[base] = n
					used[cand] = 1
					break
				}
			}
		} else {
			used[base] = 1
		}
		idents[key] = ident
	}
	for _, key := range keys {
		ident := idents[key]
		tid := ident + "Text"
		if used[tid] > 0 {
			tid = ident + "LazyText"
		}
		if used[tid] > 0 {
			for n := 2; ; n++ {
				cand := ident + "LazyText" + strconv.Itoa(n)
				if used[cand] == 0 {
					tid = cand
					break
				}
			}
		}
		used[tid] = 1
		textIdents[key] = tid
	}
	return idents, textIdents
}

func shouldSkipScanDir(name string) bool {
	if name == "." {
		return false
	}
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch name {
	case "vendor", "node_modules", "dist", "testdata":
		return true
	}
	return false
}

func paramIdent(argName string, used map[string]int) string {
	var b strings.Builder
	for _, r := range argName {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			if b.Len() == 0 && unicode.IsDigit(r) {
				b.WriteByte('p')
			}
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	base := b.String()
	if base == "" {
		base = "arg"
	}
	if goKeywords[base] {
		base += "Arg"
	}
	if idx, exists := used[base]; exists {
		used[base] = idx + 1
		return base + strconv.Itoa(idx+1)
	}
	used[base] = 1
	return base
}

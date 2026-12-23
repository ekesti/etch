package i18ncmd

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

// ExtractOptions configures `etch i18n extract`.
type ExtractOptions struct {
	Dir       string
	Source    string
	ScanDirs  []string
	StateFile string
}

// ExtractResult summarizes inline strings extracted into the source catalog.
type ExtractResult struct {
	SourceFile string
	Found      int
	Added      int
}

type extractedString struct {
	Key     string
	Text    string
	Comment string
}

// Extract scans Go source files for `i18n.T(literal[, comment])` calls, updates
// `<dir>/<source>.json`, marks removed inline keys stale in the drift state,
// and runs Sync against target locale files.
func Extract(opts ExtractOptions) (ExtractResult, error) {
	if strings.TrimSpace(opts.Dir) == "" {
		opts.Dir = "locales"
	}
	if strings.TrimSpace(opts.Source) == "" {
		opts.Source = "en"
	}
	if strings.TrimSpace(opts.StateFile) == "" {
		opts.StateFile = ".i18n-state.json"
	}
	if len(opts.ScanDirs) == 0 {
		opts.ScanDirs = []string{"."}
	}

	found, err := scanInlineCalls(opts.ScanDirs, opts.Dir)
	if err != nil {
		return ExtractResult{}, err
	}
	if err := os.MkdirAll(opts.Dir, 0o755); err != nil {
		return ExtractResult{}, err
	}
	srcPath := filepath.Join(opts.Dir, opts.Source+".json")
	var cf *catalogFile
	if existing, rerr := readCatalogFile(srcPath); rerr == nil {
		cf = existing
	} else if os.IsNotExist(rerr) {
		cf = &catalogFile{
			Locale:       opts.Source,
			Messages:     make(map[string]string),
			Descriptions: make(map[string]string),
			Meta:         make(map[string]jsontext.Value),
		}
	} else {
		return ExtractResult{}, rerr
	}

	inlineKeys := make(map[string]bool, len(found))
	added := 0
	for _, item := range found {
		inlineKeys[item.Key] = true
		if _, exists := cf.Messages[item.Key]; !exists {
			cf.Keys = append(cf.Keys, item.Key)
			added++
		}
		cf.Messages[item.Key] = item.Text
		if item.Comment != "" {
			cf.Descriptions[item.Key] = item.Comment
		}
	}

	if err := writeSourceCatalog(srcPath, opts.Source, cf); err != nil {
		return ExtractResult{}, err
	}

	statePath := filepath.Join(opts.Dir, opts.StateFile)
	st, err := readStateFile(statePath, opts.Source)
	if err != nil {
		return ExtractResult{}, err
	}
	for k := range inlineKeys {
		se := st.Entries[k]
		se.Inline = true
		se.Stale = false
		st.Entries[k] = se
	}
	for k, se := range st.Entries {
		if se.Inline && !inlineKeys[k] {
			se.Stale = true
			st.Entries[k] = se
		}
	}
	if err := writeStateFile(statePath, st); err != nil {
		return ExtractResult{}, err
	}

	if _, err := Sync(SyncOptions{
		Dir:       opts.Dir,
		Source:    opts.Source,
		StateFile: opts.StateFile,
	}); err != nil {
		return ExtractResult{}, err
	}
	return ExtractResult{
		SourceFile: srcPath,
		Found:      len(found),
		Added:      added,
	}, nil
}

func scanInlineCalls(dirs []string, excludeDir string) ([]extractedString, error) {
	absExcl, _ := filepath.Abs(excludeDir)
	fset := token.NewFileSet()
	seenKey := make(map[string]string)
	var out []extractedString

	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if abs, _ := filepath.Abs(path); abs == absExcl {
					return filepath.SkipDir
				}
				if shouldSkipScanDir(d.Name()) {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			f, perr := parser.ParseFile(fset, path, nil, 0)
			if perr != nil {
				return perr
			}
			aliases := make(map[string]bool)
			for _, imp := range f.Imports {
				if strings.Trim(imp.Path.Value, `"`) == "ekesti.dev/etch/i18n" {
					name := "i18n"
					if imp.Name != nil && imp.Name.Name != "_" && imp.Name.Name != "." {
						name = imp.Name.Name
					}
					aliases[name] = true
				}
			}
			if len(aliases) == 0 {
				return nil
			}
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) == 0 {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "T" {
					return true
				}
				id, ok := sel.X.(*ast.Ident)
				if !ok || !aliases[id.Name] {
					return true
				}
				lit, ok := call.Args[0].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				text, uerr := strconv.Unquote(lit.Value)
				if uerr != nil || text == "" {
					return true
				}
				comment := ""
				if len(call.Args) >= 2 {
					if cl, ok := call.Args[1].(*ast.BasicLit); ok && cl.Kind == token.STRING {
						comment, _ = strconv.Unquote(cl.Value)
					}
				}
				key := inlineKey(text)
				if prev, dup := seenKey[key]; dup && prev != text {
					key = key + "_" + hashText(text)[:4]
				}
				if _, ok := seenKey[key]; !ok {
					seenKey[key] = text
					out = append(out, extractedString{Key: key, Text: text, Comment: comment})
				}
				return true
			})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func inlineKey(text string) string {
	var b strings.Builder
	wordCount := 0
	inWord := false
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if !inWord {
				wordCount++
				if wordCount > 5 {
					break
				}
				if b.Len() > 0 {
					b.WriteRune(unicode.ToUpper(r))
				} else {
					b.WriteRune(unicode.ToLower(r))
				}
				inWord = true
			} else {
				b.WriteRune(unicode.ToLower(r))
			}
		} else {
			inWord = false
		}
	}
	if b.Len() == 0 {
		return "str_" + hashText(text)[:6]
	}
	return b.String()
}

func writeSourceCatalog(path, source string, cf *catalogFile) error {
	var b bytes.Buffer
	b.WriteString("{\n  \"@@locale\": " + quoteJSON(source))
	if cf.Lookup {
		b.WriteString(",\n  \"@@lookup\": true")
	}
	for _, key := range cf.Keys {
		val := cf.Messages[key]
		b.WriteString(",\n  " + quoteJSON(key) + ": " + quoteJSON(val))
		raw, hasMeta := cf.Meta["@"+key]
		if desc := cf.Descriptions[key]; desc != "" {
			if hasMeta {
				var metaObj map[string]any
				if err := json.Unmarshal(raw, &metaObj); err == nil && metaObj != nil {
					metaObj["description"] = desc
					if merged, merr := json.Marshal(metaObj, jsontext.WithIndentPrefix("  "), jsontext.WithIndent("  "), json.Deterministic(true)); merr == nil {
						b.WriteString(fmt.Sprintf(",\n  %s: %s", quoteJSON("@"+key), merged))
						continue
					}
				}
			}
			b.WriteString(",\n  " + quoteJSON("@"+key) + ": {\n    \"description\": " + quoteJSON(desc) + "\n  }")
		} else if hasMeta {
			if indented, err := jsontext.AppendFormat(nil, raw, jsontext.WithIndentPrefix("  "), jsontext.WithIndent("  ")); err == nil {
				b.WriteString(fmt.Sprintf(",\n  %s: %s", quoteJSON("@"+key), indented))
			}
		}
	}
	b.WriteString("\n}\n")
	return os.WriteFile(path, b.Bytes(), 0o644)
}

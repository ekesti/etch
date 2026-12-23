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
	"slices"
	"strings"

	"ekesti.dev/etch/i18n"
	"ekesti.dev/etch/internal/i18nicu"
)

// SyncOptions configures `etch i18n sync`.
type SyncOptions struct {
	Dir       string
	Source    string
	StateFile string
}

// TargetSyncStats summarizes changes applied to one target locale file.
type TargetSyncStats struct {
	Locale      string
	Added       int
	Removed     int
	NeedsReview int
}

// SyncResult describes what Sync updated.
type SyncResult struct {
	Targets []TargetSyncStats
	Stale   []string
}

type targetEntryState struct {
	SourceHash string `json:"source_hash"`
	TargetHash string `json:"target_hash,omitempty"`
	State      string `json:"state"` // "new", "translated", "needs_review"
}

type stateEntry struct {
	SourceHash string                      `json:"source_hash"`
	Inline     bool                        `json:"inline,omitzero"`
	Stale      bool                        `json:"stale,omitzero"`
	Targets    map[string]targetEntryState `json:"targets,omitempty"`
}

type catalogStateFile struct {
	Source  string                `json:"source"`
	Entries map[string]stateEntry `json:"entries"`
}

func readStateFile(path, source string) (*catalogStateFile, error) {
	st := &catalogStateFile{
		Source:  source,
		Entries: make(map[string]stateEntry),
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return st, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(data, st); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if st.Entries == nil {
		st.Entries = make(map[string]stateEntry)
	}
	return st, nil
}

func writeStateFile(path string, st *catalogStateFile) error {
	data, err := json.Marshal(st, jsontext.WithIndent("  "), json.Deterministic(true))
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}

// Sync synchronizes all target locale JSON files with the source catalog, trims
// unused CLDR plural branches on newly added entries, and tracks source-text
// drift in the sidecar state file.
func Sync(opts SyncOptions) (SyncResult, error) {
	if strings.TrimSpace(opts.Dir) == "" {
		opts.Dir = "locales"
	}
	if strings.TrimSpace(opts.Source) == "" {
		opts.Source = "en"
	}
	if strings.TrimSpace(opts.StateFile) == "" {
		opts.StateFile = ".i18n-state.json"
	}

	srcTag, src, targets, targetOrder, err := loadAllCatalogs(opts.Dir, opts.Source)
	if err != nil {
		return SyncResult{}, err
	}
	statePath := filepath.Join(opts.Dir, opts.StateFile)
	st, err := readStateFile(statePath, srcTag)
	if err != nil {
		return SyncResult{}, err
	}

	// Mark entries missing from source as stale or prune deleted non-inline keys.
	for k, e := range st.Entries {
		if _, ok := src.Messages[k]; !ok {
			if e.Inline {
				e.Stale = true
				st.Entries[k] = e
			} else {
				delete(st.Entries, k)
			}
		}
	}

	var res SyncResult
	for _, key := range src.Keys {
		srcVal := src.Messages[key]
		srcHash := hashText(srcVal)
		se := st.Entries[key]
		se.Stale = false
		if se.Targets == nil {
			se.Targets = make(map[string]targetEntryState, len(targetOrder))
		}
		se.SourceHash = srcHash
		st.Entries[key] = se
	}

	for _, lang := range targetOrder {
		tCat := targets[lang]
		stats := TargetSyncStats{Locale: lang}
		var out bytes.Buffer
		out.WriteString("{\n  \"@@locale\": " + quoteJSON(lang))

		for _, key := range src.Keys {
			srcVal := src.Messages[key]
			srcHash := hashText(srcVal)
			se := st.Entries[key]
			ts := se.Targets[lang]

			val, exists := tCat.Messages[key]
			if !exists {
				trimmed, err := i18nicu.TrimPluralBranches(srcVal, lang)
				if err != nil {
					return SyncResult{}, fmt.Errorf("%s key %q: %w", opts.Source, key, err)
				}
				val = trimmed
				stats.Added++
				ts = targetEntryState{SourceHash: srcHash, TargetHash: hashText(val), State: "new"}
			} else {
				valHash := hashText(val)
				if ts.State == "" {
					if val == srcVal && len(srcVal) > 0 && isEnglishWord(srcVal) {
						ts.State = "new"
					} else {
						ts.State = "translated"
					}
					ts.SourceHash = srcHash
					ts.TargetHash = valHash
				} else if ts.SourceHash != "" && ts.SourceHash != srcHash {
					ts.SourceHash = srcHash
					if ts.TargetHash != "" && valHash != ts.TargetHash {
						ts.State = "translated"
					} else {
						ts.State = "needs_review"
						stats.NeedsReview++
					}
					ts.TargetHash = valHash
				} else if ts.State == "new" {
					if val != srcVal {
						ts.State = "translated"
					}
					ts.TargetHash = valHash
				} else if ts.State == "needs_review" {
					if ts.TargetHash == "" {
						// Legacy state file without target_hash: record current target hash
						// and keep needs_review until the translator edits the target string.
						ts.TargetHash = valHash
						stats.NeedsReview++
					} else if valHash != ts.TargetHash {
						ts.State = "translated"
						ts.TargetHash = valHash
					} else {
						stats.NeedsReview++
					}
				} else {
					ts.TargetHash = valHash
				}
			}

			se.Targets[lang] = ts
			st.Entries[key] = se
			out.WriteString(",\n  " + quoteJSON(key) + ": " + quoteJSON(val))
		}
		for k := range tCat.Messages {
			if _, ok := src.Messages[k]; !ok {
				stats.Removed++
			}
		}
		out.WriteString("\n}\n")
		targetPath := filepath.Join(opts.Dir, lang+".json")
		if err := os.WriteFile(targetPath, out.Bytes(), 0o644); err != nil {
			return SyncResult{}, err
		}
		res.Targets = append(res.Targets, stats)
	}

	if err := writeStateFile(statePath, st); err != nil {
		return SyncResult{}, err
	}
	return res, nil
}

func isEnglishWord(s string) bool {
	for _, r := range s {
		if r > 0x7f {
			return false
		}
	}
	return strings.ContainsAny(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ")
}

// CheckOptions configures `etch i18n check`.
type CheckOptions struct {
	Dir       string
	Source    string
	Pkg       string
	StateFile string
	ScanDirs  []string
	Strict    bool
}

// CheckResult reports errors, warnings, and checked languages.
type CheckResult struct {
	Languages []string
	Messages  int
	Errors    []string
	Warnings  []string
}

// Check verifies ICU syntax, key parity, placeholder parity, CLDR plural
// categories, optional strict state cleanliness, and optional unused keys.
func Check(opts CheckOptions) (CheckResult, error) {
	if strings.TrimSpace(opts.Dir) == "" {
		opts.Dir = "locales"
	}
	if strings.TrimSpace(opts.Source) == "" {
		opts.Source = "en"
	}
	if strings.TrimSpace(opts.StateFile) == "" {
		opts.StateFile = ".i18n-state.json"
	}
	if strings.TrimSpace(opts.Pkg) == "" {
		opts.Pkg = sanitizePkgName(filepath.Base(filepath.Clean(opts.Dir)))
	}

	srcTag, src, targets, targetOrder, err := loadAllCatalogs(opts.Dir, opts.Source)
	if err != nil {
		return CheckResult{}, err
	}
	res := CheckResult{
		Languages: append([]string{srcTag}, targetOrder...),
		Messages:  len(src.Keys),
	}

	srcParsed := make(map[string]*i18nicu.ParsedMessage, len(src.Keys))
	for _, key := range src.Keys {
		pm, perr := i18nicu.ParseMessage(src.Messages[key])
		if perr != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("%s.json %q: invalid ICU: %v", opts.Source, key, perr))
			continue
		}
		srcParsed[key] = pm
		if derr := checkPluralSelectors(pm.Nodes, opts.Source); derr != "" {
			res.Errors = append(res.Errors, fmt.Sprintf("%s.json %q: %s", opts.Source, key, derr))
		}
	}

	statePath := filepath.Join(opts.Dir, opts.StateFile)
	st, serr := readStateFile(statePath, srcTag)
	if serr != nil {
		res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", opts.StateFile, serr))
	}

	for _, lang := range targetOrder {
		tCat := targets[lang]
		for _, key := range src.Keys {
			tRaw, ok := tCat.Messages[key]
			if !ok {
				res.Errors = append(res.Errors, fmt.Sprintf("%s.json missing key %q", lang, key))
				continue
			}
			pm, perr := i18nicu.ParseMessage(tRaw)
			if perr != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("%s.json %q: invalid ICU: %v", lang, key, perr))
				continue
			}
			if spm := srcParsed[key]; spm != nil {
				if perr := checkArgParity(lang, spm.Args, pm.Args); perr != "" {
					res.Errors = append(res.Errors, fmt.Sprintf("%s.json %q: %s", lang, key, perr))
				}
			}
			if derr := checkPluralSelectors(pm.Nodes, lang); derr != "" {
				res.Errors = append(res.Errors, fmt.Sprintf("%s.json %q: %s", lang, key, derr))
			}
			if opts.Strict && st != nil {
				if ts, ok := st.Entries[key].Targets[lang]; ok && (ts.State == "needs_review" || ts.State == "new") {
					res.Errors = append(res.Errors, fmt.Sprintf("%s.json %q: status is %s", lang, key, ts.State))
				}
			}
		}
		for key := range tCat.Messages {
			if _, ok := src.Messages[key]; !ok {
				res.Errors = append(res.Errors, fmt.Sprintf("%s.json has extra key %q absent from %s.json", lang, key, opts.Source))
			}
		}
	}

	if len(opts.ScanDirs) > 0 {
		usedIdents, scanErr := scanCatalogRefs(opts.ScanDirs, opts.Dir, opts.Pkg)
		if scanErr != nil {
			return res, scanErr
		}
		idents, textIdents := assignCatalogIdents(src.Keys)
		for _, key := range src.Keys {
			id := idents[key]
			tid := textIdents[key]
			if !usedIdents[id] && !usedIdents[tid] {
				res.Errors = append(res.Errors, fmt.Sprintf("unused key %q (%s.%s)", key, opts.Pkg, id))
			}
		}
	}

	return res, nil
}

func checkArgParity(lang string, want, got []i18nicu.MessageArg) string {
	wm := make(map[string]i18nicu.ArgType, len(want))
	for _, a := range want {
		wm[a.Name] = a.Type
	}
	gm := make(map[string]i18nicu.ArgType, len(got))
	for _, a := range got {
		gm[a.Name] = a.Type
	}
	singlePlural := len(i18n.PluralCategories(lang)) == 1
	for name, wt := range wm {
		gt, ok := gm[name]
		if !ok {
			return fmt.Sprintf("missing placeholder {%s}", name)
		}
		if gt != wt && !(singlePlural && wt == i18nicu.ArgInt && gt == i18nicu.ArgString) {
			return fmt.Sprintf("placeholder {%s} type mismatch", name)
		}
	}
	for name := range gm {
		if _, ok := wm[name]; !ok {
			return fmt.Sprintf("unexpected placeholder {%s}", name)
		}
	}
	return ""
}

func checkPluralSelectors(nodes []i18nicu.ICUNode, locale string) string {
	allowed := make(map[string]bool, 6)
	for _, c := range i18n.PluralCategories(locale) {
		allowed[c.String()] = true
	}
	for _, n := range nodes {
		switch n.Kind {
		case i18nicu.NodePlural:
			for _, br := range n.Branches {
				if strings.HasPrefix(br.Selector, "=") {
					continue
				}
				if !allowed[br.Selector] {
					return fmt.Sprintf("plural selector %q is not used by locale %q", br.Selector, locale)
				}
				if msg := checkPluralSelectors(br.Nodes, locale); msg != "" {
					return msg
				}
			}
		case i18nicu.NodeSelect:
			for _, br := range n.Branches {
				if msg := checkPluralSelectors(br.Nodes, locale); msg != "" {
					return msg
				}
			}
		}
	}
	return ""
}

func scanCatalogRefs(dirs []string, excludeDir, pkgName string) (map[string]bool, error) {
	refs := make(map[string]bool)
	absExcl, _ := filepath.Abs(excludeDir)
	fset := token.NewFileSet()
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
			aliases := map[string]bool{pkgName: true}
			for _, imp := range f.Imports {
				impPath := strings.Trim(imp.Path.Value, `"`)
				if strings.HasSuffix(impPath, "/"+pkgName) || impPath == pkgName {
					if imp.Name != nil {
						aliases[imp.Name.Name] = true
					}
				}
			}
			ast.Inspect(f, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				id, ok := sel.X.(*ast.Ident)
				if ok && aliases[id.Name] {
					refs[sel.Sel.Name] = true
				}
				return true
			})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	_ = slices.Sort[[]string]
	return refs, nil
}

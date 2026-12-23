package i18ncmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"ekesti.dev/etch/cmd/etch/internal/appconfig"
	"ekesti.dev/etch/i18n"
)

// Run dispatches `etch i18n <subcommand> [flags]`.
func Run(args []string) int {
	if len(args) == 0 {
		printUsage()
		return 0
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "gen":
		return runGen(rest)
	case "sync":
		return runSync(rest)
	case "check":
		return runCheck(rest)
	case "extract":
		return runExtract(rest)
	case "-h", "--help", "help":
		printUsage()
		return 0
	default:
		fmt.Fprintf(os.Stderr, "etch i18n: unknown subcommand %q\n\n", sub)
		printUsage()
		return 2
	}
}

func printUsage() {
	fmt.Print(`etch i18n - Compile and verify message catalogs

Usage:
  etch i18n <command> [flags]

Commands:
  gen       Compile locales/*.json into zero-alloc Go catalog code
  sync      Sync target locale files with source, trim plural cases, and track source drift
  check     Validate ICU syntax, placeholder parity, CLDR plural cases, and unused keys
  extract   Extract i18n.T("...") inline strings from Go files into the source catalog

Run 'etch i18n <command> -h' for flags.
`)
}

func applyI18nConfig(fs *flag.FlagSet, dir, source *string, lookup *bool) error {
	set := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		set[f.Name] = true
	})
	cfg, err := appconfig.Load(".")
	if err != nil {
		return err
	}
	if cfg.I18n == nil {
		return nil
	}
	if dir != nil && !set["dir"] && cfg.I18n.Dir != "" {
		*dir = cfg.I18n.Dir
	}
	if source != nil && !set["source"] && cfg.I18n.Source != "" {
		*source = cfg.I18n.Source
	}
	if lookup != nil && !set["lookup"] && cfg.I18n.Lookup {
		*lookup = true
	}
	return nil
}

func runGen(args []string) int {
	fs := flag.NewFlagSet("gen", flag.ContinueOnError)
	dir := fs.String("dir", "locales", "catalogs directory")
	source := fs.String("source", "en", "source locale tag")
	pkg := fs.String("pkg", "", "Go package name (defaults to directory base name)")
	out := fs.String("out", "catalog_gen.go", "output Go file inside -dir")
	lookup := fs.Bool("lookup", false, "generate dynamic Has/Lookup/FormatWith helpers")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := applyI18nConfig(fs, dir, source, lookup); err != nil {
		fmt.Fprintf(os.Stderr, "etch i18n gen: %v\n", err)
		return 1
	}
	res, err := Generate(GenOptions{
		Dir:    *dir,
		Source: *source,
		Pkg:    *pkg,
		Out:    *out,
		Lookup: *lookup,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "etch i18n gen: %v\n", err)
		return 1
	}
	fmt.Printf("generated %s (%d messages across %s)\n", res.OutPath, res.Messages, strings.Join(res.Languages, ", "))
	return 0
}

func runSync(args []string) int {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	dir := fs.String("dir", "locales", "catalogs directory")
	source := fs.String("source", "en", "source locale tag")
	state := fs.String("state", ".i18n-state.json", "drift state file inside -dir")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := applyI18nConfig(fs, dir, source, nil); err != nil {
		fmt.Fprintf(os.Stderr, "etch i18n sync: %v\n", err)
		return 1
	}
	res, err := Sync(SyncOptions{
		Dir:       *dir,
		Source:    *source,
		StateFile: *state,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "etch i18n sync: %v\n", err)
		return 1
	}
	for _, t := range res.Targets {
		fmt.Printf("%s: %d added, %d removed, %d needs_review\n", t.Locale, t.Added, t.Removed, t.NeedsReview)
	}
	return 0
}

func runCheck(args []string) int {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	dir := fs.String("dir", "locales", "catalogs directory")
	source := fs.String("source", "en", "source locale tag")
	state := fs.String("state", ".i18n-state.json", "drift state file inside -dir")
	scan := fs.String("scan", "", "comma-separated directories to scan for unused catalog keys")
	strict := fs.Bool("strict", false, "fail if any entry is untranslated or needs_review")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := applyI18nConfig(fs, dir, source, nil); err != nil {
		fmt.Fprintf(os.Stderr, "etch i18n check: %v\n", err)
		return 1
	}
	var scanDirs []string
	if strings.TrimSpace(*scan) != "" {
		for _, p := range strings.Split(*scan, ",") {
			if s := strings.TrimSpace(p); s != "" {
				scanDirs = append(scanDirs, s)
			}
		}
	}
	res, err := Check(CheckOptions{
		Dir:       *dir,
		Source:    *source,
		StateFile: *state,
		ScanDirs:  scanDirs,
		Strict:    *strict,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "etch i18n check: %v\n", err)
		return 1
	}
	for _, w := range res.Warnings {
		fmt.Fprintf(os.Stderr, "warning: %s\n", w)
	}
	if len(res.Errors) > 0 {
		for _, e := range res.Errors {
			fmt.Fprintf(os.Stderr, "error: %s\n", e)
		}
		return 1
	}
	fmt.Printf("ok: %d messages checked across %s\n", res.Messages, strings.Join(res.Languages, ", "))
	return 0
}

func runExtract(args []string) int {
	fs := flag.NewFlagSet("extract", flag.ContinueOnError)
	dir := fs.String("dir", "locales", "catalogs directory")
	source := fs.String("source", "en", "source locale tag")
	scan := fs.String("scan", ".", "comma-separated directories to scan for i18n.T calls")
	state := fs.String("state", ".i18n-state.json", "drift state file inside -dir")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := applyI18nConfig(fs, dir, source, nil); err != nil {
		fmt.Fprintf(os.Stderr, "etch i18n extract: %v\n", err)
		return 1
	}
	var scanDirs []string
	for _, p := range strings.Split(*scan, ",") {
		if s := strings.TrimSpace(p); s != "" {
			scanDirs = append(scanDirs, s)
		}
	}
	res, err := Extract(ExtractOptions{
		Dir:       *dir,
		Source:    *source,
		ScanDirs:  scanDirs,
		StateFile: *state,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "etch i18n extract: %v\n", err)
		return 1
	}
	fmt.Printf("extracted %d strings (%d added to %s)\n", res.Found, res.Added, res.SourceFile)
	return 0
}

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

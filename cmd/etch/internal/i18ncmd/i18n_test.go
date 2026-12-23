package i18ncmd

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func etchRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("could not locate etch go.mod")
		}
		dir = parent
	}
}

func TestSyncAndCheckDriftAndPluralTrimming(t *testing.T) {
	dir := t.TempDir()
	locDir := filepath.Join(dir, "locales")
	if err := os.MkdirAll(locDir, 0o755); err != nil {
		t.Fatal(err)
	}
	en := `{
  "@@locale": "en",
  "greeting": "Hello",
  "sheets": "{count, plural, =0 {Empty} one {# sheet} other {{total} sheets}}",
  "tagQuery": "{not, select, yes {Tag is not {value}} other {Tag is {value}}}"
}`
	ja := `{
  "@@locale": "ja",
  "greeting": "こんにちは",
  "staleKey": "old"
}`
	if err := os.WriteFile(filepath.Join(locDir, "en.json"), []byte(en), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locDir, "ja.json"), []byte(ja), 0o644); err != nil {
		t.Fatal(err)
	}

	syncRes, err := Sync(SyncOptions{Dir: locDir, Source: "en"})
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if len(syncRes.Targets) != 1 || syncRes.Targets[0].Added != 2 || syncRes.Targets[0].Removed != 1 {
		t.Fatalf("unexpected sync stats: %+v", syncRes.Targets)
	}

	jaSynced, err := os.ReadFile(filepath.Join(locDir, "ja.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(jaSynced), "one {") || !strings.Contains(string(jaSynced), "=0 {Empty}") {
		t.Fatalf("expected ja.json plural branches trimmed: %s", jaSynced)
	}
	if strings.Contains(string(jaSynced), "staleKey") {
		t.Fatalf("expected staleKey pruned from ja.json: %s", jaSynced)
	}

	chkRes, err := Check(CheckOptions{Dir: locDir, Source: "en"})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if len(chkRes.Errors) > 0 {
		t.Fatalf("Check reported errors: %v", chkRes.Errors)
	}

	// Non-strict passed, strict fails because added keys are untranslated ("new").
	strictRes, err := Check(CheckOptions{Dir: locDir, Source: "en", Strict: true})
	if err != nil {
		t.Fatalf("Check strict: %v", err)
	}
	if len(strictRes.Errors) == 0 {
		t.Fatal("expected strict Check to report untranslated entries")
	}

	// Mutate English source text -> Sync must mark target greeting as needs_review.
	enUpdated := strings.ReplaceAll(en, `"Hello"`, `"Hi there"`)
	if err := os.WriteFile(filepath.Join(locDir, "en.json"), []byte(enUpdated), 0o644); err != nil {
		t.Fatal(err)
	}
	syncRes2, err := Sync(SyncOptions{Dir: locDir, Source: "en"})
	if err != nil {
		t.Fatalf("Sync after edit: %v", err)
	}
	if syncRes2.Targets[0].NeedsReview < 1 {
		t.Fatalf("expected needs_review >= 1 after source edit, got %+v", syncRes2.Targets[0])
	}

	// Break placeholder parity in ja.json -> Check must report placeholder error.
	badJA := strings.ReplaceAll(string(jaSynced), "{total}", "{wrong}")
	if err := os.WriteFile(filepath.Join(locDir, "ja.json"), []byte(badJA), 0o644); err != nil {
		t.Fatal(err)
	}
	badRes, err := Check(CheckOptions{Dir: locDir, Source: "en"})
	if err != nil || len(badRes.Errors) == 0 {
		t.Fatalf("expected placeholder mismatch error, got err=%v res=%+v", err, badRes)
	}
}

func TestExtractAndUnusedKeyScan(t *testing.T) {
	dir := t.TempDir()
	locDir := filepath.Join(dir, "locales")
	appDir := filepath.Join(dir, "app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srcGo := `package app

import "ekesti.dev/etch/i18n"

func Title() string {
	return i18n.T("Open Notebook", "Window title")
}
`
	if err := os.WriteFile(filepath.Join(appDir, "app.go"), []byte(srcGo), 0o644); err != nil {
		t.Fatal(err)
	}

	ext, err := Extract(ExtractOptions{
		Dir:      locDir,
		Source:   "en",
		ScanDirs: []string{dir},
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if ext.Found != 1 || ext.Added != 1 {
		t.Fatalf("unexpected Extract result: %+v", ext)
	}

	if _, err := Generate(GenOptions{Dir: locDir, Source: "en", Pkg: "locales"}); err != nil {
		t.Fatalf("Generate: %v", err)
	}

	// app.go uses i18n.T(...) rather than locales.OpenNotebook(), so Check -scan
	// must flag unused key until app references locales.OpenNotebook().
	unusedRes, err := Check(CheckOptions{Dir: locDir, Source: "en", Pkg: "locales", ScanDirs: []string{dir}})
	if err != nil || len(unusedRes.Errors) == 0 {
		t.Fatalf("expected unused key warning/error, got %+v err=%v", unusedRes, err)
	}
}

func TestGenerateCompilesAndExecutesZeroAllocCatalog(t *testing.T) {
	repoRoot := etchRepoRoot(t)
	tmp := t.TempDir()
	locDir := filepath.Join(tmp, "locales")
	if err := os.MkdirAll(locDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locDir, "en.json"), []byte(`{
  "@@locale": "en",
  "untitled": "Untitled",
  "words": "{count, plural, =0 {No words} one {# word} other {{total} words}}",
  "tagIs": "{not, select, yes {Tag is not {value}} other {Tag is {value}}}",
  "createTag": "Create #{tag}"
}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locDir, "zh-Hans.json"), []byte(`{
  "@@locale": "zh-Hans",
  "untitled": "未命名",
  "words": "{count, plural, =0 {尚无字数} other {{total} 字}}",
  "tagIs": "{not, select, yes {标签不是 {value}} other {标签是 {value}}}",
  "createTag": "创建 #{tag}"
}`), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := Generate(GenOptions{Dir: locDir, Source: "en", Pkg: "locales", Lookup: true})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if !slices.Equal(res.Languages, []string{"en", "zh-Hans"}) || res.Messages != 4 {
		t.Fatalf("unexpected GenResult: %+v", res)
	}

	if sumData, serr := os.ReadFile(filepath.Join(repoRoot, "go.sum")); serr == nil {
		_ = os.WriteFile(filepath.Join(tmp, "go.sum"), sumData, 0o644)
	}
	goMod := "module example.com/testcat\n\ngo 1.26\n\nrequire ekesti.dev/etch v0.0.0\nreplace ekesti.dev/etch => " + repoRoot + "\n"
	if err := os.WriteFile(filepath.Join(tmp, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	testCode := `package locales

import (
	"strings"
	"testing"
)

func TestCompiledCatalog(t *testing.T) {
	if got := In("zh-Hans").Untitled(); got != "未命名" {
		t.Fatalf("zh-Hans Untitled = %q", got)
	}
	if got := In("en").Words(0, "0"); got != "No words" {
		t.Fatalf("en Words(0) = %q", got)
	}
	if got := In("en").Words(1, "1"); got != "1 word" {
		t.Fatalf("en Words(1) = %q", got)
	}
	if got := In("en").Words(5, "5"); got != "5 words" {
		t.Fatalf("en Words(5) = %q", got)
	}
	if got := In("zh-Hans").Words(5, "5"); got != "5 字" {
		t.Fatalf("zh-Hans Words(5) = %q", got)
	}
	if got := In("zh-Hans").TagIs("yes", "work"); got != "标签不是 work" {
		t.Fatalf("zh-Hans TagIs = %q", got)
	}
	if got := In("en").CreateTag("todo"); got != "Create #todo" {
		t.Fatalf("CreateTag = %q", got)
	}
	if got := UntitledText().In("zh-Hans"); got != "未命名" {
		t.Fatalf("UntitledText = %q", got)
	}
	if !strings.HasPrefix(In("en-XA").Untitled(), "[") {
		t.Fatalf("en-XA Untitled = %q", In("en-XA").Untitled())
	}
	if !Has("words") || Has("missing") {
		t.Fatal("Has mismatch")
	}
	if got, ok := Lookup("zh-Hans", "untitled"); !ok || got != "未命名" {
		t.Fatalf("Lookup = %q, %v", got, ok)
	}
	if got, ok := FormatWith("zh-Hans", "createTag", func(a string) string { return "{" + a + "}" }); !ok || got != "创建 #{tag}" {
		t.Fatalf("FormatWith = %q, %v", got, ok)
	}
	allocs := testing.AllocsPerRun(100, func() {
		_ = In("zh-Hans").Untitled()
	})
	if allocs != 0 {
		t.Fatalf("static lookup allocs = %v, want 0", allocs)
	}
}
`
	if err := os.WriteFile(filepath.Join(locDir, "catalog_exec_test.go"), []byte(testCode), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-mod=mod", "-count=1", "./locales")
	cmd.Dir = tmp
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go test generated catalog failed: %v\n%s", err, out)
	}
}

func TestApplyI18nConfigFromManifest(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	if err := os.WriteFile(filepath.Join(tmp, "etch.json"), []byte(`{"i18n":{"dir":"strings","source":"ja","lookup":true}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	fs := flag.NewFlagSet("gen", flag.ContinueOnError)
	dir := fs.String("dir", "locales", "")
	source := fs.String("source", "en", "")
	lookup := fs.Bool("lookup", false, "")
	if err := fs.Parse([]string{"-source", "fr"}); err != nil {
		t.Fatal(err)
	}
	if err := applyI18nConfig(fs, dir, source, lookup); err != nil {
		t.Fatal(err)
	}
	if *dir != "strings" || *source != "fr" || !*lookup {
		t.Fatalf("got dir=%q source=%q lookup=%v, want strings/fr/true", *dir, *source, *lookup)
	}
}

func TestCLI18NeedsReviewClearMultiOffsetReservedIdentsAndExtractMeta(t *testing.T) {
	repoRoot := etchRepoRoot(t)
	tmp := t.TempDir()
	locDir := filepath.Join(tmp, "locales")
	if err := os.MkdirAll(locDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Catalog with reserved names (messages, languages, lookup), reserved param names (i18n, msgs, _b),
	// multi-offset plurals on same arg, exact-only offset plural, and nested select-in-plural with #.
	enJSON := `{
  "@@locale": "en",
  "messages": "Inbox",
  "@messages": {
    "description": "Inbox title",
    "placeholders": { "count": { "type": "int" } }
  },
  "languages": "Languages label",
  "multiOffset": "{n, plural, offset:1 =0 {none} one {# more} other {# others}} / {n, plural, offset:2 =0 {z} one {# a} other {# b}}",
  "exactOffset": "{n, plural, offset:1 =0 {zero} =1 {one} other {many}}",
  "reservedParams": "Hi {i18n} {msgs} {_b} {strings}",
  "nestedSel": "{n, plural, one {{g, select, f {She has # item} other {They have # item}}} other {{g, select, f {She has # items} other {They have # items}}}}"
}`
	jaJSON := `{
  "@@locale": "ja",
  "messages": "受信箱"
}`
	if err := os.WriteFile(filepath.Join(locDir, "en.json"), []byte(enJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locDir, "ja.json"), []byte(jaJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	// Initial Sync.
	if _, err := Sync(SyncOptions{Dir: locDir, Source: "en"}); err != nil {
		t.Fatalf("Sync 1: %v", err)
	}
	// Mutate English "messages" -> triggers needs_review.
	enEdited := strings.ReplaceAll(enJSON, `"Inbox"`, `"All Messages"`)
	_ = os.WriteFile(filepath.Join(locDir, "en.json"), []byte(enEdited), 0o644)
	res2, err := Sync(SyncOptions{Dir: locDir, Source: "en"})
	if err != nil || res2.Targets[0].NeedsReview != 1 {
		t.Fatalf("expected 1 needs_review after source edit, got res=%+v err=%v", res2, err)
	}
	// Translator updates ja.json "messages" -> next Sync clears needs_review to translated!
	jaBytes, _ := os.ReadFile(filepath.Join(locDir, "ja.json"))
	jaEdited := strings.ReplaceAll(string(jaBytes), `"受信箱"`, `"すべてのメッセージ"`)
	_ = os.WriteFile(filepath.Join(locDir, "ja.json"), []byte(jaEdited), 0o644)
	res3, err := Sync(SyncOptions{Dir: locDir, Source: "en"})
	if err != nil || res3.Targets[0].NeedsReview != 0 {
		t.Fatalf("expected needs_review cleared after translator edit, got res=%+v err=%v", res3, err)
	}

	// Legacy state file without target_hash must remain needs_review on first sync (not auto-clear).
	legacyState := `{
  "source": "en",
  "entries": {
    "messages": {
      "source_hash": "` + hashText("All Messages") + `",
      "targets": {
        "ja": { "source_hash": "` + hashText("All Messages") + `", "state": "needs_review" }
      }
    }
  }
}`
	_ = os.WriteFile(filepath.Join(locDir, ".i18n-state.json"), []byte(legacyState), 0o644)
	resLegacy, err := Sync(SyncOptions{Dir: locDir, Source: "en"})
	if err != nil || resLegacy.Targets[0].NeedsReview != 1 {
		t.Fatalf("legacy needs_review without target_hash should stay needs_review on first sync: res=%+v err=%v", resLegacy, err)
	}

	// Extract must preserve existing @messages ARB placeholders metadata AND skip vendor/node_modules/testdata.
	_ = os.MkdirAll(filepath.Join(tmp, "vendor", "lib"), 0o755)
	_ = os.WriteFile(filepath.Join(tmp, "vendor", "lib", "v.go"), []byte("package lib\nimport \"ekesti.dev/etch/i18n\"\nvar _ = i18n.T(\"From Vendor\")\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(tmp, "app"), 0o755)
	_ = os.WriteFile(filepath.Join(tmp, "app", "a.go"), []byte("package app\nimport (\n\t\"ekesti.dev/etch/i18n\"\n\t\"example.com/cli18/locales\"\n)\nfunc Use() string {\n\t_ = i18n.T(\"App String\")\n\treturn locales.Messages2() + locales.Languages2() + locales.MultiOffset(3) + locales.ExactOffset(2) + locales.ReservedParams(\"a\",\"b\",\"c\",\"d\") + locales.NestedSel(2, \"f\") + locales.AppString()\n}\n"), 0o644)
	if _, err := Extract(ExtractOptions{Dir: locDir, Source: "en", ScanDirs: []string{tmp}}); err != nil {
		t.Fatalf("Extract: %v", err)
	}
	enAfterExtract, _ := os.ReadFile(filepath.Join(locDir, "en.json"))
	if !strings.Contains(string(enAfterExtract), `"placeholders"`) {
		t.Fatalf("Extract dropped @messages ARB placeholders metadata:\n%s", enAfterExtract)
	}
	if strings.Contains(string(enAfterExtract), "From Vendor") {
		t.Fatalf("Extract scanned vendor directory unexpectedly:\n%s", enAfterExtract)
	}

	// Generate must compile and pass go test with multi-offset, exact-only offset, reserved names, and nested #.
	if _, err := Generate(GenOptions{Dir: locDir, Source: "en", Pkg: "locales", Lookup: true}); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	// Check -scan must recognize renamed Messages2 & Languages2 as used!
	chk, err := Check(CheckOptions{Dir: locDir, Source: "en", Pkg: "locales", ScanDirs: []string{filepath.Join(tmp, "app")}})
	if err != nil || len(chk.Errors) > 0 {
		t.Fatalf("Check -scan failed on renamed colliding keys: err=%v errors=%v", err, chk.Errors)
	}

	if sumData, serr := os.ReadFile(filepath.Join(repoRoot, "go.sum")); serr == nil {
		_ = os.WriteFile(filepath.Join(tmp, "go.sum"), sumData, 0o644)
	}
	goMod := "module example.com/cli18\n\ngo 1.26\n\nrequire ekesti.dev/etch v0.0.0\nreplace ekesti.dev/etch => " + repoRoot + "\n"
	_ = os.WriteFile(filepath.Join(tmp, "go.mod"), []byte(goMod), 0o644)
	execTest := `package locales
import "testing"
func TestCLI18GeneratedCatalog(t *testing.T) {
	if got := In("en").Messages2(); got != "All Messages" {
		t.Fatalf("Messages2 = %q", got)
	}
	if got := In("en").MultiOffset(3); got != "2 others / 1 a" {
		t.Fatalf("MultiOffset(3) = %q, want '2 others / 1 a'", got)
	}
	if got := In("en").ExactOffset(1); got != "one" {
		t.Fatalf("ExactOffset(1) = %q", got)
	}
	if got := In("en").ReservedParams("A", "B", "C", "D"); got != "Hi A B C D" {
		t.Fatalf("ReservedParams = %q", got)
	}
	if got := In("en").NestedSel(1, "f"); got != "She has 1 item" {
		t.Fatalf("NestedSel(1, f) = %q", got)
	}
	if got := In("en").NestedSel(5, "f"); got != "She has 5 items" {
		t.Fatalf("NestedSel(5, f) = %q", got)
	}
}
`
	_ = os.WriteFile(filepath.Join(locDir, "cli18_exec_test.go"), []byte(execTest), 0o644)
	cmd := exec.Command("go", "test", "-mod=mod", "-count=1", "./locales")
	cmd.Dir = tmp
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go test generated CLI-18 catalog failed: %v\n%s", err, out)
	}
}

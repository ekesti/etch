package tier0

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"go/ast"
	goimporter "go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"

	"ekesti.dev/etch/internal/devparam"
)

const (
	etchImportPath = "ekesti.dev/etch"
	// BuildTag enables the committed etch.DevParam hook in package etch so
	// live-patch overlay builds never place replacement files inside GOMODCACHE.
	BuildTag = "etch_dev_param"
)

// BuildTags returns extra with BuildTag included (deduplicated across both
// comma- and space-separated Go -tags lists).
func BuildTags(extra string) string {
	fields := strings.FieldsFunc(extra, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	if slices.Contains(fields, BuildTag) {
		return strings.Join(fields, ",")
	}
	fields = append(fields, BuildTag)
	return strings.Join(fields, ",")
}

type listedModule struct {
	Path string `json:"Path"`
	Dir  string `json:"Dir"`
	Main bool   `json:"Main"`
}

type listedPackage struct {
	ImportPath string            `json:"ImportPath"`
	Name       string            `json:"Name"`
	Dir        string            `json:"Dir"`
	GoFiles    []string          `json:"GoFiles"`
	Export     string            `json:"Export"`
	ImportMap  map[string]string `json:"ImportMap"`
	Deps       []string          `json:"Deps"`
	Module     *listedModule     `json:"Module"`
}

type tier0Slot struct {
	id           uint32
	candIdx      int
	start        int
	end          int
	typeExpr     string
	kind         string // "int", "uint", "float", "string", "bool"
	currentValue string
}

type trackedCandidate struct {
	astKind string
	rawText string
}

type instrumentedFile struct {
	absPath  string
	tokens   []string
	cands    []trackedCandidate
	slotMask []bool
	slotsByC map[int]*tier0Slot
	slots    []*tier0Slot
}

// Engine instruments user scalar literals with etch.DevParam via a Go -overlay
// and computes structural vs literal-only diffs across edits.
type Engine struct {
	workDir    string
	pkg        string
	tags       string
	overlayDir string

	prepareMu sync.Mutex
	mu        sync.Mutex
	nextID    uint32
	files     map[string]*instrumentedFile
}

func NewEngine(workDir, pkg, tags, overlayDir string) *Engine {
	return &Engine{
		workDir:    workDir,
		pkg:        pkg,
		tags:       tags,
		overlayDir: overlayDir,
		nextID:     1,
		files:      make(map[string]*instrumentedFile),
	}
}

// InvalidateCache clears all cached Tier 0 file snapshots and removes any stale
// generated overlay artifacts so subsequent edits fall back cleanly to a fresh rebuild.
func (e *Engine) InvalidateCache() {
	if e == nil {
		return
	}
	e.prepareMu.Lock()
	defer e.prepareMu.Unlock()
	e.mu.Lock()
	e.files = make(map[string]*instrumentedFile)
	e.nextID = 1
	e.mu.Unlock()
	if e.overlayDir != "" {
		_ = os.RemoveAll(e.overlayDir)
	}
}

func (e *Engine) clearFilesOnError() {
	e.mu.Lock()
	e.files = make(map[string]*instrumentedFile)
	e.nextID = 1
	e.mu.Unlock()
}

func (e *Engine) PrepareOverlay(ctx context.Context) (overlayJSONPath string, slotCount int, err error) {
	e.prepareMu.Lock()
	overlayJSONPath, slotCount, err = e.prepareOverlayWork(ctx)
	if err != nil {
		e.clearFilesOnError()
	}
	e.prepareMu.Unlock()
	// Return large transient go/types + go/importer + go list heap spans back
	// to the OS now that the per-package typecheck stack frames have unwound.
	debug.FreeOSMemory()
	return overlayJSONPath, slotCount, err
}

func (e *Engine) prepareOverlayWork(ctx context.Context) (overlayJSONPath string, slotCount int, err error) {
	if err := os.RemoveAll(e.overlayDir); err != nil {
		return "", 0, err
	}
	if err := os.MkdirAll(e.overlayDir, 0o755); err != nil {
		return "", 0, err
	}

	mainPkgs, exportMap, etchDeps, err := e.loadPackageGraph(ctx)
	if err != nil {
		return "", 0, err
	}
	if _, usesEtch := etchDeps[etchImportPath]; !usesEtch {
		e.clearFilesOnError()
		return "", 0, nil
	}

	newFiles := make(map[string]*instrumentedFile)
	replaceMap := make(map[string]string)
	nextID := uint32(1)
	overlaySeq := 0
	totalSlots := 0

	for _, lp := range mainPkgs {
		if _, skip := etchDeps[lp.ImportPath]; skip {
			continue
		}
		slotsAdded, ierr := e.instrumentPackage(lp, exportMap, newFiles, replaceMap, &nextID, &overlaySeq)
		if ierr != nil {
			return "", 0, ierr
		}
		totalSlots += slotsAdded
	}

	overlayPath := filepath.Join(e.overlayDir, "overlay.json")
	ovPayload, err := json.Marshal(struct {
		Replace map[string]string `json:"Replace"`
	}{Replace: replaceMap}, json.Deterministic(true))
	if err != nil {
		return "", 0, err
	}
	if err := os.WriteFile(overlayPath, ovPayload, 0o600); err != nil {
		return "", 0, err
	}

	e.mu.Lock()
	e.nextID = nextID
	e.files = newFiles
	e.mu.Unlock()

	if len(replaceMap) == 0 {
		return "", 0, nil
	}
	return overlayPath, totalSlots, nil
}

func (e *Engine) instrumentPackage(
	lp listedPackage,
	exportMap map[string]string,
	newFiles map[string]*instrumentedFile,
	replaceMap map[string]string,
	nextID *uint32,
	overlaySeq *int,
) (int, error) {
	fset := token.NewFileSet()
	parsedFiles := make([]*ast.File, 0, len(lp.GoFiles))
	absPaths := make([]string, 0, len(lp.GoFiles))
	rawSources := make([][]byte, 0, len(lp.GoFiles))
	for _, gf := range lp.GoFiles {
		ap := filepath.Clean(filepath.Join(lp.Dir, gf))
		src, rerr := os.ReadFile(ap)
		if rerr != nil {
			return 0, nil
		}
		pf, perr := parser.ParseFile(fset, ap, src, parser.ParseComments)
		if perr != nil {
			return 0, nil
		}
		parsedFiles = append(parsedFiles, pf)
		absPaths = append(absPaths, ap)
		rawSources = append(rawSources, src)
	}
	if len(parsedFiles) == 0 {
		return 0, nil
	}

	info := &types.Info{
		Types: make(map[ast.Expr]types.TypeAndValue),
		Uses:  make(map[*ast.Ident]types.Object),
	}
	imp := goimporter.ForCompiler(fset, "gc", func(impPath string) (io.ReadCloser, error) {
		resolved := impPath
		if mapped, ok := lp.ImportMap[impPath]; ok && mapped != "" {
			resolved = mapped
		}
		if exp := exportMap[resolved]; exp != "" {
			return os.Open(exp)
		}
		if exp := exportMap[impPath]; exp != "" {
			return os.Open(exp)
		}
		return nil, fmt.Errorf("no export data for %s", impPath)
	})
	conf := types.Config{
		Importer: imp,
		Error:    func(error) {},
	}
	pkgTypes, checkErr := conf.Check(lp.ImportPath, fset, parsedFiles, info)
	if checkErr != nil || pkgTypes == nil {
		return 0, nil
	}

	totalSlots := 0
	for fi, pf := range parsedFiles {
		ap := absPaths[fi]
		src := rawSources[fi]
		tf := fset.File(pf.Package)
		if tf == nil {
			continue
		}

		extracted := extractFileAST(pf, tf)
		fileImports := collectFileImports(pf)
		tracked := make([]trackedCandidate, len(extracted.cands))
		slotMask := make([]bool, len(extracted.cands))
		slotsByC := make(map[int]*tier0Slot, len(extracted.cands))
		var slots []*tier0Slot

		for ci, cand := range extracted.cands {
			tracked[ci] = trackedCandidate{
				astKind: cand.astKind,
				rawText: cand.rawText,
			}
			if cand.astKind == "bool" {
				if id, ok := cand.expr.(*ast.Ident); ok {
					if obj, uok := info.Uses[id].(*types.Const); !uok || obj.Pkg() != nil {
						continue
					}
				}
			}
			tv, ok := info.Types[cand.expr]
			if !ok || tv.Type == nil {
				continue
			}
			typeExpr, valKind, tok := resolveScalarTypeExpr(tv.Type, pkgTypes, fileImports, cand.shadowed)
			if !tok || typeExpr == "" {
				continue
			}
			normVal, nok := normalizeLiteral(valKind, cand.astKind, cand.rawText)
			if !nok {
				continue
			}
			id := *nextID
			(*nextID)++
			slot := &tier0Slot{
				id:           id,
				candIdx:      ci,
				start:        cand.start,
				end:          cand.end,
				typeExpr:     typeExpr,
				kind:         valKind,
				currentValue: normVal,
			}
			slotMask[ci] = true
			slotsByC[ci] = slot
			slots = append(slots, slot)
		}

		newFiles[ap] = &instrumentedFile{
			absPath:  ap,
			tokens:   extracted.tokens,
			cands:    tracked,
			slotMask: slotMask,
			slotsByC: slotsByC,
			slots:    slots,
		}

		if len(slots) == 0 {
			continue
		}

		instSrc := applyInstrumentSplices(src, tf.Offset(pf.Name.End()), slots)
		*overlaySeq++
		outFile := filepath.Join(e.overlayDir, fmt.Sprintf("%d_%s", *overlaySeq, filepath.Base(ap)))
		if werr := os.WriteFile(outFile, instSrc, 0o600); werr != nil {
			return 0, werr
		}
		replaceMap[ap] = outFile
		totalSlots += len(slots)
	}
	return totalSlots, nil
}

func (e *Engine) loadPackageGraph(ctx context.Context) ([]listedPackage, map[string]string, map[string]struct{}, error) {
	args := []string{"list", "-export", "-deps", "-json"}
	if e.tags != "" {
		args = append(args, "-tags", e.tags)
	}
	args = append(args, e.pkg)

	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = e.workDir
	cmd.Env = tier0ListEnv(os.Environ(), e.workDir)
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("go list -export stdout pipe: %w", err)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, nil, nil, fmt.Errorf("go list -export start: %w", err)
	}

	var mainPkgs []listedPackage
	exportMap := make(map[string]string, 64)
	etchDeps := make(map[string]struct{})
	dec := jsontext.NewDecoder(stdoutPipe)
	var decodeErr error
	for {
		var lp listedPackage
		if derr := json.UnmarshalDecode(dec, &lp); derr != nil {
			if errors.Is(derr, io.EOF) {
				break
			}
			decodeErr = derr
			_, _ = io.Copy(io.Discard, stdoutPipe)
			break
		}
		if lp.Export != "" {
			exportMap[lp.ImportPath] = lp.Export
		}
		if lp.ImportPath == etchImportPath {
			etchDeps[etchImportPath] = struct{}{}
			for _, dep := range lp.Deps {
				etchDeps[dep] = struct{}{}
			}
		}
		if lp.Module != nil && lp.Module.Main && lp.Name != "" && len(lp.GoFiles) > 0 {
			mainPkgs = append(mainPkgs, lp)
		}
	}

	waitErr := cmd.Wait()
	if waitErr != nil {
		return nil, nil, nil, fmt.Errorf("go list -export: %w: %s", waitErr, strings.TrimSpace(stderr.String()))
	}
	if decodeErr != nil {
		return nil, nil, nil, decodeErr
	}

	return mainPkgs, exportMap, etchDeps, nil
}

// tier0ListEnv enforces CGO_ENABLED=0 and aligned PWD so `go list -export`
// matches devcmd's pure-Go `go build -overlay` export graph.
func tier0ListEnv(env []string, workDir string) []string {
	out := make([]string, 0, len(env)+2)
	for _, entry := range env {
		if strings.HasPrefix(entry, "CGO_ENABLED=") || strings.HasPrefix(entry, "PWD=") {
			continue
		}
		out = append(out, entry)
	}
	out = append(out, "CGO_ENABLED=0")
	if workDir != "" {
		out = append(out, "PWD="+workDir)
	}
	return out
}

// DiffFiles analyzes changedGoFiles against the active instrumented AST snapshots.
// It returns patches when only instrumented scalar literals changed, an empty slice
// with canTier0=true for comment/whitespace-only edits, or canTier0=false on any
// structural edit, new/deleted file, syntax error, or incompatible literal kind.
func (e *Engine) DiffFiles(changedGoFiles []string) (patches []devparam.Patch, canTier0 bool, reason string) {
	if len(changedGoFiles) == 0 {
		return nil, true, ""
	}
	e.mu.Lock()
	filesSnap := e.files
	e.mu.Unlock()
	if len(filesSnap) == 0 {
		return nil, false, "tier 0 overlay not prepared"
	}

	fset := token.NewFileSet()
	for _, rawPath := range changedGoFiles {
		ap := filepath.Clean(rawPath)
		inst, ok := filesSnap[ap]
		if !ok {
			return nil, false, filepath.Base(ap) + " not tracked in Tier 0"
		}
		src, err := os.ReadFile(ap)
		if err != nil {
			return nil, false, "read error"
		}
		pf, err := parser.ParseFile(fset, ap, src, 0)
		if err != nil {
			return nil, false, "syntax error"
		}
		tf := fset.File(pf.Package)
		if tf == nil {
			return nil, false, "parse metadata missing"
		}
		cur := extractFileAST(pf, tf)
		if !slices.Equal(cur.tokens, inst.tokens) {
			return nil, false, firstTokenDiff(inst.tokens, cur.tokens)
		}
		if len(cur.cands) != len(inst.cands) {
			return nil, false, "slot count changed"
		}
		for ci, cand := range cur.cands {
			if !inst.slotMask[ci] {
				if cand.rawText != inst.cands[ci].rawText || cand.astKind != inst.cands[ci].astKind {
					return nil, false, "non-instrumented literal changed"
				}
				continue
			}
			slot := inst.slotsByC[ci]
			if slot == nil {
				return nil, false, "missing slot metadata"
			}
			normVal, ok := normalizeLiteral(slot.kind, cand.astKind, cand.rawText)
			if !ok {
				return nil, false, "incompatible literal type"
			}
			if normVal != slot.currentValue {
				patches = append(patches, devparam.Patch{
					ID:    slot.id,
					Kind:  slot.kind,
					Value: normVal,
				})
			}
		}
	}
	return patches, true, ""
}

// CommitPatches advances cached literal values after Process B applies patches cleanly.
func (e *Engine) CommitPatches(patches []devparam.Patch) {
	if len(patches) == 0 {
		return
	}
	byID := make(map[uint32]string, len(patches))
	for _, p := range patches {
		byID[p.ID] = p.Value
	}
	e.mu.Lock()
	for _, inst := range e.files {
		for _, slot := range inst.slots {
			if next, ok := byID[slot.id]; ok {
				slot.currentValue = next
			}
		}
	}
	e.mu.Unlock()
}

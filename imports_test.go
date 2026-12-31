package etch

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
)

const (
	modulePath   = "ekesti.dev/etch"
	modulePrefix = modulePath + "/"
)

func TestSemanticTierImportDAG(t *testing.T) {
	fset := token.NewFileSet()
	for _, tier := range []string{".", "gfx", "motion", "i18n", "ui", "kit", "sys", "native", "internal", "cmd", "examples"} {
		err := filepath.WalkDir(tier, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				if d == nil && os.IsNotExist(walkErr) {
					return nil
				}
				return walkErr
			}
			if d.IsDir() {
				base := d.Name()
				if p != "." && (strings.HasPrefix(base, ".") || base == "testdata") {
					return filepath.SkipDir
				}
				// Root walk inspects only root *.go files; sub-tiers have their own walks.
				if tier == "." && p != "." {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("parse imports %s: %v", p, err)
			}
			relPkg := filepath.ToSlash(filepath.Dir(p))
			for _, imp := range file.Imports {
				impPath := strings.Trim(imp.Path.Value, `"`)
				var relImp string
				if impPath == modulePath {
					relImp = "."
				} else if strings.HasPrefix(impPath, modulePrefix) {
					relImp = strings.TrimPrefix(impPath, modulePrefix)
				} else {
					continue
				}

				if relImp == "." && !isAllowedRootEtchImporter(relPkg) {
					t.Errorf("%s (%s): package must not import root %s", p, relPkg, impPath)
				}

				isCoreTier := (tier != "internal" && tier != "cmd") ||
					hasPkgPrefix(relPkg, "internal/os") ||
					hasPkgPrefix(relPkg, "internal/gpu") ||
					hasPkgPrefix(relPkg, "internal/rt")
				if isCoreTier && (hasPkgPrefix(relImp, "internal/devhost") || hasPkgPrefix(relImp, "cmd")) {
					// Root dev.go/window.go legitimately bridge the thin devhost/client and devhost/devparam runtime hooks.
					if !(relPkg == "." && (relImp == "internal/devhost/client" || relImp == "internal/devhost/devparam")) {
						t.Errorf("%s (%s): core tier must not import %s", p, relPkg, impPath)
					}
				}

				switch {
				case relPkg == ".":
					if hasPkgPrefix(relImp, "ui") || hasPkgPrefix(relImp, "kit") ||
						hasPkgPrefix(relImp, "native") || hasPkgPrefix(relImp, "examples") ||
						hasPkgPrefix(relImp, "internal/gpu") || hasPkgPrefix(relImp, "internal/os/mock") ||
						isOSBackendImport(relImp) {
						t.Errorf("%s (%s): root etch package must not import %s", p, relPkg, impPath)
					}
				case relPkg == "gfx/geom":
					t.Errorf("%s (%s): gfx/geom must not import any module package (%s)", p, relPkg, impPath)
				case tier == "gfx":
					if !hasPkgPrefix(relImp, "gfx") && !hasPkgPrefix(relImp, "internal/gfx") {
						t.Errorf("%s (%s): gfx tier must only import gfx/* or internal/gfx/* (not %s)", p, relPkg, impPath)
					}
				case tier == "motion":
					if relImp != "sys/input" && relImp != "gfx/geom" {
						t.Errorf("%s (%s): motion tier must only import gfx/geom or sys/input (not %s)", p, relPkg, impPath)
					}
				case tier == "i18n":
					if hasPkgPrefix(relImp, "ui") || hasPkgPrefix(relImp, "kit") ||
						hasPkgPrefix(relImp, "native") || hasPkgPrefix(relImp, "internal/rt") ||
						hasPkgPrefix(relImp, "internal/gpu") || hasPkgPrefix(relImp, "internal/os/mock") ||
						isOSBackendImport(relImp) {
						t.Errorf("%s (%s): i18n tier must not import %s", p, relPkg, impPath)
					}
				case relPkg == "sys/transfer":
					t.Errorf("%s (%s): sys/transfer must not import any module package (%s)", p, relPkg, impPath)
				case relPkg == "sys/input":
					if relImp != "gfx/geom" && relImp != "sys/transfer" && !hasPkgPrefix(relImp, "internal/os/input") {
						t.Errorf("%s (%s): sys/input must only import gfx/geom, sys/transfer, or internal/os/input (not %s)", p, relPkg, impPath)
					}
				case tier == "sys":
					if hasPkgPrefix(relImp, "internal/rt") || hasPkgPrefix(relImp, "ui") ||
						hasPkgPrefix(relImp, "kit") || hasPkgPrefix(relImp, "native") ||
						hasPkgPrefix(relImp, "internal/gpu") || hasPkgPrefix(relImp, "internal/os/mock") ||
						isOSBackendImport(relImp) {
						t.Errorf("%s (%s): sys tier must not import %s", p, relPkg, impPath)
					}
				case tier == "internal" && hasPkgPrefix(relPkg, "internal/rt"):
					if hasPkgPrefix(relImp, "ui") || hasPkgPrefix(relImp, "kit") ||
						hasPkgPrefix(relImp, "native") || isOSBackendImport(relImp) {
						t.Errorf("%s (%s): internal/rt tier must not import %s", p, relPkg, impPath)
					}
					if hasPkgPrefix(relImp, "internal/os/mock") {
						t.Errorf("%s (%s): production internal/rt package must not import %s", p, relPkg, impPath)
					}
				case relPkg == "ui":
					if hasPkgPrefix(relImp, "kit") || hasPkgPrefix(relImp, "native") ||
						(hasPkgPrefix(relImp, "internal") && !isAllowedUIInternalImport(relImp)) {
						t.Errorf("%s (%s): ui tier must not import %s", p, relPkg, impPath)
					}
				case relPkg == "ui/uitest":
					if hasPkgPrefix(relImp, "kit") || hasPkgPrefix(relImp, "native") ||
						hasPkgPrefix(relImp, "cmd") ||
						(hasPkgPrefix(relImp, "internal") && !isAllowedUIInternalImport(relImp)) {
						t.Errorf("%s (%s): ui/uitest must not import %s", p, relPkg, impPath)
					}
				case tier == "kit":
					if hasPkgPrefix(relImp, "internal") || hasPkgPrefix(relImp, "ui/uitest") {
						t.Errorf("%s (%s): kit tier must not import %s", p, relPkg, impPath)
					}
				case tier == "native":
					if hasPkgPrefix(relImp, "internal/rt") || hasPkgPrefix(relImp, "ui") ||
						hasPkgPrefix(relImp, "kit") || hasPkgPrefix(relImp, "internal/os/mock") ||
						isOSBackendImport(relImp) {
						t.Errorf("%s (%s): native tier must not import %s", p, relPkg, impPath)
					}
				case tier == "examples":
					if hasPkgPrefix(relImp, "internal") || hasPkgPrefix(relImp, "native") || hasPkgPrefix(relImp, "ui/uitest") {
						t.Errorf("%s (%s): examples must only import public APIs (not %s)", p, relPkg, impPath)
					}
				case tier == "internal" && hasPkgPrefix(relPkg, "internal/os"):
					if hasPkgPrefix(relImp, "internal/rt") || hasPkgPrefix(relImp, "ui") ||
						hasPkgPrefix(relImp, "kit") || hasPkgPrefix(relImp, "native") {
						t.Errorf("%s (%s): internal/os package must not import %s", p, relPkg, impPath)
					}
				case tier == "internal" && hasPkgPrefix(relPkg, "internal/gpu"):
					// internal/gpu backends legitimately depend on internal/os/driver for surface/window types.
					if hasPkgPrefix(relImp, "internal/rt") || hasPkgPrefix(relImp, "ui") ||
						hasPkgPrefix(relImp, "kit") || hasPkgPrefix(relImp, "native") ||
						hasPkgPrefix(relImp, "internal/devhost") ||
						(hasPkgPrefix(relImp, "internal/os") && relImp != "internal/os/driver") {
						t.Errorf("%s (%s): internal/gpu package must not import %s", p, relPkg, impPath)
					}
				case hasPkgPrefix(relPkg, "internal/devhost/proto"):
					if hasPkgPrefix(relImp, "ui") || hasPkgPrefix(relImp, "kit") ||
						hasPkgPrefix(relImp, "internal/rt") || hasPkgPrefix(relImp, "internal/gpu") ||
						hasPkgPrefix(relImp, "internal/devhost/host") ||
						hasPkgPrefix(relImp, "internal/devhost/devtools") ||
						hasPkgPrefix(relImp, "internal/devhost/client") {
						t.Errorf("%s (%s): internal/devhost/proto must not import %s", p, relPkg, impPath)
					}
				case hasPkgPrefix(relPkg, "internal/devhost/client"):
					if hasPkgPrefix(relImp, "ui") || hasPkgPrefix(relImp, "kit") ||
						hasPkgPrefix(relImp, "internal/devhost/host") ||
						hasPkgPrefix(relImp, "internal/devhost/devtools") {
						t.Errorf("%s (%s): internal/devhost/client must not import %s", p, relPkg, impPath)
					}
				case hasPkgPrefix(relPkg, "internal/devhost/devtools"):
					if hasPkgPrefix(relImp, "internal/devhost/host") ||
						hasPkgPrefix(relImp, "internal/devhost/client") ||
						hasPkgPrefix(relImp, "internal/gpu") ||
						hasPkgPrefix(relImp, "internal/os") {
						t.Errorf("%s (%s): internal/devhost/devtools must not import %s", p, relPkg, impPath)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", tier, err)
		}
	}
	// Also ensure example *_test.go files do not reach into internal/* or native/*.
	_ = filepath.WalkDir("examples", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || (d != nil && d.IsDir()) || !strings.HasSuffix(p, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse imports %s: %v", p, err)
		}
		for _, imp := range file.Imports {
			impPath := strings.Trim(imp.Path.Value, `"`)
			if !strings.HasPrefix(impPath, modulePrefix) {
				continue
			}
			relImp := strings.TrimPrefix(impPath, modulePrefix)
			if hasPkgPrefix(relImp, "internal") || hasPkgPrefix(relImp, "native") {
				t.Errorf("%s: example test must only import public APIs (not %s)", p, impPath)
			}
		}
		return nil
	})
}

func TestNoExportedInternalTypeLeaks(t *testing.T) {
	fset := token.NewFileSet()
	for _, tier := range []string{".", "gfx", "motion", "i18n", "ui", "kit", "sys", "native"} {
		err := filepath.WalkDir(tier, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				if d == nil && os.IsNotExist(walkErr) {
					return nil
				}
				return walkErr
			}
			if d.IsDir() {
				base := d.Name()
				if p != "." && (strings.HasPrefix(base, ".") || base == "testdata" || base == "internal" || base == "cmd") {
					return filepath.SkipDir
				}
				// Root walk inspects only root *.go files; sub-tiers have their own walks.
				if tier == "." && p != "." {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, p, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", p, err)
			}
			internalAliases := make(map[string]string)
			for _, imp := range file.Imports {
				impPath := strings.Trim(imp.Path.Value, `"`)
				if !strings.HasPrefix(impPath, modulePrefix+"internal/") && impPath != modulePrefix+"internal" {
					continue
				}
				alias := path.Base(impPath)
				if imp.Name != nil {
					if imp.Name.Name == "_" {
						continue
					}
					if imp.Name.Name == "." {
						t.Errorf("%s: dot-import of internal package %s is disallowed", p, impPath)
						continue
					}
					alias = imp.Name.Name
				}
				internalAliases[alias] = impPath
			}
			if len(internalAliases) == 0 {
				return nil
			}
			for _, decl := range file.Decls {
				switch d := decl.(type) {
				case *ast.GenDecl:
					for _, spec := range d.Specs {
						switch s := spec.(type) {
						case *ast.TypeSpec:
							if !ast.IsExported(s.Name.Name) {
								continue
							}
							if s.TypeParams != nil {
								checkExportedTypeExpr(t, p, "type "+s.Name.Name, s.TypeParams, internalAliases)
							}
							checkExportedTypeExpr(t, p, "type "+s.Name.Name, s.Type, internalAliases)
						case *ast.ValueSpec:
							hasExported := false
							for _, n := range s.Names {
								if ast.IsExported(n.Name) {
									hasExported = true
									break
								}
							}
							if hasExported && s.Type != nil {
								checkExportedTypeExpr(t, p, "var/const", s.Type, internalAliases)
							}
						}
					}
				case *ast.FuncDecl:
					if !ast.IsExported(d.Name.Name) {
						continue
					}
					recvName := receiverTypeName(d.Recv)
					if d.Recv != nil && !ast.IsExported(recvName) {
						continue
					}
					checkExportedTypeExpr(t, p, "func "+d.Name.Name, d.Type, internalAliases)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", tier, err)
		}
	}
	// Also ensure example *_test.go files do not reach into internal/* or native/*.
	_ = filepath.WalkDir("examples", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || (d != nil && d.IsDir()) || !strings.HasSuffix(p, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse imports %s: %v", p, err)
		}
		for _, imp := range file.Imports {
			impPath := strings.Trim(imp.Path.Value, `"`)
			if !strings.HasPrefix(impPath, modulePrefix) {
				continue
			}
			relImp := strings.TrimPrefix(impPath, modulePrefix)
			if hasPkgPrefix(relImp, "internal") || hasPkgPrefix(relImp, "native") {
				t.Errorf("%s: example test must only import public APIs (not %s)", p, impPath)
			}
		}
		return nil
	})
}

func isAllowedRootEtchImporter(relPkg string) bool {
	switch relPkg {
	case "ui", "sys/dialog", "sys/menu", "sys/shell", "native/macos", "native/windows", "native/linux":
		return true
	}
	return hasPkgPrefix(relPkg, "internal/devhost") || hasPkgPrefix(relPkg, "examples")
}

func isAllowedUIInternalImport(relImp string) bool {
	return hasPkgPrefix(relImp, "internal/gfx") ||
		hasPkgPrefix(relImp, "internal/rt") ||
		hasPkgPrefix(relImp, "internal/probe") ||
		hasPkgPrefix(relImp, "internal/os/input") ||
		relImp == "internal/os/host" ||
		relImp == "internal/capwarn" ||
		hasPkgPrefix(relImp, "internal/uibridge")
}

func hasPkgPrefix(rel, prefix string) bool {
	return rel == prefix || strings.HasPrefix(rel, prefix+"/")
}

func isOSBackendImport(relImp string) bool {
	for _, prefix := range []string{"internal/os/darwin", "internal/os/windows", "internal/os/linux"} {
		if hasPkgPrefix(relImp, prefix) {
			return true
		}
	}
	return false
}

func receiverTypeName(recv *ast.FieldList) string {
	if recv == nil || len(recv.List) == 0 {
		return ""
	}
	expr := recv.List[0].Type
	for {
		switch e := expr.(type) {
		case *ast.StarExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		case *ast.Ident:
			return e.Name
		default:
			return ""
		}
	}
}

func checkExportedTypeExpr(t *testing.T, filePath, declDesc string, node ast.Node, internalAliases map[string]string) {
	if node == nil {
		return
	}
	switch n := node.(type) {
	case *ast.FieldList:
		if n == nil || len(n.List) == 0 {
			return
		}
	case *ast.StructType:
		if n.Fields == nil {
			return
		}
		for _, f := range n.Fields.List {
			if len(f.Names) == 0 {
				// Embedded field: exported if its base type name is exported.
				if ast.IsExported(baseIdentName(f.Type)) {
					checkExportedTypeExpr(t, filePath, declDesc, f.Type, internalAliases)
				}
				continue
			}
			for _, name := range f.Names {
				if ast.IsExported(name.Name) {
					checkExportedTypeExpr(t, filePath, declDesc+"."+name.Name, f.Type, internalAliases)
					break
				}
			}
		}
		return
	case *ast.InterfaceType:
		if n.Methods == nil {
			return
		}
		for _, m := range n.Methods.List {
			if len(m.Names) == 0 {
				checkExportedTypeExpr(t, filePath, declDesc, m.Type, internalAliases)
				continue
			}
			for _, name := range m.Names {
				if ast.IsExported(name.Name) {
					checkExportedTypeExpr(t, filePath, declDesc+"."+name.Name, m.Type, internalAliases)
					break
				}
			}
		}
		return
	}
	ast.Inspect(node, func(sub ast.Node) bool {
		if st, ok := sub.(*ast.StructType); ok {
			checkExportedTypeExpr(t, filePath, declDesc, st, internalAliases)
			return false
		}
		if it, ok := sub.(*ast.InterfaceType); ok {
			checkExportedTypeExpr(t, filePath, declDesc, it, internalAliases)
			return false
		}
		sel, ok := sub.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		if pkgPath, isInternal := internalAliases[id.Name]; isInternal {
			t.Errorf("%s: exported %s references internal type %s.%s (%s)", filePath, declDesc, id.Name, sel.Sel.Name, pkgPath)
		}
		return true
	})
}

func baseIdentName(expr ast.Expr) string {
	for {
		switch e := expr.(type) {
		case *ast.StarExpr:
			expr = e.X
		case *ast.SelectorExpr:
			return e.Sel.Name
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		case *ast.Ident:
			return e.Name
		default:
			return ""
		}
	}
}

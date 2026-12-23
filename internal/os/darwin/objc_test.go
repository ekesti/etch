//go:build darwin && !ios

package darwin

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// TestSuperFromDefinedClass rejects purego's objc.ID.SendSuper, which
// resolves super from the object's class: once key-value observing gives
// the object a subclass of its own, it calls the override again, until the
// stack overflows. Overrides call sendSuper with the class they are defined
// in.
func TestSuperFromDefinedClass(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if s, ok := n.(*ast.SelectorExpr); ok && s.Sel.Name == "SendSuper" {
				t.Errorf("%s: SendSuper resolves super from the object's class; call sendSuper", fset.Position(s.Pos()))
			}
			return true
		})
	}
}

// TestCFReleaseZeroIsSafe verifies DARWIN-20: cfRelease(0) is a safe no-op.
func TestCFReleaseZeroIsSafe(t *testing.T) {
	load()
	cfRelease(0)
}

// TestDarwinFFIABIGuards prevents regressions of DARWIN-03, DARWIN-04, and DARWIN-05:
// - stageTransition returns CGFloat (double) -> must use msgFloat, never sendInt.
// - CALayer setOpacity: takes float (32-bit) -> must use msgSetFloat32, never msgSetFloat.
// - spelling.go must use c0 bindings (msgRange / msgCheckSpelling), never objc.Send.
func TestDarwinFFIABIGuards(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if name == "spelling.go" {
				if idx, ok := call.Fun.(*ast.IndexExpr); ok {
					if selExpr, ok := idx.X.(*ast.SelectorExpr); ok && selExpr.Sel.Name == "Send" {
						t.Errorf("%s: spelling.go must use c0 bindings instead of objc.Send", fset.Position(call.Pos()))
					}
				}
			}
			ident, ok := call.Fun.(*ast.Ident)
			if !ok || len(call.Args) < 2 {
				return true
			}
			if ident.Name == "sendInt" {
				if lit, ok := call.Args[1].(*ast.BasicLit); ok && lit.Value == `"stageTransition"` {
					t.Errorf("%s: stageTransition returns CGFloat; use msgFloat instead of sendInt", fset.Position(call.Pos()))
				}
			}
			if ident.Name == "msgSetFloat" {
				if selCall, ok := call.Args[1].(*ast.CallExpr); ok && len(selCall.Args) == 1 {
					if lit, ok := selCall.Args[0].(*ast.BasicLit); ok && lit.Value == `"setOpacity:"` {
						t.Errorf("%s: CALayer setOpacity: takes float32; use msgSetFloat32 instead of msgSetFloat", fset.Position(call.Pos()))
					}
				}
			}
			return true
		})
	}
}

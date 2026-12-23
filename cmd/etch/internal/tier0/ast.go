package tier0

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"math"
	"slices"
	"strconv"
	"strings"
)

type astCandidate struct {
	start    int
	end      int
	astKind  string // "int", "float", "string", "bool"
	rawText  string
	expr     ast.Expr
	shadowed map[string]struct{}
}

type astFileExtract struct {
	tokens []string
	cands  []astCandidate
}

func applyInstrumentSplices(orig []byte, pkgNameEnd int, slots []*tier0Slot) []byte {
	type splice struct {
		start int
		end   int
		text  string
	}
	splices := make([]splice, 0, len(slots)+1)
	splices = append(splices, splice{
		start: pkgNameEnd,
		end:   pkgNameEnd,
		text:  fmt.Sprintf("; import __etchdev %q", etchImportPath),
	})
	for _, sl := range slots {
		splices = append(splices, splice{
			start: sl.start,
			end:   sl.end,
			text:  fmt.Sprintf("__etchdev.DevParam[%s](%d, %s)", sl.typeExpr, sl.id, orig[sl.start:sl.end]),
		})
	}
	// Apply in ascending byte order via clean streaming buffer copy.
	slices.SortFunc(splices, func(a, b splice) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return a.end - b.end
	})
	var buf bytes.Buffer
	buf.Grow(len(orig) + len(splices)*32)
	cursor := 0
	for _, sp := range splices {
		if sp.start > cursor {
			buf.Write(orig[cursor:sp.start])
		}
		buf.WriteString(sp.text)
		cursor = sp.end
	}
	if cursor < len(orig) {
		buf.Write(orig[cursor:])
	}
	return buf.Bytes()
}

type fileImport struct {
	explicitAlias string
	isDotOrBlank  bool
}

func collectFileImports(f *ast.File) map[string]fileImport {
	m := make(map[string]fileImport, len(f.Imports))
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil || p == "" {
			continue
		}
		var fi fileImport
		if imp.Name != nil {
			switch imp.Name.Name {
			case "_", ".":
				fi.isDotOrBlank = true
			default:
				fi.explicitAlias = imp.Name.Name
			}
		}
		// Keep a non-blank/non-dot import if the same path is imported twice.
		if prev, exists := m[p]; exists && !prev.isDotOrBlank && fi.isDotOrBlank {
			continue
		}
		m[p] = fi
	}
	return m
}

func resolveScalarTypeExpr(t types.Type, curPkg *types.Package, fileImports map[string]fileImport, shadowed map[string]struct{}) (typeExpr, kind string, ok bool) {
	if t == nil {
		return "", "", false
	}
	switch tv := t.(type) {
	case *types.Basic:
		k, bok := basicScalarKind(tv.Kind())
		if !bok {
			return "", "", false
		}
		name := tv.Name()
		if _, sh := shadowed[name]; sh {
			return "", "", false
		}
		if curPkg != nil && curPkg.Scope().Lookup(name) != nil {
			return "", "", false
		}
		return name, k, true

	case *types.Named:
		if tv.TypeArgs().Len() > 0 || tv.TypeParams().Len() > 0 {
			return "", "", false
		}
		obj := tv.Obj()
		if obj == nil {
			return "", "", false
		}
		u, uok := tv.Underlying().(*types.Basic)
		if !uok {
			return "", "", false
		}
		k, bok := basicScalarKind(u.Kind())
		if !bok {
			return "", "", false
		}
		return qualifyObjectTypeExpr(obj, k, curPkg, fileImports, shadowed)

	case *types.Alias:
		if tv.TypeArgs().Len() == 0 && tv.TypeParams().Len() == 0 {
			obj := tv.Obj()
			if obj != nil {
				u, uok := types.Unalias(tv).Underlying().(*types.Basic)
				if uok {
					if k, bok := basicScalarKind(u.Kind()); bok {
						if expr, qk, qok := qualifyObjectTypeExpr(obj, k, curPkg, fileImports, shadowed); qok {
							return expr, qk, true
						}
					}
				}
			}
		}
		return resolveScalarTypeExpr(types.Unalias(tv), curPkg, fileImports, shadowed)
	}
	return "", "", false
}

func qualifyObjectTypeExpr(obj *types.TypeName, kind string, curPkg *types.Package, fileImports map[string]fileImport, shadowed map[string]struct{}) (string, string, bool) {
	if obj.Pkg() == nil {
		// Universe built-in alias such as byte or rune.
		if _, sh := shadowed[obj.Name()]; sh {
			return "", "", false
		}
		if curPkg != nil && curPkg.Scope().Lookup(obj.Name()) != nil {
			return "", "", false
		}
		return obj.Name(), kind, true
	}
	if obj.Pkg() == curPkg {
		if _, sh := shadowed[obj.Name()]; sh {
			return "", "", false
		}
		return obj.Name(), kind, true
	}
	if !obj.Exported() {
		return "", "", false
	}
	imp, imported := fileImports[obj.Pkg().Path()]
	if !imported || imp.isDotOrBlank {
		return "", "", false
	}
	qualifier := imp.explicitAlias
	if qualifier == "" {
		qualifier = obj.Pkg().Name()
	}
	if qualifier == "" {
		return "", "", false
	}
	if _, sh := shadowed[qualifier]; sh {
		return "", "", false
	}
	return qualifier + "." + obj.Name(), kind, true
}

func basicScalarKind(bk types.BasicKind) (string, bool) {
	switch bk {
	case types.Int, types.Int8, types.Int16, types.Int32, types.Int64:
		return "int", true
	case types.Uint, types.Uint8, types.Uint16, types.Uint32, types.Uint64, types.Uintptr:
		return "uint", true
	case types.Float32, types.Float64:
		return "float", true
	case types.String:
		return "string", true
	case types.Bool:
		return "bool", true
	default:
		return "", false
	}
}

func normalizeLiteral(slotKind, astKind, rawText string) (string, bool) {
	switch slotKind {
	case "int":
		if astKind != "int" {
			return "", false
		}
		v, err := strconv.ParseInt(rawText, 0, 64)
		if err != nil {
			return "", false
		}
		return strconv.FormatInt(v, 10), true

	case "uint":
		if astKind != "int" || strings.HasPrefix(rawText, "-") {
			return "", false
		}
		v, err := strconv.ParseUint(rawText, 0, 64)
		if err != nil {
			return "", false
		}
		return strconv.FormatUint(v, 10), true

	case "float":
		if astKind != "int" && astKind != "float" {
			return "", false
		}
		v, err := strconv.ParseFloat(rawText, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return "", false
		}
		if v == 0 {
			v = 0
		}
		return strconv.FormatFloat(v, 'g', -1, 64), true

	case "string":
		if astKind != "string" {
			return "", false
		}
		s, err := strconv.Unquote(rawText)
		if err != nil {
			return "", false
		}
		return s, true

	case "bool":
		if astKind != "bool" {
			return "", false
		}
		if rawText == "true" || rawText == "false" {
			return rawText, true
		}
		return "", false

	default:
		return "", false
	}
}

type astExtractor struct {
	tf     *token.File
	tokens []string
	cands  []astCandidate
	scopes []map[string]struct{}
}

func extractFileAST(f *ast.File, tf *token.File) astFileExtract {
	ex := &astExtractor{tf: tf}
	ex.pushScope()
	ex.emit("PKG:" + f.Name.Name)
	for _, imp := range f.Imports {
		ex.emit("IMP")
		if imp.Name != nil {
			ex.emit(imp.Name.Name)
		}
		ex.emit(imp.Path.Value)
	}
	for _, d := range f.Decls {
		ex.walkDecl(d, false)
	}
	ex.popScope()
	return astFileExtract{tokens: ex.tokens, cands: ex.cands}
}

func (ex *astExtractor) emit(tok string) {
	ex.tokens = append(ex.tokens, tok)
}

func (ex *astExtractor) pushScope() {
	ex.scopes = append(ex.scopes, make(map[string]struct{}))
}

func (ex *astExtractor) popScope() {
	if len(ex.scopes) > 0 {
		ex.scopes = ex.scopes[:len(ex.scopes)-1]
	}
}

func (ex *astExtractor) bindIdent(id *ast.Ident) {
	if id == nil || id.Name == "_" || len(ex.scopes) == 0 {
		return
	}
	ex.scopes[len(ex.scopes)-1][id.Name] = struct{}{}
}

func (ex *astExtractor) isShadowed(name string) bool {
	for i := len(ex.scopes) - 1; i >= 0; i-- {
		if _, ok := ex.scopes[i][name]; ok {
			return true
		}
	}
	return false
}

func (ex *astExtractor) walkDecl(d ast.Decl, insideFunc bool) {
	switch decl := d.(type) {
	case *ast.GenDecl:
		ex.emit("GEN:" + decl.Tok.String())
		// Never instrument const or type declarations, nor package-level initializers.
		liftSpecs := insideFunc && decl.Tok == token.VAR
		for _, sp := range decl.Specs {
			switch s := sp.(type) {
			case *ast.ImportSpec:
				ex.emit("ISPEC")
			case *ast.ValueSpec:
				ex.emit("VSPEC")
				for _, nm := range s.Names {
					ex.emit("ID:" + nm.Name)
				}
				if s.Type != nil {
					ex.walkType(s.Type)
				}
				for _, val := range s.Values {
					ex.walkExpr(val, liftSpecs)
				}
				for _, nm := range s.Names {
					ex.bindIdent(nm)
				}
			case *ast.TypeSpec:
				ex.emit("TSPEC:" + s.Name.Name)
				ex.bindIdent(s.Name)
				if s.TypeParams != nil {
					ex.walkFieldList(s.TypeParams, false)
				}
				if s.Assign.IsValid() {
					ex.emit("=")
				}
				ex.walkType(s.Type)
			}
		}

	case *ast.FuncDecl:
		ex.emit("FUNC:" + decl.Name.Name)
		ex.bindIdent(decl.Name)
		ex.pushScope()
		if decl.Recv != nil {
			ex.emit("RECV")
			ex.walkFieldList(decl.Recv, true)
		}
		ex.walkFuncType(decl.Type, true)
		if decl.Body != nil {
			ex.walkStmt(decl.Body, true)
		}
		ex.popScope()

	case *ast.BadDecl:
		ex.emit("BADDECL")
	}
}

func (ex *astExtractor) walkFuncType(ft *ast.FuncType, bindNames bool) {
	ex.emit("FTYPE")
	if ft.TypeParams != nil {
		ex.walkFieldList(ft.TypeParams, bindNames)
	}
	if ft.Params != nil {
		ex.walkFieldList(ft.Params, bindNames)
	}
	if ft.Results != nil {
		ex.walkFieldList(ft.Results, bindNames)
	}
}

func (ex *astExtractor) walkFieldList(fl *ast.FieldList, bindNames bool) {
	ex.emit("FL")
	for _, f := range fl.List {
		ex.emit("FLD")
		for _, nm := range f.Names {
			ex.emit("ID:" + nm.Name)
			if bindNames {
				ex.bindIdent(nm)
			}
		}
		ex.walkType(f.Type)
		if f.Tag != nil {
			ex.emit("TAG:" + f.Tag.Value)
		}
	}
}

func (ex *astExtractor) walkType(expr ast.Expr) {
	if expr == nil {
		return
	}
	switch t := expr.(type) {
	case *ast.Ident:
		ex.emit("TID:" + t.Name)
	case *ast.SelectorExpr:
		ex.emit("TSEL")
		ex.walkType(t.X)
		ex.emit("." + t.Sel.Name)
	case *ast.StarExpr:
		ex.emit("TPTR")
		ex.walkType(t.X)
	case *ast.ArrayType:
		ex.emit("TARR")
		if t.Len != nil {
			ex.walkExpr(t.Len, false)
		}
		ex.walkType(t.Elt)
	case *ast.MapType:
		ex.emit("TMAP")
		ex.walkType(t.Key)
		ex.walkType(t.Value)
	case *ast.ChanType:
		ex.emit(fmt.Sprintf("TCHAN:%d", t.Dir))
		ex.walkType(t.Value)
	case *ast.StructType:
		ex.emit("TSTRUCT")
		ex.walkFieldList(t.Fields, false)
	case *ast.InterfaceType:
		ex.emit("TIFACE")
		ex.walkFieldList(t.Methods, false)
	case *ast.FuncType:
		ex.walkFuncType(t, false)
	case *ast.IndexExpr:
		ex.emit("TIDX")
		ex.walkType(t.X)
		ex.walkType(t.Index)
	case *ast.IndexListExpr:
		ex.emit("TIDXS")
		ex.walkType(t.X)
		for _, ind := range t.Indices {
			ex.walkType(ind)
		}
	case *ast.Ellipsis:
		ex.emit("TDOTS")
		ex.walkType(t.Elt)
	case *ast.ParenExpr:
		ex.emit("TPAREN")
		ex.walkType(t.X)
	default:
		ex.walkExpr(expr, false)
	}
}

func (ex *astExtractor) walkStmt(stmt ast.Stmt, lift bool) {
	if stmt == nil {
		ex.emit("NILSTMT")
		return
	}
	switch s := stmt.(type) {
	case *ast.BlockStmt:
		ex.emit("{")
		ex.pushScope()
		for _, st := range s.List {
			ex.walkStmt(st, lift)
		}
		ex.popScope()
		ex.emit("}")
	case *ast.DeclStmt:
		ex.walkDecl(s.Decl, lift)
	case *ast.EmptyStmt:
		ex.emit(";")
	case *ast.LabeledStmt:
		ex.emit("LBL:" + s.Label.Name)
		ex.walkStmt(s.Stmt, lift)
	case *ast.ExprStmt:
		ex.emit("ESTMT")
		ex.walkExpr(s.X, lift)
	case *ast.SendStmt:
		ex.emit("<-")
		ex.walkExpr(s.Chan, lift)
		ex.walkExpr(s.Value, lift)
	case *ast.IncDecStmt:
		ex.emit("INCDEC:" + s.Tok.String())
		ex.walkExpr(s.X, lift)
	case *ast.AssignStmt:
		ex.emit("ASGN:" + s.Tok.String())
		for _, rhs := range s.Rhs {
			ex.walkExpr(rhs, lift)
		}
		for _, lhs := range s.Lhs {
			if s.Tok == token.DEFINE {
				if id, ok := lhs.(*ast.Ident); ok {
					ex.bindIdent(id)
				}
			}
			ex.walkExpr(lhs, false)
		}
	case *ast.GoStmt:
		ex.emit("GO")
		ex.walkExpr(s.Call, lift)
	case *ast.DeferStmt:
		ex.emit("DEFER")
		ex.walkExpr(s.Call, lift)
	case *ast.ReturnStmt:
		ex.emit("RET")
		for _, r := range s.Results {
			ex.walkExpr(r, lift)
		}
	case *ast.BranchStmt:
		ex.emit("BR:" + s.Tok.String())
		if s.Label != nil {
			ex.emit(s.Label.Name)
		}
	case *ast.IfStmt:
		ex.emit("IF")
		ex.pushScope()
		if s.Init != nil {
			ex.walkStmt(s.Init, lift)
		}
		ex.walkExpr(s.Cond, lift)
		ex.walkStmt(s.Body, lift)
		if s.Else != nil {
			ex.emit("ELSE")
			ex.walkStmt(s.Else, lift)
		}
		ex.popScope()
	case *ast.SwitchStmt:
		ex.emit("SW")
		ex.pushScope()
		if s.Init != nil {
			ex.walkStmt(s.Init, lift)
		}
		if s.Tag != nil {
			ex.walkExpr(s.Tag, lift)
		}
		ex.walkStmt(s.Body, lift)
		ex.popScope()
	case *ast.CaseClause:
		ex.emit("CASE")
		for _, ce := range s.List {
			ex.walkExpr(ce, false)
		}
		ex.pushScope()
		for _, st := range s.Body {
			ex.walkStmt(st, lift)
		}
		ex.popScope()
	case *ast.TypeSwitchStmt:
		ex.emit("TSW")
		ex.pushScope()
		if s.Init != nil {
			ex.walkStmt(s.Init, lift)
		}
		ex.walkStmt(s.Assign, lift)
		ex.walkStmt(s.Body, lift)
		ex.popScope()
	case *ast.SelectStmt:
		ex.emit("SEL")
		ex.walkStmt(s.Body, lift)
	case *ast.CommClause:
		ex.emit("COMM")
		ex.pushScope()
		if s.Comm != nil {
			ex.walkStmt(s.Comm, lift)
		}
		for _, st := range s.Body {
			ex.walkStmt(st, lift)
		}
		ex.popScope()
	case *ast.ForStmt:
		ex.emit("FOR")
		ex.pushScope()
		if s.Init != nil {
			ex.walkStmt(s.Init, lift)
		}
		if s.Cond != nil {
			ex.walkExpr(s.Cond, lift)
		}
		if s.Post != nil {
			ex.walkStmt(s.Post, lift)
		}
		ex.walkStmt(s.Body, lift)
		ex.popScope()
	case *ast.RangeStmt:
		ex.emit("RANGE:" + s.Tok.String())
		ex.pushScope()
		ex.walkExpr(s.X, lift)
		if s.Key != nil {
			if s.Tok == token.DEFINE {
				if id, ok := s.Key.(*ast.Ident); ok {
					ex.bindIdent(id)
				}
			}
			ex.walkExpr(s.Key, false)
		}
		if s.Value != nil {
			if s.Tok == token.DEFINE {
				if id, ok := s.Value.(*ast.Ident); ok {
					ex.bindIdent(id)
				}
			}
			ex.walkExpr(s.Value, false)
		}
		ex.walkStmt(s.Body, lift)
		ex.popScope()
	default:
		ex.emit(fmt.Sprintf("STMT:%T", stmt))
	}
}

func (ex *astExtractor) snapshotLocalShadowed() map[string]struct{} {
	if len(ex.scopes) <= 1 {
		return nil
	}
	total := 0
	for i := 1; i < len(ex.scopes); i++ {
		total += len(ex.scopes[i])
	}
	if total == 0 {
		return nil
	}
	out := make(map[string]struct{}, total)
	for i := 1; i < len(ex.scopes); i++ {
		for k := range ex.scopes[i] {
			out[k] = struct{}{}
		}
	}
	return out
}

func (ex *astExtractor) addCandidate(astKind, rawText string, expr ast.Expr) {
	ex.emit("__CAND__")
	ex.cands = append(ex.cands, astCandidate{
		start:    ex.tf.Offset(expr.Pos()),
		end:      ex.tf.Offset(expr.End()),
		astKind:  astKind,
		rawText:  rawText,
		expr:     expr,
		shadowed: ex.snapshotLocalShadowed(),
	})
}

func (ex *astExtractor) walkExpr(expr ast.Expr, lift bool) {
	if expr == nil {
		ex.emit("NILEXPR")
		return
	}
	switch e := expr.(type) {
	case *ast.UnaryExpr:
		if lift && e.Op == token.SUB {
			if lit, ok := e.X.(*ast.BasicLit); ok && (lit.Kind == token.INT || lit.Kind == token.FLOAT) {
				kind := "int"
				if lit.Kind == token.FLOAT {
					kind = "float"
				}
				ex.addCandidate(kind, "-"+lit.Value, e)
				return
			}
		}
		ex.emit("UNARY:" + e.Op.String())
		ex.walkExpr(e.X, lift)

	case *ast.BasicLit:
		if lift {
			switch e.Kind {
			case token.INT:
				ex.addCandidate("int", e.Value, e)
				return
			case token.FLOAT:
				ex.addCandidate("float", e.Value, e)
				return
			case token.STRING:
				ex.addCandidate("string", e.Value, e)
				return
			}
		}
		ex.emit("LIT:" + e.Kind.String() + ":" + e.Value)

	case *ast.Ident:
		if lift && (e.Name == "true" || e.Name == "false") && !ex.isShadowed(e.Name) {
			ex.addCandidate("bool", e.Name, e)
			return
		}
		ex.emit("ID:" + e.Name)

	case *ast.BinaryExpr:
		ex.emit("BIN:" + e.Op.String())
		childLift := lift && e.Op != token.SHL && e.Op != token.SHR
		ex.walkExpr(e.X, childLift)
		ex.walkExpr(e.Y, childLift)

	case *ast.ParenExpr:
		ex.emit("()")
		ex.walkExpr(e.X, lift)

	case *ast.CallExpr:
		ex.emit("CALL")
		ex.walkExpr(e.Fun, lift)
		argLift := lift && !isRestrictedCall(e.Fun)
		for _, a := range e.Args {
			ex.walkExpr(a, argLift)
		}
		if e.Ellipsis.IsValid() {
			ex.emit("...")
		}

	case *ast.SelectorExpr:
		ex.emit("SEL")
		ex.walkExpr(e.X, lift)
		ex.emit("." + e.Sel.Name)

	case *ast.IndexExpr:
		ex.emit("IDX")
		ex.walkExpr(e.X, lift)
		ex.walkExpr(e.Index, lift)

	case *ast.IndexListExpr:
		ex.emit("IDXS")
		ex.walkExpr(e.X, lift)
		for _, ind := range e.Indices {
			ex.walkExpr(ind, false)
		}

	case *ast.SliceExpr:
		ex.emit(fmt.Sprintf("SLICE:%v", e.Slice3))
		ex.walkExpr(e.X, lift)
		ex.walkExpr(e.Low, lift)
		ex.walkExpr(e.High, lift)
		ex.walkExpr(e.Max, lift)

	case *ast.TypeAssertExpr:
		ex.emit("ASSERT")
		ex.walkExpr(e.X, lift)
		ex.walkType(e.Type)

	case *ast.CompositeLit:
		ex.emit("COMP")
		ex.walkType(e.Type)
		for _, el := range e.Elts {
			ex.walkExpr(el, lift)
		}

	case *ast.KeyValueExpr:
		ex.emit("KV")
		ex.walkExpr(e.Key, false)
		ex.walkExpr(e.Value, lift)

	case *ast.StarExpr:
		ex.emit("DEREF")
		ex.walkExpr(e.X, lift)

	case *ast.FuncLit:
		ex.emit("FLIT")
		ex.pushScope()
		ex.walkFuncType(e.Type, true)
		ex.walkStmt(e.Body, true)
		ex.popScope()

	case *ast.Ellipsis:
		ex.emit("DOTS")
		ex.walkType(e.Elt)

	default:
		ex.emit(fmt.Sprintf("EXPR:%T", expr))
	}
}

func isRestrictedCall(fun ast.Expr) bool {
	switch f := fun.(type) {
	case *ast.Ident:
		switch f.Name {
		case "complex", "real", "imag", "new":
			return true
		}
	case *ast.SelectorExpr:
		if id, ok := f.X.(*ast.Ident); ok && id.Name == "unsafe" {
			return true
		}
	}
	return false
}

func firstTokenDiff(prev, cur []string) string {
	n := min(len(prev), len(cur))
	for i := range n {
		if prev[i] != cur[i] {
			return fmt.Sprintf("structure changed at token %d (%q -> %q)", i, prev[i], cur[i])
		}
	}
	return fmt.Sprintf("structure changed (tokens %d -> %d)", len(prev), len(cur))
}

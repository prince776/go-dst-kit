package dstlint

import (
	"go/ast"
	"go/token"
	"go/types"
	"strings"

	"golang.org/x/tools/go/analysis"
)

// mutableGlobals finds the package's package-level variables written
// outside init in its non-test files ([flags-global-mutable]): each
// declaring identifier, with the position of its first such write.
func mutableGlobals(pass *analysis.Pass) map[*ast.Ident]token.Pos {
	decl := map[types.Object]*ast.Ident{}
	for _, f := range pass.Files {
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.VAR {
				continue
			}
			for _, spec := range g.Specs {
				for _, name := range spec.(*ast.ValueSpec).Names {
					if obj := pass.TypesInfo.Defs[name]; obj != nil && name.Name != "_" {
						decl[obj] = name
					}
				}
			}
		}
	}
	first := map[*ast.Ident]token.Pos{}
	// written notes a write to e, if e is rooted at one of the package's
	// variables (through fields, indexes, dereferences and parentheses).
	written := func(e ast.Expr, at token.Pos) {
		id := root(pass, e)
		if id == nil {
			return
		}
		name, ok := decl[pass.TypesInfo.Uses[id]]
		if !ok {
			return
		}
		if p, seen := first[name]; !seen || at < p {
			first[name] = at
		}
	}
	for _, f := range pass.Files {
		if strings.HasSuffix(pass.Fset.Position(f.Pos()).Filename, "_test.go") {
			continue
		}
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil || fd.Recv == nil && fd.Name.Name == "init" {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.AssignStmt:
					if n.Tok == token.DEFINE {
						return true
					}
					for _, l := range n.Lhs {
						written(l, n.Pos())
					}
				case *ast.IncDecStmt:
					written(n.X, n.Pos())
				case *ast.CallExpr:
					if id, ok := n.Fun.(*ast.Ident); ok && (id.Name == "delete" || id.Name == "clear") && len(n.Args) > 0 {
						if _, builtin := pass.TypesInfo.Uses[id].(*types.Builtin); builtin {
							written(n.Args[0], n.Pos())
						}
					}
					if sel, ok := n.Fun.(*ast.SelectorExpr); ok && mutatingMethod(pass, sel) {
						written(sel.X, n.Pos())
					}
				}
				return true
			})
		}
	}
	return first
}

// mutatingMethod reports whether sel is a method that changes a
// sync/atomic value or a sync.Map: what a package-level counter or cache
// is usually made of.
func mutatingMethod(pass *analysis.Pass, sel *ast.SelectorExpr) bool {
	fn, ok := pass.TypesInfo.Uses[sel.Sel].(*types.Func)
	if !ok || fn.Pkg() == nil {
		return false
	}
	sig, _ := fn.Type().(*types.Signature)
	if sig == nil || sig.Recv() == nil {
		return false
	}
	switch fn.Pkg().Path() {
	case "sync/atomic":
		switch fn.Name() {
		case "Store", "Add", "Swap", "CompareAndSwap", "And", "Or":
			return true
		}
	case "sync":
		if recvName(sig.Recv().Type()) == "Map" {
			switch fn.Name() {
			case "Store", "LoadOrStore", "LoadAndDelete", "Delete", "Swap", "CompareAndSwap", "CompareAndDelete", "Clear":
				return true
			}
		}
	}
	return false
}

// root is the variable e writes into: x for x, x.f, x[i], *x, (x).f[i];
// nil for another package's variable (pkg.V) or a write through a call.
func root(pass *analysis.Pass, e ast.Expr) *ast.Ident {
	for {
		switch x := e.(type) {
		case *ast.Ident:
			return x
		case *ast.ParenExpr:
			e = x.X
		case *ast.IndexExpr:
			e = x.X
		case *ast.StarExpr:
			e = x.X
		case *ast.SelectorExpr:
			if id, ok := x.X.(*ast.Ident); ok {
				if _, isPkg := pass.TypesInfo.Uses[id].(*types.PkgName); isPkg {
					return nil
				}
			}
			e = x.X
		default:
			return nil
		}
	}
}

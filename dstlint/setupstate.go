package dstlint

import (
	"go/ast"
	"go/token"
	"go/types"
	"strings"

	"golang.org/x/tools/go/analysis"
)

const (
	ruleSetupState = "setup-state"
	dsttestPath    = "github.com/prince776/go-dst-kit/dsttest"
)

// setupState reports, in f (a _test.go file), a setup function given to
// dsttest's Run, Sweep or Explore (or a Runner's Run) that writes a
// variable declared outside it ([flags-setup-state]): a sweep runs its
// seeds in worker processes, so the write stays in the worker and the
// test reads the value it started with.
func setupState(pass *analysis.Pass, f *ast.File, report reporter) {
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || !runsSeeds(pass, call) {
			return true
		}
		for _, a := range call.Args {
			if !isSetup(pass.TypesInfo.TypeOf(a)) {
				continue
			}
			var body ast.Node
			var outside func(v *types.Var) bool
			switch a := ast.Unparen(a).(type) {
			case *ast.FuncLit:
				body = a.Body
				outside = func(v *types.Var) bool { return v.Pos() < a.Pos() || v.Pos() >= a.End() }
			case *ast.Ident, *ast.SelectorExpr:
				fn, _ := pass.TypesInfo.Uses[selOrIdent(a)].(*types.Func)
				if fn == nil || fn.Pkg() != pass.Pkg {
					continue
				}
				body = funcBody(pass, fn)
				outside = func(v *types.Var) bool { return v.Parent() == pass.Pkg.Scope() }
			}
			if body == nil {
				continue
			}
			setupWrites(pass, body, func(id *ast.Ident, at token.Pos) {
				v, ok := pass.TypesInfo.Uses[id].(*types.Var)
				if !ok || v.IsField() || !outside(v) {
					return
				}
				report(at, "the setup writes %s, declared outside it: a sweep runs seeds in worker processes, where the write stays, "+
					"so what the test reads of it after the run is the value it started with; report per-run observations with "+
					"h.Note(key, value) and read them from the report (rep.Notes(key), dsttest.NotesOf, dsttest.SumNotes), or use h.Count, or check inside the run", v.Name())
			})
		}
		return true
	})
}

// runsSeeds reports whether call is dsttest's Run, Sweep or Explore, or
// the Run method of a dsttest Runner.
func runsSeeds(pass *analysis.Pass, call *ast.CallExpr) bool {
	fn := callee(pass, call)
	if fn == nil || fn.Pkg() == nil || fn.Pkg().Path() != dsttestPath {
		return false
	}
	sig, _ := fn.Type().(*types.Signature)
	if sig == nil {
		return false
	}
	if sig.Recv() != nil {
		return fn.Name() == "Run" && recvName(sig.Recv().Type()) == "Runner"
	}
	switch fn.Name() {
	case "Run", "Sweep", "Explore":
		return true
	}
	return false
}

// isSetup reports whether t is func(*dsttest.Harness).
func isSetup(t types.Type) bool {
	sig, ok := t.(*types.Signature)
	if !ok || t == nil || sig.Params().Len() != 1 || sig.Results().Len() != 0 {
		return false
	}
	return isNamed(sig.Params().At(0).Type(), dsttestPath, "Harness")
}

func selOrIdent(e ast.Expr) *ast.Ident {
	if s, ok := e.(*ast.SelectorExpr); ok {
		return s.Sel
	}
	return e.(*ast.Ident)
}

// funcBody is the body of fn, declared in the package.
func funcBody(pass *analysis.Pass, fn *types.Func) *ast.BlockStmt {
	for _, f := range pass.Files {
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && pass.TypesInfo.Defs[fd.Name] == fn {
				return fd.Body
			}
		}
	}
	return nil
}

// setupWrites calls written for each variable n writes: assigns,
// increments, appends to (by assigning), sets an element or field of,
// deletes from or clears; or changes through sync/atomic (a value's
// methods, or the functions given its address) or a sync.Map's writing
// methods.
func setupWrites(pass *analysis.Pass, n ast.Node, written func(id *ast.Ident, at token.Pos)) {
	note := func(e ast.Expr, at token.Pos) {
		if id := root(pass, e); id != nil {
			written(id, at)
		}
	}
	ast.Inspect(n, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			if n.Tok != token.DEFINE {
				for _, l := range n.Lhs {
					note(l, n.Pos())
				}
			}
		case *ast.IncDecStmt:
			note(n.X, n.Pos())
		case *ast.CallExpr:
			if id, ok := n.Fun.(*ast.Ident); ok && (id.Name == "delete" || id.Name == "clear") && len(n.Args) > 0 {
				if _, builtin := pass.TypesInfo.Uses[id].(*types.Builtin); builtin {
					note(n.Args[0], n.Pos())
				}
			}
			if sel, ok := n.Fun.(*ast.SelectorExpr); ok && mutatingMethod(pass, sel) {
				note(sel.X, n.Pos())
			}
			if fn := callee(pass, n); fn != nil && fn.Pkg() != nil && fn.Pkg().Path() == "sync/atomic" && len(n.Args) > 0 {
				if u, ok := ast.Unparen(n.Args[0]).(*ast.UnaryExpr); ok && u.Op == token.AND && !strings.HasPrefix(fn.Name(), "Load") {
					note(u.X, n.Pos())
				}
			}
		}
		return true
	})
}

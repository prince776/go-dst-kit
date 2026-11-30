package dstlint

import (
	"go/ast"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/analysis"
)

// nowCompare are time.Time's methods that compare two instants: on two
// readings of a simulated World's Now they see a clock step, where Go's
// monotonic readings wouldn't.
var nowCompare = map[string]bool{"Sub": true, "Before": true, "After": true, "Compare": true, "Equal": true}

// nowSub reports, in f, a comparison of times (Sub, Before, After,
// Compare, Equal) with an operand from a World's Now: w.Now() itself, a
// time it gives plus or minus a duration (w.Now().Add(d)), or a local
// variable every assignment of which is one ([flags-now-sub]).
func nowSub(pass *analysis.Pass, f *ast.File, report func(token.Pos, string, ...any)) {
	// The local variables only ever set from a World's Now.
	fromNow := map[types.Object]bool{}
	other := map[types.Object]bool{}
	assign := func(lhs ast.Expr, rhs ast.Expr) {
		id, ok := lhs.(*ast.Ident)
		if !ok {
			return
		}
		obj := pass.TypesInfo.ObjectOf(id)
		if obj == nil || obj.Parent() == pass.Pkg.Scope() {
			return // not a local
		}
		if rhs != nil && isWorldNow(pass, rhs, nil) {
			fromNow[obj] = true
		} else {
			other[obj] = true
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.AssignStmt:
			if len(x.Lhs) == len(x.Rhs) {
				for i := range x.Lhs {
					assign(x.Lhs[i], x.Rhs[i])
				}
			} else {
				for _, l := range x.Lhs {
					assign(l, nil)
				}
			}
		case *ast.ValueSpec:
			for i, id := range x.Names {
				var v ast.Expr
				if i < len(x.Values) {
					v = x.Values[i]
				}
				assign(id, v)
			}
		case *ast.UnaryExpr:
			if x.Op == token.AND { // its address is taken: set elsewhere too
				assign(x.X, nil)
			}
		}
		return true
	})
	vars := map[types.Object]bool{}
	for obj := range fromNow {
		if !other[obj] {
			vars[obj] = true
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 1 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || !nowCompare[sel.Sel.Name] || !isTimeMethod(pass, sel) {
			return true
		}
		if isWorldNow(pass, sel.X, vars) || isWorldNow(pass, call.Args[0], vars) {
			report(call.Pos(), "time.Time.%s on a World's Now sees a clock step (clock.step) where Go's monotonic reading doesn't; use w.Since or w.Until", sel.Sel.Name)
		}
		return true
	})
}

// isTimeMethod reports whether sel is a method of time.Time.
func isTimeMethod(pass *analysis.Pass, sel *ast.SelectorExpr) bool {
	fn, ok := pass.TypesInfo.Uses[sel.Sel].(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg().Path() != "time" {
		return false
	}
	sig, _ := fn.Type().(*types.Signature)
	if sig == nil || sig.Recv() == nil {
		return false
	}
	named, _ := sig.Recv().Type().(*types.Named)
	return named != nil && named.Obj().Name() == "Time"
}

// isWorldNow reports whether e is a World's Now: w.Now(), w.Now().Add(d)
// (or a chain of Adds), or one of vars.
func isWorldNow(pass *analysis.Pass, e ast.Expr, vars map[types.Object]bool) bool {
	switch x := ast.Unparen(e).(type) {
	case *ast.Ident:
		return vars[pass.TypesInfo.ObjectOf(x)]
	case *ast.CallExpr:
		sel, ok := x.Fun.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		fn, ok := pass.TypesInfo.Uses[sel.Sel].(*types.Func)
		if !ok || fn.Pkg() == nil {
			return false
		}
		switch {
		case fn.Pkg().Path() == dstPath && fn.Name() == "Now":
			sig, _ := fn.Type().(*types.Signature)
			return sig != nil && sig.Recv() != nil
		case fn.Pkg().Path() == "time" && fn.Name() == "Add" && len(x.Args) == 1:
			return isWorldNow(pass, sel.X, vars)
		}
	}
	return false
}

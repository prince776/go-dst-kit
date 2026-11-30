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

// wallFuncs are the time functions whose Time has no monotonic reading.
var wallFuncs = map[string]bool{
	"Unix": true, "UnixMilli": true, "UnixMicro": true, "Date": true, "Parse": true, "ParseInLocation": true,
}

// wallMethods are time.Time's methods that strip the monotonic reading.
var wallMethods = map[string]bool{
	"UTC": true, "Local": true, "In": true, "Round": true, "Truncate": true, "AddDate": true,
}

// nowSub reports, in f, a comparison of times (Sub, Before, After,
// Compare, Equal) with an operand from a World's Now (w.Now(), a time it
// gives plus or minus a duration, or a local variable only ever set from
// one) and another that may carry a monotonic reading: another Now, or a
// time of unknown origin (a field, a parameter). Against a time that
// provably has none (time.Unix, Date, Parse, t.UTC(), t.Round(0), ...)
// Go does wall arithmetic in production too, so it isn't reported
// ([flags-now-sub]).
func nowSub(pass *analysis.Pass, f *ast.File, report func(token.Pos, string, ...any)) {
	// Each local's assignments (a nil value: set some other way).
	sets := map[types.Object][]ast.Expr{}
	assign := func(lhs ast.Expr, rhs ast.Expr) {
		id, ok := ast.Unparen(lhs).(*ast.Ident)
		if !ok {
			return
		}
		obj := pass.TypesInfo.ObjectOf(id)
		if obj == nil || obj.Parent() == pass.Pkg.Scope() {
			return // not a local
		}
		sets[obj] = append(sets[obj], rhs)
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.AssignStmt:
			if len(x.Lhs) == len(x.Rhs) {
				for i := range x.Lhs {
					assign(x.Lhs[i], x.Rhs[i])
				}
			} else {
				for i, l := range x.Lhs {
					var v ast.Expr
					if _, isCall := ast.Unparen(x.Rhs[0]).(*ast.CallExpr); isCall && i == 0 {
						v = x.Rhs[0] // t, err := time.Parse(...): t is the call's first result
					}
					assign(l, v)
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
		case *ast.RangeStmt:
			assign(x.Key, nil)
			if x.Value != nil {
				assign(x.Value, nil)
			}
		case *ast.UnaryExpr:
			if x.Op == token.AND { // its address is taken: set elsewhere too
				assign(x.X, nil)
			}
		}
		return true
	})
	// The locals only ever set from what is (by pred, given the locals
	// found so far): grown to a fixed point, so a := w.Now(); b := a
	// counts.
	only := func(pred func(ast.Expr, map[types.Object]bool) bool) map[types.Object]bool {
		vars := map[types.Object]bool{}
		for changed := true; changed; {
			changed = false
			for obj, rhs := range sets {
				if vars[obj] {
					continue
				}
				all := true
				for _, r := range rhs {
					if r == nil || !pred(r, vars) {
						all = false
						break
					}
				}
				if all {
					vars[obj], changed = true, true
				}
			}
		}
		return vars
	}
	nowVars := only(func(e ast.Expr, vars map[types.Object]bool) bool { return isWorldNow(pass, e, vars) })
	wallVars := only(func(e ast.Expr, vars map[types.Object]bool) bool { return isWall(pass, e, vars) })
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 1 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || !nowCompare[sel.Sel.Name] || !isTimeMethod(pass, sel) {
			return true
		}
		a, b := sel.X, call.Args[0]
		if isWorldNow(pass, a, nowVars) && !isWall(pass, b, wallVars) ||
			isWorldNow(pass, b, nowVars) && !isWall(pass, a, wallVars) {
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

// timeCall returns the function of a call (a time.Time method or a
// package function) and its receiver expression (nil for a function).
func timeCall(pass *analysis.Pass, e ast.Expr) (*types.Func, ast.Expr) {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok {
		return nil, nil
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return nil, nil
	}
	fn, ok := pass.TypesInfo.Uses[sel.Sel].(*types.Func)
	if !ok || fn.Pkg() == nil {
		return nil, nil
	}
	if sig, _ := fn.Type().(*types.Signature); sig != nil && sig.Recv() != nil {
		return fn, sel.X
	}
	return fn, nil
}

// isWorldNow reports whether e is a World's Now: w.Now(), w.Now().Add(d)
// (or a chain of Adds), or one of vars.
func isWorldNow(pass *analysis.Pass, e ast.Expr, vars map[types.Object]bool) bool {
	if id, ok := ast.Unparen(e).(*ast.Ident); ok {
		return vars[pass.TypesInfo.ObjectOf(id)]
	}
	fn, recv := timeCall(pass, e)
	switch {
	case fn == nil:
		return false
	case fn.Pkg().Path() == dstPath && fn.Name() == "Now":
		return recv != nil
	case fn.Pkg().Path() == "time" && fn.Name() == "Add" && recv != nil:
		return isWorldNow(pass, recv, vars)
	}
	return false
}

// isWall reports whether e is a time that provably has no monotonic
// reading: from time.Unix, Date, Parse and the like, a method that strips
// it (UTC, Local, In, Round, Truncate, AddDate), the zero Time, such a
// time plus a duration, or one of vars.
func isWall(pass *analysis.Pass, e ast.Expr, vars map[types.Object]bool) bool {
	switch x := ast.Unparen(e).(type) {
	case *ast.Ident:
		return vars[pass.TypesInfo.ObjectOf(x)]
	case *ast.CompositeLit:
		return isTimeType(pass.TypesInfo.TypeOf(x))
	}
	fn, recv := timeCall(pass, e)
	if fn == nil || fn.Pkg().Path() != "time" {
		return false
	}
	if recv == nil {
		return wallFuncs[fn.Name()]
	}
	if !isTimeType(pass.TypesInfo.TypeOf(recv)) {
		return false
	}
	return wallMethods[fn.Name()] || fn.Name() == "Add" && isWall(pass, recv, vars)
}

// isTimeType reports whether t is time.Time.
func isTimeType(t types.Type) bool {
	named, _ := t.(*types.Named)
	return named != nil && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == "time" && named.Obj().Name() == "Time"
}

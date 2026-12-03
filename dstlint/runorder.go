package dstlint

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"

	"golang.org/x/tools/go/analysis"
)

const ruleRunOrder = "run-order"

// runOrder reports, in f (a _test.go file), a call to dsttest's Run,
// Sweep or Explore (or a Runner's Run) made only on some paths: inside a
// range over a map, or inside an if, switch or loop whose condition reads
// an earlier call's Report or Result ([flags-run-order]). A sweep's
// worker finds its Runner by the order of these calls in the test
// function, so the calls must be the same, in the same order, every time
// it runs. A subtest's function (testing's Run) is a test function of its
// own: what encloses it doesn't count.
func runOrder(pass *analysis.Pass, f *ast.File, report reporter) {
	var stack []ast.Node
	ast.Inspect(f, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		if ifs, ok := n.(*ast.IfStmt); ok && readsResult(pass, ifs.Cond) {
			if encl := enclosingBody(stack); encl != nil && runAfter(pass, encl, ifs.End()) {
				for _, br := range []ast.Stmt{ifs.Body, ifs.Else} {
					if stop := stops(pass, br); stop != nil {
						report(stop.Pos(), "the test stops on an earlier run's result before a later run: in a sweep's worker the earlier "+
							"reports are empty, so the test stops before it reaches the run the worker is for; make every call unconditionally "+
							"and in a fixed order first, then assert")
					}
				}
			}
		}
		if call, ok := n.(*ast.CallExpr); ok && !runsSeeds(pass, call) && argsReadResult(pass, call) {
			// A helper given an earlier run's result that can stop the
			// test (mustFail(t, rep), testify's require), before a later
			// run.
			if encl := enclosingBody(stack); encl != nil && runAfter(pass, encl, call.End()) {
				if why := helperStops(pass, call); why != "" {
					report(call.Pos(), "%s gets an earlier run's result and can stop the test before a later run: in a sweep's worker the earlier "+
						"reports are empty, so it stops before the run the worker is for; make every call unconditionally and in a fixed order first, then assert", why)
				}
			}
		}
		if call, ok := n.(*ast.CallExpr); ok && runsSeeds(pass, call) {
			if why := conditional(pass, stack, call); why != "" {
				report(call.Pos(), "a run %s: a sweep's worker finds its Runner by the order of the test function's Run, Sweep and Explore calls, "+
					"so they must be the same every time; make every call unconditionally and in a fixed order first, then assert", why)
			}
		}
		stack = append(stack, n)
		return true
	})
}

// conditional says why call, under the nodes of stack, is made only on
// some paths, or "".
func conditional(pass *analysis.Pass, stack []ast.Node, call ast.Node) string {
	for i := len(stack) - 1; i >= 0; i-- {
		child := call
		if i+1 < len(stack) {
			child = stack[i+1]
		}
		switch s := stack[i].(type) {
		case *ast.CallExpr:
			if fn := callee(pass, s); fn != nil && fn.Pkg() != nil && fn.Pkg().Path() == "testing" && fn.Name() == "Run" {
				return "" // a subtest: its own test function
			}
		case *ast.RangeStmt:
			if child != s.Body {
				continue
			}
			if t := pass.TypesInfo.TypeOf(s.X); t != nil {
				if _, isMap := t.Underlying().(*types.Map); isMap {
					return "inside a range over a map (its order changes from one process to the next)"
				}
			}
			if readsResult(pass, s.X) {
				return "inside a loop over an earlier run's result"
			}
		case *ast.ForStmt:
			if child == s.Body && readsResult(pass, s.Cond) {
				return "inside a loop whose condition reads an earlier run's result"
			}
		case *ast.IfStmt:
			if (child == s.Body || child == s.Else) && readsResult(pass, s.Cond) {
				return "inside an if whose condition reads an earlier run's result"
			}
		case *ast.SwitchStmt:
			if child != s.Body {
				continue
			}
			if readsResult(pass, s.Tag) {
				return "inside a switch on an earlier run's result"
			}
			for _, c := range s.Body.List {
				for _, e := range c.(*ast.CaseClause).List {
					if readsResult(pass, e) {
						return "inside a switch whose cases read an earlier run's result"
					}
				}
			}
		}
	}
	return ""
}

// readsResult reports whether e reads a dsttest Report or Result.
func readsResult(pass *analysis.Pass, e ast.Expr) bool {
	if e == nil {
		return false
	}
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		if x, ok := n.(ast.Expr); ok && !found {
			t := pass.TypesInfo.TypeOf(x)
			found = isNamed(t, dsttestPath, "Report") || isNamed(t, dsttestPath, "Result")
		}
		return !found
	})
	return found
}

// runAfter reports whether encl makes a run (Run, Sweep, Explore, a
// Runner's Run) after pos.
func runAfter(pass *analysis.Pass, encl *ast.BlockStmt, pos token.Pos) bool {
	found := false
	ast.Inspect(encl, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok && !found && c.Pos() >= pos && runsSeeds(pass, c) {
			found = true
		}
		return !found
	})
	return found
}

// stops returns the first statement in s (not in a function literal)
// that ends the test function: testing's Fatal*, FailNow or Skip*,
// runtime.Goexit, or a return.
func stops(pass *analysis.Pass, s ast.Stmt) ast.Node {
	if s == nil {
		return nil
	}
	var stop ast.Node
	ast.Inspect(s, func(n ast.Node) bool {
		if stop != nil {
			return false
		}
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt:
			stop = n
		case *ast.CallExpr:
			if fn := callee(pass, n); fn != nil && fn.Pkg() != nil {
				switch fn.Pkg().Path() {
				case "testing":
					switch fn.Name() {
					case "Fatal", "Fatalf", "FailNow", "Skip", "Skipf", "SkipNow":
						stop = n
					}
				case "runtime":
					if fn.Name() == "Goexit" {
						stop = n
					}
				}
			}
		}
		return stop == nil
	})
	return stop
}

// argsReadResult reports whether one of call's arguments reads a dsttest
// Report or Result.
func argsReadResult(pass *analysis.Pass, call *ast.CallExpr) bool {
	for _, a := range call.Args {
		if readsResult(pass, a) {
			return true
		}
	}
	return false
}

// helperStops says how call can stop the test ("mustFail (t.Fatalf at
// x_test.go:12)", "require.Len"), or "": a function of testify's require,
// or one declared in the package whose body stops the test ([stops]) not
// inside a function literal.
func helperStops(pass *analysis.Pass, call *ast.CallExpr) string {
	fn := callee(pass, call)
	if fn == nil || fn.Pkg() == nil {
		return ""
	}
	if fn.Pkg().Path() == "github.com/stretchr/testify/require" {
		return "require." + fn.Name()
	}
	if fn.Pkg() != pass.Pkg {
		return ""
	}
	for _, f := range pass.Files {
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil || pass.TypesInfo.Defs[fd.Name] != fn {
				continue
			}
			var stop ast.Node // a testing stop; the helper's own return isn't one
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if _, lit := n.(*ast.FuncLit); lit || stop != nil {
					return false
				}
				if c, ok := n.(*ast.CallExpr); ok {
					if s := stops(pass, &ast.ExprStmt{X: c}); s != nil {
						stop = s
					}
				}
				return stop == nil
			})
			if stop != nil {
				at := pass.Fset.Position(stop.Pos())
				return fmt.Sprintf("%s (it stops the test at %s:%d)", fn.Name(), filepath.Base(at.Filename), at.Line)
			}
		}
	}
	return ""
}

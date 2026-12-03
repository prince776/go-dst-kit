package dstlint

import (
	"go/ast"
	"go/types"

	"golang.org/x/tools/go/analysis"
)

const ruleRunOrder = "run-order"

// runOrder reports, in f (a _test.go file), a call to dsttest's Run,
// Sweep, Explore or Plants (or a Runner's Run) inside a range over a map
// ([flags-run-order]). A sweep's worker runs the test function again and
// must meet the same runs, in the same order, before the one it serves;
// a map's order changes from one process to the next. (Runs under a
// condition on an earlier run's report are fine: in a worker, the
// earlier calls return the reports they returned in the test's process.)
// A subtest's function (testing's Run) is a test function of its own:
// what encloses it doesn't count.
func runOrder(pass *analysis.Pass, f *ast.File, report reporter) {
	var stack []ast.Node
	ast.Inspect(f, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		if call, ok := n.(*ast.CallExpr); ok && runsSeeds(pass, call) && inMapRange(pass, stack, call) {
			report(call.Pos(), "a run inside a range over a map (its order changes from one process to the next): a sweep's worker must meet "+
				"the test's runs in the same order as the test's process; range over sorted keys")
		}
		stack = append(stack, n)
		return true
	})
}

// inMapRange reports whether call, under the nodes of stack, is in the
// body of a range over a map, up to the subtest it is in.
func inMapRange(pass *analysis.Pass, stack []ast.Node, call ast.Node) bool {
	for i := len(stack) - 1; i >= 0; i-- {
		child := call
		if i+1 < len(stack) {
			child = stack[i+1]
		}
		switch s := stack[i].(type) {
		case *ast.CallExpr:
			if fn := callee(pass, s); fn != nil && fn.Pkg() != nil && fn.Pkg().Path() == "testing" && fn.Name() == "Run" {
				return false // a subtest: its own test function
			}
		case *ast.RangeStmt:
			if child != s.Body {
				continue
			}
			if t := pass.TypesInfo.TypeOf(s.X); t != nil {
				if _, isMap := t.Underlying().(*types.Map); isMap {
					return true
				}
			}
		}
	}
	return false
}

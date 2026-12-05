package dstlint

import (
	"go/ast"
	"go/types"
	"strings"

	"golang.org/x/tools/go/analysis"
)

// ruleRealWorld reports the real World made in simulated code.
const ruleRealWorld = "real-world"

const realworldPath = kitPath + "/realworld"

// realWorldMakers are realworld's functions that return the real World.
var realWorldMakers = map[string]bool{"Default": true, "New": true}

const realWorldAdvice = "is the real World: in a simulation, code given it runs outside the simulation (real time, disk and network; " +
	"nondeterministic) and nothing reports it; fall back from a nil World with dst.Or(w) or dst.Current(), or leave the World nil " +
	"(the real World is made in main)"

// realWorldUses reports, in a non-test file of a simulated package, each
// use of a realworld function that returns the real World, outside the
// function main of package main ([flags-real-world]).
func realWorldUses(pass *analysis.Pass, f *ast.File, report reporter) {
	if strings.HasSuffix(pass.Fset.Position(f.Pos()).Filename, "_test.go") {
		return
	}
	isMain := pass.Pkg.Name() == "main"
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && isMain && fd.Recv == nil && fd.Name.Name == "main" {
			continue // the entry point: where the real World is meant
		}
		ast.Inspect(d, func(n ast.Node) bool {
			var id *ast.Ident
			switch n := n.(type) {
			case *ast.SelectorExpr:
				id = n.Sel
			case *ast.Ident:
				if !dotImported(pass, f, n) {
					return true
				}
				id = n
			default:
				return true
			}
			fn, ok := pass.TypesInfo.Uses[id].(*types.Func)
			if ok && fn.Pkg() != nil && fn.Pkg() != pass.Pkg && fn.Pkg().Path() == realworldPath && realWorldMakers[fn.Name()] {
				report(id.Pos(), "realworld.%s %s", fn.Name(), realWorldAdvice)
			}
			return true
		})
	}
}

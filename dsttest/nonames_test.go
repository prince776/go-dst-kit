package dsttest_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/fault/faults"
)

// Verifies: [no-special-access] (the runner's half)
// The runner names no built-in fault in its logic: in dsttest and the
// internal packages it drives faults through (simworld, injector, devenv),
// package faults is named only by faults.All() and faults.Groups() (the
// catalog: its faults and its group rules) and inside
// the default Mix (settings.go's DefaultFaults()), and no string literal names
// a built-in or its family, but for one site allowed by exception E1 (the
// fault points' points.latency, newRegistry, until stage 2). Fails on any
// other: a built-in the runner treats by name, which a test's own fault
// couldn't get. Read from the source, not the tests.
func TestRunnerNamesNoBuiltin(t *testing.T) {
	var names []string
	for _, f := range faults.All() {
		names = append(names, f.Name())
	}
	builtin := func(s string) bool {
		for _, n := range names {
			if n == s || strings.HasPrefix(n, strings.TrimSuffix(s, ".")+".") {
				return true
			}
		}
		return false
	}
	allowed := func(file, fn, decl, what string) bool {
		switch {
		case what == "faults.All" || what == "faults.Groups":
			return true
		case filepath.Base(file) == "settings.go" && fn == "DefaultFaults":
			return true
		case filepath.Base(file) == "harness.go" && fn == "newRegistry" && what == "faults.PointsLatency": // E1
			return true
		}
		return false
	}
	seen := 0
	for _, dir := range []string{".", "../internal/simworld", "../internal/injector", "../internal/devenv"} {
		fset := token.NewFileSet()
		pkgs, err := parser.ParseDir(fset, dir, func(fi fs.FileInfo) bool { return !strings.HasSuffix(fi.Name(), "_test.go") }, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, pkg := range pkgs {
			for file, f := range pkg.Files {
				alias := ""
				for _, imp := range f.Imports {
					if p, _ := strconv.Unquote(imp.Path.Value); p == "github.com/prince776/go-dst-kit/fault/faults" {
						alias = "faults"
						if imp.Name != nil {
							alias = imp.Name.Name
						}
					}
				}
				for _, d := range f.Decls {
					fn, decl := "", ""
					switch d := d.(type) {
					case *ast.FuncDecl:
						fn = d.Name.Name
					case *ast.GenDecl:
						for _, sp := range d.Specs {
							if vs, ok := sp.(*ast.ValueSpec); ok && len(vs.Names) > 0 {
								decl = vs.Names[0].Name
							}
						}
					}
					ast.Inspect(d, func(n ast.Node) bool {
						switch n := n.(type) {
						case *ast.SelectorExpr:
							if x, ok := n.X.(*ast.Ident); ok && alias != "" && x.Name == alias {
								seen++
								what := "faults." + n.Sel.Name
								if !allowed(file, fn, decl, what) {
									t.Errorf("%s: the runner names %s", fset.Position(n.Pos()), what)
								}
							}
						case *ast.BasicLit:
							if n.Kind != token.STRING {
								return true
							}
							if s, err := strconv.Unquote(n.Value); err == nil && strings.Contains(s, ".") && builtin(s) {
								seen++
								if !allowed(file, fn, decl, s) {
									t.Errorf("%s: the runner names the built-in %q", fset.Position(n.Pos()), s)
								}
							}
						}
						return true
					})
				}
			}
		}
	}
	if seen == 0 {
		t.Fatal("vacuous: no use of package faults found (the default Mix and the catalog use it)")
	}
}

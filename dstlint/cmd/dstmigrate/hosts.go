package main

// dstmigrate -hosts: renames stage 2's deprecated dsttest names to the
// current ones, by type, so only dsttest's own are touched:
//
//	h.Machine(...)       -> h.Host(...)    (a *dsttest.Harness method)
//	h.Machines()         -> h.Hosts()
//	dsttest.Machine      -> dsttest.Host   (the type, *dsttest.Machine too)
//	dsttest.MachineOption -> dsttest.HostOption
//
// The old names are aliases of the new ones, so the code type-checks
// before and after; a method or type of the same name elsewhere (a
// project's own Machine) is left alone.

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/types"
	"os"

	"golang.org/x/tools/go/packages"
)

// hostRenames are the deprecated names and their replacements.
var hostRenames = map[string]string{"Machine": "Host", "Machines": "Hosts", "MachineOption": "HostOption"}

// migrateHosts renames in the packages patterns name (their tests too),
// writing the files (or printing them, dryRun). It returns the files it
// changed.
func migrateHosts(patterns []string, dryRun bool) ([]string, error) {
	cfg := &packages.Config{Mode: packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo, Tests: true}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		return nil, err
	}
	done := map[string]bool{} // a file is in a package and its test variant
	var changed []string
	for _, p := range pkgs {
		for i, f := range p.Syntax {
			name := p.CompiledGoFiles[i]
			if done[name] {
				continue
			}
			if !renameHosts(f, p.TypesInfo) {
				continue
			}
			done[name] = true
			var buf bytes.Buffer
			if err := format.Node(&buf, p.Fset, f); err != nil {
				return changed, fmt.Errorf("%s: %v", name, err)
			}
			changed = append(changed, name)
			if dryRun {
				fmt.Printf("// %s\n%s", name, buf.Bytes())
			} else if err := os.WriteFile(name, buf.Bytes(), 0o644); err != nil {
				return changed, err
			}
		}
	}
	return changed, nil
}

// renameHosts renames dsttest's deprecated names in f, reporting whether
// it renamed any.
func renameHosts(f *ast.File, info *types.Info) bool {
	renamed := false
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		to, old := hostRenames[sel.Sel.Name]
		if !old {
			return true
		}
		if pn, ok := info.Uses[identOf(sel.X)].(*types.PkgName); ok {
			// dsttest.Machine, dsttest.MachineOption (not a method name)
			if pn.Imported().Path() == dsttestPath && sel.Sel.Name != "Machines" {
				sel.Sel.Name, renamed = to, true
			}
			return true
		}
		s, ok := info.Selections[sel]
		if !ok || s.Kind() != types.MethodVal || sel.Sel.Name == "MachineOption" {
			return true
		}
		fn := s.Obj().(*types.Func)
		recv := fn.Type().(*types.Signature).Recv()
		if fn.Pkg() != nil && fn.Pkg().Path() == dsttestPath && recv != nil && isHarness(recv.Type()) {
			sel.Sel.Name, renamed = to, true
		}
		return true
	})
	return renamed
}

func identOf(e ast.Expr) *ast.Ident {
	id, _ := e.(*ast.Ident)
	return id
}

func isHarness(t types.Type) bool {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	n, ok := t.(*types.Named)
	return ok && n.Obj().Name() == "Harness"
}

package main

import (
	"go/ast"
	"go/token"
	"go/types"
	"strconv"
)

// The names generated code uses: a variable of the user's must not hide
// package dst, and a type is named as the file imports its package.

// unshadow renames f's local variables and parameters called dst, which
// would hide package dst from the generated code, and returns where each
// was declared and its new name.
func (m *migrator) unshadow(f *ast.File) (at []token.Pos, name string) {
	used := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok {
			used[id.Name] = true
		}
		return true
	})
	name = "dest"
	for i := 2; used[name]; i++ {
		name = "dest" + strconv.Itoa(i)
	}
	vars := map[types.Object]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.Ident:
			v, ok := m.info.Defs[n].(*types.Var)
			if ok && n.Name == "dst" && !v.IsField() && v.Parent() != m.pkg.Scope() {
				vars[v] = true
				at = append(at, n.Pos())
			}
		case *ast.TypeSwitchStmt:
			// switch dst := x.(type): each clause has an object of its own.
			a, ok := n.Assign.(*ast.AssignStmt)
			if !ok {
				return true
			}
			if id, ok := a.Lhs[0].(*ast.Ident); ok && id.Name == "dst" {
				at = append(at, id.Pos())
				for _, c := range n.Body.List {
					if o := m.info.Implicits[c]; o != nil {
						vars[o] = true
					}
				}
				id.Name = name
			}
		}
		return true
	})
	if len(at) > 0 {
		ast.Inspect(f, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && id.Name == "dst" && vars[m.info.ObjectOf(id)] {
				id.Name = name
			}
			return true
		})
	}
	return at, name
}

// qualifier names types as code in the file being rewritten would: its
// own package's unqualified, others by the name the file imports them
// under. One the file doesn't import is imported (m.typeImports), under
// another name where the package's own is taken.
func (m *migrator) qualifier(p *types.Package) string {
	if p == m.pkg {
		return ""
	}
	taken := map[string]bool{}
	for _, im := range m.curFile.Imports {
		path, _ := strconv.Unquote(im.Path.Value)
		var name string
		if im.Name != nil {
			name = im.Name.Name
		} else if pn, ok := m.info.Implicits[im].(*types.PkgName); ok {
			name = pn.Name()
		}
		if path == p.Path() && name != "_" {
			if name == "." {
				return ""
			}
			return name
		}
		taken[name] = true
	}
	if name, ok := m.typeImports[p.Path()]; ok {
		return name
	}
	for _, name := range m.typeImports {
		taken[name] = true
	}
	name := p.Name()
	for i := 2; taken[name] || m.pkg.Scope().Lookup(name) != nil; i++ {
		name = p.Name() + strconv.Itoa(i)
	}
	if m.typeImports == nil {
		m.typeImports = map[string]string{}
	}
	m.typeImports[p.Path()] = name
	return name
}

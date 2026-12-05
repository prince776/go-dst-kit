package main

import (
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
)

// api is what go doc knows of one package: its exported top-level names,
// and for each type the exported methods declared on it, its struct
// fields and its interface's own methods. It is built from the package's
// source once, for every name a skill asks about, instead of one go doc
// process per name.
type api struct {
	top     map[string]bool            // functions, types, variables, constants
	methods map[string]bool            // any type's method names: go doc PKG Name finds them too
	members map[string]map[string]bool // type -> its methods, fields, interface methods
}

// has reports what `go doc ./PKG sym` would: sym is "Name" (a top-level
// name, or a method of any type) or "Type.Name" (a method, field or
// interface method of Type).
func (a *api) has(sym string) bool {
	if a == nil {
		return false
	}
	if typ, name, ok := strings.Cut(sym, "."); ok {
		return a.members[typ][name]
	}
	return a.top[sym] || a.methods[sym]
}

// loadAPI parses the package in dir as go doc does: its non-test files
// that the default build context selects.
func loadAPI(dir string) (*api, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	a := &api{top: map[string]bool{}, methods: map[string]bool{}, members: map[string]map[string]bool{}}
	member := func(typ, name string) {
		if !ast.IsExported(name) {
			return
		}
		if a.members[typ] == nil {
			a.members[typ] = map[string]bool{}
		}
		a.members[typ][name] = true
	}
	fset := token.NewFileSet()
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if ok, err := build.Default.MatchFile(dir, name); err != nil || !ok {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if !d.Name.IsExported() {
					continue
				}
				if d.Recv == nil {
					a.top[d.Name.Name] = true
					continue
				}
				a.methods[d.Name.Name] = true
				member(recvType(d.Recv.List[0].Type), d.Name.Name)
			case *ast.GenDecl:
				for _, s := range d.Specs {
					switch s := s.(type) {
					case *ast.ValueSpec:
						for _, n := range s.Names {
							if n.IsExported() {
								a.top[n.Name] = true
							}
						}
					case *ast.TypeSpec:
						if !s.Name.IsExported() {
							continue
						}
						a.top[s.Name.Name] = true
						switch t := s.Type.(type) {
						case *ast.StructType:
							for _, fl := range t.Fields.List {
								if len(fl.Names) == 0 {
									member(s.Name.Name, recvType(fl.Type)) // embedded: named by its type
								}
								for _, n := range fl.Names {
									member(s.Name.Name, n.Name)
								}
							}
						case *ast.InterfaceType:
							for _, m := range t.Methods.List {
								for _, n := range m.Names {
									member(s.Name.Name, n.Name)
								}
							}
						}
					}
				}
			}
		}
	}
	return a, nil
}

// recvType is the type name in a receiver or an embedded field: T, *T,
// T[K], pkg.T.
func recvType(e ast.Expr) string {
	for {
		switch t := e.(type) {
		case *ast.StarExpr:
			e = t.X
		case *ast.IndexExpr:
			e = t.X
		case *ast.IndexListExpr:
			e = t.X
		case *ast.SelectorExpr:
			return t.Sel.Name
		case *ast.Ident:
			return t.Name
		default:
			return ""
		}
	}
}

// publicPackages is every public package of the core module by its name
// (check is dsttest/check, faults fault/faults), as `go list ./...` gives
// them less internal and cmd: what a skill writes as check.X. The first
// of two packages with one name wins, in go list's order.
func publicPackages(root string) (map[string]string, error) {
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		base := d.Name()
		if rel != "." {
			// go list skips these, and other modules' directories.
			if strings.HasPrefix(base, ".") || strings.HasPrefix(base, "_") || base == "testdata" || base == "node_modules" {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
				return filepath.SkipDir
			}
		}
		if rel == "." || rel == "cmd" || strings.HasPrefix(rel, "internal") || strings.HasPrefix(rel, "cmd/") || strings.Contains(rel, "/internal/") {
			return nil
		}
		name := packageName(path)
		if name != "" && name != "main" {
			if _, ok := out[name]; !ok {
				out[name] = rel
			}
		}
		return nil
	})
	return out, err
}

// packageName is the package clause of dir's first non-test Go file the
// default build context selects, or "".
func packageName(dir string) string {
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		if ok, err := build.Default.MatchFile(dir, n); err != nil || !ok {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, n), nil, parser.PackageClauseOnly)
		if err == nil {
			return f.Name.Name
		}
	}
	return ""
}

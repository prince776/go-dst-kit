package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"regexp"
	"strings"

	"golang.org/x/tools/go/ast/astutil"
	"golang.org/x/tools/go/types/typeutil"
)

const atomicPath = "sync/atomic"

// atomicFunc matches sync/atomic's functions on integers: the operation
// and dst's typed atomic its operand becomes.
var atomicFunc = regexp.MustCompile(`^(Add|Load|Store|Swap|CompareAndSwap|And|Or)(Int32|Int64|Uint32|Uint64|Uintptr)$`)

// atomicPlan is what becomes of the package's sync/atomic uses
// ([atomic-retype]): the variables and fields every use of which is an
// atomic call become dst's typed atomics, the rest stay, with why.
type atomicPlan struct {
	retype map[*types.Var]string // the variable -> dst's type ("Int64")
	kept   map[*types.Var]string // a variable an atomic call uses that stays -> why
	// keepTyped are sync/atomic's types (Int64, Value, ...) the package
	// hands to another package: they stay, with why.
	keepTyped map[string]string
}

// planAtomics decides, over every file of the package (its tests too).
func planAtomics(files []*ast.File, info *types.Info, pkg *types.Package, fset *token.FileSet) atomicPlan {
	p := atomicPlan{retype: map[*types.Var]string{}, kept: map[*types.Var]string{}, keepTyped: map[string]string{}}
	atomicUses := map[*ast.Ident]bool{} // the operands of the atomic calls
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			fn, _ := typeutil.Callee(info, c).(*types.Func)
			if fn == nil || fn.Pkg() == nil {
				return true
			}
			if fn.Pkg().Path() == atomicPath {
				m := atomicFunc.FindStringSubmatch(fn.Name())
				if m == nil || len(c.Args) == 0 {
					return true
				}
				v, id := addrOfVar(info, c.Args[0])
				if v == nil {
					return true // reported at the call (atomicCall)
				}
				atomicUses[id] = true
				if _, seen := p.retype[v]; !seen {
					p.retype[v] = m[2]
				}
				return true
			}
			if fn.Pkg() != pkg {
				for _, a := range c.Args {
					if t := typedAtomic(info.TypeOf(a)); t != "" && p.keepTyped[t] == "" {
						pos := fset.Position(a.Pos())
						p.keepTyped[t] = fmt.Sprintf("%s.%s hands one to %s (%s:%d), which takes sync/atomic's", "atomic", t, fn.FullName(), filepathBase(pos.Filename), pos.Line)
					}
				}
			}
			return true
		})
	}
	// A variable retypes only if every use is an atomic call's operand;
	// the report names its first other use.
	first := map[*types.Var]token.Pos{}
	for id, obj := range info.Uses {
		v, ok := obj.(*types.Var)
		if !ok {
			continue
		}
		if _, cand := p.retype[v]; cand && !atomicUses[id] && (!first[v].IsValid() || id.Pos() < first[v]) {
			first[v] = id.Pos()
		}
	}
	for v, at := range first {
		pos := fset.Position(at)
		p.kept[v] = fmt.Sprintf("it is used other than by an atomic call (%s:%d)", filepathBase(pos.Filename), pos.Line)
	}
	for v := range p.retype {
		switch {
		case p.kept[v] != "":
		case v.Pkg() != pkg:
			p.kept[v] = "it is another package's"
		case v.Exported():
			p.kept[v] = "it is exported: code elsewhere may use it as an integer"
		case initialized(files, info, v):
			p.kept[v] = "its declaration gives it a value (a dst atomic starts at zero)"
		case sharesDecl(files, info, v, p.retype, p.kept):
			p.kept[v] = "it shares its declaration with a variable that stays"
		}
	}
	for v := range p.kept {
		delete(p.retype, v)
	}
	return p
}

// addrOfVar is the variable or field e takes the address of (&x,
// &s.f), with the identifier naming it.
func addrOfVar(info *types.Info, e ast.Expr) (*types.Var, *ast.Ident) {
	u, ok := ast.Unparen(e).(*ast.UnaryExpr)
	if !ok || u.Op != token.AND {
		return nil, nil
	}
	var id *ast.Ident
	switch x := ast.Unparen(u.X).(type) {
	case *ast.Ident:
		id = x
	case *ast.SelectorExpr:
		id = x.Sel
	default:
		return nil, nil
	}
	v, _ := info.Uses[id].(*types.Var)
	return v, id
}

// typedAtomic is the name of sync/atomic's type t is (or points to).
func typedAtomic(t types.Type) string {
	if t == nil {
		return ""
	}
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	n, ok := t.(*types.Named)
	if !ok || n.Obj().Pkg() == nil || n.Obj().Pkg().Path() != atomicPath {
		return ""
	}
	return n.Obj().Name()
}

// initialized reports whether v's declaration gives it a value.
func initialized(files []*ast.File, info *types.Info, v *types.Var) bool {
	found := false
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			if vs, ok := n.(*ast.ValueSpec); ok && len(vs.Values) > 0 {
				for _, name := range vs.Names {
					if info.Defs[name] == v {
						found = true
					}
				}
			}
			return !found
		})
	}
	return found
}

// sharesDecl reports whether v is declared with another name (a, b
// int64) that doesn't retype.
func sharesDecl(files []*ast.File, info *types.Info, v *types.Var, retype, kept map[*types.Var]string) bool {
	shares := false
	check := func(names []*ast.Ident) {
		mine := false
		for _, n := range names {
			mine = mine || info.Defs[n] == v
		}
		if !mine {
			return
		}
		for _, n := range names {
			o, _ := info.Defs[n].(*types.Var)
			if _, ok := retype[o]; o != v && (!ok || kept[o] != "") {
				shares = true
			}
		}
	}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.Field:
				check(n.Names)
			case *ast.ValueSpec:
				check(n.Names)
			}
			return true
		})
	}
	return shares
}

// atomicDecls retypes the declarations of the variables that become
// dst's typed atomics (int64 to dst.Int64), and reports those that stay.
func (m *migrator) atomicDecls(f *ast.File) {
	retype := func(names []*ast.Ident, typ *ast.Expr) {
		for _, n := range names {
			v, _ := m.info.Defs[n].(*types.Var)
			if t := m.atomics.retype[v]; t != "" {
				*typ = sel(ast.NewIdent("dst"), t)
				setPos(*typ, n.Pos())
				m.changes++
				return
			}
			if why := m.atomics.kept[v]; why != "" {
				m.warn(n, fmt.Sprintf("%s stays a plain integer under sync/atomic calls (not dst's typed atomic, which the simulation explores): %s", n.Name, why))
			}
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.Field:
			retype(n.Names, &n.Type)
		case *ast.ValueSpec:
			if n.Type != nil {
				retype(n.Names, &n.Type)
			}
		}
		return true
	})
}

// atomicCall rewrites a sync/atomic call on a variable that retypes:
// atomic.AddInt64(&s.n, 1) to s.n.Add(1). One that can't is reported.
func (m *migrator) atomicCall(c *astutil.Cursor, n *ast.CallExpr, s *ast.SelectorExpr) bool {
	fn, _ := m.info.Uses[s.Sel].(*types.Func)
	if fn == nil || fn.Pkg() == nil || fn.Pkg().Path() != atomicPath || fn.Type().(*types.Signature).Recv() != nil {
		return false // a typed atomic's method: its type becomes dst's
	}
	op := atomicFunc.FindStringSubmatch(fn.Name())
	if op == nil {
		m.warn(n, "atomic."+fn.Name()+" is kept: the migration rewrites sync/atomic's integer functions only (use dst.Pointer[T] or dst.Value by hand)")
		return true
	}
	if len(n.Args) == 0 {
		return true
	}
	v, _ := addrOfVar(m.info, n.Args[0])
	if v == nil || m.atomics.retype[v] == "" {
		if v == nil {
			m.warn(n, "atomic."+fn.Name()+" is kept: its operand isn't &variable or &x.field, so it can't become a dst atomic")
		}
		return true
	}
	operand := ast.Unparen(n.Args[0]).(*ast.UnaryExpr).X
	m.replace(c, call(sel(operand, op[1]), n.Args[1:]...))
	m.changes++
	return true
}

// atomicType rewrites sync/atomic's type T (atomic.Int64, Pointer[T])
// to dst's of the same name, unless the package hands one to another
// package (reported).
func (m *migrator) atomicType(id *ast.Ident, s *ast.SelectorExpr) {
	if _, isType := m.info.Uses[s.Sel].(*types.TypeName); !isType {
		return
	}
	if why := m.atomics.keepTyped[s.Sel.Name]; why != "" {
		m.warn(s, "atomic."+s.Sel.Name+" is kept: "+why)
		return
	}
	id.Name = "dst"
	m.changes++
}

func filepathBase(p string) string { return p[strings.LastIndexAny(p, `/\`)+1:] }

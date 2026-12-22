package main

import (
	"go/ast"
	"go/types"
)

// A context's Done() is a raw channel. Where one meets a channel the
// migration retypes (a result, a field, a parameter), it becomes
// dst.Done(ctx), the same channel as a dst.Chan.

// ours reports whether pkg is one this run migrates.
func (m *migrator) ours(pkg *types.Package) bool {
	return pkg != nil && (pkg == m.pkg || m.threading.pkgs[pkg.Path()])
}

// dstDone is e as a dst.Chan if e is ctx.Done() of a context.Context,
// else nil.
func (m *migrator) dstDone(e ast.Expr) ast.Expr {
	if m.ctxDone(ast.Unparen(e)) == "" {
		return nil
	}
	x := ast.Unparen(e).(*ast.CallExpr).Fun.(*ast.SelectorExpr).X
	for _, name := range []string{"Deadline", "Value"} { // all of context.Context
		if o, _, _ := types.LookupFieldOrMethod(m.info.TypeOf(x), true, nil, name); o == nil {
			return nil
		}
	}
	r := call(sel(ast.NewIdent("dst"), "Done"), x)
	setPos(r, e.Pos())
	m.changes++
	return r
}

// intoChan makes *v, going where a value of type t is wanted, a dst.Chan
// if it is a context's Done and t is a channel type that is retyped.
func (m *migrator) intoChan(v *ast.Expr, t types.Type) {
	if t == nil || !m.retypes(t) {
		return
	}
	if r := m.dstDone(*v); r != nil {
		*v = r
	}
}

// retypedPlace reports whether what is assigned to e is retyped: not a
// variable or field that stays raw, nor another package's.
func (m *migrator) retypedPlace(e ast.Expr) bool {
	var id *ast.Ident
	switch x := ast.Unparen(e).(type) {
	case *ast.Ident:
		id = x
	case *ast.SelectorExpr:
		id = x.Sel
	case *ast.IndexExpr:
		return m.retypedPlace(x.X)
	case *ast.StarExpr:
		return true
	default:
		return false
	}
	v, ok := m.info.ObjectOf(id).(*types.Var)
	return ok && m.ours(v.Pkg()) && !m.raw[v.Origin()]
}

// doneArgs converts the contexts' Done passed to a function of the run's
// packages, a function value or append.
func (m *migrator) doneArgs(n *ast.CallExpr) {
	if tv := m.info.Types[n.Fun]; tv.IsType() {
		return // a conversion
	}
	if id, ok := ast.Unparen(n.Fun).(*ast.Ident); ok && m.info.Uses[id] == types.Universe.Lookup("append") {
		if s, ok := m.info.TypeOf(n).Underlying().(*types.Slice); ok && !n.Ellipsis.IsValid() && m.retypedPlace(n.Args[0]) {
			for i := 1; i < len(n.Args); i++ {
				m.intoChan(&n.Args[i], s.Elem())
			}
		}
		return
	}
	sig, ok := m.info.TypeOf(n.Fun).(*types.Signature)
	if !ok {
		return
	}
	if fn, ok := typeutilCallee(m.info, n).(*types.Func); ok {
		if !m.ours(fn.Pkg()) {
			return // its parameters stay as they are
		}
		sig = fn.Origin().Type().(*types.Signature) // a type parameter is not a channel
	}
	params := sig.Params()
	for i := range n.Args {
		switch {
		case sig.Variadic() && i >= params.Len()-1:
			if s, ok := params.At(params.Len() - 1).Type().(*types.Slice); ok && !n.Ellipsis.IsValid() {
				m.intoChan(&n.Args[i], s.Elem())
			}
		case i < params.Len():
			m.intoChan(&n.Args[i], params.At(i).Type())
		}
	}
}

// doneElems converts the contexts' Done put in a literal: a field of a
// struct of the run's packages, an element of a slice, array or map.
func (m *migrator) doneElems(n *ast.CompositeLit) {
	t := m.info.TypeOf(n)
	if t == nil {
		return
	}
	if p, ok := t.Underlying().(*types.Pointer); ok {
		t = p.Elem() // &T elided in []*T{{...}}
	}
	for i := range n.Elts {
		v, kv := &n.Elts[i], (*ast.KeyValueExpr)(nil)
		if x, ok := n.Elts[i].(*ast.KeyValueExpr); ok {
			v, kv = &x.Value, x
		}
		switch u := t.Underlying().(type) {
		case *types.Struct:
			for j := range u.NumFields() {
				f := u.Field(j)
				named := kv == nil && i == j
				if kv != nil {
					id, ok := kv.Key.(*ast.Ident)
					named = ok && id.Name == f.Name()
				}
				if named && m.ours(f.Pkg()) && !m.raw[f.Origin()] {
					m.intoChan(v, f.Type())
				}
			}
		case *types.Slice:
			m.intoChan(v, u.Elem())
		case *types.Array:
			m.intoChan(v, u.Elem())
		case *types.Map:
			if kv != nil {
				m.intoChan(&kv.Key, u.Key())
			}
			m.intoChan(v, u.Elem())
		}
	}
}

package main

import (
	"go/ast"
	"go/printer"
	"go/token"
	"go/types"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"
)

// A select that sends on a channel the migration leaves raw can't become
// dst.Select, so the package's other channels in it stay raw too: found
// across the whole package before any file is rewritten.

// chanObj is the package's own variable or field e reads its channel
// from (through an index), or nil.
func (m *migrator) chanObj(e ast.Expr) types.Object {
	var id *ast.Ident
	switch x := ast.Unparen(e).(type) {
	case *ast.Ident:
		id = x
	case *ast.SelectorExpr:
		id = x.Sel
	case *ast.IndexExpr:
		return m.chanObj(x.X)
	default:
		return nil
	}
	v, ok := m.info.ObjectOf(id).(*types.Var)
	if !ok || v.Pkg() != m.pkg {
		return nil
	}
	return v.Origin()
}

// whyRawSend says why a send on ch can't be a dst.Select case, or "".
func (m *migrator) whyRawSend(ch ast.Expr) string {
	t := m.info.TypeOf(ch)
	if n := m.outsideChan(t); n != nil {
		return whyOutside(n)
	}
	if named, ok := m.namedChan(t); ok && !m.aliasable(named) {
		return "whose type " + named.Obj().Name() + " stays a raw channel: " + m.whyNotAlias(named)
	}
	if m.foreign(ch) {
		return "a channel from another package"
	}
	if o := m.chanObj(ch); o != nil && m.pkgRaw[o] {
		return "which stays raw (it shares another such select)"
	}
	return ""
}

// rawSend is the first send case of s that keeps it a select statement:
// the channel, and why.
func (m *migrator) rawSend(s *ast.SelectStmt) (ast.Expr, string) {
	for _, cl := range s.Body.List {
		if send, ok := cl.(*ast.CommClause).Comm.(*ast.SendStmt); ok {
			if why := m.whyRawSend(send.Chan); why != "" {
				return send.Chan, why
			}
		}
	}
	return nil, ""
}

// commChan is the channel a select case waits on, or nil (default).
func commChan(comm ast.Stmt) ast.Expr {
	var e ast.Expr
	switch c := comm.(type) {
	case *ast.SendStmt:
		return c.Chan
	case *ast.ExprStmt:
		e = c.X
	case *ast.AssignStmt:
		e = c.Rhs[0]
	}
	if u, ok := ast.Unparen(e).(*ast.UnaryExpr); ok && u.Op == token.ARROW {
		return u.X
	}
	return nil
}

func (m *migrator) exprString(e ast.Expr) string {
	var b strings.Builder
	printer.Fprint(&b, m.fset, e)
	return b.String()
}

// sharedRaw finds the package's channels that stay raw because of the
// selects they are in, and those assigned to or from one.
func (m *migrator) sharedRaw(files []*ast.File) {
	m.pkgRaw = map[types.Object]bool{}
	mark := func(o types.Object) bool {
		if o == nil || m.pkgRaw[o] {
			return false
		}
		m.pkgRaw[o] = true
		return true
	}
	for changed := true; changed; {
		changed = false
		for _, f := range files {
			m.raw = nil
			m.raw, _ = m.rawChans(f)
			flow := func(l, r ast.Expr) {
				if t := m.info.TypeOf(l); t == nil {
					return
				} else if _, isChan := t.Underlying().(*types.Chan); !isChan {
					return
				}
				a, b := m.chanObj(l), m.chanObj(r)
				if a != nil && b != nil && (m.pkgRaw[a] || m.pkgRaw[b]) {
					x, y := mark(a), mark(b)
					changed = changed || x || y
				}
			}
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.AssignStmt:
					if len(n.Lhs) == len(n.Rhs) {
						for i := range n.Lhs {
							flow(n.Lhs[i], n.Rhs[i])
						}
					}
				case *ast.ValueSpec:
					if len(n.Names) == len(n.Values) {
						for i := range n.Names {
							flow(n.Names[i], n.Values[i])
						}
					}
				case *ast.KeyValueExpr:
					if id, ok := n.Key.(*ast.Ident); ok && m.info.Uses[id] != nil {
						flow(id, n.Value)
					}
				case *ast.SelectStmt:
					send, why := m.rawSend(n)
					if send == nil {
						return true
					}
					for _, cl := range n.Body.List {
						ch := commChan(cl.(*ast.CommClause).Comm)
						if ch == nil || m.foreign(ch) || m.outsideChan(m.info.TypeOf(ch)) != nil {
							continue
						}
						o := m.chanObj(ch)
						if !mark(o) {
							continue
						}
						changed = true
						if named, ok := m.namedChan(m.info.TypeOf(ch)); ok && !m.aliasable(named) {
							continue // raw by its type, reported as that
						}
						m.warn(ch, m.exprString(ch)+" stays a raw channel: it is in a select that sends on "+m.exprString(send)+", "+why+
							", so the select can't become dst.Select; waiting on it can't be simulated")
					}
				}
				return true
			})
		}
	}
	m.raw = nil
}

// keepRawSelectTimers marks, in f, the time.After and time.Tick calls of
// the selects that stay select statements: the World's channels couldn't
// be waited on there.
func (m *migrator) keepRawSelectTimers(f *ast.File) {
	ast.Inspect(f, func(n ast.Node) bool {
		s, ok := n.(*ast.SelectStmt)
		if !ok {
			return true
		}
		if send, _ := m.rawSend(s); send == nil {
			return true
		}
		for _, cl := range s.Body.List {
			if c, ok := ast.Unparen(commChan(cl.(*ast.CommClause).Comm)).(*ast.CallExpr); ok {
				if fn, ok := typeutilCallee(m.info, c).(*types.Func); ok && fn.Pkg() != nil && fn.Pkg().Path() == "time" {
					m.keep[c] = true
					m.warn(c, "time."+fn.Name()+" stays the real clock's: its select can't become dst.Select, which the World's timers need")
				}
			}
		}
		return true
	})
}

// rawKey names a variable, field or parameter across packages: by its
// place, as a package loaded with its tests has objects of its own.
func rawKey(fset *token.FileSet, o types.Object) string {
	p := fset.Position(o.Pos())
	return p.Filename + ":" + strconv.Itoa(p.Line) + ":" + o.Name()
}

// shareRaw records what stays raw in this package, for the packages of the
// run that import it.
func (m *migrator) shareRaw(files []*ast.File) {
	if m.threading.raw == nil {
		m.threading.raw = map[string]bool{}
	}
	for _, f := range files {
		raw, _ := m.rawChans(f)
		for o := range raw {
			m.threading.raw[rawKey(m.fset, o)] = true
		}
	}
}

// shareAllRaw fills threading.raw. What stays raw in one package can keep
// a channel raw in another, so it goes round until nothing is added; the
// last round reports.
func shareAllRaw(wt *worldThreading, pkgs []*packages.Package, migrators map[*packages.Package]*migrator) {
	round := func(quiet bool) {
		for _, pkg := range pkgs {
			if m := migrators[pkg]; m != nil {
				m.quiet = quiet
				m.sharedRaw(pkg.Syntax)
				m.shareRaw(pkg.Syntax)
				m.quiet = false
			}
		}
	}
	for n := -1; n != len(wt.raw); {
		n = len(wt.raw)
		round(true)
	}
	round(false)
}

// skipFiles records the files of pkg that aren't rewritten: cgo's, which
// the go command hands over translated, in files not named .go whose
// positions are the original's.
func (wt *worldThreading) skipFiles(pkg *packages.Package) {
	if wt.unwritten == nil {
		wt.unwritten = map[string]bool{}
	}
	for i, f := range pkg.Syntax {
		if strings.HasSuffix(pkg.CompiledGoFiles[i], ".go") {
			continue
		}
		for _, d := range f.Decls {
			wt.unwritten[pkg.Fset.Position(d.Pos()).Filename] = true
		}
	}
}

// rawElsewhere reports whether o, of another package of the run, stays a
// raw channel there. A function's result does only where its file isn't
// rewritten.
func (m *migrator) rawElsewhere(o types.Object) bool {
	return m.threading.raw[rawKey(m.fset, o)] || m.threading.unwritten[m.fset.Position(o.Pos()).Filename]
}

// retypedParam reports whether fn, of another package of the run, takes a
// dst.Chan as argument i once migrated.
func (m *migrator) retypedParam(fn *types.Func, i int) bool {
	sig := fn.Origin().Signature()
	ps := sig.Params()
	if !m.ours(fn.Pkg()) || ps.Len() == 0 {
		return false
	}
	p := ps.At(min(i, ps.Len()-1))
	t := p.Type()
	if s, ok := t.Underlying().(*types.Slice); ok && sig.Variadic() && i >= ps.Len()-1 {
		t = s.Elem()
	}
	return m.outsideChan(t) == nil && !m.rawElsewhere(p)
}

// usesMigrated reports whether pkgs fail to compile for using a dst.Chan
// as a channel: what they import was migrated without them.
func usesMigrated(pkgs []*packages.Package) bool {
	return slices.ContainsFunc(pkgs, func(p *packages.Package) bool {
		return slices.ContainsFunc(p.Errors, func(e packages.Error) bool { return strings.Contains(e.Msg, "dst.Chan[") })
	})
}

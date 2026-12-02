package main

import (
	"bytes"
	"go/ast"
	"go/printer"
	"go/token"
	"go/types"

	"reflect"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ast/astutil"
)

// Threading the World through code that has none (-world-param,
// -world-field), and into the literals of types that keep one.

// worldThreading is the per-run configuration of the three.
type worldThreading struct {
	// params are the functions (Func, Type.Method) that take the World as
	// a new first parameter, w; a value is set once one is met.
	params map[string]bool
	// fields maps a config type to its World field (-world-field
	// 'Config.World'): a function given that type takes its World from
	// the field, or the real World when it's nil. A value is set once the
	// type is met.
	fields map[string]string
	met    map[string]bool
}

func parseWorldThreading(params, fields string) worldThreading {
	wt := worldThreading{params: map[string]bool{}, fields: map[string]string{}, met: map[string]bool{}}
	for _, p := range strings.Split(params, ",") {
		if p = strings.TrimSpace(p); p != "" {
			wt.params[p] = false
		}
	}
	for _, f := range strings.Split(fields, ",") {
		if t, fld, ok := strings.Cut(strings.TrimSpace(f), "."); ok {
			wt.fields[t] = fld
		}
	}
	return wt
}

// funcKey names a function as -world-param does: Func, or Type.Method.
func funcKey(fn *types.Func) string {
	sig, _ := fn.Type().(*types.Signature)
	if sig != nil && sig.Recv() != nil {
		t := sig.Recv().Type()
		if p, ok := t.(*types.Pointer); ok {
			t = p.Elem()
		}
		if n, ok := t.(*types.Named); ok {
			return n.Obj().Name() + "." + fn.Name()
		}
	}
	return fn.Name()
}

// declaresW reports whether fd already declares a name w (a parameter,
// a variable, anything), which a World named w would collide with.
func (m *migrator) declaresW(fd *ast.FuncDecl) bool {
	found := false
	ast.Inspect(fd, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name == "w" && m.info.Defs[id] != nil {
			found = true
		}
		return !found
	})
	return found
}

// worldParam gives fd (a -world-param function) the World as its first
// parameter, w. It reports whether it did.
func (m *migrator) worldParam(fd *ast.FuncDecl) bool {
	if _, listed := m.threading.params[m.funcName]; !listed {
		return false
	}
	m.threading.params[m.funcName] = true
	if m.declaresW(fd) {
		m.warn(fd, m.funcName+" already declares w: -world-param can't add the World as w; add it by hand")
		return false
	}
	name := "w"
	if l := fd.Type.Params; len(l.List) > 0 && m.fset.Position(l.List[0].Pos()).Line > m.fset.Position(l.Opening).Line {
		// A parameter list on its own lines: spliceWorld puts w on its
		// own line too.
		name = paramMarker
	}
	field := &ast.Field{Names: []*ast.Ident{ast.NewIdent(name)}, Type: &ast.StarExpr{X: sel(ast.NewIdent("dst"), "World")}}
	fd.Type.Params.List = append([]*ast.Field{field}, fd.Type.Params.List...)
	m.changes++
	return true
}

// worldParamCall passes the World at hand to a call of a -world-param
// function.
func (m *migrator) worldParamCall(n *ast.CallExpr) {
	var id *ast.Ident
	switch f := ast.Unparen(n.Fun).(type) {
	case *ast.Ident:
		id = f
	case *ast.SelectorExpr:
		id = f.Sel
	case *ast.IndexExpr: // generic instantiation
		if i, ok := f.X.(*ast.Ident); ok {
			id = i
		}
	}
	if id == nil {
		return
	}
	fn, ok := m.info.Uses[id].(*types.Func)
	if !ok {
		return
	}
	if _, listed := m.threading.params[funcKey(fn)]; !listed {
		return
	}
	w := m.w()
	if m.worldArgs == nil {
		m.worldArgs = map[ast.Expr]bool{}
	}
	m.worldArgs[w] = true
	n.Args = append([]ast.Expr{w}, n.Args...)
	m.changes++
}

// configParam is the World expression a function gets from a parameter
// of a -world-field type ("conf.World"), or "".
func (m *migrator) configParam(fd *ast.FuncDecl) string {
	if fd.Body == nil || len(m.threading.fields) == 0 {
		return ""
	}
	for _, f := range fd.Type.Params.List {
		t := m.info.TypeOf(f.Type)
		if p, ok := t.(*types.Pointer); ok {
			t = p.Elem()
		}
		n, ok := t.(*types.Named)
		if !ok || n.Obj().Pkg() != m.pkg {
			continue
		}
		if fld, ok := m.threading.fields[n.Obj().Name()]; ok {
			for _, name := range f.Names {
				if name.Name != "_" {
					return name.Name + "." + fld
				}
			}
		}
	}
	return ""
}

// worldFallback starts fd's body with the World from the config field
// (expression from), through dst.Or: when it's nil, the World the code
// runs on (the real one in production; inside a simulation the
// machine's, and the run reports the site). A marker statement
// here, which spliceWorld writes out, so the body's comments stay where
// they were and a blank line follows.
func (m *migrator) worldFallback(fd *ast.FuncDecl, from string) {
	mark := &ast.ExprStmt{X: &ast.CallExpr{Fun: &ast.Ident{Name: fallbackMarker, NamePos: fd.Body.Lbrace + 1}, Args: []ast.Expr{ast.NewIdent(from)}, Lparen: fd.Body.Lbrace + 1, Rparen: fd.Body.Lbrace + 1}}
	fd.Body.List = append([]ast.Stmt{mark}, fd.Body.List...)
	m.need(dstPath)
	m.changes++
}

const (
	paramMarker    = "__dstWorldParam"
	fallbackMarker = "__dstWorldFallback"
	fillMarker     = "__dstWorldFill"
	fieldMarker    = "__dstWorldField"
	ownMarker      = "__dstWorldOwn"
	noElseMarker   = "__dstNoElse"
)

var (
	paramRE     = regexp.MustCompile(`(?m)^(\t+)` + paramMarker + ` \*dst\.World, `)
	paramOpenRE = regexp.MustCompile(`\(` + paramMarker + ` \*dst\.World,\n(\t+)`)
	fieldRE     = regexp.MustCompile(`(?m)^(\t+)` + fieldMarker + `(\w+)\s+\*dst\.World\n`)
	ownRE       = regexp.MustCompile(`(?m)^(\t+)` + ownMarker + `(\w+)\s+\*dst\.World\n`)
	noElseRE    = regexp.MustCompile(`\} else \{\n\t*` + noElseMarker + `\(\)\n\t*\}`)
	fallbackRE  = regexp.MustCompile(`(?m)^(\t+)` + fallbackMarker + `\((.*)\)\n`)
	fillRE      = regexp.MustCompile(`\{` + fillMarker + `(\d+),\s*`)
)

// spliceWorld writes out the markers worldParam, worldFallback and
// fillWorld left in the printed file src.
func (m *migrator) spliceWorld(src []byte) []byte {
	src = paramRE.ReplaceAll(src, []byte("${1}w *dst.World,\n${1}"))
	src = paramOpenRE.ReplaceAll(src, []byte("(\n${1}w *dst.World,\n${1}"))
	src = bytes.ReplaceAll(src, []byte(paramMarker), []byte("w"))
	src = noElseRE.ReplaceAll(src, []byte("}"))
	src = ownRE.ReplaceAll(src, []byte("\n${1}// ${2} is the World this runs in (go-dst-kit): its goroutines,\n${1}// timers, clock, channels and randomness. Its constructors set it.\n${1}${2} *dst.World\n"))
	src = fieldRE.ReplaceAll(src, []byte("\n${1}// ${2} is the World this runs in (go-dst-kit): its goroutines,\n${1}// timers, clock, channels and randomness. Nil is the World the code\n${1}// runs on (dst.Or): the real World in production.\n${1}${2} *dst.World\n"))
	src = fallbackRE.ReplaceAll(src, []byte("${1}w := dst.Or(${2})\n\n"))
	for {
		loc := fillRE.FindSubmatchIndex(src)
		if loc == nil {
			return src
		}
		i, _ := strconv.Atoi(string(src[loc[2]:loc[3]]))
		// The literal's elements are on lines of their own: so is this one,
		// indented as the next (gofmt aligns the keys after).
		lineStart := bytes.LastIndexByte(src[:loc[0]], '\n') + 1
		indent := leadingTabs(src[lineStart:]) + "\t"
		repl := "{\n" + indent + m.fills[i] + ",\n" + indent
		src = append(src[:loc[0]:loc[0]], append([]byte(repl), src[loc[1]:]...)...)
	}
}

func leadingTabs(b []byte) string {
	n := 0
	for n < len(b) && b[n] == '\t' {
		n++
	}
	return string(b[:n])
}

// missingWorldFields maps each -world type of pkg whose template names a
// field the type lacks (not even promoted) to that field.
func missingWorldFields(pkg *types.Package, worlds map[string]string) map[string]string {
	out := map[string]string{}
	for name, tmpl := range worlds {
		fld := worldFieldOf(tmpl)
		tn, ok := pkg.Scope().Lookup(name).(*types.TypeName)
		if fld == "" || !ok {
			continue
		}
		if _, ok := tn.Type().Underlying().(*types.Struct); !ok {
			continue
		}
		if obj, _, _ := types.LookupFieldOrMethod(tn.Type(), true, pkg, fld); obj == nil {
			out[name] = fld
		}
	}
	return out
}

// addWorldFields gives each -world-field type declared in f the World
// field, when it hasn't one, and each type in m.missing its own.
func (m *migrator) addWorldFields(f *ast.File) {
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.TYPE {
			continue
		}
		for _, s := range g.Specs {
			ts := s.(*ast.TypeSpec)
			marker := fieldMarker
			fld, ok := m.threading.fields[ts.Name.Name]
			if !ok {
				fld, ok = m.missing[ts.Name.Name]
				marker = ownMarker
			}
			if !ok || m.info.Defs[ts.Name] == nil || m.info.Defs[ts.Name].Pkg() != m.pkg {
				continue
			}
			if marker == fieldMarker {
				m.threading.met[ts.Name.Name] = true
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok {
				continue
			}
			has := false
			for _, x := range st.Fields.List {
				for _, n := range x.Names {
					has = has || n.Name == fld
				}
			}
			if has {
				continue
			}
			// A marker spliceWorld writes out with its doc comment, after a
			// blank line. Every node of it is at the closing brace: one
			// without a position lets the printer put the comments that
			// follow the struct (the next type's doc) inside the field.
			at := st.Fields.Closing - 1
			typ := &ast.StarExpr{Star: at, X: &ast.SelectorExpr{X: &ast.Ident{Name: "dst", NamePos: at}, Sel: &ast.Ident{Name: "World", NamePos: at}}}
			st.Fields.List = append(st.Fields.List, &ast.Field{Names: []*ast.Ident{{Name: marker + fld, NamePos: at}}, Type: typ})
			m.changes++
		}
	}
}

// worldFieldOf is the field a -world template reads the World from
// ("$.w" and "dstworld.Or($.world)" both name one), or "".
func worldFieldOf(tmpl string) string {
	if inner, ok := strings.CutSuffix(tmpl, ")"); ok {
		if i := strings.Index(inner, "("); i > 0 {
			tmpl = inner[i+1:]
		}
	}
	f, ok := strings.CutPrefix(tmpl, "$.")
	if !ok || strings.ContainsAny(f, ".()[] ") {
		return ""
	}
	return f
}

// fillWorld sets the World field in a literal of a type that keeps its
// World there (-world 'T=$.w'), when the literal leaves it unset and a
// World is at hand: through one embedded struct (Raft{raftState:
// raftState{w: w}}) when the field is promoted.
func (m *migrator) fillWorld(n *ast.CompositeLit) {
	t := m.info.TypeOf(n)
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	named, ok := t.(*types.Named)
	if !ok || named.Obj().Pkg() != m.pkg {
		return
	}
	if fld, ok := m.missing[named.Obj().Name()]; ok {
		m.fillAdded(n, named.Obj().Name(), fld)
		return
	}
	if m.world == "__w" {
		return
	}
	fld := worldFieldOf(m.worlds[named.Obj().Name()])
	st, ok := named.Underlying().(*types.Struct)
	if fld == "" || !ok || setsOwnWorld(named) {
		return
	}
	for _, e := range n.Elts {
		if _, keyed := e.(*ast.KeyValueExpr); !keyed {
			return // positional: every field is set
		}
	}
	keys := map[string]bool{}
	for _, e := range n.Elts {
		if id, ok := e.(*ast.KeyValueExpr).Key.(*ast.Ident); ok {
			keys[id.Name] = true
		}
	}
	var elt ast.Expr
	for i := range st.NumFields() {
		f := st.Field(i)
		if f.Name() == fld && isWorld(f.Type()) {
			if keys[fld] {
				return
			}
			elt = &ast.KeyValueExpr{Key: ast.NewIdent(fld), Value: m.w()}
			break
		}
	}
	if elt == nil {
		for i := range st.NumFields() {
			f := st.Field(i)
			en, ok := f.Type().(*types.Named)
			if !f.Embedded() || !ok || en.Obj().Pkg() != m.pkg {
				continue
			}
			if es, ok := en.Underlying().(*types.Struct); ok {
				for j := range es.NumFields() {
					if es.Field(j).Name() == fld && isWorld(es.Field(j).Type()) {
						if keys[f.Name()] {
							return // set in the embedded literal, or deliberately not
						}
						inner := &ast.CompositeLit{Type: ast.NewIdent(en.Obj().Name()), Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent(fld), Value: m.w()}}}
						elt = &ast.KeyValueExpr{Key: ast.NewIdent(f.Name()), Value: inner}
					}
				}
			}
			if elt != nil {
				break
			}
		}
	}
	if elt == nil {
		return
	}
	if len(n.Elts) > 0 && m.fset.Position(n.Elts[0].Pos()).Line > m.fset.Position(n.Lbrace).Line {
		// Elements on lines of their own: a marker spliceWorld writes out
		// on a line of its own.
		var b strings.Builder
		printer.Fprint(&b, token.NewFileSet(), elt)
		m.fills = append(m.fills, b.String())
		elt = &ast.Ident{Name: fillMarker + strconv.Itoa(len(m.fills)-1), NamePos: n.Lbrace + 1}
	}
	n.Elts = append([]ast.Expr{elt}, n.Elts...)
	m.changes++
}

// fillAdded gives a literal of a type that gets its World field from this
// migration (m.missing) the World at hand, or reports why it can't.
func (m *migrator) fillAdded(n *ast.CompositeLit, typ, fld string) {
	if len(n.Elts) > 0 {
		if _, keyed := n.Elts[0].(*ast.KeyValueExpr); !keyed {
			m.warn(n, "a positional "+typ+" literal: the migration adds its field "+fld+"; add the World by hand")
			return
		}
	}
	if m.world == "__w" {
		m.warn(n, "a "+typ+" literal with no World at hand: the migration adds its field "+fld+"; set it by hand")
		return
	}
	elt := ast.Expr(&ast.KeyValueExpr{Key: ast.NewIdent(fld), Value: m.w()})
	if len(n.Elts) > 0 && m.fset.Position(n.Elts[0].Pos()).Line > m.fset.Position(n.Lbrace).Line {
		var b strings.Builder
		printer.Fprint(&b, token.NewFileSet(), elt)
		m.fills = append(m.fills, b.String())
		elt = &ast.Ident{Name: fillMarker + strconv.Itoa(len(m.fills)-1), NamePos: n.Lbrace + 1}
	}
	n.Elts = append([]ast.Expr{elt}, n.Elts...)
	m.changes++
}

// setsOwnWorld reports whether t has a method taking a World (an
// init(w)): its literals leave the field to it.
func setsOwnWorld(t *types.Named) bool {
	ms := types.NewMethodSet(types.NewPointer(t))
	for i := range ms.Len() {
		sig, ok := ms.At(i).Type().(*types.Signature)
		if !ok {
			continue
		}
		for j := range sig.Params().Len() {
			if isWorld(sig.Params().At(j).Type()) {
				return true
			}
		}
	}
	return false
}

// ownWorld is the name of a function's own *dst.World parameter (the
// first, if it has several), or "".
func ownWorld(info *types.Info, ft *ast.FuncType) string {
	if ft.Params == nil {
		return ""
	}
	for _, f := range ft.Params.List {
		if !isWorld(info.TypeOf(f.Type)) {
			continue
		}
		for _, name := range f.Names {
			if name.Name != "_" {
				return name.Name
			}
		}
	}
	return ""
}

func isWorld(t types.Type) bool {
	p, ok := t.(*types.Pointer)
	if !ok {
		return false
	}
	n, ok := p.Elem().(*types.Named)
	return ok && n.Obj().Name() == "World" && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == dstPath
}

// paramWorld is the World a function without a -world receiver gets from
// a parameter of a -world type (newStream(session *Session) with
// 'Session=$.world': session.world), or "".
func (m *migrator) paramWorld(fd *ast.FuncDecl) string {
	for _, f := range fd.Type.Params.List {
		t := m.info.TypeOf(f.Type)
		if p, ok := t.(*types.Pointer); ok {
			t = p.Elem()
		}
		n, ok := t.(*types.Named)
		if !ok || n.Obj().Pkg() != m.pkg {
			continue
		}
		if tmpl, ok := m.worlds[n.Obj().Name()]; ok {
			for _, name := range f.Names {
				if name.Name != "_" {
					return strings.ReplaceAll(tmpl, "$", name.Name)
				}
			}
		}
	}
	return ""
}

// trySelect rewrites a select of one send or receive and a default (a
// send or receive that doesn't wait) as TrySend or TryRecv, which need no
// World: `select { case ch <- v: A; default: B }` is `if ch.TrySend(v)
// { A } else { B }`. It reports whether it did; a select it can't
// rewrite exactly (a break in it, a labeled select, an assignment
// receive) is left to the planner.
func (m *migrator) trySelect(c *astutil.Cursor, s *ast.SelectStmt) bool {
	if len(s.Body.List) != 2 {
		return false
	}
	if _, labeled := c.Parent().(*ast.LabeledStmt); labeled {
		return false
	}
	var comm, def *ast.CommClause
	for _, st := range s.Body.List {
		cl := st.(*ast.CommClause)
		if cl.Comm == nil {
			def = cl
		} else {
			comm = cl
		}
	}
	if comm == nil || def == nil || breaks(comm.Body) || breaks(def.Body) {
		return false
	}
	at := s.Select
	var cond ast.Expr
	var init ast.Stmt
	// The if's init declares the case's variables and a flag: names the
	// bodies use from outside must not be shadowed by them
	// ([try-select-keeps-names]).
	got := freshName("got", comm.Body, def.Body, comm.Comm)
	switch x := comm.Comm.(type) {
	case *ast.SendStmt:
		if !m.isChan(x.Chan) {
			return false
		}
		moveTo(x, at)
		cond = placedCall(x.Chan, "TrySend", at, x.Value)
	case *ast.ExprStmt:
		u, ok := x.X.(*ast.UnaryExpr)
		if !ok || !m.isChan(u.X) || m.ctxDone(u.X) != "" {
			return false
		}
		moveTo(x, at)
		cond = placedCall(u.X, "TryRecv", at)
		if len(comm.Body) > 0 || len(def.Body) > 0 {
			init = &ast.AssignStmt{Lhs: []ast.Expr{placedIdent("_", at), placedIdent("_", at), placedIdent(got, at)}, Tok: token.DEFINE, TokPos: at, Rhs: []ast.Expr{cond}}
			cond = placedIdent(got, at)
		}
	case *ast.AssignStmt:
		u, ok := x.Rhs[0].(*ast.UnaryExpr)
		if x.Tok != token.DEFINE || !ok || !m.isChan(u.X) || m.ctxDone(u.X) != "" {
			return false
		}
		// The else would see the case's variables where the default saw
		// the outer ones of the same names.
		for _, l := range x.Lhs {
			if id, ok := l.(*ast.Ident); ok && id.Name != "_" && usesName(def.Body, id.Name) {
				return false
			}
		}
		moveTo(x, at)
		lhs := append([]ast.Expr{}, x.Lhs...)
		if len(lhs) == 1 {
			lhs = append(lhs, placedIdent("_", at))
		}
		init = &ast.AssignStmt{Lhs: append(lhs, placedIdent(got, at)), Tok: token.DEFINE, TokPos: at, Rhs: []ast.Expr{placedCall(u.X, "TryRecv", at)}}
		cond = placedIdent(got, at)
	default:
		return false
	}
	if init == nil && len(comm.Body) == 0 && len(def.Body) == 0 {
		// One statement where the select was: it ends on the select's
		// last line, so no blank line opens after it.
		cond.(*ast.CallExpr).Rparen = s.Body.Rbrace
		m.replace(c, &ast.ExprStmt{X: cond})
		m.changes++
		return true
	}
	// The if starts on the select's line, and its blocks end where the
	// clauses did, so the lines between statements stay as they were.
	ifs := &ast.IfStmt{If: at, Init: init, Cond: cond, Body: &ast.BlockStmt{Lbrace: comm.Colon, List: comm.Body, Rbrace: def.Case}}
	elseBody := def.Body
	if len(elseBody) == 0 {
		// An else holding a marker spliceWorld deletes: the if's closing
		// brace then sits on the select's last line.
		elseBody = []ast.Stmt{&ast.ExprStmt{X: &ast.CallExpr{Fun: placedIdent(noElseMarker, def.Colon), Lparen: def.Colon, Rparen: def.Colon}}}
	}
	ifs.Else = &ast.BlockStmt{Lbrace: def.Colon, List: elseBody, Rbrace: s.Body.Rbrace}
	m.replace(c, ifs)
	m.changes++
	return true
}

// freshName is base, or base with a number, whichever no identifier in
// nodes is named: a name the if's init can declare without hiding one the
// select's bodies (or its case) refer to.
func freshName(base string, body, def []ast.Stmt, comm ast.Node) string {
	for i := 0; ; i++ {
		name := base
		if i > 0 {
			name = base + strconv.Itoa(i)
		}
		if !usesName(body, name) && !usesName(def, name) && !nodeUsesName(comm, name) {
			return name
		}
	}
}

// usesName reports whether an identifier in stmts is named name.
func usesName(stmts []ast.Stmt, name string) bool {
	for _, st := range stmts {
		if nodeUsesName(st, name) {
			return true
		}
	}
	return false
}

func nodeUsesName(n ast.Node, name string) bool {
	found := false
	ast.Inspect(n, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name == name {
			found = true
		}
		return !found
	})
	return found
}

// moveTo puts every position in n at at: the moved case's expressions,
// printed on the select's line.
func moveTo(n ast.Node, at token.Pos) {
	posType := reflect.TypeOf(token.Pos(0))
	ast.Inspect(n, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		v := reflect.ValueOf(n)
		if v.Kind() != reflect.Pointer || v.Elem().Kind() != reflect.Struct {
			return true
		}
		v = v.Elem()
		for i := range v.NumField() {
			// A zero Pos is an absent token (a call's Ellipsis, an
			// implicit semicolon): it stays absent.
			if f := v.Field(i); f.Type() == posType && f.CanSet() && f.Int() != 0 {
				f.SetInt(int64(at))
			}
		}
		return true
	})
}

// breaks reports whether stmts hold a break that would leave the select
// they are in.
func breaks(stmts []ast.Stmt) bool {
	found := false
	for _, st := range stmts {
		ast.Inspect(st, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.ForStmt, *ast.RangeStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt, *ast.FuncLit:
				return false
			case *ast.BranchStmt:
				found = found || n.Tok == token.BREAK
			}
			return !found
		})
	}
	return found
}

// placedCall is x.method(args), positioned at at.
func placedCall(x ast.Expr, method string, at token.Pos, args ...ast.Expr) *ast.CallExpr {
	return &ast.CallExpr{Fun: &ast.SelectorExpr{X: x, Sel: placedIdent(method, at)}, Lparen: at, Args: args, Rparen: at}
}

func placedIdent(name string, at token.Pos) *ast.Ident { return &ast.Ident{Name: name, NamePos: at} }

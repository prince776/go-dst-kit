package main

import (
	"bytes"
	"go/ast"
	"go/printer"
	"go/token"
	"go/types"
	"maps"

	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ast/astutil"
	"golang.org/x/tools/go/packages"
)

// Threading the World through code that has none (-world-param,
// -world-field), and into the literals of types that keep one.

// worldThreading is the per-run configuration of the three.
type worldThreading struct {
	// params are the functions (Func, Type.Method) that take the World as
	// a new first parameter, w; a value is set once one is met.
	params map[string]bool
	// raw are the run's variables, fields and parameters that stay raw
	// channels, by rawKey.
	raw map[string]bool
	// unwritten are the files of the run's packages it doesn't rewrite (cgo's).
	unwritten map[string]bool
	// pkgs are the run's packages; declined the listed functions of them
	// that keep their parameters (declaring w already), by path and name,
	// whose calls keep their arguments.
	pkgs, declined map[string]bool
	// fields maps a config type to its World field (-world-field
	// 'Config.World'): a function given that type takes its World from
	// the field, or the real World when it's nil. A value is set once the
	// type is met.
	fields map[string]string
	met    map[string]bool
}

func parseWorldThreading(params, fields string) worldThreading {
	wt := worldThreading{params: map[string]bool{}, pkgs: map[string]bool{}, declined: map[string]bool{}, fields: map[string]string{}, met: map[string]bool{}}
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

// fieldTemplate is the World expression in the methods of a -world-field
// type: the field, read as the library pattern does ([world-field-methods]).
func (m *migrator) fieldTemplate(name string) (string, bool) {
	fld, ok := m.threading.fields[name]
	if !ok {
		return "", false
	}
	if tn, ok := m.pkg.Scope().Lookup(name).(*types.TypeName); !ok {
		return "", false
	} else if _, ok := tn.Type().Underlying().(*types.Struct); !ok {
		return "", false
	}
	return "dst.Or($." + fld + ")", true
}

// declare notes, before any file is rewritten, which functions of pkgs
// -world-param will leave as they are.
func (wt *worldThreading) declare(pkgs []*packages.Package) {
	for _, pkg := range pkgs {
		wt.pkgs[pkg.PkgPath] = true
		m := &migrator{info: pkg.TypesInfo}
		for _, f := range pkg.Syntax {
			for _, d := range f.Decls {
				fd, ok := d.(*ast.FuncDecl)
				if !ok {
					continue
				}
				if fn, ok := pkg.TypesInfo.Defs[fd.Name].(*types.Func); ok && m.declaresW(fd) {
					wt.declined[pkg.PkgPath+"."+funcKey(fn)] = true
				}
			}
		}
	}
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
		m.warn(fd, m.funcName+" already declares w: -world-param can't add the World as w; add it by hand, to its calls too (they are unchanged)")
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
	if !ok || fn.Pkg() == nil {
		return
	}
	// A listed function of a package of this run that takes the
	// parameter: not os.Open for a -world-param Open.
	key := funcKey(fn)
	if _, listed := m.threading.params[key]; !listed || !m.threading.pkgs[fn.Pkg().Path()] || m.threading.declined[fn.Pkg().Path()+"."+key] {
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

// worldFallback gives fd the World from the config field (expression
// from, "opts.World"), through dst.Or: when it's nil, the World the code
// runs on (the real one in production; inside a simulation the
// process's, and the run reports the site). A marker statement, which
// spliceWorld writes out, so the body's comments stay where they were.
//
// Where it goes ([fallback-after-nil-check]): a config passed by value
// is read at the top of the body. One passed by pointer is read where
// the function itself shows the pointer isn't nil, and no earlier: just
// before its first statement that reads through the pointer whatever
// happens (the original would panic there too), or just after an `if
// opts == nil` that returns, panics or sets it to a new value, whichever
// comes first. When no such place precedes the function's first use of
// the World, the read is guarded (`if opts != nil`) and reported.
func (m *migrator) worldFallback(f *ast.File, fd *ast.FuncDecl, from string) {
	name, _, _ := strings.Cut(from, ".")
	at, marker := 0, fallbackMarker
	if p := paramVar(m.info, fd, name); p != nil && isPointer(p.Type()) {
		var proven bool
		at, proven = m.nonNilPoint(fd, p)
		switch {
		case !proven:
			marker = fallbackSafeMarker
			m.warn(fd, m.funcName+" reads "+from+" only when "+name+" isn't nil (dst.Or(nil) otherwise): nothing before its first use of the World shows "+name+" is non-nil; check that is what a nil "+name+" should mean")
		case at > 0:
			marker = fallbackMidMarker
		}
	}
	pos := fd.Body.Lbrace + 1
	if at > 0 {
		// After the statement before it, and after a comment that ends
		// that statement's line.
		pos = fd.Body.List[at-1].End()
		line := m.fset.Position(pos).Line
		for _, cg := range f.Comments {
			if cg.Pos() >= pos && m.fset.Position(cg.Pos()).Line == line && cg.End() < fd.Body.Rbrace {
				pos = cg.End()
			}
		}
	}
	mark := &ast.ExprStmt{X: &ast.CallExpr{Fun: &ast.Ident{Name: marker, NamePos: pos}, Args: []ast.Expr{ast.NewIdent(from)}, Lparen: pos, Rparen: pos}}
	fd.Body.List = slices.Insert(fd.Body.List, at, ast.Stmt(mark))
	m.need(dstPath)
	m.changes++
}

// paramVar is fd's parameter called name.
func paramVar(info *types.Info, fd *ast.FuncDecl, name string) *types.Var {
	for _, f := range fd.Type.Params.List {
		for _, n := range f.Names {
			if n.Name == name {
				v, _ := info.Defs[n].(*types.Var)
				return v
			}
		}
	}
	return nil
}

// nonNilPoint is the index in fd's body a read through the pointer
// parameter p goes before, and whether the function shows p isn't nil
// there ([fallback-after-nil-check]). Unproven, the index is where a
// guarded read goes: after the last `if p == nil { p = ... }` before
// the first use of the World, so a default's World is still read.
func (m *migrator) nonNilPoint(fd *ast.FuncDecl, p *types.Var) (at int, proven bool) {
	for i, s := range fd.Body.List {
		if m.surelyDerefs(s, p) {
			return i, true
		}
		if usesWorld(s) {
			break
		}
		switch m.nilGuard(s, p) {
		case guardProves:
			return i + 1, true
		case guardDefaults:
			at = i + 1
		}
	}
	return at, false
}

const (
	guardNone     = iota
	guardDefaults // if p == nil { p = something }: non-nil only if something is
	guardProves   // if p == nil { return / panic / p = &T{} / p = new(T) }
)

// nilGuard classifies s as a check of p against nil.
func (m *migrator) nilGuard(s ast.Stmt, p *types.Var) int {
	is, ok := s.(*ast.IfStmt)
	if !ok || is.Init != nil || len(is.Body.List) == 0 {
		return guardNone
	}
	// p == nil, or p == nil || more: the body runs whenever p is nil.
	cond := ast.Unparen(is.Cond)
	for {
		b, ok := cond.(*ast.BinaryExpr)
		if !ok || b.Op != token.LOR {
			break
		}
		cond = ast.Unparen(b.X)
	}
	b, ok := cond.(*ast.BinaryExpr)
	if !ok || b.Op != token.EQL {
		return guardNone
	}
	x, y := ast.Unparen(b.X), ast.Unparen(b.Y)
	if isNil(x) {
		x, y = y, x
	}
	if id, ok := x.(*ast.Ident); !ok || m.info.Uses[id] != p || !isNil(y) {
		return guardNone
	}
	switch last := is.Body.List[len(is.Body.List)-1].(type) {
	case *ast.ReturnStmt:
		return guardProves
	case *ast.ExprStmt:
		if c, ok := last.X.(*ast.CallExpr); ok {
			if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "panic" && m.info.Uses[id] == types.Universe.Lookup("panic") {
				return guardProves
			}
		}
	case *ast.AssignStmt:
		if len(last.Lhs) != 1 || len(last.Rhs) != 1 || last.Tok != token.ASSIGN {
			return guardNone
		}
		if id, ok := last.Lhs[0].(*ast.Ident); !ok || m.info.Uses[id] != p {
			return guardNone
		}
		switch r := ast.Unparen(last.Rhs[0]).(type) {
		case *ast.UnaryExpr:
			if _, lit := ast.Unparen(r.X).(*ast.CompositeLit); lit && r.Op == token.AND {
				return guardProves
			}
		case *ast.CallExpr:
			if id, ok := r.Fun.(*ast.Ident); ok && id.Name == "new" && m.info.Uses[id] == types.Universe.Lookup("new") {
				return guardProves
			}
		}
		return guardDefaults
	}
	return guardNone
}

// surelyDerefs reports whether running s always reads through the
// pointer p (a field of it, or *p) before anything else can leave s:
// in the expressions s evaluates first, outside function literals and
// the right side of && and ||. With p nil the original panics there.
func (m *migrator) surelyDerefs(s ast.Stmt, p *types.Var) bool {
	var first []ast.Node
	add := func(es ...ast.Expr) {
		for _, e := range es {
			if e != nil {
				first = append(first, e)
			}
		}
	}
	switch s := s.(type) {
	case *ast.ExprStmt:
		add(s.X)
	case *ast.AssignStmt:
		add(s.Rhs...)
		add(s.Lhs...)
	case *ast.DeclStmt:
		if g, ok := s.Decl.(*ast.GenDecl); ok && g.Tok == token.VAR {
			for _, sp := range g.Specs {
				add(sp.(*ast.ValueSpec).Values...)
			}
		}
	case *ast.ReturnStmt:
		add(s.Results...)
	case *ast.IncDecStmt:
		add(s.X)
	case *ast.SendStmt:
		add(s.Chan, s.Value)
	case *ast.IfStmt:
		if s.Init != nil {
			return m.surelyDerefs(s.Init, p)
		}
		add(s.Cond)
	case *ast.SwitchStmt:
		if s.Init != nil {
			return m.surelyDerefs(s.Init, p)
		}
		add(s.Tag)
	case *ast.ForStmt:
		if s.Init != nil {
			return m.surelyDerefs(s.Init, p)
		}
		add(s.Cond)
	case *ast.RangeStmt:
		add(s.X)
	}
	isP := func(e ast.Expr) bool {
		id, ok := ast.Unparen(e).(*ast.Ident)
		return ok && m.info.Uses[id] == p
	}
	found := false
	for _, n := range first {
		ast.Inspect(n, func(n ast.Node) bool {
			if found {
				return false
			}
			switch n := n.(type) {
			case *ast.FuncLit:
				return false
			case *ast.BinaryExpr:
				if n.Op == token.LAND || n.Op == token.LOR {
					found = found || m.surelyDerefsExpr(n.X, p)
					return false
				}
			case *ast.StarExpr:
				found = found || isP(n.X)
			case *ast.SelectorExpr:
				if sel := m.info.Selections[n]; sel != nil && sel.Kind() == types.FieldVal && isP(n.X) {
					found = true
				}
			}
			return !found
		})
	}
	return found
}

func (m *migrator) surelyDerefsExpr(e ast.Expr, p *types.Var) bool {
	return m.surelyDerefs(&ast.ExprStmt{X: e}, p)
}

// usesWorld reports whether s uses the function's World, w: the name
// (not a field or a literal's key called w), a World field left to
// spliceWorld, or a select, whose World the text pass writes.
func usesWorld(s ast.Stmt) bool {
	skip := map[*ast.Ident]bool{}
	found := false
	ast.Inspect(s, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			skip[n.Sel] = true
		case *ast.KeyValueExpr:
			if id, ok := n.Key.(*ast.Ident); ok {
				skip[id] = true
			}
		case *ast.SelectStmt:
			found = true
		case *ast.Ident:
			if (n.Name == "w" && !skip[n]) || strings.HasPrefix(n.Name, fillMarker) {
				found = true
			}
		}
		return !found
	})
	return found
}

const (
	paramMarker    = "__dstWorldParam"
	fallbackMarker = "__dstWorldFallback"
	// fallbackMidMarker is the fallback below the top of the body (no
	// blank line after); fallbackSafeMarker reads the field only when
	// the config pointer isn't nil.
	fallbackMidMarker  = "__dstWorldMidFallback"
	fallbackSafeMarker = "__dstWorldSafeFallback"
	fillMarker         = "__dstWorldFill"
	fieldMarker        = "__dstWorldField"
	ownMarker          = "__dstWorldOwn"
	noElseMarker       = "__dstNoElse"
	fromCtxMarker      = "__dstWorldFromCtx"
)

var (
	paramRE      = regexp.MustCompile(`(?m)^(\t+)` + paramMarker + ` \*dst\.World, `)
	paramOpenRE  = regexp.MustCompile(`\(` + paramMarker + ` \*dst\.World,\n(\t+)`)
	fieldRE      = regexp.MustCompile(`(?m)^(\t+)` + fieldMarker + `(\w+)\s+\*dst\.World\n`)
	ownRE        = regexp.MustCompile(`(?m)^(\t+)` + ownMarker + `(\w+)\s+\*dst\.World\n`)
	noElseRE     = regexp.MustCompile(`\} else \{\n\t*` + noElseMarker + `\(\)\n\t*\}`)
	noElseLineRE = regexp.MustCompile(`(?:\n\t*)?` + noElseMarker + `\(\)`)
	fallbackRE   = regexp.MustCompile(`(?m)^(\t+)` + fallbackMarker + `\((.*)\)\n`)
	fallbackMid  = regexp.MustCompile(`(?m)^(\t+)` + fallbackMidMarker + `\((.*)\)\n`)
	// The marker follows the statement before it (or the body's brace).
	fallbackSafe = regexp.MustCompile(`(?m)^(\t+)` + fallbackSafeMarker + `\((\w+)\.(.*)\)\n`)
	fromCtxRE    = regexp.MustCompile(`(?m)^(\t+)` + fromCtxMarker + `\((\w+)\)\n`)
	fillRE       = regexp.MustCompile(`\{` + fillMarker + `(\d+),\s*`)
)

// spliceWorld writes out the markers worldParam, worldFallback and
// fillWorld left in the printed file src.
func (m *migrator) spliceWorld(src []byte) []byte {
	src = paramRE.ReplaceAll(src, []byte("${1}w *dst.World,\n${1}"))
	src = paramOpenRE.ReplaceAll(src, []byte("(\n${1}w *dst.World,\n${1}"))
	src = bytes.ReplaceAll(src, []byte(paramMarker), []byte("w"))
	src = noElseRE.ReplaceAll(src, []byte("}"))
	src = noElseLineRE.ReplaceAll(src, nil) // beside a comment the default held
	src = ownRE.ReplaceAll(src, []byte("\n${1}// ${2} is the World this runs in (go-dst-kit): its goroutines,\n${1}// timers, clock, channels and randomness. Nil is the World the code\n${1}// runs on (dst.Or): the real World in production.\n${1}${2} *dst.World\n"))
	src = fieldRE.ReplaceAll(src, []byte("\n${1}// ${2} is the World this runs in (go-dst-kit): its goroutines,\n${1}// timers, clock, channels and randomness. Nil is the World the code\n${1}// runs on (dst.Or): the real World in production.\n${1}${2} *dst.World\n"))
	src = fallbackRE.ReplaceAll(src, []byte("${1}w := dst.Or(${2})\n\n"))
	src = fallbackMid.ReplaceAll(src, []byte("${1}w := dst.Or(${2})\n"))
	src = fallbackSafe.ReplaceAll(src, []byte("${1}w := dst.Or(nil)\n${1}if ${2} != nil {\n${1}\tw = dst.Or(${2}.${3})\n${1}}\n\n"))
	src = fromCtxRE.ReplaceAll(src, []byte("${1}w := dst.FromContext(${2})\n\n"))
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

// orWorlds is worlds with each type whose field this migration adds
// (missing), or an earlier run added (its comment says so), reading it
// through dst.Or: a zero value of the type, or another package's literal,
// was usable before and has a nil field now.
func orWorlds(worlds, missing map[string]string, files []*ast.File) map[string]string {
	out := maps.Clone(worlds)
	or := func(name, fld string) {
		if out[name] == "$."+fld {
			out[name] = "dst.Or($." + fld + ")"
		}
	}
	for name, fld := range missing {
		or(name, fld)
	}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			ts, ok := n.(*ast.TypeSpec)
			if !ok {
				return true
			}
			if st, ok := ts.Type.(*ast.StructType); ok {
				for _, x := range st.Fields.List {
					if strings.Contains(strings.Join(strings.Fields(x.Doc.Text()), " "), addedFieldDoc) && len(x.Names) == 1 {
						or(ts.Name.Name, x.Names[0].Name)
					}
				}
			}
			return false
		})
	}
	return out
}

// addedFieldDoc is what the comment of a field the migration added says
// (spliceWorld), its lines joined.
const addedFieldDoc = "Nil is the World the code runs on (dst.Or)"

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

// worldFromCtx is the -world-ctx case of the World-expression switch:
// fd has a context.Context parameter and no World in reach. It returns
// ("w", "ctx:"+param) when fd can take its World from the context,
// ("", "") when it cannot (no context parameter, or a w already
// declared). Idempotent: a function whose body already has the inserted
// line (w := dst.FromContext(ctx), as a run of the tool wrote it)
// takes "w" with no marker, so a second run changes nothing.
func (m *migrator) worldFromCtx(fd *ast.FuncDecl) (world, fallback string) {
	if fd.Body == nil {
		return "", ""
	}
	ctxName := ""
	for _, fld := range fd.Type.Params.List {
		t := m.info.TypeOf(fld.Type)
		n, ok := t.(*types.Named)
		if !ok || n.Obj().Pkg() == nil || n.Obj().Pkg().Path() != "context" || n.Obj().Name() != "Context" {
			continue
		}
		for _, name := range fld.Names {
			if name.Name != "_" {
				ctxName = name.Name
			}
		}
	}
	if ctxName == "" {
		return "", ""
	}
	if m.declaresW(fd) {
		// A w is already declared: the inserted line would collide. If it
		// is the tool's own (w := dst.FromContext(ctx)), the function is
		// already migrated: use it and insert nothing.
		if m.hasFromCtxDecl(fd, ctxName) {
			return "w", ""
		}
		m.warn(fd, m.funcName+" already declares w: -world-ctx cannot add the World as w; add it by hand")
		return "", ""
	}
	return "w", "ctx:" + ctxName
}

// hasFromCtxDecl reports whether fd's body declares
// w := dst.FromContext(ctxName), as a run of the tool with -world-ctx
// wrote it.
func (m *migrator) hasFromCtxDecl(fd *ast.FuncDecl, ctxName string) bool {
	found := false
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || as.Tok != token.DEFINE || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
			return !found
		}
		id, ok := as.Lhs[0].(*ast.Ident)
		if !ok || id.Name != "w" {
			return !found
		}
		call, ok := as.Rhs[0].(*ast.CallExpr)
		if !ok || len(call.Args) != 1 {
			return !found
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "FromContext" {
			return !found
		}
		arg, ok := call.Args[0].(*ast.Ident)
		if ok && arg.Name == ctxName {
			found = true
		}
		return !found
	})
	return found
}

// worldFromCtxInsert writes the marker spliceWorld turns into
// w := dst.FromContext(ctxName), at the top of fd's body.
func (m *migrator) worldFromCtxInsert(f *ast.File, fd *ast.FuncDecl, ctxName string) {
	pos := fd.Body.Lbrace + 1
	mark := &ast.ExprStmt{X: &ast.CallExpr{Fun: &ast.Ident{Name: fromCtxMarker, NamePos: pos}, Args: []ast.Expr{ast.NewIdent(ctxName)}, Lparen: pos, Rparen: pos}}
	fd.Body.List = slices.Insert(fd.Body.List, 0, ast.Stmt(mark))
	m.need(dstPath)
	m.changes++
}

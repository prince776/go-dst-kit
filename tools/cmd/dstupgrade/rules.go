package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/tools/go/packages"
)

// The rewrites, each a row of the CHANGELOG's "Package dst" and "Package
// dsttest" tables or of RENAMES.md's "Renamed and removed in v0.3.0".
// Each applies only where the old name no longer type-checks against the new kit.

// pkgRenames: package-level names, by the package's path under the kit.
var pkgRenames = map[string]map[string]string{
	"dst":            {"Locker": "FileLocker", "Get": "OnlyDevice"},
	"dsttest":        {"Machine": "Host", "MachineOption": "HostOption", "AllFaults": "DefaultFaults", "WithDisk": "RootDisk", "Swarm": "Settings", "Escape": "Stall"},
	"fault/faults":   {"Disk": "PowerLossEffects"},
	"fault":          {"Span": "Uniform"},
	"device/simdisk": {"FS": "Disk"},
	"integration/dstgrpc": {
		"NewServerExact": "NewServer", "NewClientExact": "NewClient",
		"UnaryInterceptor": "UnaryInterceptorOption", "StreamInterceptor": "StreamInterceptorOption",
		"WithUnaryInterceptor": "WithUnaryInterceptorOption", "WithStreamInterceptor": "WithStreamInterceptorOption",
	},
}

// memberRenames: fields and methods of the kit's types, old name to new.
// A rename applies where the type has the new name and not the old.
var memberRenames = map[string]string{
	"Machine":  "Host",         // Harness
	"Machines": "Hosts",        // Harness
	"Swarm":    "Settings",     // Harness, Result
	"On":       "FaultOn",      // Harness
	"Summary":  "FaultSummary", // Harness
	"Settings": "Summary",      // FaultState
	"Escapes":  "Stalls",       // Report
	"Crash":    "PowerOff",     // Host
	"Restart":  "PowerOn",      // Host
	"Freeze":   "Pause",        // fault.Host
	"Thaw":     "Resume",       // fault.Host
	"Now":      "Elapsed",      // sim.Env
}

// worldFuncs: World methods that became dst functions taking the World.
var worldFuncs = map[string]bool{"Buggify": true, "Logf": true, "Simulated": true}

// exploreFields: Options.ExploreX fields, now Options.Explore.X.
var exploreFields = map[string]string{
	"ExploreBy": "By", "ExploreStrike": "Strike", "ExploreFresh": "Fresh",
	"ExploreBudget": "Budget", "ExploreRootBudget": "RootBudget", "ExploreBatch": "Batch",
}

// takeT: functions that now take a testing.TB first, by old arity.
var takeT = map[string]int{"dsttest.Sweep": 2, "dsttest.Explore": 2, "dsttest/shrink.Run": 4}

type rewrite struct {
	ed   *editor
	p    *packages.Package
	info *types.Info
	fset *token.FileSet
	file *ast.File
	f    *fileEdits
	errs []token.Pos
}

// note records a caveat of a rewrite at p in f's file: something for the
// user to check that the rewrite itself couldn't know.
func (r *rewrite) note(p token.Pos, text string) {
	pos := r.fset.Position(p)
	r.f.notes[pos.Filename+":"+strconv.Itoa(pos.Line)] = text
}

func (r *rewrite) off(p token.Pos) int { return r.fset.Position(p).Offset }
func (r *rewrite) src(n ast.Node) string {
	return string(r.f.src[r.off(n.Pos()):r.off(n.End())])
}
func (r *rewrite) replace(n ast.Node, text string) {
	r.f.add(edit{r.off(n.Pos()), r.off(n.End()), text})
}
func (r *rewrite) insert(p token.Pos, text string) { r.f.add(edit{r.off(p), r.off(p), text}) }

// broken: a type error lies within [from, to).
func (r *rewrite) broken(from, to token.Pos) bool {
	for _, e := range r.errs {
		if from <= e && e < to {
			return true
		}
	}
	return false
}

// kitPkg is the path under the kit of the package sel's X names, or "".
func (r *rewrite) kitPkg(sel *ast.SelectorExpr) string {
	id, ok := sel.X.(*ast.Ident)
	if !ok {
		return ""
	}
	pn, ok := r.info.Uses[id].(*types.PkgName)
	if !ok {
		return ""
	}
	return under(pn.Imported().Path())
}

func under(path string) string {
	if path == kit {
		return "."
	}
	if strings.HasPrefix(path, kit+"/") {
		return strings.TrimPrefix(path, kit+"/")
	}
	return ""
}

// kitNamed is the kit type of e (through a pointer): its path under the
// kit and name, or "".
func (r *rewrite) kitNamed(e ast.Expr) (*types.Named, string) {
	t := r.info.TypeOf(e)
	if t == nil {
		return nil, ""
	}
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	n, ok := t.(*types.Named)
	if !ok || n.Obj().Pkg() == nil {
		return nil, ""
	}
	u := under(n.Obj().Pkg().Path())
	if u == "" {
		return nil, ""
	}
	return n, u + "." + n.Obj().Name()
}

// markerName derives the marker variable for a Sometimes from the
// behaviour's name: "leader elected" is leaderElected, the runner's
// "fault: link.cut" is faultLinkCut, "host powered off" is
// hostPoweredOff.
func markerName(name string) string {
	var words []string
	for _, w := range strings.FieldsFunc(name, func(r rune) bool {
		return r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if w == "" {
			continue
		}
		if len(words) > 0 {
			w = strings.ToUpper(w[:1]) + w[1:]
		}
		words = append(words, w)
	}
	if s := strings.Join(words, ""); s != "" && !unicode.IsDigit(rune(s[0])) {
		return s
	}
	return "happened"
}

// markerVar is the variable name for the markers of the Sometimes calls
// an Expect rewrite leaves, fresh for the file.
func (r *rewrite) markerVar() string {
	for i := 0; ; i++ {
		name := "marker"
		if i > 0 {
			name += strconv.Itoa(i)
		}
		if !r.f.taken[name] {
			r.f.taken[name] = true
			return name
		}
	}
}

func unresolved(r *rewrite, sel *ast.SelectorExpr) bool {
	return r.info.Uses[sel.Sel] == nil && r.info.Selections[sel] == nil
}

// importName is the file's name for a kit package, adding the import if
// the file lacks it.
func (r *rewrite) importName(sub string) string {
	path := kit + "/" + sub
	for _, im := range r.file.Imports {
		if p, _ := strconv.Unquote(im.Path.Value); p == path {
			if im.Name != nil {
				return im.Name.Name
			}
			return sub[strings.LastIndex(sub, "/")+1:]
		}
	}
	r.f.imports[path] = ""
	return sub[strings.LastIndex(sub, "/")+1:]
}

func (r *rewrite) stdImport(path string) string {
	for _, im := range r.file.Imports {
		if p, _ := strconv.Unquote(im.Path.Value); p == path && im.Name != nil {
			return im.Name.Name
		}
	}
	r.f.imports[path] = ""
	return path
}

// pkgRef is the file's name for the package at path, adding the import
// if the file lacks it: the import's name, or the path's last element.
func (r *rewrite) pkgRef(path string) string {
	for _, im := range r.file.Imports {
		if p, _ := strconv.Unquote(im.Path.Value); p == path {
			if im.Name != nil {
				return im.Name.Name
			}
			return path[strings.LastIndex(path, "/")+1:]
		}
	}
	r.f.imports[path] = ""
	return path[strings.LastIndex(path, "/")+1:]
}

// testingName is the name of the innermost enclosing function's testing
// parameter (a *testing.T, B, F or a testing.TB), or "t".
func (r *rewrite) testingName(stack []ast.Node) string {
	for i := len(stack) - 1; i >= 0; i-- {
		var ft *ast.FuncType
		switch fn := stack[i].(type) {
		case *ast.FuncDecl:
			ft = fn.Type
		case *ast.FuncLit:
			ft = fn.Type
		default:
			continue
		}
		for _, fld := range ft.Params.List {
			switch types.TypeString(r.info.TypeOf(fld.Type), nil) {
			case "*testing.T", "*testing.B", "*testing.F", "testing.TB":
				if len(fld.Names) > 0 && fld.Names[0].Name != "_" {
					return fld.Names[0].Name
				}
			}
		}
	}
	return "t"
}

func (r *rewrite) run() {
	var stack []ast.Node
	ast.Inspect(r.file, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		var parent ast.Node
		if len(stack) > 0 {
			parent = stack[len(stack)-1]
		}
		switch n := n.(type) {
		case *ast.CallExpr:
			r.call(n, stack)
		case *ast.SelectorExpr:
			r.selector(n, parent, stack)
		case *ast.CompositeLit:
			r.options(n)
		case *ast.BasicLit:
			if n.Kind == token.STRING && n.Value == `"host crashed"` {
				r.replace(n, `"host powered off"`)
			}
		}
		stack = append(stack, n)
		return true
	})
}

// funcName is "pkg.Name" (pkg under the kit) for a call of a kit
// function, through an instantiation.
func (r *rewrite) funcName(fun ast.Expr) (string, *ast.SelectorExpr) {
	switch f := fun.(type) {
	case *ast.IndexExpr:
		fun = f.X
	case *ast.IndexListExpr:
		fun = f.X
	}
	sel, ok := fun.(*ast.SelectorExpr)
	if !ok {
		return "", nil
	}
	if u := r.kitPkg(sel); u != "" {
		return u + "." + sel.Sel.Name, sel
	}
	return "", nil
}

func (r *rewrite) call(c *ast.CallExpr, stack []ast.Node) {
	r.takeTB(c)
	name, sel := r.funcName(c.Fun)
	switch {
	case name == "dst.Call" && len(c.Args) >= 2:
		// dst.Call(ctx, w, ...) is dst.Call(w, ctx, ...).
		if r.isWorld(c.Args[1]) && !r.isWorld(c.Args[0]) {
			a, b := r.src(c.Args[0]), r.src(c.Args[1])
			r.f.add(edit{r.off(c.Args[0].Pos()), r.off(c.Args[1].End()), b + ", " + a})
		}
		r.callOpCtx(c)
	case takeT[name] != 0 && len(c.Args) == takeT[name] && c.Ellipsis == token.NoPos:
		r.insert(c.Args[0].Pos(), r.testingName(stack)+", ")
	case name == "dst.Exit" && unresolved(r, sel) && len(c.Args) == 2:
		r.replace(c, r.src(c.Args[0])+".Exit("+r.src(c.Args[1])+")")
	case name == "dsttest.WithMount" && unresolved(r, sel) && len(c.Args) == 2:
		x := r.src(sel.X)
		r.replace(c, x+".Mount("+r.src(c.Args[0])+", "+x+".Disk("+r.src(c.Args[1])+"))")
	case name == "integration/dsthttp.Serve" && len(c.Args) == 3 && r.broken(c.Pos(), c.End()):
		// dsthttp.Serve(w, ln, h) is dsthttp.Serve(w, &http.Server{Handler: h}, ln).
		if t := r.info.TypeOf(c.Args[1]); t == nil || !strings.HasSuffix(t.String(), "net/http.Server") {
			http := r.pkgRef("net/http")
			r.f.add(edit{r.off(c.Args[1].Pos()), r.off(c.Args[2].End()),
				"&" + http + ".Server{Handler: " + r.src(c.Args[2]) + "}, " + r.src(c.Args[1])})
		}
	case name == "integration/dsthttp.ListenAndServe" && len(c.Args) == 3 && r.broken(c.Pos(), c.End()):
		// dsthttp.ListenAndServe(w, addr, h) is dsthttp.ListenAndServe(w, &http.Server{Addr: addr, Handler: h}).
		http := r.pkgRef("net/http")
		r.f.add(edit{r.off(c.Args[1].Pos()), r.off(c.Args[2].End()),
			"&" + http + ".Server{Addr: " + r.src(c.Args[1]) + ", Handler: " + r.src(c.Args[2]) + "}"})
	case (name == "integration/dsthttp.Transport" || name == "integration/dsthttp.Client") && len(c.Args) == 1 && r.broken(c.Pos(), c.End()):
		// Transport(w) is Transport(w, nil), Client(w) is Client(w, nil).
		r.insert(c.Args[0].End(), ", nil")
	case name == "integration/dstgrpc.RealServerOptions" || name == "integration/dstgrpc.RealDialOptions":
		r.realOptions(c, stack, strings.TrimPrefix(name, "integration/dstgrpc."))
	case name == "integration/dstgrpc.NewClient" && len(c.Args) >= 2:
		// v0.2's NewClient prepended insecure transport credentials to
		// whatever it was given; v0.3.0's adds nothing. Where the call
		// shows v0.2 (its own option types, now broken) or has no options
		// at all, keep the default as an explicit option — unless a
		// credentials option is already there.
		if !r.hasCredentials(c) && (len(c.Args) == 2 || r.broken(c.Pos(), c.End()) || r.anyUntyped(c.Args[2:])) {
			grpc := r.pkgRef("google.golang.org/grpc")
			insecure := r.pkgRef("google.golang.org/grpc/credentials/insecure")
			r.insert(c.Args[1].End(), ", "+grpc+".WithTransportCredentials("+insecure+".NewCredentials())")
			r.note(c.Pos(), "v0.2's dstgrpc.NewClient defaulted to insecure transport credentials; kept here as an explicit option: production now uses whatever credentials the caller passes — pass real credentials where production does")
		}
	}
	// A World method that became a dst function: w.Logf(f, a) is
	// dst.Logf(w, f, a).
	if s, ok := c.Fun.(*ast.SelectorExpr); ok && worldFuncs[s.Sel.Name] && unresolved(r, s) && r.isWorld(s.X) {
		text := r.importName("dst") + "." + s.Sel.Name + "(" + r.src(s.X)
		if len(c.Args) > 0 {
			text += ", "
		}
		r.f.add(edit{r.off(c.Pos()), r.off(c.Lparen) + 1, text})
	}
	// h.Expect(a, b) is one Sometimes per name. Sometimes returns the
	// behaviour's marker, to call where it happens; Expect never knew
	// that, so the marker goes to a variable with a TODO — never read,
	// so the file won't compile until the user wires it to the behaviour
	// or drops it — and the rewrite is reported: an Expect rewritten to
	// bare h.Sometimes calls would still compile while nothing calls the
	// markers. The whole call is one edit: replacing the selector first
	// would leave a Sometimes of several arguments, which no later pass
	// recognises. The replacement's last line ends in the TODO comment,
	// so a statement that shared the call's line ("; next") would be
	// commented out: break the line first.
	if s, ok := c.Fun.(*ast.SelectorExpr); ok && s.Sel.Name == "Expect" && unresolved(r, s) && len(c.Args) > 0 && len(stack) > 0 {
		_, isStmt := stack[len(stack)-1].(*ast.ExprStmt)
		if _, n := r.kitNamed(s.X); n == "dsttest.Harness" && isStmt {
			x := r.src(s.X)
			v := r.markerVar()
			if c.Ellipsis != token.NoPos {
				r.replace(c, "for _, name := range "+r.src(c.Args[0])+" {\n"+v+" := "+x+".Sometimes(name) // TODO(dstupgrade)\n}")
				r.expectReport(c, []string{r.src(c.Args[0]) + " (a slice, its names unknown at rewrite time)"})
			} else {
				text := v + " := " + x + ".Sometimes(" + r.src(c.Args[0]) + ") // TODO(dstupgrade)"
				for i := 1; i < len(c.Args); i++ {
					text += "\n" + v + " = " + x + ".Sometimes(" + r.src(c.Args[i]) + ") // TODO(dstupgrade)"
				}
				r.replace(c, text+r.lineBreak(c.End()))
				var names []string
				for _, a := range c.Args {
					names = append(names, r.src(a))
				}
				r.expectReport(c, names)
			}
		}
	}
	// h.Sometimes(name) called as a statement is v0.2's counting call,
	// whose marker is dropped; in v0.3 Sometimes is setup-only and panics
	// anywhere else, so a behaviour-site call is h.Mark(name). One in the
	// setup func's own body just declares: leave it (its dropped marker
	// is fine for a name the runner records, and a TODO otherwise is
	// what the Expect rewrite already says). For each behaviour-site
	// name, if no Sometimes or Expect in the setup func's body declares
	// it, say so: v0.2 only counted it, so declaring it would require a
	// seed to reach it — the user's call.
	if s, ok := c.Fun.(*ast.SelectorExpr); ok && s.Sel.Name == "Sometimes" && len(c.Args) == 1 && c.Ellipsis == token.NoPos && len(stack) > 0 {
		_, isStmt := stack[len(stack)-1].(*ast.ExprStmt)
		if _, n := r.kitNamed(s.X); n == "dsttest.Harness" && isStmt && !r.inSetupBody(stack) {
			r.replace(c, r.src(s.X)+".Mark("+r.src(c.Args[0])+")")
			if lit, err := strconv.Unquote(r.src(c.Args[0])); err == nil && !r.setupDeclares(stack, lit) {
				r.note(c.Pos(), "Sometimes rewritten to Mark("+strconv.Quote(lit)+"): v0.2 only counted it, so it isn't declared; to require a seed to reach it add h.Sometimes("+strconv.Quote(lit)+") in setup")
			}
		}
	}
	// h.Rate(name) is h.FaultSettings(name).Rate.
	if s, ok := c.Fun.(*ast.SelectorExpr); ok && s.Sel.Name == "Rate" && unresolved(r, s) {
		if _, n := r.kitNamed(s.X); n == "dsttest.Harness" {
			r.replace(s.Sel, "FaultSettings")
			r.insert(c.End(), ".Rate")
		}
	}
}

func (r *rewrite) isWorld(e ast.Expr) bool {
	_, n := r.kitNamed(e)
	return n == "dst.World"
}

// callOpCtx rewrites the operation of a dst.Call written against v0.2,
// whose op took no context, to v0.3.0's, which takes one: a literal
// func() (T, error) becomes func(ctx context.Context) (T, error), the
// parameter named after the context the body captures so the body picks up
// the operation's context through shadowing, unchanged. Only a literal is
// rewritten; an op passed as a named function or method value is reported
// with the fix (rewriting a named function's signature could break its
// other callers). It applies only where the call no longer type-checks.
func (r *rewrite) callOpCtx(c *ast.CallExpr) {
	if len(c.Args) != 5 {
		return
	}
	op := c.Args[4]
	// The context the call was passed (its ctx argument), for naming.
	var passed types.Object
	if id, ok := ast.Unparen(c.Args[1]).(*ast.Ident); ok {
		passed = r.info.Uses[id]
	}
	lit, ok := ast.Unparen(op).(*ast.FuncLit)
	if !ok {
		// An op that isn't a literal: the old shape can't be told apart
		// here, so report it only where the call is broken.
		if r.broken(c.Pos(), c.End()) {
			r.note(op.Pos(), "dst.Call's operation is "+r.src(op)+", not a literal: give it a context (func(ctx context.Context) (T, error)), or wrap it in one")
		}
		return
	}
	if lit.Type.Params == nil || len(lit.Type.Params.List) != 0 {
		return // already takes parameters: not the old shape
	}
	if !r.broken(c.Pos(), c.End()) {
		return
	}
	name := r.capturedCtx(lit, passed)
	// Replace the empty "()" parameter list with the context parameter.
	r.f.add(edit{r.off(lit.Type.Params.Opening), r.off(lit.Type.Params.Closing) + 1,
		"(" + name + " " + r.stdImport("context") + ".Context)"})
}

// capturedCtx names the context a dst.Call operation's body captures: the
// variable the call was passed as its ctx argument if the body uses it,
// else the outermost captured context.Context the body uses, else "ctx".
func (r *rewrite) capturedCtx(lit *ast.FuncLit, passed types.Object) string {
	isCtx := func(o types.Object) bool {
		if o == nil {
			return false
		}
		return types.TypeString(o.Type(), nil) == "context.Context"
	}
	// The identifiers the body's uses resolve to, in source order.
	var order []types.Object
	used := map[types.Object]bool{}
	ast.Inspect(lit.Body, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		o := r.info.Uses[id]
		if !isCtx(o) || used[o] {
			return true
		}
		// A captured context: declared outside the literal.
		if lit.Pos() <= o.Pos() && o.Pos() < lit.End() {
			return true // the literal's own declaration
		}
		used[o] = true
		order = append(order, o)
		return true
	})
	if passed != nil && used[passed] {
		return passed.Name()
	}
	if len(order) > 0 {
		return order[0].Name()
	}
	return "ctx"
}

// lineBreak is "\n" plus the line's indentation where a statement follows
// p on the same line (a multi-line replacement whose last line is a
// comment would comment it out), and "" at the line's end.
func (r *rewrite) lineBreak(p token.Pos) string {
	rest := r.f.src[r.off(p):]
	i := 0
	for i < len(rest) && rest[i] != '\n' {
		i++
	}
	if strings.Trim(string(rest[:i]), " \t;") == "" {
		return ""
	}
	pos := r.fset.Position(p)
	start := r.off(p) - pos.Column + 1
	j := start
	for j < len(r.f.src) && (r.f.src[j] == ' ' || r.f.src[j] == '\t') {
		j++
	}
	return "\n" + string(r.f.src[start:j])
}

// setupFunc is the harness setup func the stack ends in: the func literal
// passed to dsttest.Sweep, Run or Explore. direct reports whether the
// stack's end sits in that literal's own body (not in a nested func's, as
// a host's start func or a check is).
func (r *rewrite) setupFunc(stack []ast.Node) (lit *ast.FuncLit, direct bool) {
	for i := len(stack) - 1; i >= 0; i-- {
		l, ok := stack[i].(*ast.FuncLit)
		if !ok {
			continue
		}
		if i == 0 {
			return nil, false
		}
		call, ok := stack[i-1].(*ast.CallExpr)
		if !ok {
			continue // a func not directly a call's argument: keep looking
		}
		name, _ := r.funcName(call.Fun)
		switch name {
		case "dsttest.Sweep", "dsttest.Run", "dsttest.Explore":
			return l, lit == nil
		}
		lit = l // a nested func (a host's start func, a check): remember
	}
	return nil, false
}

// inSetupBody reports whether the call the stack ends in sits directly in
// the harness setup func's body.
func (r *rewrite) inSetupBody(stack []ast.Node) bool {
	_, direct := r.setupFunc(stack)
	return direct
}

// setupDeclares reports whether the enclosing setup func's body declares
// the behaviour name with Sometimes or Expect (a top-level statement).
func (r *rewrite) setupDeclares(stack []ast.Node, name string) bool {
	lit, _ := r.setupFunc(stack)
	if lit == nil {
		return false
	}
	for _, stmt := range lit.Body.List {
		es, ok := stmt.(*ast.ExprStmt)
		if !ok {
			continue
		}
		call, ok := es.X.(*ast.CallExpr)
		if !ok {
			continue
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || (sel.Sel.Name != "Sometimes" && sel.Sel.Name != "Expect") {
			continue
		}
		for _, a := range call.Args {
			bl, ok := a.(*ast.BasicLit)
			if !ok || bl.Kind != token.STRING {
				continue
			}
			if s, err := strconv.Unquote(bl.Value); err == nil && s == name {
				return true
			}
		}
	}
	return false
}

// hasCredentials reports whether a NewClient call's arguments name a
// credentials option.
func (r *rewrite) hasCredentials(c *ast.CallExpr) bool {
	for _, a := range c.Args {
		if strings.Contains(r.src(a), "Credentials") {
			return true
		}
	}
	return false
}

// anyUntyped reports whether any of the expressions has no type or the
// invalid type (its own declaration is broken, as a dstgrpc.DialOption
// var's is).
func (r *rewrite) anyUntyped(args []ast.Expr) bool {
	for _, a := range args {
		if t := r.info.TypeOf(a); t == nil || t == types.Typ[types.Invalid] {
			return true
		}
	}
	return false
}

// realOptions rewrites a RealServerOptions/RealDialOptions call passed
// straight to NewServer or NewClient into the grpc options themselves;
// anywhere else it can't (one option held many), and it says so.
func (r *rewrite) realOptions(c *ast.CallExpr, stack []ast.Node, name string) {
	if len(c.Args) > 0 && len(stack) > 0 {
		if outer, ok := stack[len(stack)-1].(*ast.CallExpr); ok {
			on, _ := r.funcName(outer.Fun)
			switch on {
			case "integration/dstgrpc.NewServer", "integration/dstgrpc.NewClient",
				"integration/dstgrpc.NewServerExact", "integration/dstgrpc.NewClientExact":
				var args []string
				for _, a := range c.Args {
					args = append(args, r.src(a))
				}
				r.replace(c, strings.Join(args, ", "))
				return
			}
		}
	}
	r.note(c.Pos(), "dstgrpc."+name+" is gone: pass the grpc options to NewServer/NewClient directly (a simulated World checks them and applies what it models)")
}

// expectReport records what a rewritten Expect left for the user: the
// marker each Sometimes returned must be called where the behaviour
// happens, and each name is reported with the variable it suggests.
func (r *rewrite) expectReport(c *ast.CallExpr, names []string) {
	var kinds []string
	for _, n := range names {
		if lit, err := strconv.Unquote(n); err == nil {
			n = strconv.Quote(lit) + " (" + markerName(lit) + ")"
		}
		kinds = append(kinds, n)
	}
	pos := r.fset.Position(c.Pos())
	r.f.notes[pos.Filename+":"+strconv.Itoa(pos.Line)] = fmt.Sprintf(
		"Expect rewritten to Sometimes(%s): call each returned marker where the behaviour happens — a name the runner records (a fault, a point, a host's event) is counted by it, so drop that marker — or, where the behaviour is only counted, use h.Mark(name); Sometimes panics called after setup returns",
		strings.Join(kinds, ", "))
}

func (r *rewrite) selector(sel *ast.SelectorExpr, parent ast.Node, stack []ast.Node) {
	called := false
	if c, ok := parent.(*ast.CallExpr); ok && c.Fun == sel {
		called = true
	}
	// Package-level names.
	if u := r.kitPkg(sel); u != "" {
		pkg := r.info.Uses[sel.X.(*ast.Ident)].(*types.PkgName).Imported()
		name := sel.Sel.Name
		if nn, ok := pkgRenames[u][name]; ok && unresolved(r, sel) && pkg.Scope().Lookup(nn) != nil {
			text := nn
			if fn, ok := pkg.Scope().Lookup(nn).(*types.Func); ok && !called && fn.Type().(*types.Signature).Params().Len() == 0 && !r.isIndexed(sel, parent) {
				text += "()"
			}
			r.replace(sel.Sel, text)
			if u+"/"+name == "fault/faults/Disk" {
				r.note(sel.Pos(), "v0.2's faults.Disk also enabled disk.dirs-unordered; faults.PowerLossEffects doesn't (v0.3's defaults follow real file systems). To keep it add fault.Enable(\"disk.dirs-unordered\"), or use faults.StrictPOSIX()")
			}
			return
		}
		// A variable that became a function (faults.Gray, NeverCrash,
		// dstlint.Rules): called where the value was used.
		if fn, ok := r.info.Uses[sel.Sel].(*types.Func); ok && !called && fn.Type().(*types.Signature).Params().Len() == 0 && r.broken(sel.Pos(), sel.End()+1) {
			r.insert(sel.End(), "()")
			return
		}
		if u == "device/simnet" && name == "ErrTimeout" && unresolved(r, sel) {
			r.replace(sel, r.stdImport("os")+".ErrDeadlineExceeded")
		}
		// dstgrpc's own option types are grpc's now.
		if u == "integration/dstgrpc" && (name == "ServerOption" || name == "DialOption") && unresolved(r, sel) {
			r.replace(sel, r.pkgRef("google.golang.org/grpc")+"."+name)
		}
		return
	}
	_, tn := r.kitNamed(sel.X)
	if tn == "" {
		return
	}
	if tn == "dsttest.Options" {
		r.optionsField(sel, parent, stack)
		return
	}
	if !unresolved(r, sel) {
		return
	}
	nn, ok := memberRenames[sel.Sel.Name]
	if !ok {
		return
	}
	if obj, _, _ := types.LookupFieldOrMethod(r.info.TypeOf(sel.X), true, r.p.Types, nn); obj != nil {
		r.replace(sel.Sel, nn)
	}
}

// isIndexed: sel is instantiated (dst.Get[T] is dst.OnlyDevice[T]).
func (r *rewrite) isIndexed(sel *ast.SelectorExpr, parent ast.Node) bool {
	switch p := parent.(type) {
	case *ast.IndexExpr:
		return p.X == sel
	case *ast.IndexListExpr:
		return p.X == sel
	}
	return false
}

// optionsField rewrites the Explore fields of a dsttest.Options and drops
// StrictIdentity.
func (r *rewrite) optionsField(sel *ast.SelectorExpr, parent ast.Node, stack []ast.Node) {
	name := sel.Sel.Name
	if f, ok := exploreFields[name]; ok && unresolved(r, sel) {
		if as, ok := parent.(*ast.AssignStmt); ok && name == "ExploreBy" && as.Tok == token.ASSIGN && len(as.Lhs) == len(as.Rhs) {
			for i, l := range as.Lhs {
				if l == sel {
					r.replace(sel.Sel, "Explore.By")
					r.replace(as.Rhs[i], r.byValue(as.Rhs[i]))
					return
				}
			}
		}
		r.replace(sel.Sel, "Explore."+f)
		return
	}
	if name == "StrictIdentity" && unresolved(r, sel) {
		if as, ok := parent.(*ast.AssignStmt); ok && len(as.Lhs) == 1 && as.Lhs[0] == sel {
			r.deleteLine(as)
		}
		return
	}
	// Options.Explore was the run count: o.Explore used as a number is
	// o.Explore.Runs.
	if name == "Explore" {
		if _, ok := parent.(*ast.SelectorExpr); ok {
			return
		}
		if t := r.info.TypeOf(sel); t == nil || !strings.HasSuffix(t.String(), "dsttest.ExploreOptions") {
			return
		}
		stmt := enclosingStmt(stack)
		if stmt != nil && r.broken(stmt.Pos(), stmt.End()) {
			r.insert(sel.End(), ".Runs")
		}
	}
}

func enclosingStmt(stack []ast.Node) ast.Node {
	for i := len(stack) - 1; i >= 0; i-- {
		if s, ok := stack[i].(ast.Stmt); ok {
			return s
		}
	}
	return nil
}

// byValue is ExploreBy's comma-separated string as Explore.By's slice.
func (r *rewrite) byValue(e ast.Expr) string {
	if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING {
		s, err := strconv.Unquote(lit.Value)
		if err == nil {
			if s == "" {
				return "nil"
			}
			var q []string
			for _, p := range strings.Split(s, ",") {
				q = append(q, strconv.Quote(strings.TrimSpace(p)))
			}
			return "[]string{" + strings.Join(q, ", ") + "}"
		}
	}
	return r.stdImport("strings") + ".Split(" + r.src(e) + `, ",")`
}

// options rewrites a dsttest.Options literal's Explore fields into one
// Explore: dsttest.ExploreOptions{...} and drops StrictIdentity.
func (r *rewrite) options(lit *ast.CompositeLit) {
	n, tn := r.kitNamed(lit)
	if tn != "dsttest.Options" || n == nil {
		return
	}
	var parts []string
	var first ast.Expr
	var drop []*ast.KeyValueExpr
	for _, el := range lit.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			return
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok {
			continue
		}
		switch {
		case key.Name == "Explore":
			if t := r.info.TypeOf(kv.Value); t != nil && strings.HasSuffix(t.String(), "dsttest.ExploreOptions") {
				return // already new
			}
			parts = append(parts, "Runs: "+r.src(kv.Value))
		case key.Name == "ExploreBy":
			parts = append(parts, "By: "+r.byValue(kv.Value))
		case exploreFields[key.Name] != "":
			parts = append(parts, exploreFields[key.Name]+": "+r.src(kv.Value))
		case key.Name == "StrictIdentity":
		default:
			continue
		}
		if first == nil && key.Name != "StrictIdentity" {
			first = kv
		}
		drop = append(drop, kv)
	}
	if len(drop) == 0 {
		return
	}
	pkg := r.qualifier(lit)
	for _, kv := range drop {
		end := r.off(kv.End())
		// Take the comma after it too.
		rest := r.f.src[end:]
		i := 0
		for i < len(rest) && (rest[i] == ' ' || rest[i] == '\t') {
			i++
		}
		if i < len(rest) && rest[i] == ',' {
			end += i + 1
		}
		text := ""
		if kv == first {
			text = "Explore: " + pkg + "ExploreOptions{" + strings.Join(parts, ", ") + "},"
		}
		r.f.add(edit{r.off(kv.Pos()), end, text})
	}
}

// qualifier is "dsttest." as the file names the package of lit's type
// ("" inside dsttest).
func (r *rewrite) qualifier(lit *ast.CompositeLit) string {
	if r.p.Types.Path() == kit+"/dsttest" {
		return ""
	}
	return r.importName("dsttest") + "."
}

// deleteLine deletes a statement, with its line if it has the line to
// itself.
func (r *rewrite) deleteLine(n ast.Node) {
	start, end := r.off(n.Pos()), r.off(n.End())
	src := r.f.src
	s := start
	for s > 0 && (src[s-1] == ' ' || src[s-1] == '\t') {
		s--
	}
	if (s == 0 || src[s-1] == '\n') && end < len(src) && src[end] == '\n' {
		start, end = s, end+1
	}
	r.f.add(edit{start, end, ""})
}

// takeTB: a helper (a function or a method) of the module's own tests
// that takes a *testing.T, called with a *dsttest.T (h.T(check)) or with
// a testing.TB (a helper this rewrote passing its t on: upgrade's next
// pass, so a chain converts in one run), takes a testing.TB instead:
// every *testing.T is one, and so is the simulation's T. Only a function
// declared in a _test.go file is changed (test-side code; production code
// never takes a TB), and only where the call doesn't type-check. One that
// then uses what testing.TB lacks (Run, Parallel, Deadline) is left to
// the user, with a hint.
func (r *rewrite) takeTB(c *ast.CallExpr) {
	if !r.broken(c.Pos(), c.End()) {
		return
	}
	var fn *types.Func
	switch f := c.Fun.(type) {
	case *ast.Ident: // a function
		fn, _ = r.info.Uses[f].(*types.Func)
	case *ast.SelectorExpr: // a method (a function of another package is never the module's test file's)
		if sel, ok := r.info.Selections[f]; ok && sel.Kind() == types.MethodVal {
			fn, _ = sel.Obj().(*types.Func)
		}
	}
	if fn == nil || fn.Pkg() != r.p.Types {
		return
	}
	var decl *ast.FuncDecl
	var file *ast.File
	for _, f := range r.p.Syntax {
		if f.Pos() <= fn.Pos() && fn.Pos() < f.End() {
			file = f
			for _, d := range f.Decls {
				if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Pos() == fn.Pos() {
					decl = fd
				}
			}
		}
	}
	if decl == nil {
		return
	}
	name := r.fset.File(file.Pos()).Name()
	if !strings.HasSuffix(name, "_test.go") {
		return
	}
	var params []*ast.Field // one per parameter
	for _, fld := range decl.Type.Params.List {
		for range max(1, len(fld.Names)) {
			params = append(params, fld)
		}
	}
	for i, a := range c.Args {
		if i >= len(params) {
			break
		}
		// A *dsttest.T, or a testing.TB: a helper this rewrote passing its
		// t on (the next pass, so a chain of helpers converts in one run).
		if _, kt := r.kitNamed(a); kt != "dsttest.T" && types.TypeString(r.info.TypeOf(a), nil) != "testing.TB" {
			continue
		}
		fld := params[i]
		if types.TypeString(r.info.TypeOf(fld.Type), nil) != "*testing.T" {
			continue
		}
		f := r.ed.file(name)
		if f == nil {
			continue
		}
		start, end := r.fset.Position(fld.Type.Pos()).Offset, r.fset.Position(fld.Type.End()).Offset
		f.add(edit{start, end, strings.TrimSuffix(string(f.src[start:end]), ".T")[1:] + ".TB"})
		f.notes[r.fset.Position(decl.Pos()).Filename+":"+strconv.Itoa(r.fset.Position(decl.Pos()).Line)] =
			decl.Name.Name + " takes a testing.TB, not a *testing.T, so it can take h.T(check): a simulation's T fails the seed, and FailNow ends the simulated goroutine that calls it"
	}
}

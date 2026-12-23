package dstlint

import (
	"go/ast"
	"go/token"
	"go/types"
	"strings"

	"golang.org/x/tools/go/analysis"
)

// The rules for what the Go runtime gives a real process that one test
// process shared by every simulated process and seed can't.
const (
	ruleExit     = "exit"
	ruleIterPull = "iter-pull"
	ruleCgo      = "cgo"
	ruleGCTiming = "gc-timing"
	ruleProcess  = "process-state"
	ruleMapOrder = "map-order"
	ruleHidden   = "hidden-order"
)

const (
	exitAdvice = "it ends the whole test process (every parallel seed) with no seed or replay line, and os.Exit(0) can even pass; " +
		"return the error from start, or use w.Exit(code) (the process exits and its supervisor sees it)"
	panicAdvice = "a panic fails the run unless h.OnPanic classifies its value as fail-stop (a crash the system must survive): " +
		"make sure it does, or return the error"
	registryAdvice = "registers in a process-global registry outside init: every simulated process, and each restart, registers again " +
		"in the one test process (a panic on the second boot, or processes mixing their state); register once in init, or keep a registry per instance"
)

// registries are functions (and variables) that register in a
// process-global registry: fine in init, not in code a process runs at
// every boot.
var registries = map[string]map[string]bool{
	"expvar":   {"Publish": true, "NewInt": true, "NewFloat": true, "NewMap": true, "NewString": true},
	"net/http": {"Handle": true, "HandleFunc": true},
	"flag": {"Bool": true, "BoolVar": true, "Int": true, "IntVar": true, "Int64": true, "Int64Var": true, "Uint": true, "UintVar": true,
		"Uint64": true, "Uint64Var": true, "String": true, "StringVar": true, "Float64": true, "Float64Var": true, "Duration": true,
		"DurationVar": true, "Var": true, "Func": true, "BoolFunc": true, "TextVar": true},
	"github.com/prometheus/client_golang/prometheus": {"MustRegister": true, "Register": true, "DefaultRegisterer": true},
}

const promauto = "github.com/prometheus/client_golang/prometheus/promauto"

// fatalLoggers are logging packages whose Fatal functions and methods
// exit the process.
var fatalLoggers = map[string]bool{
	"k8s.io/klog": true, "k8s.io/klog/v2": true, "go.uber.org/zap": true, "github.com/sirupsen/logrus": true,
}

// runtimeRules reports, in f, what the Go runtime gives each real process
// that a simulation's one test process shares or can't reproduce
// ([flags-exit], [flags-iter-pull], [flags-cgo], [flags-gc-timing],
// [flags-process-state], [flags-map-order], [flags-hidden-order]).
func runtimeRules(pass *analysis.Pass, f *ast.File, worldFuncs map[types.Object]bool, report func(string) reporter) {
	if at := cgoFile(pass, f); at.IsValid() {
		report(ruleCgo)(at, "cgo in a simulated package: C code isn't simulated (its globals are one per test process, shared by every "+
			"simulated process and seed and kept across restarts; its threads and clock are real; a kill frees none of its memory); "+
			"keep C behind an interface the simulation fakes (site/reference/compatibility.md)")
	}
	isMain := pass.Pkg.Name() == "main"
	for _, d := range f.Decls {
		registering := false // a function other than init (and main in package main)
		if fd, ok := d.(*ast.FuncDecl); ok {
			registering = !(fd.Recv == nil && (fd.Name.Name == "init" || isMain && fd.Name.Name == "main"))
		}
		ast.Inspect(d, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				runtimeUse(pass, n.Sel, registering, report)
			case *ast.Ident:
				if dotImported(pass, f, n) {
					runtimeUse(pass, n, registering, report)
				}
			case *ast.RangeStmt:
				if t := pass.TypesInfo.TypeOf(n.X); t != nil {
					what := mapOrdered(pass, f, n.X, map[types.Object]bool{})
					if _, isMap := t.Underlying().(*types.Map); isMap {
						what = "a map"
					}
					if what == "" {
						return true
					}
					if makesWorldOp(pass, n.Body, worldFuncs) {
						report(ruleMapOrder)(n.Pos(), "range over %s makes World operations in map order, which Go randomizes, so a seed's runs differ: "+
							"range over sorted keys (slices.Sorted(maps.Keys(m)))", what)
					} else if call := effectCall(pass, n.Body); call != "" {
						report(ruleMapOrder)(n.Pos(), "range over %s calls %s, whose implementations may make World operations, in map order, which Go randomizes, so a seed's runs differ: "+
							"range over sorted keys (slices.Sorted(maps.Keys(m)))", what, call)
					}
				}
			case *ast.BinaryExpr:
				switch n.Op {
				case token.LSS, token.LEQ, token.GTR, token.GEQ:
					if addressOf(pass, n.X) || addressOf(pass, n.Y) {
						report(ruleHidden)(n.Pos(), "an ordering by address: addresses differ between runs, so the order does too; order by a stable key")
					}
				}
			}
			return true
		})
	}
}

// cgoFile returns where f imports "C", or NoPos. The go tool hands an
// analyzer a cgo file translated (its import "C" gone, //line directives
// pointing back at the original): such a file, in a package with cgo's
// generated runtime/cgo import, is reported at its package clause.
func cgoFile(pass *analysis.Pass, f *ast.File) token.Pos {
	for _, imp := range f.Imports {
		if strings.Trim(imp.Path.Value, `"`) == "C" {
			return imp.Pos()
		}
	}
	tf := pass.Fset.File(f.Pos())
	if tf == nil || pass.Fset.Position(f.Package).Filename == tf.Name() {
		return token.NoPos // not a translated file
	}
	for _, g := range pass.Files {
		for _, imp := range g.Imports {
			if strings.Trim(imp.Path.Value, `"`) == "runtime/cgo" {
				return f.Package
			}
		}
	}
	return token.NoPos
}

// runtimeUse reports id if it names a function (or registry) of the
// runtime rules.
func runtimeUse(pass *analysis.Pass, id *ast.Ident, registering bool, report func(string) reporter) {
	obj := pass.TypesInfo.Uses[id]
	if obj == nil || obj.Pkg() == nil {
		return
	}
	path, name := obj.Pkg().Path(), obj.Name()
	recv := ""
	if fn, ok := obj.(*types.Func); ok {
		if sig, _ := fn.Type().(*types.Signature); sig != nil && sig.Recv() != nil {
			recv = recvName(sig.Recv().Type())
		}
	} else if _, isVar := obj.(*types.Var); !isVar || obj.(*types.Var).IsField() {
		return
	}
	at := id.Pos()
	switch {
	case path == "os" && name == "Exit" && recv == "",
		path == "log" && strings.HasPrefix(name, "Fatal") && (recv == "" || recv == "Logger"),
		fatalLoggers[path] && (strings.HasPrefix(name, "Fatal") || path != "go.uber.org/zap" && strings.HasPrefix(name, "Exit")):
		report(ruleExit)(at, "%s %s", qualified(obj.Pkg().Name(), recv, name), exitAdvice)
	case path == "log" && strings.HasPrefix(name, "Panic") && (recv == "" || recv == "Logger"):
		report(ruleExit)(at, "%s panics: %s", qualified(obj.Pkg().Name(), recv, name), panicAdvice)
	case path == "iter" && (name == "Pull" || name == "Pull2"):
		report(ruleIterPull)(at, "iter.%s runs the sequence on a coroutine the World didn't start: a World operation there fails the run "+
			"(and dst.Current there is the real World); range over the sequence instead, or keep World operations out of it", name)
	case path == "runtime" && (name == "SetFinalizer" || name == "AddCleanup"), path == "weak" && name == "Make":
		report(ruleGCTiming)(at, "%s depends on when the collector runs, which other parallel seeds' allocations move: what it does happens "+
			"at a moment no seed decides, outside the World; close or release explicitly (site/guides/escapes.md)", qualified(obj.Pkg().Name(), recv, name))
	case registering && recv == "" && (registries[path][name] || path == promauto && strings.HasPrefix(name, "New")):
		report(ruleProcess)(at, "%s %s", qualified(obj.Pkg().Name(), recv, name), registryAdvice)
	case path == "sync" && recv == "Map" && name == "Range",
		path == "reflect" && recv == "Value" && (name == "MapRange" || name == "MapKeys"):
		report(ruleMapOrder)(at, "%s visits a map in an order that differs between runs of a seed: sort what it gives before acting on it", qualified(obj.Pkg().Name(), recv, name))
	case path == "hash/maphash" && name == "MakeSeed" && recv == "":
		report(ruleHidden)(at, "maphash.MakeSeed is random per process, so hashes (and what is ordered or sharded by them) differ between runs; "+
			"seed from the World (w.Rand()) with a fixed hash, or don't let the hash order anything observable")
	case path == "runtime" && name == "NumGoroutine":
		report(ruleHidden)(at, "runtime.NumGoroutine counts every parallel seed's goroutines (and those a killed process left): don't let it decide anything")
	}
}

func qualified(pkg, recv, name string) string {
	if recv != "" {
		return pkg + "." + recv + "." + name
	}
	return pkg + "." + name
}

// addressOf reports whether e is uintptr(unsafe.Pointer(...)): an address.
func addressOf(pass *analysis.Pass, e ast.Expr) bool {
	c, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok || len(c.Args) != 1 {
		return false
	}
	tv, ok := pass.TypesInfo.Types[c.Fun]
	if !ok || !tv.IsType() {
		return false
	}
	if b, ok := tv.Type.Underlying().(*types.Basic); !ok || b.Kind() != types.Uintptr {
		return false
	}
	at, _ := pass.TypesInfo.TypeOf(c.Args[0]).Underlying().(*types.Basic)
	return at != nil && at.Kind() == types.UnsafePointer
}

// worldReads are the World's methods, and dst's functions, that read
// without acting: in any order they give the same and change nothing.
var worldReads = map[string]bool{"Now": true, "Since": true, "Until": true, "FS": true, "Net": true,
	"Rand": true, "MathRand": true, "GOMAXPROCS": true, "NumCPU": true}

var dstReads = map[string]bool{"Logf": true, "Simulated": true, "OnlyDevice": true}

// worldOp reports whether call is a World operation: a function or
// method of package dst (but the reads: worldReads, dstReads), or a call
// given a *dst.World.
func worldOp(pass *analysis.Pass, call *ast.CallExpr) bool {
	if fn := callee(pass, call); fn != nil && fn.Pkg() != nil && fn.Pkg().Path() == dstPath {
		sig, _ := fn.Type().(*types.Signature)
		switch {
		case sig != nil && sig.Recv() != nil && recvName(sig.Recv().Type()) == "World":
			return !worldReads[fn.Name()]
		case sig != nil && sig.Recv() == nil:
			return !dstReads[fn.Name()]
		}
		return true
	}
	for _, a := range call.Args {
		if isWorldPtr(pass.TypesInfo.TypeOf(a)) {
			return true
		}
	}
	return false
}

func callee(pass *analysis.Pass, call *ast.CallExpr) *types.Func {
	switch f := ast.Unparen(call.Fun).(type) {
	case *ast.Ident:
		fn, _ := pass.TypesInfo.Uses[f].(*types.Func)
		return fn
	case *ast.SelectorExpr:
		fn, _ := pass.TypesInfo.Uses[f.Sel].(*types.Func)
		return fn
	case *ast.IndexExpr: // a generic function, instantiated
		return callee(pass, &ast.CallExpr{Fun: f.X})
	}
	return nil
}

// makesWorldOp reports whether n makes a World operation, directly or
// through a call to a function of the package that makes one.
func makesWorldOp(pass *analysis.Pass, n ast.Node, worldFuncs map[types.Object]bool) bool {
	found := false
	ast.Inspect(n, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok && !found {
			if worldOp(pass, c) {
				found = true
			} else if fn := callee(pass, c); fn != nil && (worldFuncs[fn.Origin()] || viaInterface(pass, fn, worldFuncs)) {
				found = true
			}
		}
		return !found
	})
	return found
}

// effectCall names a call in n made for its effect (it returns nothing, or
// only an error) on an interface the package declares, or "": what
// implements it, in whatever package, is likely simulated code too.
func effectCall(pass *analysis.Pass, n ast.Node) string {
	found := ""
	ast.Inspect(n, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok || found != "" {
			return found == ""
		}
		sel, ok := ast.Unparen(c.Fun).(*ast.SelectorExpr)
		if !ok {
			return true
		}
		named, ok := types.Unalias(pass.TypesInfo.TypeOf(sel.X)).(*types.Named)
		if !ok || named.Obj().Pkg() != pass.Pkg || !types.IsInterface(named) {
			return true
		}
		fn := callee(pass, c)
		if fn == nil {
			return true
		}
		switch res := fn.Signature().Results(); {
		case res.Len() == 0, res.Len() == 1 && types.Identical(res.At(0).Type(), types.Universe.Lookup("error").Type()):
			found = named.Obj().Name() + "." + fn.Name()
		}
		return found == ""
	})
	return found
}

// viaInterface reports whether fn is an interface's method that a type of
// the package implements with one that makes a World operation.
func viaInterface(pass *analysis.Pass, fn *types.Func, worldFuncs map[types.Object]bool) bool {
	recv := fn.Signature().Recv()
	if recv == nil {
		return false
	}
	iface, ok := recv.Type().Underlying().(*types.Interface)
	if !ok {
		return false
	}
	for o := range worldFuncs {
		m, ok := o.(*types.Func)
		if !ok || m.Name() != fn.Name() || m.Signature().Recv() == nil {
			continue
		}
		t := m.Signature().Recv().Type()
		if p, ok := t.(*types.Pointer); ok {
			t = p.Elem()
		}
		if types.Implements(types.NewPointer(t), iface) {
			return true
		}
		// A type of the package that embeds t has the method too.
		for _, name := range pass.Pkg.Scope().Names() {
			tn, ok := pass.Pkg.Scope().Lookup(name).(*types.TypeName)
			if !ok || types.IsInterface(tn.Type()) || !types.Implements(types.NewPointer(tn.Type()), iface) {
				continue
			}
			if got, _, _ := types.LookupFieldOrMethod(tn.Type(), true, pass.Pkg, fn.Name()); got == o {
				return true
			}
		}
	}
	return false
}

// worldFuncs are the package's functions and methods that make a World
// operation, directly or through one another (a fixed point).
func worldFuncs(pass *analysis.Pass) map[types.Object]bool {
	bodies := map[types.Object]*ast.BlockStmt{}
	for _, f := range pass.Files {
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Body != nil {
				if obj := pass.TypesInfo.Defs[fd.Name]; obj != nil {
					bodies[obj] = fd.Body
				}
			}
		}
	}
	set := map[types.Object]bool{}
	for changed := true; changed; {
		changed = false
		for obj, body := range bodies {
			if !set[obj] && makesWorldOp(pass, body, set) {
				set[obj], changed = true, true
			}
		}
	}
	return set
}

// mapOrdered names the maps function (maps.Keys, Values or All) whose
// order e's elements come in, or "": the call itself, slices.Collect or
// AppendSeq of it, or a variable f sets from one, or appends to in a range
// over one or over a map, and never hands to a sort.
func mapOrdered(pass *analysis.Pass, f *ast.File, e ast.Expr, seen map[types.Object]bool) string {
	switch x := ast.Unparen(e).(type) {
	case *ast.CallExpr:
		fn := callee(pass, x)
		if fn == nil || fn.Pkg() == nil {
			return ""
		}
		switch path, name := fn.Pkg().Path(), fn.Name(); {
		case path == "maps" && (name == "Keys" || name == "Values" || name == "All"):
			return "maps." + name
		case path == "slices" && name == "Collect" && len(x.Args) == 1:
			return mapOrdered(pass, f, x.Args[0], seen)
		case path == "slices" && name == "AppendSeq" && len(x.Args) == 2:
			return mapOrdered(pass, f, x.Args[1], seen)
		}
	case *ast.Ident:
		v, ok := pass.TypesInfo.Uses[x].(*types.Var)
		if !ok || seen[v] || sortedSomewhere(pass, f, v) {
			return ""
		}
		seen[v] = true
		what := ""
		set := func(lhs, rhs ast.Expr) {
			if id, ok := lhs.(*ast.Ident); ok && what == "" && pass.TypesInfo.ObjectOf(id) == v {
				what = mapOrdered(pass, f, rhs, seen)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.AssignStmt:
				if len(n.Lhs) == len(n.Rhs) {
					for i := range n.Lhs {
						set(n.Lhs[i], n.Rhs[i])
					}
				}
			case *ast.ValueSpec:
				if len(n.Names) == len(n.Values) {
					for i := range n.Names {
						set(n.Names[i], n.Values[i])
					}
				}
			case *ast.RangeStmt:
				if what == "" && appendsTo(pass, n.Body, v) {
					if t := pass.TypesInfo.TypeOf(n.X); t != nil {
						if _, isMap := t.Underlying().(*types.Map); isMap {
							what = v.Name() + " (filled by a range over a map)"
						} else {
							what = mapOrdered(pass, f, n.X, seen)
						}
					}
				}
			}
			return what == ""
		})
		return what
	}
	return ""
}

// appendsTo reports whether body appends something other than constants to
// v.
func appendsTo(pass *analysis.Pass, body *ast.BlockStmt, v *types.Var) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok || found || len(c.Args) < 2 {
			return !found
		}
		fn, ok := ast.Unparen(c.Fun).(*ast.Ident)
		if !ok || pass.TypesInfo.Uses[fn] != types.Universe.Lookup("append") {
			return true
		}
		if to, ok := ast.Unparen(c.Args[0]).(*ast.Ident); !ok || pass.TypesInfo.Uses[to] != v {
			return true
		}
		for _, a := range c.Args[1:] {
			found = found || pass.TypesInfo.Types[a].Value == nil
		}
		return !found
	})
	return found
}

// sortedSomewhere reports whether f hands v to a sort: a function of
// package sort or slices, or one with "sort" in its name.
func sortedSomewhere(pass *analysis.Pass, f *ast.File, v *types.Var) bool {
	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok || found {
			return !found
		}
		fn := callee(pass, c)
		if fn == nil || fn.Pkg() == nil {
			return true
		}
		path, name := fn.Pkg().Path(), strings.ToLower(fn.Name())
		if !(path == "sort" && !strings.HasPrefix(name, "search") || strings.Contains(name, "sort")) {
			return true
		}
		for _, a := range c.Args {
			ast.Inspect(a, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok && pass.TypesInfo.Uses[id] == v {
					found = true
				}
				return !found
			})
		}
		return !found
	})
	return found
}

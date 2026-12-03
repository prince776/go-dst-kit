package dstlint

import (
	"go/ast"
	"go/token"
	"go/types"
	"strings"

	"golang.org/x/tools/go/analysis"
)

const (
	ruleSetupState = "setup-state"
	dsttestPath    = "github.com/prince776/go-dst-kit/dsttest"
)

// setupState reports, in f (a _test.go file), a setup function given to
// dsttest's Run, Sweep, Explore or Plants (or a Runner's Run) that writes a
// variable declared outside it which the calling function reads after the
// run ([flags-setup-state]): a sweep runs its seeds in worker processes,
// so the write stays in the worker and the test reads the value it
// started with. The setup may be a function literal, a function of the
// package, a local variable holding a literal, or what a factory (a local
// literal or a function of the package) returns; a write may be made
// through a pointer (or map) the setup hands a function of the package
// that writes through it, at any depth (writers).
func setupState(pass *analysis.Pass, f *ast.File, writers map[*types.Func]writeSet, report reporter) {
	var stack []ast.Node
	ast.Inspect(f, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		stack = append(stack, n)
		call, ok := n.(*ast.CallExpr)
		if !ok || !runsSeeds(pass, call) {
			return true
		}
		encl := enclosingBody(stack)
		if encl == nil {
			return true
		}
		for _, a := range call.Args {
			if !isSetup(pass.TypesInfo.TypeOf(a)) {
				continue
			}
			for _, st := range resolveSetups(pass, encl, a, 0) {
				check := func(body ast.Node, outside func(v *types.Var) bool) {
					setupWrites(pass, body, writers, func(id *ast.Ident, at token.Pos, _ bool) {
						v, ok := pass.TypesInfo.Uses[id].(*types.Var)
						if !ok || v.IsField() || !outside(v) || !readAfter(pass, encl, call, v) && !readElsewhere(pass, encl, v) {
							return
						}
						report(at, "the setup writes %s, declared outside it, and the test reads it after the run: a sweep runs seeds in worker processes, "+
							"where the write stays, so what the test reads is the value it started with; report per-run observations with "+
							"h.Note(key, value) and read them from the report (rep.Notes(key), dsttest.NotesOf, dsttest.SumNotes), or use h.Count, or check inside the run", v.Name())
					})
				}
				check(st.body, st.outside)
				// And the writes of the test's own helpers the setup calls
				// (note := func(...) { bad = append(bad, ...) }): they run
				// in the worker with it.
				for _, lit := range calledLits(pass, encl, st.body) {
					check(lit.Body, func(v *types.Var) bool {
						return st.outside(v) && (v.Pos() < lit.Pos() || v.Pos() >= lit.End())
					})
				}
			}
		}
		return true
	})
}

// enclosingBody is the body of the innermost function in stack.
func enclosingBody(stack []ast.Node) *ast.BlockStmt {
	for i := len(stack) - 1; i >= 0; i-- {
		switch fn := stack[i].(type) {
		case *ast.FuncLit:
			return fn.Body
		case *ast.FuncDecl:
			return fn.Body
		}
	}
	return nil
}

// A setupFn is a setup's body, and which variables are declared outside
// it.
type setupFn struct {
	body    ast.Node
	outside func(v *types.Var) bool
}

// resolveSetups finds the setup functions e (in encl) can be.
func resolveSetups(pass *analysis.Pass, encl *ast.BlockStmt, e ast.Expr, depth int) []setupFn {
	if depth > 3 {
		return nil
	}
	switch e := ast.Unparen(e).(type) {
	case *ast.FuncLit:
		return []setupFn{{e.Body, func(v *types.Var) bool { return v.Pos() < e.Pos() || v.Pos() >= e.End() }}}
	case *ast.Ident, *ast.SelectorExpr:
		switch obj := pass.TypesInfo.Uses[selOrIdent(e)].(type) {
		case *types.Func:
			if body := funcBody(pass, obj); body != nil && obj.Pkg() == pass.Pkg {
				return []setupFn{{body, func(v *types.Var) bool { return v.Parent() == pass.Pkg.Scope() }}}
			}
		case *types.Var:
			var out []setupFn
			for _, lit := range assignedLits(pass, encl, obj) {
				out = append(out, resolveSetups(pass, encl, lit, depth+1)...)
			}
			return out
		}
	case *ast.CallExpr: // a factory: the setups it returns
		var bodies []*ast.BlockStmt
		switch fn := ast.Unparen(e.Fun).(type) {
		case *ast.FuncLit:
			bodies = append(bodies, fn.Body)
		case *ast.Ident, *ast.SelectorExpr:
			switch obj := pass.TypesInfo.Uses[selOrIdent(fn)].(type) {
			case *types.Func:
				if obj.Pkg() == pass.Pkg {
					if b := funcBody(pass, obj); b != nil {
						bodies = append(bodies, b)
					}
				}
			case *types.Var:
				for _, lit := range assignedLits(pass, encl, obj) {
					bodies = append(bodies, lit.Body)
				}
			}
		}
		var out []setupFn
		for _, b := range bodies {
			for _, r := range returned(b) {
				out = append(out, resolveSetups(pass, b, r, depth+1)...)
			}
		}
		return out
	}
	return nil
}

// calledLits are the function literals of encl, outside body, that body
// calls through the local variables holding them, directly or through
// one another: the test's helper closures a setup uses.
func calledLits(pass *analysis.Pass, encl *ast.BlockStmt, body ast.Node) []*ast.FuncLit {
	var out []*ast.FuncLit
	seen := map[*ast.FuncLit]bool{}
	var visit func(n ast.Node)
	visit = func(n ast.Node) {
		ast.Inspect(n, func(c ast.Node) bool {
			call, ok := c.(*ast.CallExpr)
			if !ok {
				return true
			}
			id, ok := ast.Unparen(call.Fun).(*ast.Ident)
			if !ok {
				return true
			}
			v, ok := pass.TypesInfo.Uses[id].(*types.Var)
			if !ok {
				return true
			}
			for _, lit := range assignedLits(pass, encl, v) {
				if seen[lit] || lit.Pos() >= body.Pos() && lit.End() <= body.End() {
					continue // inside the setup: its writes are the setup's
				}
				seen[lit] = true
				out = append(out, lit)
				visit(lit.Body)
			}
			return true
		})
	}
	visit(body)
	return out
}

// assignedLits are the function literals assigned to v in encl.
func assignedLits(pass *analysis.Pass, encl *ast.BlockStmt, v *types.Var) []*ast.FuncLit {
	var lits []*ast.FuncLit
	ast.Inspect(encl, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			if len(n.Lhs) == len(n.Rhs) {
				for i, l := range n.Lhs {
					if id, ok := l.(*ast.Ident); ok && (pass.TypesInfo.Defs[id] == v || pass.TypesInfo.Uses[id] == v) {
						if lit, ok := ast.Unparen(n.Rhs[i]).(*ast.FuncLit); ok {
							lits = append(lits, lit)
						}
					}
				}
			}
		case *ast.ValueSpec:
			if len(n.Names) == len(n.Values) {
				for i, id := range n.Names {
					if lit, ok := ast.Unparen(n.Values[i]).(*ast.FuncLit); ok && pass.TypesInfo.Defs[id] == v {
						lits = append(lits, lit)
					}
				}
			}
		}
		return true
	})
	return lits
}

// returned are the results body's return statements give (not those of
// literals inside it).
func returned(body *ast.BlockStmt) []ast.Expr {
	var out []ast.Expr
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt:
			out = append(out, n.Results...)
		}
		return true
	})
	return out
}

// isRead reports whether the identifier on top of stack is read: not
// the bare target of an assignment or increment.
func isRead(stack []ast.Node) bool {
	id := stack[len(stack)-1]
	switch p := stack[len(stack)-2].(type) {
	case *ast.AssignStmt:
		for _, l := range p.Lhs {
			if l == id {
				return false
			}
		}
	case *ast.IncDecStmt:
		return p.X != id
	}
	return true
}

// readElsewhere reports whether a package-level v is read in the
// package's _test.go files outside encl: another test may assert on it.
// (The package's own code reading it, a hook a setup sets, runs in the
// worker with the write.)
func readElsewhere(pass *analysis.Pass, encl *ast.BlockStmt, v *types.Var) bool {
	if v.Parent() != pass.Pkg.Scope() {
		return false
	}
	found := false
	for _, f := range pass.Files {
		if !strings.HasSuffix(pass.Fset.Position(f.Pos()).Filename, "_test.go") {
			continue
		}
		var stack []ast.Node
		ast.Inspect(f, func(n ast.Node) bool {
			if found {
				return false
			}
			if n == nil {
				stack = stack[:len(stack)-1]
				return true
			}
			if n == ast.Node(encl) {
				return false
			}
			stack = append(stack, n)
			if id, ok := n.(*ast.Ident); ok && pass.TypesInfo.Uses[id] == v && isRead(stack) {
				found = true
			}
			return true
		})
	}
	return found
}

// readAfter reports whether encl reads v after call: at a later position,
// in a deferred call, or in a loop that also makes call (its next turn).
// An assignment or increment of v is not a read.
func readAfter(pass *analysis.Pass, encl *ast.BlockStmt, call *ast.CallExpr, v *types.Var) bool {
	var stack []ast.Node
	found := false
	ast.Inspect(encl, func(n ast.Node) bool {
		if found {
			return false
		}
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		stack = append(stack, n)
		id, ok := n.(*ast.Ident)
		if !ok || pass.TypesInfo.Uses[id] != v || id.Pos() >= call.Pos() && id.Pos() < call.End() {
			return true
		}
		if !isRead(stack) {
			return true
		}
		if id.Pos() >= call.End() {
			found = true
		}
		for _, a := range stack {
			switch a := a.(type) {
			case *ast.DeferStmt:
				found = true
			case *ast.ForStmt, *ast.RangeStmt:
				if a.Pos() <= call.Pos() && call.End() <= a.End() {
					found = true
				}
			}
		}
		return true
	})
	return found
}

// runsSeeds reports whether call is dsttest's Run, Sweep, Explore or Plants, or
// the Run method of a dsttest Runner.
func runsSeeds(pass *analysis.Pass, call *ast.CallExpr) bool {
	fn := callee(pass, call)
	if fn == nil || fn.Pkg() == nil || fn.Pkg().Path() != dsttestPath {
		return false
	}
	sig, _ := fn.Type().(*types.Signature)
	if sig == nil {
		return false
	}
	if sig.Recv() != nil {
		return fn.Name() == "Run" && recvName(sig.Recv().Type()) == "Runner"
	}
	switch fn.Name() {
	case "Run", "Sweep", "Explore", "Plants":
		return true
	}
	return false
}

// isSetup reports whether t is func(*dsttest.Harness).
func isSetup(t types.Type) bool {
	sig, ok := t.(*types.Signature)
	if !ok || t == nil || sig.Params().Len() != 1 || sig.Results().Len() != 0 {
		return false
	}
	return isNamed(sig.Params().At(0).Type(), dsttestPath, "Harness")
}

func selOrIdent(e ast.Expr) *ast.Ident {
	if s, ok := e.(*ast.SelectorExpr); ok {
		return s.Sel
	}
	return e.(*ast.Ident)
}

// funcBody is the body of fn, declared in the package.
func funcBody(pass *analysis.Pass, fn *types.Func) *ast.BlockStmt {
	for _, f := range pass.Files {
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && pass.TypesInfo.Defs[fd.Name] == fn {
				return fd.Body
			}
		}
	}
	return nil
}

// A writeSet is which of a function's parameters it writes through:
// indexes, and -1 for the receiver.
type writeSet map[int]bool

// writers finds the package's functions and methods that write through
// a pointer or map parameter (or receiver): directly, through a method
// that changes it (sync/atomic, sync.Map), or by handing it to another
// such function (a fixed point).
func writers(pass *analysis.Pass) map[*types.Func]writeSet {
	type decl struct {
		fn     *types.Func
		body   *ast.BlockStmt
		params map[*types.Var]int
	}
	var decls []decl
	for _, f := range pass.Files {
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			fn, _ := pass.TypesInfo.Defs[fd.Name].(*types.Func)
			if fn == nil {
				continue
			}
			sig := fn.Type().(*types.Signature)
			params := map[*types.Var]int{}
			if sig.Recv() != nil && sharesMemory(sig.Recv().Type()) {
				params[sig.Recv()] = -1
			}
			for i := 0; i < sig.Params().Len(); i++ {
				p := sig.Params().At(i)
				t := p.Type()
				if sl, ok := t.(*types.Slice); ok && sig.Variadic() && i == sig.Params().Len()-1 {
					t = sl.Elem() // ptrs ...*T: each argument
				}
				if sharesMemory(t) {
					params[p] = i
				}
			}
			if len(params) > 0 {
				decls = append(decls, decl{fn, fd.Body, params})
			}
		}
	}
	set := map[*types.Func]writeSet{}
	for changed := true; changed; {
		changed = false
		for _, d := range decls {
			setupWrites(pass, d.body, set, func(id *ast.Ident, _ token.Pos, rebound bool) {
				v, _ := pass.TypesInfo.Uses[id].(*types.Var)
				if rebound {
					return // the parameter itself, not what it points to
				}
				i, isParam := d.params[v]
				if !isParam || set[d.fn][i] {
					return
				}
				if set[d.fn] == nil {
					set[d.fn] = writeSet{}
				}
				set[d.fn][i], changed = true, true
			})
		}
	}
	return set
}

// sharesMemory reports whether a value of type t, passed, lets the
// callee change the caller's variable: a pointer or a map.
func sharesMemory(t types.Type) bool {
	switch t.Underlying().(type) {
	case *types.Pointer, *types.Map:
		return true
	}
	return false
}

// setupWrites calls written for each variable n writes: assigns,
// increments, appends to (by assigning), sets an element or field of,
// deletes from or clears; changes through sync/atomic (a value's
// methods, or the functions given its address) or a sync.Map's writing
// methods; or hands (its address, or itself if a pointer or map) to a
// function of the package that writes through it (writers).
//
// rebound is true when the write assigns (or increments) the variable
// itself, not something it points to: for a pointer parameter, that is
// no write through it.
func setupWrites(pass *analysis.Pass, n ast.Node, writers map[*types.Func]writeSet, written func(id *ast.Ident, at token.Pos, rebound bool)) {
	note := func(e ast.Expr, at token.Pos) {
		if u, ok := ast.Unparen(e).(*ast.UnaryExpr); ok && u.Op == token.AND {
			e = u.X
		}
		if id := root(pass, e); id != nil {
			written(id, at, false)
		}
	}
	assigned := func(e ast.Expr, at token.Pos) {
		if id, ok := ast.Unparen(e).(*ast.Ident); ok {
			written(id, at, true)
			return
		}
		note(e, at)
	}
	ast.Inspect(n, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			if n.Tok != token.DEFINE {
				for _, l := range n.Lhs {
					assigned(l, n.Pos())
				}
			}
		case *ast.IncDecStmt:
			assigned(n.X, n.Pos())
		case *ast.CallExpr:
			if id, ok := n.Fun.(*ast.Ident); ok && (id.Name == "delete" || id.Name == "clear") && len(n.Args) > 0 {
				if _, builtin := pass.TypesInfo.Uses[id].(*types.Builtin); builtin {
					note(n.Args[0], n.Pos())
				}
			}
			if sel, ok := n.Fun.(*ast.SelectorExpr); ok && mutatingMethod(pass, sel) {
				note(sel.X, n.Pos())
			}
			fn := callee(pass, n)
			if fn == nil {
				break
			}
			if fn.Pkg() != nil && fn.Pkg().Path() == "sync/atomic" && len(n.Args) > 0 {
				if u, ok := ast.Unparen(n.Args[0]).(*ast.UnaryExpr); ok && u.Op == token.AND && !strings.HasPrefix(fn.Name(), "Load") {
					note(u.X, n.Pos())
				}
			}
			sig, _ := fn.Type().(*types.Signature)
			for i := range writers[fn.Origin()] {
				switch {
				case i == -1:
					if sel, ok := ast.Unparen(n.Fun).(*ast.SelectorExpr); ok {
						note(sel.X, n.Pos())
					}
				case sig != nil && sig.Variadic() && i == sig.Params().Len()-1 && !n.Ellipsis.IsValid():
					for _, a := range n.Args[min(i, len(n.Args)):] {
						note(a, n.Pos())
					}
				case i < len(n.Args):
					note(n.Args[i], n.Pos())
				}
			}
		}
		return true
	})
}

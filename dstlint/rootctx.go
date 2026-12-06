package dstlint

import (
	"go/ast"
	"go/types"
	"strings"

	"golang.org/x/tools/go/analysis"
)

// rootContext reports [flags-root-context]: in the non-test files of a
// simulated package (the function main of package main excepted: nothing
// hands it a context), a context.Background or context.TODO call in a
// function that has a context.Context parameter or a World at hand (a
// parameter, the receiver or a local, by up to three field selections).
// A fresh root context there is most likely where the context the code
// was given should flow instead: it carries no World (dst.FromContext
// falls back, and the run warns), and nothing the caller set on its
// context (a deadline, a value, cancellation) reaches it. It also
// reports [flags-from-context]: a dst.FromContext call where a World is
// at hand in the function (a parameter or the receiver, by up to three
// field selections): the World at hand is the one to use (a context
// carrying another World fails the run as misuse); FromContext is for
// code that holds none, and its lookup is the small cost
// [from-context-real-cost] lets that code pay instead.

func rootContext(pass *analysis.Pass, f *ast.File, report func(string) reporter) {
	if strings.HasSuffix(pass.Fset.Position(f.Pos()).Filename, "_test.go") {
		return
	}
	rc, fc := report(ruleRootContext), report(ruleFromContext)
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Body == nil {
			continue
		}
		if pass.Pkg.Name() == "main" && fd.Recv == nil && fd.Name.Name == "main" {
			continue // main is the root: nothing hands it a context
		}
		ctxParam := ""
		roots := map[types.Object]string{}
		var order []types.Object
		consider := func(id *ast.Ident) {
			if id == nil || id.Name == "_" {
				return
			}
			v, ok := pass.TypesInfo.Defs[id].(*types.Var)
			if !ok {
				return
			}
			if _, seen := roots[v]; seen {
				return
			}
			if p := reach(pass.Pkg, id.Name, v.Type(), reachDepth); p != "" {
				roots[v] = p
				order = append(order, v)
			}
		}
		for _, fl := range []*ast.FieldList{fd.Recv, fd.Type.Params} {
			if fl == nil {
				continue
			}
			for _, fld := range fl.List {
				if isCtxType(pass.TypesInfo.TypeOf(fld.Type)) {
					for _, n := range fld.Names {
						if n.Name != "_" {
							ctxParam = n.Name
						}
					}
				}
				for _, n := range fld.Names {
					consider(n)
				}
			}
		}
		if ctxParam == "" && len(order) == 0 {
			continue // neither a context nor a World in reach: nothing better to suggest
		}
		atHand := ""
		if len(order) > 0 {
			atHand = roots[order[0]]
		}
		// A root context handed to a kit context constructor (given the
		// World explicitly, and the new context carries it) is the
		// constructor pattern, not this mistake: their arguments are out.
		// Locals a statement declares are not walked: the reach is the
		// receiver and the parameters only, which is cheap.
		kitParent := map[*ast.CallExpr]bool{}
		for _, arg := range kitCtxArgs(pass, fd.Body) {
			kitParent[arg] = true
		}
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || kitParent[call] {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			fn, ok := pass.TypesInfo.Uses[sel.Sel].(*types.Func)
			if !ok || fn.Pkg() == nil {
				return true
			}
			switch {
			case len(call.Args) == 0 && fn.Pkg().Path() == "context" && (fn.Name() == "Background" || fn.Name() == "TODO"):
				if ctxParam != "" {
					rc(call.Pos(), "a fresh %s where the context the code was given (%s) is at hand carries no World and none of its values, deadline or cancellation; derive the context from %s, or make it with dst.WithWorld(%s(), %s)",
						fn.Name()+"()", ctxParam, ctxParam, fn.Name(), orWorld(atHand, ctxParam))
				} else {
					rc(call.Pos(), "a fresh %s where a World (%s) is at hand carries no World; make it with dst.WithWorld(%s(), %s), or derive it from the context the code was given",
						fn.Name()+"()", atHand, fn.Name(), atHand)
				}
			case len(call.Args) == 1 && fn.Pkg().Path() == dstPath && fn.Name() == "FromContext":
				if atHand != "" {
					fc(call.Pos(), "dst.FromContext where a World (%s) is at hand: use it (a context carrying another World fails the run as misuse; FromContext is for code that holds none)", atHand)
				}
			}
			return true
		})
	}
}

// orWorld is the World expression a root-context fix suggests: the World
// at hand, or dst.FromContext of the context parameter when that is all
// there is.
func orWorld(atHand, ctxParam string) string {
	if atHand != "" {
		return atHand
	}
	return "dst.FromContext(" + ctxParam + ")"
}

// isCtxType reports whether t is context.Context.
func isCtxType(t types.Type) bool {
	n, ok := t.(*types.Named)
	return ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == "context" && n.Obj().Name() == "Context"
}

// kitCtxArgs are the context arguments of the calls in body of the
// kit context constructors that are given their World explicitly
// (dst.WithCancel, WithTimeout, WithDeadline and their Cause variants,
// dst.NotifyContext, dst.WithWorld): a root context there becomes a
// context carrying that World.
func kitCtxArgs(pass *analysis.Pass, body *ast.BlockStmt) []*ast.CallExpr {
	var out []*ast.CallExpr
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		fn, ok := pass.TypesInfo.Uses[sel.Sel].(*types.Func)
		if !ok || fn.Pkg() == nil || !kitCtxCtor[fn.Pkg().Path()+"."+fn.Name()] {
			return true
		}
		for _, a := range call.Args {
			if c, ok := a.(*ast.CallExpr); ok {
				out = append(out, c)
			}
		}
		return true
	})
	return out
}

// kitCtxCtor names, by package path and name, the context constructors
// a root context flows through into a context carrying a World: the kit
// constructors given their World explicitly (WithCancel, WithTimeout,
// WithDeadline and their Cause variants, NotifyContext, WithWorld), and
// signal.NotifyContext, whose line the escape rule already owns.
var kitCtxCtor = map[string]bool{
	"github.com/prince776/go-dst-kit/dst.WithCancel":        true,
	"github.com/prince776/go-dst-kit/dst.WithCancelCause":   true,
	"github.com/prince776/go-dst-kit/dst.WithTimeout":       true,
	"github.com/prince776/go-dst-kit/dst.WithTimeoutCause":  true,
	"github.com/prince776/go-dst-kit/dst.WithDeadline":      true,
	"github.com/prince776/go-dst-kit/dst.WithDeadlineCause": true,
	"github.com/prince776/go-dst-kit/dst.NotifyContext":     true,
	"github.com/prince776/go-dst-kit/dst.WithWorld":         true,
	"os/signal.NotifyContext":                               true,
}

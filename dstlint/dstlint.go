// Package dstlint is an analyzer that finds code in simulated packages
// that would escape the World: raw goroutines, channels, select, the
// clock, sync primitives that wait, context timers, global randomness, and
// the os, os/exec, net (dialing, listening and name resolution), net/http
// (servers, clients and transports, httptest) and gRPC entry points.
//
// A package is simulated code, and checked, when one of its non-test
// files imports dst, or when any of its files has the comment
//
//	//dst:simulated
//
// A //dst:real comment in any of its files opts it out (a package that
// imports dst only to wire up the real World, say). cmd/dstlint says so
// when none of the packages it was given is in scope.
//
// Every use of dst.Current (the calling goroutine's World) is reported
// in every package, opted in or not: it is a last resort, for leaf code
// that no World can reach. Excuse each use with //dst:ok and the reason.
//
// Each report names its rule, in brackets at the end of the message:
//
//   - escape: a construct or library entry point that escapes the World
//   - dst-current: a use of dst.Current
//   - context-watcher: a goroutine started outside the World that waits on a context
//   - real-clock: a library method that reads the real clock
//   - global-primitive: a package-level waiting primitive
//   - pooled-world-value: a pooled value holding a World's channel or timer
//   - now-sub: a comparison of a World's Now with a monotonic time
//   - unset-world: a struct literal leaving its World unset
//   - atomic: sync/atomic, where dst's typed atomics would be explored
//   - step-result: dst.Step's error thrown away
//   - global-mutable: a package-level variable written outside init
//   - exit: os.Exit, log.Fatal and loggers' Fatal (and log.Panic), which
//     end every seed of the test process
//   - iter-pull: iter.Pull, whose coroutine the World didn't start
//   - cgo: import "C", which no simulation reaches
//   - gc-timing: finalizers, cleanups and weak pointers, which run when
//     the collector decides
//   - process-state: the pid, hostname and environment, and
//     process-wide registries written outside init
//   - map-order: World operations in map order, sync.Map.Range and
//     reflect's map iteration
//   - hidden-order: maphash.MakeSeed, runtime.NumGoroutine and ordering
//     by address
//   - setup-state: in a _test.go file, a setup that writes a variable
//     declared outside it, a write a sweep's worker process keeps
//   - run-order: in a _test.go file, a run inside a range over a map,
//     whose order a sweep's worker can't match
//   - real-world: realworld.Default or New outside main, which in a
//     simulation silently runs the real World
//   - root-context: a fresh root context (context.Background, TODO) where
//     the context the code was given, or a World, is at hand
//   - from-context: dst.FromContext where a World is already at hand
//
// A line is excused with a comment giving the reason, at the end of the
// line, or alone on the line above:
//
//	mu.Lock() //dst:ok guards a cache no goroutine waits on
//
//	//dst:ok now-sub: a log line's age, not a timeout
//	age := start.Sub(parsed)
//
// A plain reason excuses every rule on that line; "rule[,rule]: reason"
// excuses only the rules named. A reason that starts with any word and a
// colon reads as rules (an unknown one is reported): write
// //dst:ok: Note: ... to excuse every rule with such a reason. The -disable flag
// (-disable=now-sub,unset-world) turns rules off for the whole run, and
// the -only flag (-only=escape,real-clock) runs just the rules named, to
// adopt one rule at a time. With both, -only chooses the rules and
// -disable takes away from them: a rule named by both is off. A broken
// //dst:ok (no reason, an unknown rule) is reported whatever the flags.
//
// Run it with `go run github.com/prince776/go-dst-kit/dstlint/cmd/dstlint@latest ./...`
// or as a go vet tool.
//
// Verified:
//   - [flags-escapes] Every construct in the escape list is reported, with
//     its World replacement, in an opted-in package, including a name
//     reached through a dot import (the dot import itself is reported).
//     An http.Client literal without a Transport or with a Timeout, and
//     any http.Transport literal, are reported (the real network and real
//     timers); a declaration of type *http.Client is not. So are an
//     httputil.ReverseProxy without a Transport, and
//     NewSingleHostReverseProxy unless the file then sets one.
//   - [server-advice] (*http.Server).Serve, ListenAndServe, ServeTLS and
//     ListenAndServeTLS are reported in an opted-in package, with advice
//     that keeps the server's timeouts and Shutdown in production
//     (dsthttp.Serve in simulation; excuse the production path); the
//     http.Server type itself is not reported.
//   - [respects-opt-in] A package is reported only when it is in scope
//     (internal/scope: a non-test file imports dst, or a file says
//     //dst:simulated, and none says //dst:real), except for dst.Current.
//   - [real-world-tests-unchecked] In a simulated package, a _test.go
//     file is checked when it imports a go-dst-kit package, except one
//     that imports realworld and not dsttest: a test of the package on
//     the real World, which nothing simulated runs (a helper simulations
//     call belongs in a file that doesn't build the real World).
//   - [says-scope] -scope prints, for each package, whether it is
//     checked and why (//dst:real, //dst:simulated, a non-test file
//     importing dst, or none); cmd/dstlint says on standard error when
//     none of the packages it was given is in scope.
//   - [flags-atomic] In a simulated package, sync/atomic's functions and
//     types are reported (rule atomic), with dst's typed atomic to use:
//     they take no scheduling point, so a race across them is never
//     explored.
//   - [flags-step-result] A call of dst.Step whose result is thrown away
//     (a statement, assigned to _, deferred or started with go) is
//     reported (rule step-result): a stopped call must return at once.
//     Both come from the substitution table (internal/subst), as every
//     reported object does.
//   - [flags-call-op-ctx] A dst.Call whose operation is a literal that
//     ignores the context dst.Call hands it, while capturing an outer
//     context that reaches dst.FromContext inside the body, is reported
//     (rule call-op-ctx): on a service host the work runs on the service's
//     machine, where the captured context's World isn't the goroutine's
//     own. A literal that uses its parameter, needs no context, or is a
//     named function isn't.
//   - [flags-dst-current] Every use of dst.Current is reported, in every
//     package: it is the last resort for code no World reaches; so is a
//     dot import of dst, which would hide one.
//   - [respects-ok] A //dst:ok comment with a reason suppresses the
//     reports on its own line, and, alone on its line, on the next line;
//     a trailing one never reaches the next line. "rule[,rule]: reason"
//     suppresses only those rules, and any leading word (or words) and a
//     colon reads as rules, whatever its case: "note: x" or "Note: x"
//     names an unknown rule. A //dst:ok with no reason, or naming an
//     unknown rule, suppresses nothing and is itself reported, saying
//     that //dst:ok: why excuses every rule (a renamed rule's report
//     names its new name). //dst:ok: reads its reason as is, never as
//     rules; //dst:okay and the like aren't excuses.
//   - [names-rules] Every report ends with its rule's name in brackets,
//     and -disable=rule[,rule] turns exactly those rules off (an unknown
//     name is an error).
//   - [only-rules] -only=rule[,rule] reports exactly those rules; with
//     -disable too, those rules less the disabled ones; an unknown or
//     empty name is an error that lists the rules; a broken //dst:ok is
//     still reported.
//   - [flags-context-watcher] In an opted-in package, a go statement whose
//     function captures a context.Context or a receive-only struct{}
//     channel (a Done channel), or is passed a context, is reported with
//     dst.AfterDone as the fix, even where //dst:ok excuses the line: a
//     goroutine started outside the World that waits on a simulated
//     context wakes at a real moment (a database/sql or pgx cancel
//     watcher). The runner fails such a goroutine's Done call; this
//     catches the one that received a Done channel captured before. A
//     local function variable is followed to the literals assigned to it
//     (f := func() { <-ctx.Done() }; go f()).
//   - [flags-real-clock-methods] In an opted-in package, a library
//     method that reads or waits on the real clock (x/time/rate's
//     Limiter Wait, WaitN, Allow, Reserve, Tokens, SetLimit and SetBurst,
//     and Reservation's Delay and Cancel; not the forms taking a time,
//     given w.Now()) is reported, with its World replacement.
//   - [flags-global-primitive] In an opted-in package, a package-level
//     variable that is, or holds (in a struct or array, at any depth), a
//     dst.Mutex, RWMutex, WaitGroup, Once or Cond is reported: every
//     simulation running at once (a sweep's parallel seeds) shares it,
//     and the World fails them as misuse when they do.
//   - [flags-pooled-world-value] In an opted-in package, a pool
//     (dst.Pool or sync.Pool) whose New makes a value holding a
//     dst.Chan, Timer or Ticker (through pointers and struct fields, at
//     any depth) is reported: the pool can hand the value to code in
//     another World, where its channel would wait outside that World.
//   - [flags-now-sub] In an opted-in package, a comparison of two times
//     (time.Time's Sub, Before, After, Compare or Equal) with an operand
//     from a World's Now (w.Now(), w.Now().Add(d), or a local variable
//     only ever set from one) is reported when the other operand may
//     carry a monotonic reading (another Now, a field, a parameter): in a
//     simulation a clock step moves both readings' wall time, where Go's
//     monotonic readings wouldn't see it; w.Since and w.Until don't. Not
//     reported: comparing with a time that provably has no monotonic
//     reading (time.Unix, UnixMilli, UnixMicro, Date, Parse,
//     ParseInLocation, the zero Time; t.UTC(), Local, In, Round,
//     Truncate, AddDate; such a time plus a duration; a local only ever
//     set from one), where Go does wall arithmetic in production too, and
//     comparing times with no World's Now in them.
//   - [flags-unset-world] In an opted-in package's non-test files, a keyed
//     literal of a struct with a *dst.World field that leaves it unset is
//     reported when a World is at hand in the function (from a parameter,
//     the receiver or a local, by up to three field selections; not the
//     variable of the literal or of one it is nested in), unless the
//     function sets that very field after the literal (the literal's
//     variable and field path: s.w for s := &T{...}, s.child.w for a
//     literal nested at s's child), by assignment or through a setter
//     method of the package called on that path (a set before it, wiped
//     by the literal's assignment, doesn't count; a set of another
//     literal's field doesn't either). Only a set that always runs after
//     the literal counts: a statement of the literal's own block, or of a
//     block enclosing it, after it; one in an if, for, switch, select,
//     closure or defer doesn't (set in every branch, excuse it with
//     //dst:ok), and the report says so. Such a literal's nil World
//     panics on use, or, behind an adopter's dst.Current() fallback, is
//     the caller's World: right inside a simulated task, the real World
//     outside one, and the missing wiring never shows.
//   - [flags-global-mutable] In an opted-in package's non-test files, a
//     package-level variable that a function other than init writes
//     (assigns, increments, sets an element or field of, deletes from or
//     clears; or changes through a sync/atomic value's Store, Add, Swap,
//     CompareAndSwap, And or Or, or a sync.Map's writing methods) is
//     reported once, at its declaration, naming the first write: a
//     simulation is one Go process, so every simulated process shares the
//     variable and a restarted process sees what its dead incarnation
//     left ([globals-outlive-processes] in dsttest). Not reported: a
//     variable only set in its declaration or in init, another package's
//     variable, a pointer read through without writing.
//   - [flags-exit] In an opted-in package, os.Exit, log.Fatal* (functions
//     and Logger methods), and the Fatal* (and klog's Exit*) functions and
//     methods of klog, zap and logrus are reported with w.Exit as the
//     fix; log.Panic* is reported pointing at h.OnPanic. Logging calls
//     that don't exit are not reported.
//   - [flags-iter-pull] In an opted-in package, iter.Pull and Pull2 are
//     reported; ranging over a sequence is not.
//   - [flags-cgo] A cgo file of an opted-in package is reported, at its
//     import "C" or, as the go tool hands it over translated, at its
//     package clause.
//   - [flags-gc-timing] In an opted-in package, runtime.SetFinalizer,
//     runtime.AddCleanup and weak.Make are reported.
//   - [flags-process-state] In an opted-in package, os.Getpid, Getppid,
//     Hostname, Getenv, LookupEnv, Setenv, Unsetenv, Environ, Clearenv and
//     ExpandEnv are
//     reported with the World's equivalent; so is a call to a
//     process-wide registry (expvar's Publish and New*, http.Handle and
//     HandleFunc, flag's definitions, prometheus's MustRegister, Register
//     and DefaultRegisterer, promauto's New*) in a function other than
//     init, or main in package main. Not reported: a registry call in a
//     package-level initializer, or on a registry, mux or flag set of
//     the code's own.
//   - [flags-map-order] In an opted-in package, a range over a map whose
//     body makes a World operation (a function or method of dst other
//     than those that only read, like Now, Rand and Logf; a call given a
//     *dst.World; or a call to a function or method of the package that
//     makes one, transitively; or one to an interface's method that a
//     type of the package implements so, or one for its effect, returning
//     nothing or only an error, on what the map holds, to a method of an
//     interface the package declares and others can implement) is reported, so is such a range
//     over maps.Keys, Values or All (called there, collected by
//     slices.Collect or AppendSeq, or through a variable the file never
//     hands to a sort; slices.Sorted and SortedFunc are quiet) and over a
//     slice filled in a range over a map and never sorted, as are sync.Map.Range and
//     reflect.Value's MapRange and MapKeys. A map range whose body only
//     computes, logs or reads the clock is not.
//   - [flags-setup-state] In a _test.go file of any package, a setup
//     given to dsttest.Run, Sweep, Explore or Plants, or a Runner's Run (a
//     function literal, a function of the package, a local variable
//     holding a literal, or what a factory returns), that writes a
//     variable declared outside it (the test function's, or a package's:
//     assigns, increments, appends to, sets an element or field of,
//     deletes from or clears, changes through sync/atomic or a sync.Map,
//     or hands its address, or itself if a pointer or map, to a function
//     of the package that writes through it, at any depth; itself or in
//     a closure of the test's that it calls) is reported,
//     also from a goroutine it starts, when the test function reads the
//     variable after the run (later, in a defer, or in a loop around the
//     run) or, for a package's variable, another test reads it. Not
//     reported: state the setup makes, a variable never read after the
//     run, a package variable only the package's code reads, a helper
//     that rebinds its parameter or only reads through it, RunSeed and
//     RunPath (one seed, in this process), a non-test file.
//   - [flags-run-order] In a _test.go file of any package, a call to
//     dsttest.Run, Sweep, Explore or Plants, or a Runner's Run, inside a
//     range over a map is reported, up to the subtest (testing's Run) it
//     is in. Not reported: a run in a range over a slice, one in a
//     subtest run per map entry, and runs or stops decided by an earlier
//     run's report (a worker's earlier calls return the test's reports).
//   - [flags-real-world] In an opted-in package's non-test files, every
//     use of realworld.Default or realworld.New (a call or a function
//     value) is reported, with dst.Or(w), dst.Current() or a nil World as
//     the fix: falling back to the real World (if w == nil { w =
//     realworld.Default() }) is right in production, but in a simulation
//     runs that code on the real clock, disk and network, unreported. Not
//     reported: the function main of package main (the entry point, where
//     the real World is made and passed down), a _test.go file (a test
//     picks its World on purpose), a //dst:real package.
//   - [flags-hidden-order] In an opted-in package, maphash.MakeSeed,
//     runtime.NumGoroutine and an ordering comparison (<, <=, >, >=) of
//     uintptr(unsafe.Pointer(...)) are reported; an equality of addresses
//     is not.
//   - [flags-root-context] In the non-test files of an opted-in package,
//     a context.Background or context.TODO call is reported where the
//     function has a context.Context parameter or a World at hand (a
//     parameter, the receiver or a local, by up to three field
//     selections): a fresh root context there carries no World
//     (dst.FromContext of it falls back, and the run warns) and none of
//     the values, deadline or cancellation of the context the code was
//     given; derive it from the given one, or make it with dst.WithWorld.
//     The function main of package main is not reported (nothing hands
//     it a context), nor a _test.go file, nor a root context handed to a
//     constructor that carries a World into the context it makes (the
//     kit constructors, and signal.NotifyContext, whose line the escape
//     rule owns).
//     it a context), nor a _test.go file.
//   - [flags-from-context] In the non-test files of an opted-in package,
//     a dst.FromContext call is reported where a World is at hand in the
//     function (a parameter or the receiver, by up to three field
//     selections): the World at hand is the one to use, and a context
//     carrying another World fails the run as misuse.
//
// Depends on: golang.org/x/tools/go/analysis
package dstlint

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/types/typeutil"

	"github.com/prince776/go-dst-kit/dstlint/internal/scope"
	"github.com/prince776/go-dst-kit/dstlint/internal/subst"
)

// The rules, by the name reports and excuses use.
const (
	ruleEscape      = "escape"
	ruleCurrent     = "dst-current"
	ruleCtxWatcher  = "context-watcher"
	ruleRealClock   = "real-clock"
	ruleShared      = "global-primitive"
	rulePooled      = "pooled-world-value"
	ruleNowSub      = "now-sub"
	ruleUnsetWorld  = "unset-world"
	ruleMutable     = "global-mutable"
	ruleAtomic      = "atomic"
	ruleStepResult  = "step-result"
	ruleRootContext = "root-context"
	ruleFromContext = "from-context"
	ruleCallOpCtx   = "call-op-ctx"
)

// rules lists every rule's name.
var rules = []string{ruleEscape, ruleCurrent, ruleCtxWatcher, ruleRealClock, ruleShared, rulePooled, ruleNowSub, ruleUnsetWorld, ruleMutable,
	ruleExit, ruleIterPull, ruleCgo, ruleGCTiming, ruleProcess, ruleMapOrder, ruleHidden, ruleSetupState, ruleRunOrder,
	ruleAtomic, ruleStepResult, ruleRealWorld, ruleRootContext, ruleFromContext, ruleCallOpCtx}

// Rules is every rule's name, as reports, //dst:ok and -disable write it.
func Rules() []string { return slices.Clone(rules) }

// Analyzer reports World escapes in simulated packages (internal/scope).
var Analyzer = &analysis.Analyzer{
	Name: "dstlint",
	Doc:  "report code in simulated packages (importing dst, or marked //dst:simulated) that escapes the dst World",
	Run:  run,
}

// disable is the -disable flag: rules not to report.
var disable string

// only is the -only flag: the rules to report, the others off.
var only string

// showScope is the -scope flag: say, for each package, whether it is
// simulated code and why.
var showScope bool

func init() {
	Analyzer.Flags.StringVar(&disable, "disable", "", "comma-separated rules not to report: "+strings.Join(rules, ", "))
	Analyzer.Flags.StringVar(&only, "only", "", "comma-separated rules to report, and no other (with -disable: these less the disabled): "+strings.Join(rules, ", "))
	Analyzer.Flags.BoolVar(&showScope, "scope", false, "print, for each package, whether it is simulated code (checked) and why")
}

const dstPath = "github.com/prince776/go-dst-kit/dst"

// rulesOff is the rules the flags turn off: with -only, every rule it
// doesn't name; and every rule -disable names.
func rulesOff(only, disable string) (map[string]bool, error) {
	named := func(flag, v string) (map[string]bool, error) {
		out := map[string]bool{}
		for _, r := range strings.Split(v, ",") {
			r = strings.TrimSpace(r)
			if !slices.Contains(rules, r) {
				return nil, fmt.Errorf("dstlint: -%s: unknown rule %q (rules: %s)", flag, r, strings.Join(rules, ", "))
			}
			out[r] = true
		}
		return out, nil
	}
	off := map[string]bool{}
	if only != "" {
		on, err := named("only", only)
		if err != nil {
			return nil, err
		}
		for _, r := range rules {
			off[r] = !on[r]
		}
	}
	if disable != "" {
		d, err := named("disable", disable)
		if err != nil {
			return nil, err
		}
		for r := range d {
			off[r] = true
		}
	}
	return off, nil
}

// reporter reports under one rule.
type reporter func(pos token.Pos, format string, args ...any)

func run(pass *analysis.Pass) (any, error) {
	off, err := rulesOff(only, disable)
	if err != nil {
		return nil, err
	}
	simulated := optedIn(pass)
	var setters map[types.Object]bool
	if simulated {
		setters = worldSetters(pass)
	}
	var globals map[*ast.Ident]token.Pos
	var fns *worldFns
	if simulated {
		globals = mutableGlobals(pass)
		fns = worldFuncs(pass)
	}
	writeFns := writers(pass)
	for _, f := range pass.Files {
		simulated := simulated && fileInScope(pass, f)
		ex := excuses(pass, f)
		// report makes rule's reporter: excusable unless the rule is
		// context-watcher, which //dst:ok can't make deterministic.
		report := func(rule string) reporter {
			return func(pos token.Pos, format string, args ...any) {
				if off[rule] {
					return
				}
				if rule != ruleCtxWatcher && ex.excused(pass.Fset.Position(pos).Line, rule) {
					return
				}
				pass.Report(analysis.Diagnostic{Pos: pos, Category: rule, Message: fmt.Sprintf(format, args...) + " [" + rule + "]"})
			}
		}
		escape, current := report(ruleEscape), report(ruleCurrent)
		for _, bad := range ex.bad {
			pass.Report(analysis.Diagnostic{Pos: bad.pos, Category: "dst:ok", Message: bad.msg})
		}
		for _, imp := range f.Imports {
			if imp.Name == nil || imp.Name.Name != "." {
				continue
			}
			path := strings.Trim(imp.Path.Value, `"`)
			switch {
			case path == dstPath:
				current(imp.Pos(), "a dot import of dst hides uses of dst.Current from dstlint; import it by name")
			case simulated && listed(path):
				escape(imp.Pos(), "a dot import of %s hides its escapes from dstlint; import it by name", path)
			}
		}
		if strings.HasSuffix(pass.Fset.Position(f.Pos()).Filename, "_test.go") {
			setupState(pass, f, writeFns, report(ruleSetupState))
			runOrder(pass, f, report(ruleRunOrder))
		}
		if simulated {
			unsetWorld(pass, f, setters, report(ruleUnsetWorld))
			realWorldUses(pass, f, report(ruleRealWorld))
			sharedPrimitives(pass, f, report(ruleShared))
			for name, at := range globals {
				if name.Pos() >= f.Pos() && name.Pos() < f.End() {
					p := pass.Fset.Position(at)
					report(ruleMutable)(name.Pos(), "package-level %s is written outside init (%s:%d): every simulated process shares it, and a restarted process sees what the dead one left; keep it in an instance the process makes (or excuse with //dst:ok and why)",
						name.Name, filepathBase(p.Filename), p.Line)
				}
			}
			pooledWorldValues(pass, f, report(rulePooled))
			nowSub(pass, f, report(ruleNowSub))
			rootContext(pass, f, report)
			runtimeRules(pass, f, fns, report)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if id, isIdent := n.(*ast.Ident); isIdent {
				if obj := pass.TypesInfo.Uses[id]; obj != nil && obj.Pkg() != nil && obj.Pkg().Path() == dstPath && obj.Name() == "Current" {
					if _, isFunc := obj.(*types.Func); isFunc && obj.Pkg() != pass.Pkg {
						current(id.Pos(), "dst.Current is a last resort: pass a World where one is reachable (excuse with //dst:ok and why none is)")
					}
				}
			}
			if !simulated {
				return true
			}
			switch n := n.(type) {
			case *ast.ExprStmt:
				discardedResult(pass, n.X, report)
			case *ast.DeferStmt:
				discardedResult(pass, n.Call, report)
			case *ast.AssignStmt:
				switch {
				case len(n.Lhs) == len(n.Rhs):
					for i, r := range n.Rhs {
						if isBlank(n.Lhs[i]) {
							discardedResult(pass, r, report)
						}
					}
				case len(n.Rhs) == 1 && allBlank(n.Lhs):
					discardedResult(pass, n.Rhs[0], report)
				}
			case *ast.GoStmt:
				discardedResult(pass, n.Call, report)
				if waitsOnContext(pass, f, n) {
					report(ruleCtxWatcher)(n.Pos(), "go statement escapes the World; use w.Go: it waits on a context (a cancel watcher?), which wakes it at a real moment; use dst.AfterDone")
					return true
				}
				escape(n.Pos(), "go statement escapes the World; use w.Go")
			case *ast.SelectStmt:
				escape(n.Pos(), "select statement escapes the World; use dst.Select")
			case *ast.SendStmt:
				escape(n.Pos(), "channel send escapes the World; use a dst.Chan")
			case *ast.UnaryExpr:
				if n.Op == token.ARROW {
					escape(n.Pos(), "channel receive escapes the World; use a dst.Chan")
				}
			case *ast.RangeStmt:
				if t := pass.TypesInfo.TypeOf(n.X); t != nil {
					if _, isChan := t.Underlying().(*types.Chan); isChan {
						escape(n.Pos(), "range over a channel escapes the World; use dst.Chan.All")
					}
				}
			case *ast.CompositeLit:
				httpLiteral(pass, n, escape)
			case *ast.CallExpr:
				callOpCtx(pass, n, report)
				singleHostProxy(pass, f, n, escape)
				if id, isIdent := n.Fun.(*ast.Ident); isIdent && len(n.Args) > 0 {
					if _, builtin := pass.TypesInfo.Uses[id].(*types.Builtin); builtin {
						t := pass.TypesInfo.TypeOf(n.Args[0])
						switch {
						case t == nil:
						case id.Name == "make":
							if _, isChan := t.Underlying().(*types.Chan); isChan {
								escape(n.Pos(), "make(chan) escapes the World; use dst.MakeChan")
							}
						case id.Name == "new" && isNamed(t, "net/http", "Client"):
							escape(n.Pos(), "an http.Client with no Transport uses the real network (http.DefaultTransport); use dsthttp.Client(w)")
						case id.Name == "new" && isNamed(t, "net/http/httputil", "ReverseProxy"):
							escape(n.Pos(), "%s", noProxyTransport)
						case id.Name == "new" && isNamed(t, "net/http", "Transport"):
							escape(n.Pos(), "http.Transport dials the real network with its own goroutines and timers; use dsthttp.Transport(w)")
						}
					}
				}
			case *ast.SelectorExpr:
				if obj, ok := pass.TypesInfo.Uses[n.Sel].(*types.Var); ok && obj.IsField() && obj.Name() == "Timeout" && obj.Pkg() != nil && obj.Pkg().Path() == "net/http" {
					if isNamed(pass.TypesInfo.TypeOf(n.X), "net/http", "Client") {
						escape(n.Sel.Pos(), "http.Client's Timeout is a real timer; bound each request with a context from dst.WithTimeout")
					}
				}
				listedUse(pass, n.Sel, report)
			case *ast.Ident:
				// A name from a dot import: no selector to find it by.
				if dotImported(pass, f, n) {
					listedUse(pass, n, report)
				}
			}
			return true
		})
	}
	return nil, nil
}

const noProxyTransport = "httputil.ReverseProxy with no Transport uses the real network (http.DefaultTransport); set Transport: dsthttp.Transport(w)"

// singleHostProxy reports httputil.NewSingleHostReverseProxy, whose proxy
// has no Transport, unless f then sets one on the variable it is put in.
func singleHostProxy(pass *analysis.Pass, f *ast.File, call *ast.CallExpr, escape reporter) {
	fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg().Path() != "net/http/httputil" || fn.Name() != "NewSingleHostReverseProxy" {
		return
	}
	var v types.Object
	given := false
	ast.Inspect(f, func(n ast.Node) bool {
		a, ok := n.(*ast.AssignStmt)
		if !ok {
			return true
		}
		for i, l := range a.Lhs {
			if id, ok := l.(*ast.Ident); ok && i < len(a.Rhs) && ast.Unparen(a.Rhs[i]) == ast.Expr(call) {
				v = pass.TypesInfo.ObjectOf(id)
			}
			if s, ok := l.(*ast.SelectorExpr); ok && s.Sel.Name == "Transport" && v != nil {
				if id, ok := ast.Unparen(s.X).(*ast.Ident); ok && pass.TypesInfo.ObjectOf(id) == v {
					given = true
				}
			}
		}
		return true
	})
	if !given {
		e, _ := subst.Lookup("net/http/httputil", "", "NewSingleHostReverseProxy")
		escape(call.Pos(), "httputil.NewSingleHostReverseProxy makes a proxy with no Transport, which uses the real network; use %s", e.Use)
	}
}

// discardedResult reports a call, its result thrown away, of a function
// whose result must be used (a subst.Result entry: dst.Step).
func discardedResult(pass *analysis.Pass, e ast.Expr, report func(rule string) reporter) {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok {
		return
	}
	fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
	if !ok || fn.Pkg() == nil {
		return
	}
	recv := ""
	if sig, _ := fn.Type().(*types.Signature); sig != nil && sig.Recv() != nil {
		recv = recvName(sig.Recv().Type())
	}
	if r, found := subst.Lookup(fn.Pkg().Path(), recv, fn.Name()); found && r.Kind == subst.Result {
		report(r.Rule)(call.Pos(), "%s's result %s; use %s", qualified(lastElem(fn.Pkg().Path()), recv, fn.Name()), r.Why, r.Use)
	}
}

func isBlank(e ast.Expr) bool { id, ok := e.(*ast.Ident); return ok && id.Name == "_" }

// callOpCtx reports a dst.Call whose operation is a literal that ignores
// the context parameter dst.Call hands it while capturing an outer
// context that reaches dst.FromContext inside the body: on a service host
// the work runs on the service's machine, where the captured context's
// World isn't the goroutine's own ([call-op-ctx]).
func callOpCtx(pass *analysis.Pass, n *ast.CallExpr, report func(rule string) reporter) {
	if len(n.Args) != 5 {
		return
	}
	fn, ok := typeutil.Callee(pass.TypesInfo, n).(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg().Path() != dstPath || fn.Name() != "Call" {
		return
	}
	lit, ok := ast.Unparen(n.Args[4]).(*ast.FuncLit)
	if !ok || lit.Type.Params == nil || len(lit.Type.Params.List) != 1 {
		return
	}
	// The operation's context parameter, if it has a name that is never
	// used in the body.
	names := lit.Type.Params.List[0].Names
	if len(names) != 1 || names[0].Name == "_" {
		return
	}
	param := pass.TypesInfo.Defs[names[0]]
	if param == nil {
		return
	}
	paramUsed, captured := false, false
	ast.Inspect(lit.Body, func(m ast.Node) bool {
		if id, ok := m.(*ast.Ident); ok && pass.TypesInfo.Uses[id] == param {
			paramUsed = true
			return true
		}
		// An outer context reaching dst.FromContext inside the body.
		call, ok := m.(*ast.CallExpr)
		if !ok || len(call.Args) != 1 {
			return true
		}
		callee, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
		if !ok || callee.Pkg() == nil || callee.Pkg().Path() != dstPath || callee.Name() != "FromContext" {
			return true
		}
		arg, ok := ast.Unparen(call.Args[0]).(*ast.Ident)
		if !ok {
			return true
		}
		if o := pass.TypesInfo.Uses[arg]; o != nil && o != param &&
			(o.Pos() < lit.Pos() || lit.End() <= o.Pos()) &&
			types.TypeString(o.Type(), nil) == "context.Context" {
			captured = true
		}
		return true
	})
	if paramUsed || !captured {
		return
	}
	report(ruleCallOpCtx)(lit.Pos(), "the operation ignores the context dst.Call hands it and uses the caller's captured one: on a service host the work runs on the service's machine, where the captured context's World isn't the goroutine's own; use the parameter (its World is the service's, and it isn't cancelled when the caller gives up)")
}

func allBlank(es []ast.Expr) bool {
	for _, e := range es {
		if !isBlank(e) {
			return false
		}
	}
	return true
}

// listed reports whether a package has anything dstlint reports.
func listed(path string) bool { return subst.Listed(path) }

// isNamed reports whether t (or what it points to) is the named type
// path.name.
func isNamed(t types.Type, path, name string) bool {
	if t == nil {
		return false
	}
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	n, ok := t.(*types.Named)
	return ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == path && n.Obj().Name() == name
}

// httpLiteral reports an http.Client literal that uses the real network
// (no Transport) or real timers (a Timeout), and any http.Transport
// literal.
func httpLiteral(pass *analysis.Pass, lit *ast.CompositeLit, escape reporter) {
	t := pass.TypesInfo.TypeOf(lit)
	switch {
	case isNamed(t, "net/http/httputil", "ReverseProxy"):
		if !slices.ContainsFunc(lit.Elts, func(e ast.Expr) bool {
			kv, ok := e.(*ast.KeyValueExpr)
			if !ok {
				return true // unkeyed: every field given
			}
			k, _ := kv.Key.(*ast.Ident)
			return k != nil && k.Name == "Transport"
		}) {
			escape(lit.Pos(), "%s", noProxyTransport)
		}
	case isNamed(t, "net/http", "Transport"):
		escape(lit.Pos(), "http.Transport dials the real network with its own goroutines and timers; use dsthttp.Transport(w)")
	case isNamed(t, "net/http", "Client"):
		hasTransport := false
		for _, e := range lit.Elts {
			kv, ok := e.(*ast.KeyValueExpr)
			if !ok {
				hasTransport = true // unkeyed: every field given
				continue
			}
			switch k, _ := kv.Key.(*ast.Ident); {
			case k == nil:
			case k.Name == "Transport":
				hasTransport = true
			case k.Name == "Timeout":
				escape(k.Pos(), "http.Client's Timeout is a real timer; bound each request with a context from dst.WithTimeout")
			}
		}
		if !hasTransport {
			escape(lit.Pos(), "an http.Client with no Transport uses the real network (http.DefaultTransport); use dsthttp.Client(w), or Transport: dsthttp.Transport(w)")
		}
	}
}

// dotImported reports whether id names something f dot-imports.
func dotImported(pass *analysis.Pass, f *ast.File, id *ast.Ident) bool {
	obj := pass.TypesInfo.Uses[id]
	if obj == nil || obj.Pkg() == nil || obj.Pkg() == pass.Pkg || obj.Parent() != obj.Pkg().Scope() {
		return false
	}
	for _, imp := range f.Imports {
		if imp.Name != nil && imp.Name.Name == "." && strings.Trim(imp.Path.Value, `"`) == obj.Pkg().Path() {
			return true
		}
	}
	return false
}

// listedUse reports id if it names a listed function, type, variable or
// method.
func listedUse(pass *analysis.Pass, id *ast.Ident, report func(rule string) reporter) {
	obj := pass.TypesInfo.Uses[id]
	if obj == nil || obj.Pkg() == nil {
		return
	}
	path, name, recv := obj.Pkg().Path(), obj.Name(), ""
	var kind subst.Kind
	switch obj := obj.(type) {
	case *types.Func:
		kind = subst.Func
		if sig, _ := obj.Type().(*types.Signature); sig != nil && sig.Recv() != nil {
			kind, recv = subst.Method, recvName(sig.Recv().Type())
		}
	case *types.TypeName:
		kind = subst.Type
	case *types.Var:
		if obj.IsField() {
			return
		}
		kind = subst.Var
	default:
		return
	}
	e, found := subst.Lookup(path, recv, name)
	if !found || e.Kind != kind || e.Custom || e.Quiet {
		return
	}
	why := e.Why
	if why == "" {
		why = "escapes the World"
	}
	use := "use " + e.Use
	if strings.HasPrefix(e.Use, "nothing ") {
		use = e.Use
	}
	report(e.Rule)(id.Pos(), "%s %s; %s", qualified(lastElem(path), recv, name), why, use)
}

// optedIn reports whether the package's files are simulated code (see
// internal/scope).
func optedIn(pass *analysis.Pass) bool {
	in, why := scopeOf(pass)
	if showScope {
		fmt.Fprintf(os.Stderr, "dstlint: %s: %s\n", pass.Pkg.Path(), why)
	}
	return in
}

// scopeOf says whether the package is simulated code, and why.
func scopeOf(pass *analysis.Pass) (bool, string) {
	var real, marked, imports bool
	for _, f := range pass.Files {
		for _, cg := range f.Comments {
			for _, c := range cg.List {
				switch strings.TrimSpace(c.Text) {
				case "//dst:simulated":
					marked = true
				case "//dst:real":
					real = true
				}
			}
		}
		if strings.HasSuffix(pass.Fset.Position(f.Pos()).Filename, "_test.go") {
			continue
		}
		for _, imp := range f.Imports {
			if strings.Trim(imp.Path.Value, `"`) == dstPath {
				imports = true
			}
		}
	}
	in := scope.InScope(real, marked, imports)
	switch {
	case real:
		return in, "not checked: //dst:real"
	case marked:
		return in, "checked: //dst:simulated"
	case imports:
		return in, "checked: a non-test file imports dst"
	}
	return in, "not checked: no non-test file imports dst, and no //dst:simulated"
}

// fileInScope reports whether a file of a simulated package is checked
// ([real-world-tests-unchecked]): every non-test file, and a _test.go
// file that imports a go-dst-kit package, unless it imports realworld
// and not dsttest. That one is a test of the package on the real World
// (what dstmigrate -tests -test-world 'realworld.New(...)' writes), and
// a package's ordinary tests run in the real World.
func fileInScope(pass *analysis.Pass, f *ast.File) bool {
	if !strings.HasSuffix(pass.Fset.Position(f.Pos()).Filename, "_test.go") {
		return true
	}
	kit, real, runner := false, false, false
	for _, imp := range f.Imports {
		p := strings.Trim(imp.Path.Value, `"`)
		kit = kit || p == kitPath || strings.HasPrefix(p, kitPath+"/")
		real = real || p == kitPath+"/realworld"
		runner = runner || p == kitPath+"/dsttest" || strings.HasPrefix(p, kitPath+"/dsttest/")
	}
	return kit && (runner || !real)
}

// kitPath is the go-dst-kit module's path.
const kitPath = "github.com/prince776/go-dst-kit"

// lineExcuse is what the //dst:ok comments reaching one line excuse.
type lineExcuse struct {
	all   bool            // a plain reason: every rule
	rules map[string]bool // "rule[,rule]: reason": these
}

// fileExcuses are a file's //dst:ok comments, by the line they reach, and
// the malformed ones, which excuse nothing.
type fileExcuses struct {
	lines map[int]*lineExcuse
	bad   []badExcuse
}

type badExcuse struct {
	pos token.Pos
	msg string
}

func (e fileExcuses) excused(line int, rule string) bool {
	x := e.lines[line]
	return x != nil && (x.all || x.rules[rule])
}

// scoped matches a //dst:ok reason that names its rules: "now-sub: ...".
// Any word (or words, with commas) and a colon reads as rules, whatever
// its case, so "Note: ..." is an unknown rule reported, never a reason
// that silently excuses every rule; //dst:ok: is the bare form for a
// reason that starts that way.
var scoped = regexp.MustCompile(`^([A-Za-z]+(?:-[A-Za-z]+)*(?:,[A-Za-z]+(?:-[A-Za-z]+)*)*):(?:\s|$)`)

// renamedRules are rule names v0.3.0 renamed, for the report of an
// excuse that names an old one.
var renamedRules = map[string]string{"current": ruleCurrent, "ctx-watcher": ruleCtxWatcher, "shared-primitive": ruleShared, "mutable-global": ruleMutable}

// excuses reads f's //dst:ok comments ([respects-ok]). A comment excuses
// its own line; one alone on its line also excuses the next.
func excuses(pass *analysis.Pass, f *ast.File) fileExcuses {
	e := fileExcuses{lines: map[int]*lineExcuse{}}
	tf := pass.Fset.File(f.Pos())
	var src []byte
	if tf != nil && pass.ReadFile != nil {
		src, _ = pass.ReadFile(tf.Name())
	}
	for _, cg := range f.Comments {
		for _, c := range cg.List {
			rest, found := strings.CutPrefix(c.Text, "//dst:ok")
			bare := found && strings.HasPrefix(rest, ":") // //dst:ok: why: every rule, the reason read as is
			if bare {
				rest = rest[1:]
			}
			if !found || rest != "" && rest[0] != ' ' && rest[0] != '\t' {
				continue // not an excuse (//dst:okay)
			}
			reason, _, _ := strings.Cut(rest, "//") // a reason ends where another comment starts
			reason = strings.TrimSpace(reason)
			if reason == "" {
				e.bad = append(e.bad, badExcuse{c.Pos(), "//dst:ok needs a reason: //dst:ok why, or //dst:ok rule: why (it excuses nothing without one)"})
				continue
			}
			x := &lineExcuse{all: true}
			if m := scoped.FindStringSubmatch(reason); m != nil && !bare {
				x = &lineExcuse{rules: map[string]bool{}}
				for _, r := range strings.Split(m[1], ",") {
					if !slices.Contains(rules, r) {
						msg := fmt.Sprintf("//dst:ok names an unknown rule %q (rules: %s); it excuses nothing", r, strings.Join(rules, ", "))
						if to, ok := renamedRules[r]; ok {
							msg = fmt.Sprintf("//dst:ok names rule %q, renamed %q; it excuses nothing", r, to)
						}
						msg += `. A reason that starts with a word and a colon reads as rules: write //dst:ok: why to excuse every rule`
						e.bad = append(e.bad, badExcuse{c.Pos(), msg})
						x = nil
						break
					}
					x.rules[r] = true
				}
				if x == nil {
					continue
				}
				if strings.TrimSpace(reason[len(m[0]):]) == "" {
					e.bad = append(e.bad, badExcuse{c.Pos(), "//dst:ok needs a reason after the rule: //dst:ok rule: why (it excuses nothing without one)"})
					continue
				}
			}
			line := pass.Fset.Position(c.Pos()).Line
			add := func(l int) {
				have := e.lines[l]
				if have == nil {
					e.lines[l] = &lineExcuse{all: x.all, rules: maps.Clone(x.rules)}
					return
				}
				have.all = have.all || x.all
				for r := range x.rules {
					if have.rules == nil {
						have.rules = map[string]bool{}
					}
					have.rules[r] = true
				}
			}
			add(line)
			if aloneOnLine(tf, src, c.Pos()) {
				add(line + 1)
			}
		}
	}
	return e
}

// aloneOnLine reports whether only white space precedes pos on its line.
// Without the source it says no: the comment excuses only its own line.
func aloneOnLine(tf *token.File, src []byte, pos token.Pos) bool {
	if tf == nil || src == nil {
		return false
	}
	off := tf.Offset(pos)
	start := tf.Offset(tf.LineStart(tf.Line(pos)))
	if off > len(src) || start > off {
		return false
	}
	return strings.TrimSpace(string(src[start:off])) == ""
}

func filepathBase(p string) string { return p[strings.LastIndexAny(p, `/\`)+1:] }

func lastElem(path string) string {
	if path == "google.golang.org/grpc" {
		return "grpc"
	}
	if first, _, _ := strings.Cut(path, "/"); !strings.Contains(first, ".") {
		return path // the standard library: crypto/rand, not rand
	}
	if i := strings.LastIndex(path, "/"); i >= 0 && !strings.HasPrefix(path[i+1:], "v") {
		return path[i+1:]
	}
	return path
}

// waitingPrimitives are the dst types goroutines wait on, which one
// simulation can't share with another running at once.
var waitingPrimitives = map[string]bool{"Mutex": true, "RWMutex": true, "WaitGroup": true, "Once": true, "Cond": true}

// sharedPrimitives reports f's package-level variables that are, or
// hold, a primitive goroutines wait on ([flags-global-primitive]).
func sharedPrimitives(pass *analysis.Pass, f *ast.File, report func(token.Pos, string, ...any)) {
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.VAR {
			continue
		}
		for _, spec := range g.Specs {
			for _, name := range spec.(*ast.ValueSpec).Names {
				obj := pass.TypesInfo.Defs[name]
				if obj == nil || name.Name == "_" {
					continue
				}
				if what := heldPrimitive(obj.Type(), 0); what != "" {
					report(name.Pos(), "package-level %s (in %s): every simulation running at once (a sweep's parallel seeds) shares it, "+
						"which fails them as misuse; make it per instance (a field of the system under test)", what, name.Name)
				}
			}
		}
	}
}

// heldPrimitive names the waiting dst primitive t is or holds by value
// (or through a *dst.Cond, as NewCond makes), or "".
func heldPrimitive(t types.Type, depth int) string {
	if depth > 8 {
		return ""
	}
	if p, ok := t.(*types.Pointer); ok {
		if n, ok := p.Elem().(*types.Named); ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == dstPath && n.Obj().Name() == "Cond" {
			return "dst.Cond"
		}
		return ""
	}
	if n, ok := t.(*types.Named); ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == dstPath && waitingPrimitives[n.Obj().Name()] {
		return "dst." + n.Obj().Name()
	}
	switch u := t.Underlying().(type) {
	case *types.Struct:
		for i := range u.NumFields() {
			if w := heldPrimitive(u.Field(i).Type(), depth+1); w != "" {
				return w
			}
		}
	case *types.Array:
		return heldPrimitive(u.Elem(), depth+1)
	}
	return ""
}

// pooledWorldValues reports pools whose New makes a value holding a
// World's channel or timer ([flags-pooled-world-value]).
func pooledWorldValues(pass *analysis.Pass, f *ast.File, report func(token.Pos, string, ...any)) {
	isPool := func(t types.Type) bool {
		if p, ok := t.(*types.Pointer); ok {
			t = p.Elem()
		}
		n, ok := t.(*types.Named)
		if !ok || n.Obj().Pkg() == nil || n.Obj().Name() != "Pool" {
			return false
		}
		path := n.Obj().Pkg().Path()
		return path == dstPath || path == "sync"
	}
	check := func(fn ast.Expr) {
		lit, ok := fn.(*ast.FuncLit)
		if !ok {
			return
		}
		ast.Inspect(lit.Body, func(n ast.Node) bool {
			if _, nested := n.(*ast.FuncLit); nested {
				return false
			}
			ret, ok := n.(*ast.ReturnStmt)
			if !ok {
				return true
			}
			for _, r := range ret.Results {
				if what := worldBound(pass.TypesInfo.TypeOf(r), map[types.Type]bool{}); what != "" {
					report(r.Pos(), "a pooled value holding a %s: the pool can hand it to code in another World, where it would wait outside that World; "+
						"keep the World in the value and remake the %s when the World changes (site/guides/escapes.md)", what, what)
				}
			}
			return true
		})
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CompositeLit:
			if t := pass.TypesInfo.TypeOf(n); t != nil && isPool(t) {
				for _, e := range n.Elts {
					if kv, ok := e.(*ast.KeyValueExpr); ok {
						if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "New" {
							check(kv.Value)
						}
					}
				}
			}
		case *ast.AssignStmt:
			for i, l := range n.Lhs {
				if s, ok := l.(*ast.SelectorExpr); ok && s.Sel.Name == "New" && i < len(n.Rhs) {
					if t := pass.TypesInfo.TypeOf(s.X); t != nil && isPool(t) {
						check(n.Rhs[i])
					}
				}
			}
		}
		return true
	})
}

// worldBound names the World-bound dst value (a Chan, Timer or Ticker)
// t is or holds, through pointers and struct fields, or "".
func worldBound(t types.Type, seen map[types.Type]bool) string {
	if t == nil || seen[t] {
		return ""
	}
	seen[t] = true
	if p, ok := t.(*types.Pointer); ok {
		return worldBound(p.Elem(), seen)
	}
	if n, ok := t.(*types.Named); ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == dstPath {
		switch n.Obj().Name() {
		case "Chan", "Timer", "Ticker":
			return "dst." + n.Obj().Name()
		}
	}
	switch u := t.Underlying().(type) {
	case *types.Struct:
		for i := range u.NumFields() {
			if w := worldBound(u.Field(i).Type(), seen); w != "" {
				return w
			}
		}
	case *types.Array:
		return worldBound(u.Elem(), seen)
	}
	return ""
}

// recvName is a method receiver's type name ("Limiter" for *rate.Limiter).
func recvName(t types.Type) string {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	if n, ok := t.(*types.Named); ok {
		return n.Obj().Name()
	}
	return ""
}

// waitsOnContext reports whether a go statement's goroutine may wait on a
// context: its function literal captures a context.Context or a
// receive-only struct{} channel from outside, or the call passes a
// context. A local function variable is followed to the literals f
// assigns to it.
func waitsOnContext(pass *analysis.Pass, f *ast.File, g *ast.GoStmt) bool {
	isCtx := func(t types.Type) bool {
		if t == nil {
			return false
		}
		if n, ok := t.(*types.Named); ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == "context" && n.Obj().Name() == "Context" {
			return true
		}
		if ch, ok := t.Underlying().(*types.Chan); ok && ch.Dir() == types.RecvOnly {
			if st, ok := ch.Elem().Underlying().(*types.Struct); ok && st.NumFields() == 0 {
				return true
			}
		}
		return false
	}
	for _, a := range g.Call.Args {
		if isCtx(pass.TypesInfo.TypeOf(a)) {
			return true
		}
	}
	captures := func(lit *ast.FuncLit) bool {
		found := false
		ast.Inspect(lit.Body, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok || found {
				return !found
			}
			v, ok := pass.TypesInfo.Uses[id].(*types.Var)
			if ok && (v.Pos() < lit.Pos() || v.Pos() > lit.End()) && isCtx(v.Type()) {
				found = true
			}
			return true
		})
		return found
	}
	switch fn := ast.Unparen(g.Call.Fun).(type) {
	case *ast.FuncLit:
		return captures(fn)
	case *ast.Ident:
		v, ok := pass.TypesInfo.Uses[fn].(*types.Var)
		if !ok || v.Parent() == nil || v.Parent() == pass.Pkg.Scope() {
			return false
		}
		found := false
		ast.Inspect(f, func(n ast.Node) bool {
			check := func(lhs, rhs ast.Expr) {
				id, ok := lhs.(*ast.Ident)
				if lit, isLit := ast.Unparen(rhs).(*ast.FuncLit); ok && isLit && pass.TypesInfo.ObjectOf(id) == v && captures(lit) {
					found = true
				}
			}
			switch n := n.(type) {
			case *ast.AssignStmt:
				if len(n.Lhs) == len(n.Rhs) {
					for i := range n.Lhs {
						check(n.Lhs[i], n.Rhs[i])
					}
				}
			case *ast.ValueSpec:
				if len(n.Names) == len(n.Values) {
					for i := range n.Names {
						check(n.Names[i], n.Values[i])
					}
				}
			}
			return !found
		})
		return found
	}
	return false
}

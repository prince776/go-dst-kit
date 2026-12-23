// Command dstmigrate rewrites a package to run in a dst.World: the
// mechanical part of adopting go-dst-kit.
//
// It loads the package with type information and rewrites, in place,
// what the substitution table (dstlint/internal/subst) says it rewrites:
//
//   - channel types to dst.Chan[T], make(chan T, n) to dst.MakeChan[T](w, n);
//   - sends to c.Send(v), receives to c.Recv() (or dstRecv(c) where only
//     the value is used), range over a channel to range c.All(), close,
//     len and cap of channels to their methods, and a channel compared
//     with, set to, passed as or put in a literal as nil to the zero
//     dst.Chan;
//   - select statements to dst.Select, keeping their control flow: each
//     case's callback records that it fired (and what it received), and a
//     switch after the select runs the original case bodies, so break,
//     continue and return mean what they did;
//   - time.Now, Since, Until, Sleep, After, AfterFunc, NewTimer,
//     NewTicker and Tick to the World's methods, *time.Timer and
//     *time.Ticker to *dst.Timer and *dst.Ticker;
//   - context.WithCancel, WithTimeout, WithDeadline and their Cause
//     variants to dst's, context.AfterFunc to dst.AfterDone;
//   - sync.Mutex, RWMutex, WaitGroup, Once, Cond and Pool to their dst
//     types, sync.NewCond, OnceFunc, OnceValue and OnceValues to dst's;
//   - functions above used as values (clock{now: time.Now}) to the
//     World's of the same signature (w.Now), or reported;
//   - go statements to w.Go, evaluating the call's arguments first as go
//     does, and wg.Go(f) on a sync.WaitGroup to wg.Go(w, f);
//   - sync/atomic: a variable or field every use of which is an atomic
//     call (atomic.AddInt64(&s.n, 1)) to dst's typed atomic (s.n.Add(1),
//     n dst.Int64), and atomic.Int64, Bool, Pointer[T], Value and kin
//     to dst's; anything else stays and is reported, with why;
//   - runtime.Gosched to w.Yield (a spin loop must let others run), each
//     reported: a loop that makes its own progress wants w.Gosched
//     (-gosched);
//   - math/rand/v2's functions to the World's Rand by the same names
//     (rand.N to dst.N), math/rand's (v1) to its MathRand by the same
//     names (Seed too), and crypto/rand.Read, Reader and Text to the
//     World's;
//   - io.Pipe and net.Pipe to dst.Pipe and dst.NetPipe (*io.PipeReader
//     and *io.PipeWriter to dst's), net.Dial, Listen and ListenPacket to
//     w.Net()'s, net.DialTimeout to dst.DialTimeout;
//   - http.Get, Post, Head and PostForm to dsthttp.DefaultClient(w)'s,
//     http.DefaultClient and DefaultTransport to dsthttp's, http.Serve,
//     ListenAndServe, ServeTLS and ListenAndServeTLS (the server's methods
//     too: srv.Serve, Shutdown, Close, ...) to dsthttp's, each a call on
//     the user's *http.Server (the std object in the real World);
//   - grpc.NewServer and NewClient to dstgrpc.NewServer and
//     NewClient (grpc's own calls in the real World), grpc's
//     interceptor options to dstgrpc's carrying ones, *grpc.ClientConn
//     and *grpc.Server to dstgrpc's (but in interceptor signatures);
//     options it can't see into are reported, as are grpc.Dial and
//     DialContext;
//   - file I/O to the World's FS: os.OpenFile, Mkdir, MkdirAll, Remove,
//     RemoveAll, Rename, Stat, ReadDir to w.FS()'s methods;
//     os.Open, Create, ReadFile, WriteFile, Link, Chmod, Chtimes,
//     Truncate, MkdirTemp, CreateTemp, DirFS (and ioutil's ReadFile,
//     WriteFile, TempDir, TempFile) and filepath.Walk, WalkDir and Glob to
//     dst's helpers, each os's or filepath's own function in the
//     production World; *os.File to dst.File, f.WriteString to
//     io.WriteString, f.Chmod, Readdir and Readdirnames to dst's helpers.
//     Names pass through unchanged: the production real World's FS is
//     the os package, so they mean what they did; a simulated disk (and a
//     real World made with a Dir) is rooted, so code that runs simulated
//     uses names relative to it. Calls with no World equivalent
//     (os.Chown, os.Symlink, (*os.File).Fd, ...) are reported.
//     -real-fs names files whose file I/O stays on the real filesystem
//     on purpose (tests' temporary directories, operator tools): base
//     name patterns, as path.Match takes them.
//
// -map rewrites calls of other functions and methods (a project's own
// clock wrappers, say) to functions that take the World first:
// -map 'example.com/clock.Now=example.com/app/dstclock.Now' turns
// clock.Now() into dstclock.Now(w), and
// '(example.com/clock.Mono).Elapsed=example.com/app/dstclock.Elapsed'
// turns m.Elapsed() into dstclock.Elapsed(w, m).
//
// Having written, it type-checks what it wrote: every package of the
// module with its tests, for this platform and for those the files it
// left out (build constraints) are built on. It exits 0 when the result
// compiles, 3 when only the __w places listed keep it from compiling, and
// 1, naming each place, when anything else does. The files stay
// rewritten then, as they do for __w: the rest of the migration is worth
// finishing by hand, and version control has the originals.
//
// The World expression is chosen by the enclosing method's receiver:
// -world 'Raft=$.w,NetworkTransport=$.w' uses r.w in methods of Raft
// whose receiver is named r. Elsewhere it writes __w, which won't
// compile: each such place needs a World passed in by hand. Review the
// result: the rewrite is mechanical, and code relying on raw channel
// identity, reflection over channels, or channels from other packages
// needs a person.
//
// -gosched names functions whose runtime.Gosched stays w.Gosched (a turn
// for others in a loop that makes its own progress) instead of w.Yield.
// -test-world may name its package by import path
// ('example.com/app/dstworld.Real()'): test files using it import it.
//
// A -world type whose template names a field it lacks ('Client=$.w',
// Client with no w) gets the field, w *dst.World, and its keyed
// literals where a World is at hand get w: w; a literal with none at
// hand, or a positional one, is reported for a person to finish. The
// field is nil until then, and in a zero value or another package's
// literal, so its uses read it as dst.Or(c.w).
//
// -world-param names functions given the World as a new first
// parameter, w, every call passing the World at hand; -world-field names
// config types (Config.World) whose functions take the World from that
// field through dst.Or (the World the code runs on when nil). A literal
// of a -world type that leaves its World field unset gets the World at
// hand.
//
// -world-ctx is the context-first codebase (most command-line tools:
// free functions handed a context.Context first, no World anywhere):
// each function with a context parameter and no World in reach takes its
// World from the context, w := dst.FromContext(ctx) once at the top,
// instead of a new parameter cascading to every caller across packages.
//
// Usage: dstmigrate [-world MAP] [-world-param FUNCS] [-world-field
// TYPE.FIELD] [-map MAP] [-tests] [-test-world EXPR] [-real-fs PATTERNS]
// [-gosched FUNCS] [-world-ctx] [-n] packages...
//
// Verified:
//   - [lstat-keeps-links] os.Lstat is kept and reported, not rewritten to
//     the World's Stat: the real World's Stat follows symbolic links, so
//     the rewrite would change what migrated code sees in production.
//   - [inexact-is-kept] A call is rewritten only to its exact World
//     equivalent, so migrated code behaves in production as it did; a
//     call without one (os.Chown, (*os.File).Fd, ...) is kept and
//     reported.
//   - [try-select-keeps-names] A select of one case and a default
//     rewritten as an if (TryRecv) declares no name its bodies refer to
//     from outside: its flag is got, or got1, ..., whichever the bodies
//     don't use, and a case whose variables the default uses (by name)
//     becomes a dst.Select instead.
//   - [recv-in-any-assignment] A receive becomes c.Recv() only as the
//     whole right side of v = <-c, v, ok = <-c (or :=); in any other
//     assignment (x += <-c, a, b := <-c, 2) it is dstRecv(c).
//   - [labeled-select] A labeled select's label moves to the switch that
//     runs its case bodies, so a break to it leaves the same statement.
//   - [foreign-select] A select case receiving from a channel that stays
//     raw (of a package the run doesn't migrate) receives from dst.RecvOnly(ch): it builds,
//     and the real World waits on it as before (a simulated World can't,
//     as reported). A select sending on one is reported and left.
//   - [foreign-by-type] Whether a variable's channel is the package's own
//     is decided by where its values come from, not how it is written: a
//     variable set from another package's channel (done := ctx.Done()), or
//     from such a variable, and one handed to another package's function
//     taking a channel (signal.Notify), stays a raw channel, its make and
//     type with it, and is reported.
//   - [ctx-done-recv] A statement <-ctx.Done() becomes
//     dst.Done(ctx).Recv(): <-ctx.Done() in the real World, a wait on the
//     simulated context in a simulation.
//   - [recv-helper-per-package] dstRecv is written once per package
//     name: dst_recv.go for the package, dst_recv_x_test.go for its
//     external test package, so neither replaces the other.
//   - [renamed-imports] A rewritten package's names are found by the
//     package they resolve to, under any import name (gosync.Mutex).
//   - [dot-imports-reported] A dot import of a package the migration
//     rewrites is reported: its unqualified names are left as they are.
//   - [gosched-advice] Each runtime.Gosched made w.Yield is reported,
//     naming w.Gosched (and -gosched) for a loop that makes its own
//     progress.
//   - [named-chan-types] A channel type the package names (type Events
//     chan Event, type Pipe[T any] chan T) becomes an alias of dst.Chan,
//     and make(Events, n) dst.MakeChan[Event](w, n), so its values keep
//     Chan's methods. One with methods of its own (or generic, under a
//     go.mod before go1.24, which has no generic aliases) can't: it stays
//     a raw channel, type, make and uses, and is reported.
//   - [own-world-param] A function or function literal with a *dst.World
//     parameter uses it as the World inside it (func(w *dst.World) {
//     time.Sleep(d) } is w.Sleep(d)), not __w, unless -world maps its
//     receiver.
//   - [names-dont-collide] A local variable or parameter named dst, which
//     would hide package dst, is renamed (and reported); a type the
//     generated code names is spelled as its file imports the package,
//     importing it where the file doesn't; -world-param passes the World
//     only to calls of the listed functions of the run's packages that
//     take the parameter.
//   - [raw-with-its-select] A select sending on a channel that stays raw
//     can't become dst.Select: the package's other channels in it, and
//     those assigned to or from them, stay raw too, with their makes and
//     types, and the reason given is the real one.
//   - [added-field-nil-safe] A -world type that gets its World field from
//     the migration works as it did where nothing sets the field (a zero
//     value, new, another package's literal): its methods read the field
//     through dst.Or, a second run's too.
//   - [world-from-context] With -world-ctx, a function with a
//     context.Context parameter and no World in reach (not a -world
//     receiver, a -world-param function, a World parameter, or a
//     -world-field config) gets w := dst.FromContext(ctx) once at the
//     top, and its World operations use that w, instead of a new World
//     parameter; a function that already has the line (a second run)
//     uses it and is changed no further. One that declares w for
//     something else is reported and left.
//   - [func-values] A function the migration rewrites when called, used
//     as a value instead (clock{now: time.Now}), becomes the World's
//     function of the same signature where there is one (w.Now; w.Sleep,
//     w.MathRand().Intn, w.Rand().IntN, w.Net().Dial, w.FS().Stat,
//     dsthttp.DefaultClient(w).Get, ...), bound where the value is taken;
//     one whose call takes another shape (os.ReadFile, context.WithTimeout,
//     a -map function, ...) is reported, as it would stay the real one.
//   - [migrated-lints-and-simulates] A package of ordinary Go
//     (goroutines, channels, select, timers, sync's locks, os files)
//     whose type has a World field, migrated with -world and nothing
//     else changed, vets, has nothing dstlint reports, and runs under a
//     simulation: its simulated test passes, and catches a planted bug.
//   - [atomic-retype] A variable or field sync/atomic's integer functions
//     use becomes dst's typed atomic, and those calls its methods, only
//     when it is the package's own, unexported, declared without a value
//     or with a constant zero (n := int32(0) becomes var n dst.Int32),
//     apart from variables that stay, and every use of it is an atomic
//     call's operand; otherwise it stays, its declaration and every
//     call on it alike, reported with the reason. sync/atomic's types become dst's of the same name unless
//     the package hands one to another package's function.
//   - [flags-checked-first] A -test-world that isn't a Go expression is
//     an error before any file is rewritten, not a panic partway
//     through a package.
//   - [fallback-after-nil-check] -world-field's read of the World from
//     a config passed by pointer (w := dst.Or(opts.World)) never
//     dereferences a nil the original didn't: it goes where the function
//     shows the pointer isn't nil, and before its first use of the
//     World (just before the first statement that always reads through
//     the pointer, or just after an `if opts == nil` that returns,
//     panics or sets a new value, whichever comes first). When the
//     function shows no such place, the read is guarded (`if opts !=
//     nil`), after a default the function gives a nil, and reported.
//   - [reports-no-world-form] A use of a library entry point with no
//     rewrite (tls.Dial, sql.Open, syscall.Write, ...) is kept and
//     reported with what to do.
//   - [takes-chan-params] Only a channel handed to another package's
//     parameter declared a channel stays raw: one handed to an any, or to
//     a type parameter (log.Println(c), list.PushBack(c)), is converted.
//   - [world-field-methods] The methods of a -world-field type read its
//     World through dst.Or, as -world's do for an added field.
//   - [warns-exported-channels] Each channel type in exported API that is
//     retyped is reported.
//   - [keeps-select-comment] A comment between select { and its first case
//     is kept, before the dst.Select.
//   - [done-into-retyped] Where a context's Done() meets a channel the
//     migration retypes (a result, a field, a parameter, an element, a
//     send) it becomes dst.Done(ctx). A variable that only holds contexts'
//     Done stays raw; one that is a parameter or also holds the package's
//     own channel is retyped.
//   - [outside-chan-types] A channel type declared by name in a package
//     the run doesn't migrate (ginkgo.Done) can't be retyped: every
//     operation on such a value stays raw and is reported, and channels
//     made to be one stay raw.
//   - [marks-simulated] A package it rewrites gets //dst:simulated
//     (the line before the package clause of its first rewritten non-test
//     file, a directive godoc doesn't show) unless a file of it has one,
//     and the summary says so.
//   - [counts-placeholders] Each __w it writes (no World at hand) is
//     listed by line and column under its file, and the summary counts
//     them: the code won't compile until each is wired.
//   - [second-run-no-op] A second run, with the same flags, on a package
//     it migrated (its __w wired) rewrites nothing and marks nothing.
//   - [process-calls] os's process identity, environment and exit
//     (Getpid, Getppid, Hostname, Getenv, LookupEnv, Setenv, Unsetenv,
//     Clearenv, Environ, ExpandEnv, Exit), called or used as values,
//     become the World's methods of the same name (os.Getenv(k) is
//     w.Getenv(k); os.Exit is w.Exit), which are os's in the real World:
//     the program behaves the same, deferred functions skipped by Exit
//     included. log.Fatal and its kin stay (dstlint reports them):
//     rewriting them would change what is logged.
//   - [checks-output] What a run writes (or would, with -n) is
//     type-checked, tests included, for this platform and those its left
//     out files build on. An error in a package that compiled for that
//     platform before is named with its position and platforms, and the
//     run exits 1; with only undeclared __w left, it exits 3.
//   - [migrates-together] Packages migrated in one run agree: one that uses
//     a channel another declares (a call's result, a field, a parameter it
//     hands one to) uses it as a dst.Chan if the run retypes it, and as a
//     raw channel if it stays one, whatever the order of the packages. What
//     a file that uses cgo declares stays raw, as such a file isn't
//     rewritten. A package left out of the run that uses
//     such a channel no longer compiles, before or after: the run says to
//     name both in one.
//   - [cgo-unchecked] A cgo package that cgo could not run on (a package
//     it imports doesn't compile, or there is no C compiler for the
//     platform) is named as not checked, not as an error; it doesn't
//     change the exit status.
//   - [ignored-files-reported] Each .go file of a migrated package that
//     build constraints leave out of the run is named, with platforms
//     that build it, as not migrated.
//   - [loads-or-says-why] A run that loads nothing, or whose packages
//     every one fails to load because the tool's Go is older than the
//     module's ("package requires newer Go version", "go.mod requires
//     go >= ...": go list answers a too-new go directive with no
//     packages and no error, so the run would otherwise change nothing
//     and exit 0), exits non-zero, naming the cause and the fix (build
//     the tool with the project's toolchain). dstlint's pre-check says
//     the same before its checker fails the run.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/printer"
	"go/scanner"
	"go/token"
	"go/types"
	"go/version"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ast/astutil"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/imports"

	"github.com/prince776/go-dst-kit/dstlint/internal/loadfail"
	"github.com/prince776/go-dst-kit/dstlint/internal/subst"
)

const (
	dstPath       = "github.com/prince776/go-dst-kit/dst"
	dsthttpPath   = "github.com/prince776/go-dst-kit/integration/dsthttp"
	dstgrpcPath   = "github.com/prince776/go-dst-kit/integration/dstgrpc"
	realworldPath = "github.com/prince776/go-dst-kit/realworld"
	grpcPath      = "google.golang.org/grpc"
)

// grpcInterceptors are grpc's interceptor options; each becomes
// dstgrpc's carrying one (the same grpc option in the real World, its
// interceptor carried into a simulated one).
var grpcInterceptors = map[string]bool{"UnaryInterceptor": true, "StreamInterceptor": true, "ChainUnaryInterceptor": true,
	"ChainStreamInterceptor": true, "WithUnaryInterceptor": true, "WithStreamInterceptor": true,
	"WithChainUnaryInterceptor": true, "WithChainStreamInterceptor": true}

// grpcChecked are grpc's credential options: a simulated World checks
// them as grpc does (NewClient refuses a client without any).
var grpcChecked = map[string]bool{"WithTransportCredentials": true, "WithCredentialsBundle": true, "WithInsecure": true, "Creds": true}

// serverLit builds &http.Server{Handler: h} (Addr: addr too, if given):
// the *http.Server dsthttp's calls take, from http.Serve's handler or
// http.ListenAndServe's address and handler.
func serverLit(h, addr ast.Expr) ast.Expr {
	elts := []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("Handler"), Value: h}}
	if addr != nil {
		elts = append([]ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("Addr"), Value: addr}}, elts...)
	}
	return &ast.UnaryExpr{
		Op: token.AND,
		X: &ast.CompositeLit{
			Type: sel(ast.NewIdent("http"), "Server"),
			Elts: elts,
		},
	}
}

// httpServerMethod rewrites a call on an *http.Server — srv.Serve(ln),
// ListenAndServe, ServeTLS, ListenAndServeTLS, Shutdown(ctx) or Close() —
// to dsthttp's call of the same name with the World and the server first.
func (m *migrator) httpServerMethod(n *ast.CallExpr, s *ast.SelectorExpr, pos token.Pos) bool {
	p, ok := m.info.TypeOf(s.X).(*types.Pointer)
	if !ok {
		return false
	}
	named, ok := p.Elem().(*types.Named)
	if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != "net/http" || named.Obj().Name() != "Server" {
		return false
	}
	switch s.Sel.Name {
	case "Serve", "ServeTLS", "ListenAndServe", "ListenAndServeTLS", "Shutdown", "Close":
	default:
		return false
	}
	n.Fun = sel(ast.NewIdent("dsthttp"), s.Sel.Name)
	n.Args = append([]ast.Expr{m.w(), s.X}, n.Args...)
	m.need(dsthttpPath)
	setPos(n, pos)
	m.changes++
	return true
}

// grpcCall rewrites grpc.NewServer and grpc.NewClient to dstgrpc's exact
// constructors and grpc's interceptor options to dstgrpc's carrying
// ones, and reports what a simulated World won't see.
func (m *migrator) grpcCall(n *ast.CallExpr, s *ast.SelectorExpr, pos token.Pos) {
	name := s.Sel.Name
	switch {
	case name == "NewServer" || name == "NewClient":
		opts := n.Args
		if name == "NewClient" && len(opts) > 0 {
			opts = opts[1:]
		}
		m.grpcOptions(n, name, opts)
		n.Fun = sel(ast.NewIdent("dstgrpc"), name)
		n.Args = append([]ast.Expr{m.w()}, n.Args...)
	case grpcInterceptors[name]:
		n.Fun = sel(ast.NewIdent("dstgrpc"), name+"Option")
	case name == "Dial" || name == "DialContext":
		m.warn(n, "grpc."+name+" has no World equivalent (it connects at once, by the passthrough resolver); grpc.NewClient has (dstgrpc.NewClient)")
		return
	default:
		return
	}
	m.need(dstgrpcPath)
	setPos(n, pos)
	m.changes++
}

// grpcOptions reports the options of a grpc.NewServer or NewClient call
// that a simulated World won't apply: grpc options other than
// interceptors and credentials (its transport isn't grpc's), and any
// option this tool can't see into (a variable, another package's
// function, a spread slice), whose interceptors would not run there.
func (m *migrator) grpcOptions(n *ast.CallExpr, fn string, opts []ast.Expr) {
	for i, o := range opts {
		if c, ok := o.(*ast.CallExpr); ok {
			if s, ok := c.Fun.(*ast.SelectorExpr); ok {
				if id, ok := s.X.(*ast.Ident); ok {
					if m.info.Uses[id] == nil && id.Name == "dstgrpc" {
						continue // an interceptor option this migration just rewrote
					}
					if pn, ok := m.info.Uses[id].(*types.PkgName); ok {
						switch pn.Imported().Path() {
						case grpcPath:
							if grpcInterceptors[s.Sel.Name] || grpcChecked[s.Sel.Name] {
								continue
							}
							m.warn(o, "grpc."+s.Sel.Name+" (an option of grpc."+fn+") has no effect in a simulated World, whose transport isn't grpc's")
							continue
						case dstgrpcPath:
							continue
						}
					}
				}
			}
		}
		what := "this option"
		if n.Ellipsis.IsValid() && i == len(opts)-1 {
			what = "these options"
		}
		m.warn(o, "dstmigrate can't see into "+what+" of grpc."+fn+": an interceptor in them would not run in a simulated World (make it with dstgrpc.UnaryInterceptorOption and its kin)")
	}
}

// markInterceptorConns records in keepGRPC the *grpc.ClientConn types in
// d's interceptor signatures.
func (m *migrator) markInterceptorConns(d ast.Node) {
	ast.Inspect(d, func(n ast.Node) bool {
		ft, ok := n.(*ast.FuncType)
		if !ok || ft.Params == nil {
			return true
		}
		interceptor := false
		for _, f := range ft.Params.List {
			if named, ok := m.info.TypeOf(f.Type).(*types.Named); ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == grpcPath &&
				(named.Obj().Name() == "UnaryInvoker" || named.Obj().Name() == "Streamer") {
				interceptor = true
			}
		}
		if interceptor {
			for _, f := range ft.Params.List {
				if m.keepGRPC == nil {
					m.keepGRPC = map[ast.Node]bool{}
				}
				m.keepGRPC[f.Type] = true
			}
		}
		return true
	})
}

// grpcClientMethods are the *grpc.ClientConn methods dstgrpc.ClientConn
// has; grpcServerMethods the *grpc.Server ones *dstgrpc.Server has.
var (
	grpcClientMethods = map[string]bool{"Invoke": true, "NewStream": true, "Close": true}
	grpcServerMethods = map[string]bool{"RegisterService": true, "Serve": true, "Stop": true, "GracefulStop": true}
)

// grpcMethod reports a method call on a *grpc.ClientConn or *grpc.Server
// (which the migration makes dstgrpc's) that dstgrpc's lacks.
func (m *migrator) grpcMethod(n *ast.CallExpr, s *ast.SelectorExpr) {
	p, ok := m.info.TypeOf(s.X).(*types.Pointer)
	if !ok {
		return
	}
	named, ok := p.Elem().(*types.Named)
	if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != grpcPath {
		return
	}
	switch named.Obj().Name() {
	case "ClientConn":
		if !grpcClientMethods[s.Sel.Name] {
			m.warn(n, "(*grpc.ClientConn)."+s.Sel.Name+" isn't part of dstgrpc.ClientConn")
		}
	case "Server":
		if !grpcServerMethods[s.Sel.Name] {
			m.warn(n, "(*grpc.Server)."+s.Sel.Name+" isn't part of *dstgrpc.Server")
		}
	}
}

// need records that the file's rewrites use package path.
func (m *migrator) need(path string) {
	if m.imports == nil {
		m.imports = map[string]bool{}
	}
	m.imports[path] = true
}

func main() {
	worldFlag := flag.String("world", "", "receiver type -> World expression, $ for the receiver: 'Raft=$.w,Pool=$.world'")
	dryRun := flag.Bool("n", false, "print the files instead of writing them")
	tests := flag.Bool("tests", false, "also rewrite the packages' tests (from the package's test build, in the same pass)")
	testWorld := flag.String("test-world", "__w", "the World expression in test files where no -world mapping applies; a package by import path ('example.com/app/dstworld.Real()') is imported where used")
	mapFlag := flag.String("map", "", "calls rewritten to a function taking the World first: 'importpath.Func=importpath.Func,(importpath.Type).Method=importpath.Func'")
	realFS := flag.String("real-fs", "", "files whose os file I/O is left as is, by base name pattern: 'peersjson.go,*_test.go'")
	worldParamFlag := flag.String("world-param", "", "functions given the World as a new first parameter, w, with every call passing the World at hand: 'Func,Type.Method'")
	worldFieldFlag := flag.String("world-field", "", "config types whose field holds the World: a function given one takes its World from the field (dst.Or: the World the code runs on when nil); the field is added if missing: 'Config.World'")
	worldCtxFlag := flag.Bool("world-ctx", false, "functions with a context.Context parameter and no World in reach take the World from the context: insert w := dst.FromContext(ctx) once at the top and use it, instead of adding a World parameter")
	goschedFlag := flag.String("gosched", "", "functions whose runtime.Gosched is a turn for others in a loop that makes its own progress, kept as w.Gosched (elsewhere it becomes w.Yield): 'Type.Method,Func'")
	flag.Parse()
	gosched := map[string]bool{}
	for _, name := range strings.Split(*goschedFlag, ",") {
		if name = strings.TrimSpace(name); name != "" {
			gosched[name] = false // set once a function of that name is met
		}
	}
	if tw, _ := worldImport(*testWorld); tw != "" {
		if _, err := parseExpr(tw); err != nil {
			fatal(fmt.Errorf("-test-world %q isn't a Go expression: %v", *testWorld, err))
		}
	}
	threading := parseWorldThreading(*worldParamFlag, *worldFieldFlag)
	worlds := map[string]string{}
	for _, kv := range strings.Split(*worldFlag, ",") {
		if k, v, ok := strings.Cut(strings.TrimSpace(kv), "="); ok {
			worlds[k] = v
		}
	}
	callMaps, err := parseMaps(*mapFlag)
	if err != nil {
		fatal(err)
	}
	cfg := &packages.Config{Mode: packages.NeedName | packages.NeedModule | packages.NeedFiles | packages.NeedCompiledGoFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo, Tests: *tests}
	pkgs, err := packages.Load(cfg, flag.Args()...)
	// A load that found nothing, or failed only because the tool's Go is
	// older than the module's, must not read as a quiet pass
	// ([loads-or-says-why]).
	if why := loadfail.Check(err, pkgs, flag.Args()); why != "" {
		fatal(errors.New(why))
	}
	if err != nil {
		fatal(err)
	}
	if packages.PrintErrors(pkgs) > 0 {
		if usesMigrated(pkgs) {
			fmt.Fprintln(os.Stderr, "dstmigrate: a package these import was migrated before them, and its channels are dst.Chan now: "+
				"migrate a package together with those that use its channels, in one run (restore it from version control, then dstmigrate ./a ./b, or ./...)")
		}
		os.Exit(1)
	}
	seen := map[string]bool{}
	out := output{written: map[string][]byte{}, original: map[string][]byte{}, placeholders: map[string][]byte{}, run: map[string]bool{}}
	for _, pkg := range pkgs {
		for _, f := range slices.Concat(pkg.GoFiles, pkg.CompiledGoFiles) {
			out.run[f] = true
		}
	}
	ignored := ignoredFiles(pkgs)
	threading.declare(pkgs)
	// Every package's raw channels first: one that uses another's channel
	// must know whether this run retypes it.
	migrators := map[*packages.Package]*migrator{}
	for _, pkg := range pkgs {
		if *tests && skipForTests(pkg, pkgs) {
			continue
		}
		tw, twPath := worldImport(*testWorld)
		m := &migrator{testWorld: tw, testWorldPath: twPath, pkg: pkg.Types, fset: pkg.Fset, info: pkg.TypesInfo, worlds: worlds, maps: callMaps, gosched: gosched, threading: &threading, worldCtx: *worldCtxFlag}
		m.missing = missingWorldFields(pkg.Types, worlds)
		m.worlds = orWorlds(worlds, m.missing, pkg.Syntax)
		m.atomics = planAtomics(pkg.Syntax, pkg.TypesInfo, pkg.Types, pkg.Fset)
		threading.skipFiles(pkg)
		migrators[pkg] = m
	}
	shareAllRaw(&threading, pkgs, migrators)
	for _, pkg := range pkgs {
		m := migrators[pkg]
		if m == nil {
			continue
		}
		marked := hasMarker(pkg.Syntax)
		for i, f := range pkg.Syntax {
			name := pkg.CompiledGoFiles[i]
			if strings.HasSuffix(name, ".go") == false || seen[name] {
				continue // generated test main, or a file already done
			}
			seen[name] = true
			m.inTest = strings.HasSuffix(name, "_test.go")
			m.realFS = matchAny(*realFS, filepath.Base(name))
			m.plans = nil
			if !m.file(f) {
				continue
			}
			var buf bytes.Buffer
			if err := format.Node(&buf, pkg.Fset, f); err != nil {
				var raw bytes.Buffer
				printer.Fprint(&raw, pkg.Fset, f)
				fatal(fmt.Errorf("%s: %w\n%s", name, err, raw.String()))
			}
			// Plans were made after each select's children (inner first);
			// the text pass counts in source order (outer first).
			sort.Slice(m.plans, func(i, j int) bool { return m.plans[i].pos < m.plans[j].pos })
			spliced, err := spliceSelects(name, buf.Bytes(), m.plans)
			if err != nil {
				fatal(fmt.Errorf("%s: %w", name, err))
			}
			spliced = m.spliceWorld(spliced)
			m.fills = nil
			if formatted, err := format.Source(spliced); err == nil {
				spliced = formatted
			}
			src, err := imports.Process(name, spliced, nil)
			if err != nil {
				src = buf.Bytes() // left for the compile check to explain
			}
			if !marked && !m.inTest {
				// The package is simulated code now: say so where dstlint
				// and a reader look ([marks-simulated]).
				src = markSimulated(src)
				marked = true
				fmt.Fprintf(os.Stderr, "marked %s simulated (//dst:simulated in %s)\n", pkg.Types.Name(), filepath.Base(name))
			}
			orig, err := os.ReadFile(name)
			if err != nil {
				fatal(err)
			}
			out.original[name], out.written[name] = orig, src
			holes := placeholders(src)
			if len(holes) > 0 {
				unwired.files++
				unwired.places += len(holes)
				out.declarePlaceholder(pkg.Types, filepath.Dir(name), f.Name.Name)
			}
			if *dryRun {
				fmt.Printf("// ---- %s\n%s", name, src)
				if len(holes) > 0 {
					fmt.Fprintf(os.Stderr, "%s: %s: %s\n", name, needWorld(len(holes)), strings.Join(holes, ", "))
				}
				continue
			}
			if err := os.WriteFile(name, src, 0o644); err != nil {
				fatal(err)
			}
			fmt.Fprintf(os.Stderr, "rewrote %s (%d changes)\n", name, m.changes)
			if len(holes) > 0 {
				fmt.Fprintf(os.Stderr, "  %s: %s\n", needWorld(len(holes)), strings.Join(holes, ", "))
			}
		}
		if m.needRecv {
			// The helper for receives used as a value, once per package:
			// an external test package (p_test) gets its own, in a test
			// file of its own, beside the package's ([recv-helper-per-package]).
			dir := filepath.Dir(pkg.CompiledGoFiles[0])
			helper := filepath.Join(dir, recvHelperFile(pkg.Types.Name()))
			orig, err := os.ReadFile(helper)
			if err != nil {
				orig = []byte("package " + pkg.Types.Name() + "\n")
			}
			out.original[helper], out.written[helper] = orig, []byte(recvHelper(pkg.Types.Name()))
			if !*dryRun {
				if err := os.WriteFile(helper, out.written[helper], 0o644); err != nil {
					fatal(err)
				}
			}
		}
	}
	for _, f := range ignored {
		where := "no platform tried builds it with this Go (an ignore tag, or a Go version constraint)"
		if len(f.on) > 0 {
			var on []string
			for _, p := range f.on {
				on = append(on, p.String())
			}
			where = "it is built on " + strings.Join(on, ", ")
		}
		fmt.Fprintf(os.Stderr, "%s: NOT migrated: build constraints leave it out of this run (%s/%s), and %s; check it by hand (GOOS=... dstlint reports what escapes)\n",
			f.name, hostPlatform().goos, hostPlatform().goarch, where)
	}
	compiles := true
	if len(out.written) > 0 {
		compiles = compileCheck(out, checkPatterns(pkgs, flag.Args()), ignored, *dryRun, *tests)
	}
	if unwired.places > 0 {
		fmt.Fprintf(os.Stderr, "dstmigrate: %s, in %d files (listed above): the code won't compile until each is given one (-world, -world-param or -world-field, or by hand; by hand, a file may need its import of "+dstPath+" back: goimports adds it)\n",
			needWorld(unwired.places), unwired.files)
	}
	for _, name := range slices.Sorted(maps.Keys(gosched)) {
		if !gosched[name] {
			fmt.Fprintf(os.Stderr, "dstmigrate: -gosched names %s, which no migrated package has\n", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(threading.params)) {
		if !threading.params[name] {
			fmt.Fprintf(os.Stderr, "dstmigrate: -world-param names %s, which no migrated package declares\n", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(threading.fields)) {
		if !threading.met[name] {
			fmt.Fprintf(os.Stderr, "dstmigrate: -world-field names %s, which no migrated package declares\n", name)
		}
	}
	// [checks-output]
	switch {
	case !compiles:
		os.Exit(1)
	case len(out.placeholders) > 0: // a __w the package doesn't declare
		os.Exit(exitPlaceholders)
	}
}

// exitPlaceholders is the exit status when the only thing that keeps the
// result from compiling is the __w places left for a person.
const exitPlaceholders = 3

// declarePlaceholder declares __w for the compile check in the package
// name at dir, unless the package declares one of its own.
func (o output) declarePlaceholder(pkg *types.Package, dir, name string) {
	if pkg.Name() == name && pkg.Scope().Lookup("__w") != nil {
		return
	}
	file := "zz_dstmigrate_placeholder.go"
	if strings.HasSuffix(name, "_test") {
		file = "zz_dstmigrate_placeholder_x_test.go"
	}
	file = filepath.Join(dir, file)
	o.placeholders[file] = []byte("package " + name + "\n\nimport dstPlaceholder \"" + dstPath + "\"\n\nvar __w *dstPlaceholder.World\n")
}

// hasMarker reports whether any of files has a //dst:simulated comment.
func hasMarker(files []*ast.File) bool {
	for _, f := range files {
		for _, cg := range f.Comments {
			for _, c := range cg.List {
				if strings.TrimSpace(c.Text) == "//dst:simulated" {
					return true
				}
			}
		}
	}
	return false
}

var packageClause = regexp.MustCompile(`(?m)^package \w+`)

// markSimulated puts //dst:simulated on the line before src's package
// clause: a directive, which godoc doesn't show.
func markSimulated(src []byte) []byte {
	loc := packageClause.FindIndex(src)
	if loc == nil {
		return src
	}
	return append(append(append([]byte{}, src[:loc[0]]...), "//dst:simulated\n"...), src[loc[0]:]...)
}

// unwired counts the __w placeholders the migration wrote.
var unwired struct{ files, places int }

// needWorld says how many places need a World.
func needWorld(n int) string {
	if n == 1 {
		return "1 place needs a World (__w)"
	}
	return fmt.Sprintf("%d places need a World (__w)", n)
}

// placeholders lists the line:column of each __w in src.
func placeholders(src []byte) []string {
	var sc scanner.Scanner
	fset := token.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(src))
	sc.Init(file, src, nil, 0)
	var at []string
	for {
		pos, tok, lit := sc.Scan()
		if tok == token.EOF {
			return at
		}
		if tok == token.IDENT && lit == "__w" {
			p := fset.Position(pos)
			at = append(at, fmt.Sprintf("%d:%d", p.Line, p.Column))
		}
	}
}

// rewrittenPkgs are the packages whose names the migration rewrites
// (when qualified: a dot import's are reported instead).
var rewrittenPkgs = map[string]bool{"time": true, "sync": true, "context": true, "math/rand": true, "math/rand/v2": true,
	"crypto/rand": true, "runtime": true, "os": true, "io": true, "io/ioutil": true, "path/filepath": true, "net": true,
	"net/http": true, grpcPath: true, atomicPath: true}

// pkgName is the import path of the package id names, or "" if it names
// none: sync for both sync.Mutex and gosync.Mutex.
func (m *migrator) pkgName(id *ast.Ident) string {
	if pn, ok := m.info.Uses[id].(*types.PkgName); ok {
		return pn.Imported().Path()
	}
	return ""
}

// recvHelperFile is the file dstRecv is written to for package name: an
// external test package's is a test file of its own, so it neither
// replaces the package's nor joins the package's build.
func recvHelperFile(name string) string {
	if strings.HasSuffix(name, "_test") {
		return "dst_recv_x_test.go"
	}
	return "dst_recv.go"
}

// recvHelper is the source of dstRecv for package name.
func recvHelper(name string) string {
	return "package " + name + "\n\nimport \"" + dstPath + "\"\n\n" +
		"// dstRecv is <-c where only the value is used (written by dstmigrate).\n" +
		"func dstRecv[T any](c dst.Chan[T]) T { v, _ := c.Recv(); return v }\n"
}

type migrator struct {
	// keepGRPC are the *grpc.ClientConn types in interceptor signatures
	// (a parameter list with a grpc.UnaryInvoker or grpc.Streamer): grpc
	// passes its own connection there, so they stay grpc's.
	keepGRPC  map[ast.Node]bool
	warned    map[string]bool
	atomics   atomicPlan // the package's sync/atomic uses (atomics.go)
	testWorld string
	// gosched names the functions (Type.Method, Func) whose
	// runtime.Gosched stays w.Gosched; a value is set once one is met.
	gosched map[string]bool
	// threading is -world-param and -world-field.
	threading *worldThreading
	// worldCtx is -world-ctx: a function with a context.Context
	// parameter and no World in reach takes its World from the context
	// (w := dst.FromContext(ctx)) instead of a new parameter.
	worldCtx bool
	// funcName is the function being rewritten, as gosched names it.
	funcName string
	// testWorldPath is the package testWorld's expression uses, imported
	// where it is used ("" for none).
	testWorldPath string
	inTest        bool
	realFS        bool // the file's os file I/O is left as is (-real-fs)
	pkg           *types.Package
	fset          *token.FileSet
	info          *types.Info
	worlds        map[string]string
	maps          map[string]mapping // -map: calls rewritten to a function taking the World
	imports       map[string]bool    // packages the file's rewrites need
	changes       int
	needRecv      bool
	world         string   // the World expression in the current function
	wUses         int      // how often a World expression was written
	fills         []string // the file's World fields fillWorld leaves to spliceWorld
	// worldArgs are the World arguments worldParamCall passed: a go
	// statement doesn't copy them first (a World doesn't change).
	worldArgs map[ast.Expr]bool
	plans     []selectPlan // the file's selects, in source order, for the text pass
	selN      int
	mutated   map[types.Object]bool // the file's variables that change (mutatedIn)
	// raw are the file's channel variables that stay raw channels: set
	// from another package's channel (ctx.Done(), a library's), or
	// handed to another package's function that takes a channel
	// (signal.Notify). keep are their make calls and channel types,
	// left as they are (rawChans).
	raw  map[types.Object]bool
	keep map[ast.Node]bool
	// missing are the package's -world types whose template names a
	// field they lack (Client=$.w, Client without w): the field is added,
	// and their keyed literals get it (missingWorldFields).
	missing map[string]string
	// pkgRaw are the package's channels that stay raw because of the
	// selects they are in (sharedRaw).
	pkgRaw  map[types.Object]bool
	quiet   bool      // warn says nothing: a round of shareAllRaw
	curFile *ast.File // the file being rewritten
	// typeImports are the imports generated types need that the file
	// lacks: path to the name it is imported under.
	typeImports map[string]string
}

// isChan reports whether e is a channel this migration converts: one of
// the package's own, not one another package hands out (ctx.Done(), a
// library's field), which stays a raw channel.
// namedChan reports whether t is a channel type this package declares by
// name (type Events chan Event; Pipe[T] for type Pipe[T any] chan T).
func (m *migrator) namedChan(t types.Type) (*types.Named, bool) {
	n, ok := types.Unalias(t).(*types.Named)
	if !ok || n.Obj().Pkg() != m.pkg {
		return nil, false
	}
	_, isChan := n.Underlying().(*types.Chan)
	return n, isChan
}

// retypes reports whether the channel type t is one the migration
// rewrites: not another kind of type, nor a named one that stays raw.
func (m *migrator) retypes(t types.Type) bool {
	if _, ok := t.Underlying().(*types.Chan); !ok {
		return false
	}
	if m.outsideChan(t) != nil {
		return false
	}
	named, ok := m.namedChan(t)
	return !ok || m.aliasable(named)
}

// outsideChan is t if it is a channel type declared by name in a package
// this run doesn't migrate (ginkgo.Done), which therefore stays what it is,
// or one a run's package declares that can't be an alias.
func (m *migrator) outsideChan(t types.Type) *types.Named {
	n, ok := types.Unalias(t).(*types.Named)
	if !ok || n.Obj().Pkg() == nil || n.Obj().Pkg() == m.pkg {
		return nil
	}
	if _, isChan := n.Underlying().(*types.Chan); !isChan {
		return nil
	}
	if m.ours(n.Obj().Pkg()) && m.aliasable(n) {
		return nil // its own package makes it an alias of dst.Chan
	}
	return n
}

// whyOutside says why a value of the type n stays a raw channel.
func whyOutside(n *types.Named) string {
	return "a " + n.Obj().Pkg().Name() + "." + n.Obj().Name() + ", a channel type " + n.Obj().Pkg().Path() + " declares, which dstmigrate can't retype"
}

// aliasable reports whether a named channel type can become an alias of
// dst.Chan ([named-chan-types]): it has no methods (a defined type over
// dst.Chan would lose Chan's own, and an alias can't have its own), and,
// generic, the package's Go version has generic aliases (go1.24).
func (m *migrator) aliasable(n *types.Named) bool {
	return m.whyNotAlias(n) == ""
}

func (m *migrator) whyNotAlias(n *types.Named) string {
	o := n.Origin()
	if o.NumMethods() > 0 {
		return "it has methods, and dst.Chan's can't join them (rewrite it by hand: a struct embedding dst.Chan, say)"
	}
	if o.TypeParams().Len() > 0 && m.pkg.GoVersion() != "" && version.Compare(m.pkg.GoVersion(), "go1.24") < 0 {
		return "it is generic, and a generic alias needs go1.24 in go.mod"
	}
	return ""
}

func (m *migrator) isChan(e ast.Expr) bool {
	t := m.info.TypeOf(e)
	if t == nil {
		return false
	}
	if o := m.chanObj(e); o != nil && m.pkgRaw[o] {
		return false // reported where it was found (sharedRaw)
	}
	if _, ok := t.Underlying().(*types.Chan); !ok {
		return false
	}
	if n := m.outsideChan(t); n != nil {
		m.warn(e, m.exprString(e)+" is "+whyOutside(n)+": its operations stay raw, and waiting on it can't be simulated")
		return false
	}
	if named, ok := m.namedChan(t); ok && !m.aliasable(named) {
		m.warn(e, "named channel type "+named.Obj().Name()+" stays a raw channel: "+m.whyNotAlias(named))
		return false
	}
	if m.foreign(e) {
		if !m.inTest && m.ctxDone(e) == "" {
			m.warn(e, "a channel from another package stays raw; waiting on it can't be simulated")
		}
		return false
	}
	return true
}

// foreign reports whether e is a channel from another package that stays
// raw: a call to a function or method declared there, or a field of a type
// declared there, unless this run retypes it with its package.
func (m *migrator) foreign(e ast.Expr) bool {
	var obj types.Object
	switch x := ast.Unparen(e).(type) {
	case *ast.Ident:
		obj = m.info.Uses[x]
		if m.raw[obj] {
			return true // set from another package's channel, or handed to one
		}
	case *ast.CallExpr:
		switch f := ast.Unparen(x.Fun).(type) {
		case *ast.Ident:
			obj = m.info.Uses[f]
		case *ast.SelectorExpr:
			obj = m.info.Uses[f.Sel]
		}
	case *ast.SelectorExpr:
		obj = m.info.Uses[x.Sel]
		// A timer's or ticker's C: the migration makes it a dst.Timer's.
		if v, ok := obj.(*types.Var); ok && v.IsField() && v.Name() == "C" && v.Pkg() != nil && v.Pkg().Path() == "time" {
			return false
		}
	}
	if m.ctxDone(e) != "" {
		return true // a context's Done: select cases use dst.OnDone; elsewhere it stays raw
	}
	if fn, ok := obj.(*types.Func); ok && fn.Pkg() != nil && fn.Pkg().Path() == "time" && (fn.Name() == "After" || fn.Name() == "Tick") {
		return false // the migration makes it the World's
	}
	if obj == nil || obj.Pkg() == nil || obj.Pkg() == m.pkg {
		return false
	}
	return !m.ours(obj.Pkg()) || m.rawElsewhere(obj)
}

func (m *migrator) warn(n ast.Node, msg string) {
	if m.quiet {
		return
	}
	p := m.fset.Position(n.Pos())
	key := p.String() + msg
	if m.warned == nil {
		m.warned = map[string]bool{}
	}
	if !m.warned[key] {
		m.warned[key] = true
		fmt.Fprintf(os.Stderr, "%s: %s\n", p, msg)
	}
}

func (m *migrator) chanElem(e ast.Expr) string {
	return m.typeString(m.info.TypeOf(e).Underlying().(*types.Chan).Elem())
}

// typeString prints t as the migrated code spells it: a channel type
// inside it (a channel of channels, a slice of them) is a dst.Chan, as the
// rewritten declarations say.
func (m *migrator) typeString(t types.Type) string {
	switch t := t.(type) {
	case *types.Chan:
		return "dst.Chan[" + m.typeString(t.Elem()) + "]"
	case *types.Pointer:
		return "*" + m.typeString(t.Elem())
	case *types.Slice:
		return "[]" + m.typeString(t.Elem())
	case *types.Array:
		return fmt.Sprintf("[%d]%s", t.Len(), m.typeString(t.Elem()))
	case *types.Map:
		return "map[" + m.typeString(t.Key()) + "]" + m.typeString(t.Elem())
	}
	return types.TypeString(t, m.qualifier)
}

func expr(src string) ast.Expr {
	e, err := parseExpr(src)
	if err != nil {
		panic(fmt.Sprintf("dstmigrate: bad generated expression %q: %v", src, err))
	}
	return e
}

func (m *migrator) w() ast.Expr {
	m.wUses++
	if m.testWorldPath != "" && m.world == m.testWorld {
		m.need(m.testWorldPath)
	}
	return expr(m.world)
}

// worldImport splits a World expression naming its package by import
// path ("example.com/app/dstworld.Real()") into the expression as code
// writes it ("dstworld.Real()") and the path to import. go-dst-kit's
// realworld is known by its name alone ("realworld.New(...)").
func worldImport(e string) (expr, path string) {
	if i := strings.LastIndex(e[:max(strings.IndexAny(e, "(["), 0)], "/"); strings.IndexAny(e, "([") > 0 && i > 0 {
		rest := e[i+1:]
		if dot := strings.Index(rest, "."); dot > 0 {
			return rest, e[:i+1] + rest[:dot]
		}
	}
	if strings.HasPrefix(e, "realworld.") {
		return e, realworldPath
	}
	return e, ""
}

// file rewrites f; it reports whether anything changed.
func (m *migrator) file(f *ast.File) bool {
	before := m.changes
	m.curFile, m.typeImports = f, nil
	shadows, newName := m.unshadow(f)
	m.mutated = m.mutatedIn(f)
	m.raw, m.keep = m.rawChans(f)
	m.keepRawSelectTimers(f)
	m.keepOutsideMakes(f)
	m.atomicDecls(f)
	for _, im := range f.Imports {
		if p, _ := strconv.Unquote(im.Path.Value); im.Name != nil && im.Name.Name == "." && rewrittenPkgs[p] {
			m.warn(im, "a dot import of "+p+": dstmigrate rewrites its names only when they are qualified; import it by name first")
		}
	}
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		m.world = "__w"
		if m.inTest {
			m.world = m.testWorld
		}
		m.funcName = ""
		if ok {
			m.funcName = fd.Name.Name
			if fd.Recv != nil && len(fd.Recv.List) == 1 {
				m.funcName = recvType(fd.Recv.List[0].Type) + "." + fd.Name.Name
			}
			if _, listed := m.gosched[m.funcName]; listed {
				m.gosched[m.funcName] = true
			}
		}
		mapped := false
		if ok && fd.Recv != nil && len(fd.Recv.List) == 1 {
			tname := recvType(fd.Recv.List[0].Type)
			tmpl, ok := m.worlds[tname]
			if !ok {
				tmpl, ok = m.fieldTemplate(tname)
			}
			if ok && len(fd.Recv.List[0].Names) == 1 {
				m.world = strings.ReplaceAll(tmpl, "$", fd.Recv.List[0].Names[0].Name)
				mapped = true
			}
		}
		fallback := ""
		switch {
		case !ok || mapped:
		case ownWorld(m.info, fd.Type) != "":
			m.world = ownWorld(m.info, fd.Type) // [own-world-param]
		case m.worldParam(fd):
			m.world = "w"
		default:
			if from := m.paramWorld(fd); from != "" {
				m.world = from
			} else if from := m.configParam(fd); from != "" && !m.declaresW(fd) {
				m.world, fallback = "w", from
			} else if m.worldCtx {
				// [world-from-context]: a function with a context.Context
				// parameter and no World in reach takes its World from the
				// context, once, at the top.
				// A function with no context parameter keeps the
				// placeholder, reported like any other.
				if world, from := m.worldFromCtx(fd); world != "" {
					m.world, fallback = world, from
				}
			}
		}
		uses := m.wUses
		m.decl(d)
		if g, isVar := d.(*ast.GenDecl); isVar && g.Tok == token.VAR && m.wUses > uses && m.world == "__w" {
			for _, spec := range g.Specs {
				if v := spec.(*ast.ValueSpec); nodeUsesName(v, "__w") {
					m.warn(v, "the package-level variable "+v.Names[0].Name+" needs a World, and no flag can give one: move it into a type that has one, or pass the World to what uses it")
				}
			}
		}
		if fallback != "" && m.wUses > uses {
			if strings.HasPrefix(fallback, "ctx:") {
				m.worldFromCtxInsert(f, fd, strings.TrimPrefix(fallback, "ctx:"))
			} else {
				m.worldFallback(f, fd, fallback)
			}
		}
	}
	m.addWorldFields(f)
	if m.changes > before {
		astutil.AddImport(m.fset, f, dstPath)
		for _, p := range slices.Sorted(maps.Keys(m.imports)) {
			astutil.AddImport(m.fset, f, p)
		}
		for _, p := range slices.Sorted(maps.Keys(m.typeImports)) {
			name := m.typeImports[p]
			if name == path.Base(p) {
				name = ""
			}
			astutil.AddNamedImport(m.fset, f, name, p)
		}
		for _, pos := range shadows {
			fmt.Fprintf(os.Stderr, "%s: renamed the variable dst to %s: it would hide package dst\n", m.fset.Position(pos), newName)
		}
		m.imports = nil
		return true
	}
	return false
}

// mapping is one -map entry: calls of a function or method become calls of
// pkg.fn with the World first, then the receiver (for a method), then the
// arguments.
type mapping struct{ pkg, fn string }

// parseMaps reads -map: 'from=to,...', where from is importpath.Func or
// (importpath.Type).Method and to is importpath.Func.
func parseMaps(spec string) (map[string]mapping, error) {
	out := map[string]mapping{}
	for _, kv := range strings.Split(spec, ",") {
		kv = strings.TrimSpace(kv)
		if kv == "" {
			continue
		}
		from, to, ok := strings.Cut(kv, "=")
		i := strings.LastIndex(to, ".")
		if !ok || i <= 0 || i == len(to)-1 || strings.LastIndex(from, ".") <= 0 {
			return nil, fmt.Errorf("-map %q: want importpath.Func=importpath.Func or (importpath.Type).Method=importpath.Func", kv)
		}
		out[from] = mapping{pkg: to[:i], fn: to[i+1:]}
	}
	return out, nil
}

// mapKey names the function or method a call calls, as -map does, or "".
func (m *migrator) mapKey(s *ast.SelectorExpr) (key string, method bool) {
	fn, ok := m.info.Uses[s.Sel].(*types.Func)
	if !ok || fn.Pkg() == nil {
		return "", false
	}
	sig := fn.Type().(*types.Signature)
	if sig.Recv() == nil {
		return fn.Pkg().Path() + "." + fn.Name(), false
	}
	t := sig.Recv().Type()
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	named, ok := t.(*types.Named)
	if !ok || named.Obj().Pkg() == nil {
		return "", false
	}
	return "(" + named.Obj().Pkg().Path() + "." + named.Obj().Name() + ")." + fn.Name(), true
}

// waitGroupGo rewrites wg.Go(f) on a sync.WaitGroup (Go 1.25) to
// wg.Go(w, f): dst.WaitGroup.Go takes the World that runs f.
func (m *migrator) waitGroupGo(n *ast.CallExpr, s *ast.SelectorExpr) bool {
	if s.Sel.Name != "Go" || len(n.Args) != 1 {
		return false
	}
	fn, ok := m.info.Uses[s.Sel].(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg().Path() != "sync" {
		return false
	}
	recv := fn.Type().(*types.Signature).Recv()
	if recv == nil || !strings.HasSuffix(recv.Type().String(), "sync.WaitGroup") {
		return false
	}
	n.Args = append([]ast.Expr{m.w()}, n.Args...)
	m.changes++
	return true
}

// mapCall rewrites a call that -map names; it reports whether it did.
func (m *migrator) mapCall(c *astutil.Cursor, n *ast.CallExpr, s *ast.SelectorExpr) bool {
	if len(m.maps) == 0 {
		return false
	}
	key, method := m.mapKey(s)
	to, ok := m.maps[key]
	if !ok {
		return false
	}
	pos := n.Pos()
	args := []ast.Expr{m.w()}
	if method {
		args = append(args, s.X)
	}
	name := path.Base(to.pkg)
	if to.pkg == m.pkg.Path() {
		n.Fun = ast.NewIdent(to.fn) // a function of the package being migrated
	} else {
		n.Fun = sel(ast.NewIdent(name), to.fn)
		if m.imports == nil {
			m.imports = map[string]bool{}
		}
		m.imports[to.pkg] = true
	}
	n.Args = append(args, n.Args...)
	setPos(n, pos)
	m.changes++
	return true
}

// skipForTests reports whether, loading with tests, pkg is done by
// another of pkgs: the plain package when its test build (which has the
// package's files and its tests) was loaded too, or the generated main.
func skipForTests(pkg *packages.Package, pkgs []*packages.Package) bool {
	if strings.HasSuffix(pkg.ID, ".test") {
		return true
	}
	if strings.Contains(pkg.ID, " [") {
		return false
	}
	for _, p := range pkgs {
		if strings.HasPrefix(p.ID, pkg.ID+" [") {
			return true
		}
	}
	return false
}

func recvType(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.StarExpr:
		return recvType(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		return recvType(t.X)
	case *ast.IndexListExpr: // a generic receiver with several type parameters
		return recvType(t.X)
	}
	return ""
}

// decl rewrites statements first (they need the original types: select,
// send, receive), then types and calls.
// outer is what a function literal's walk restores on leaving it: the
// World expression outside it, and, for a literal with its own World
// ([own-world-param]), the outer World's uses so far (the literal's uses
// aren't the outer World's).
type outer struct {
	world string
	own   bool
	uses  int
}

func (m *migrator) decl(d ast.Node) {
	m.markInterceptorConns(d)
	var sigs []*types.Signature // enclosing functions, innermost last
	var worlds []outer
	astutil.Apply(d, func(c *astutil.Cursor) bool {
		switch n := c.Node().(type) {
		case *ast.FuncDecl:
			sig, _ := m.info.Defs[n.Name].Type().(*types.Signature)
			sigs = append(sigs, sig)
		case *ast.FuncLit:
			sig, _ := m.info.TypeOf(n).(*types.Signature)
			sigs = append(sigs, sig)
			// A literal taking a World (h.Go(func(w *dst.World) {...}))
			// uses it inside ([own-world-param]).
			o := outer{world: m.world, uses: m.wUses}
			if own := ownWorld(m.info, n.Type); own != "" {
				m.world, o.own = own, true
			}
			worlds = append(worlds, o)
		}
		return true
	}, func(c *astutil.Cursor) bool {
		switch n := c.Node().(type) {
		case *ast.FuncLit:
			sigs = sigs[:len(sigs)-1]
			o := worlds[len(worlds)-1]
			worlds = worlds[:len(worlds)-1]
			m.world = o.world
			if o.own {
				m.wUses = o.uses
			}
		case *ast.FuncDecl:
			sigs = sigs[:len(sigs)-1]
		case *ast.ReturnStmt:
			// return nil where a result is a channel: the zero dst.Chan.
			if len(sigs) > 0 && sigs[len(sigs)-1] != nil {
				res := sigs[len(sigs)-1].Results()
				for i := range n.Results {
					if i < res.Len() && len(n.Results) == res.Len() {
						m.intoChan(&n.Results[i], res.At(i).Type())
					}
				}
				for i, r := range n.Results {
					if i < res.Len() && isNil(r) {
						if ch, ok := res.At(i).Type().Underlying().(*types.Chan); ok && m.retypes(res.At(i).Type()) {
							n.Results[i] = &ast.ParenExpr{X: &ast.CompositeLit{Type: &ast.IndexExpr{X: sel(ast.NewIdent("dst"), "Chan"), Index: expr(m.typeString(ch.Elem()))}}}
							setPos(n, n.Pos())
							m.changes++
						}
					}
				}
			}
		case *ast.SelectStmt:
			if m.trySelect(c, n) {
				break
			}
			plan, ok := m.planSelect(n)
			if !ok {
				send, why := m.rawSend(n)
				m.warn(n, "this select stays a select statement: it sends on "+m.exprString(send)+", "+why+"; rewrite it by hand")
				m.plans = append(m.plans, selectPlan{pos: n.Pos(), raw: true})
				break
			}
			if l, ok := c.Parent().(*ast.LabeledStmt); ok && gotoTo(d, l.Label.Name) {
				m.warn(n, "goto "+l.Label.Name+" jumps to a select whose label moves to the switch after dst.Select, skipping the wait: rewrite the goto by hand")
			}
			m.plans = append(m.plans, plan)
			m.changes++
		case *ast.ValueSpec:
			if len(n.Names) == len(n.Values) {
				for i, id := range n.Names {
					if v := m.info.Defs[id]; v != nil && m.retypedPlace(id) {
						m.intoChan(&n.Values[i], v.Type())
					}
				}
			}
		case *ast.SendStmt:
			if ch, ok := m.info.TypeOf(n.Chan).Underlying().(*types.Chan); ok && m.isChan(n.Chan) {
				m.intoChan(&n.Value, ch.Elem())
			}
			if !inComm(c) && m.isChan(n.Chan) {
				m.replace(c, &ast.ExprStmt{X: call(sel(n.Chan, "Send"), n.Value)})
				m.changes++
			}
		case *ast.AssignStmt:
			if len(n.Lhs) == len(n.Rhs) {
				for i, l := range n.Lhs {
					if m.retypedPlace(l) {
						m.intoChan(&n.Rhs[i], m.info.TypeOf(l))
					}
				}
			}
			// ch = nil: the zero dst.Chan.
			if len(n.Lhs) == len(n.Rhs) {
				for i, r := range n.Rhs {
					if isNil(r) && m.isChan(n.Lhs[i]) {
						n.Rhs[i] = m.zeroChan(n.Lhs[i])
						setPos(n, n.Pos())
						m.changes++
					}
				}
			}
			if recvStmt(n) {
				if u := n.Rhs[0].(*ast.UnaryExpr); m.isChan(u.X) {
					if inComm(c) {
						break
					}
					lhs := n.Lhs
					if len(lhs) == 1 {
						lhs = append(lhs, ast.NewIdent("_"))
					}
					n.Lhs, n.Rhs = lhs, []ast.Expr{call(sel(u.X, "Recv"))}
					setPos(n, n.Pos())
					m.changes++
				}
			}
		case *ast.ExprStmt:
			if u, ok := n.X.(*ast.UnaryExpr); ok && u.Op == token.ARROW && !inComm(c) && m.ctxDone(u.X) != "" {
				// <-ctx.Done(): dst.Done(ctx).Recv(), which waits on a
				// simulated context in a simulation and is <-ctx.Done() in
				// the real World ([ctx-done-recv]).
				n.X = call(sel(call(sel(ast.NewIdent("dst"), "Done"), u.X.(*ast.CallExpr).Fun.(*ast.SelectorExpr).X), "Recv"))
				setPos(n, n.Pos())
				m.changes++
				break
			}
			if u, ok := n.X.(*ast.UnaryExpr); ok && u.Op == token.ARROW && m.isChan(u.X) {
				if !inComm(c) {
					n.X = call(sel(u.X, "Recv"))
					setPos(n, n.Pos())
					m.changes++
				}
			}
		case *ast.UnaryExpr:
			if n.Op == token.ARROW && m.isChan(n.X) {
				switch p := c.Parent().(type) {
				case *ast.ExprStmt: // rewritten above
				case *ast.AssignStmt:
					if recvStmt(p) {
						break // rewritten above
					}
					// x += <-c, a, b := <-c, 2: only the value is used
					// ([recv-in-any-assignment]).
					m.replace(c, call(ast.NewIdent("dstRecv"), n.X))
					m.needRecv = true
					m.changes++
				default:
					m.replace(c, call(ast.NewIdent("dstRecv"), n.X))
					m.needRecv = true
					m.changes++
				}
			}
		case *ast.RangeStmt:
			if m.isChan(n.X) {
				n.X = call(sel(n.X, "All"))
				setPos(n, n.Pos())
				m.changes++
			}
		case *ast.CallExpr:
			m.doneArgs(n)
			m.nilChanArgs(n)
			m.worldParamCall(n)
			m.callExpr(c, n)
		case *ast.SelectorExpr:
			m.noWorldForm(n)
			m.funcValue(c, n)
		case *ast.CompositeLit:
			m.doneElems(n)
			m.nilChanElems(n)
			m.fillWorld(n)
		case *ast.BinaryExpr:
			if (n.Op == token.EQL || n.Op == token.NEQ) && (isNil(n.Y) && m.isChan(n.X) || isNil(n.X) && m.isChan(n.Y)) {
				ch := n.X
				if isNil(n.X) {
					ch = n.Y
				}
				n.X, n.Y = ch, m.zeroChan(ch)
				setPos(n, n.Pos())
				m.changes++
			}
		case *ast.GoStmt:
			m.replace(c, m.goStmt(n))
			m.changes++
		}
		return true
	})
	// Types last: make(chan) is rewritten in callExpr, so remaining
	// ChanTypes are in type positions. A named channel type becomes an
	// alias of dst.Chan, or stays raw ([named-chan-types]).
	ast.Inspect(d, func(n ast.Node) bool {
		if ts, ok := n.(*ast.TypeSpec); ok && ts.Assign == token.NoPos {
			if tn, ok := m.info.Defs[ts.Name].(*types.TypeName); ok {
				if named, ok := m.namedChan(tn.Type()); ok && !m.aliasable(named) {
					if ct, ok := ts.Type.(*ast.ChanType); ok {
						m.keep[ct] = true
					}
				}
			}
		}
		return true
	})
	m.warnExported(d)
	var typeWorlds []outer
	astutil.Apply(d, func(c *astutil.Cursor) bool {
		if n, ok := c.Node().(*ast.FuncLit); ok {
			o := outer{world: m.world, uses: m.wUses}
			if own := ownWorld(m.info, n.Type); own != "" {
				m.world, o.own = own, true
			}
			typeWorlds = append(typeWorlds, o)
		}
		return true
	}, func(c *astutil.Cursor) bool {
		switch n := c.Node().(type) {
		case *ast.FuncLit:
			o := typeWorlds[len(typeWorlds)-1]
			typeWorlds = typeWorlds[:len(typeWorlds)-1]
			m.world = o.world
			if o.own {
				m.wUses = o.uses
			}
		case *ast.TypeSpec:
			if _, isChan := n.Type.(*ast.ChanType); isChan || n.Assign != token.NoPos {
				break // kept raw, or already an alias
			}
			if tn, ok := m.info.Defs[n.Name].(*types.TypeName); ok {
				if _, ok := m.namedChan(tn.Type()); ok {
					n.Assign = n.Name.End()
					m.changes++
				}
			}
		case *ast.ChanType:
			if m.keep[n] {
				break // a raw channel's type (rawChans)
			}
			m.replace(c, &ast.IndexExpr{X: sel(ast.NewIdent("dst"), "Chan"), Index: n.Value})
			m.changes++
		case *ast.StarExpr:
			// *os.File: the World's dst.File (an interface).
			if s, ok := n.X.(*ast.SelectorExpr); ok && !m.realFS {
				if tn, ok := m.info.Uses[s.Sel].(*types.TypeName); ok && tn.Name() == "File" && tn.Pkg() != nil && tn.Pkg().Path() == "os" {
					m.replace(c, sel(ast.NewIdent("dst"), "File"))
					m.changes++
				}
			}
			// *grpc.ClientConn and *grpc.Server: dstgrpc's (grpc's own in
			// the real World).
			if s, ok := n.X.(*ast.SelectorExpr); ok && !m.keepGRPC[n] {
				if tn, ok := m.info.Uses[s.Sel].(*types.TypeName); ok && tn.Pkg() != nil && tn.Pkg().Path() == grpcPath &&
					(tn.Name() == "ClientConn" || tn.Name() == "Server") {
					if tn.Name() == "ClientConn" {
						m.replace(c, sel(ast.NewIdent("dstgrpc"), "ClientConn")) // an interface
					} else {
						n.X = sel(ast.NewIdent("dstgrpc"), "Server")
					}
					m.need(dstgrpcPath)
					m.changes++
				}
			}
		case *ast.SelectorExpr:
			// http.DefaultClient and DefaultTransport: dsthttp's (the same
			// objects in the real World).
			if v, ok := m.info.Uses[n.Sel].(*types.Var); ok && v.Pkg() != nil && v.Pkg().Path() == "net/http" && (v.Name() == "DefaultClient" || v.Name() == "DefaultTransport") {
				fn := map[string]string{"DefaultClient": "DefaultClient", "DefaultTransport": "Transport"}[v.Name()]
				args := []ast.Expr{m.w()}
				if v.Name() == "DefaultTransport" {
					args = append(args, ast.NewIdent("nil")) // the default
				}
				r := call(sel(ast.NewIdent("dsthttp"), fn), args...)
				setPos(r, n.Pos())
				m.replace(c, r)
				m.need(dsthttpPath)
				m.changes++
				break
			}
			// crypto/rand.Reader, under any import name: the World's
			// dst.CryptoReader.
			if v, ok := m.info.Uses[n.Sel].(*types.Var); ok && v.Name() == "Reader" && v.Pkg() != nil && v.Pkg().Path() == "crypto/rand" {
				r := call(sel(ast.NewIdent("dst"), "CryptoReader"), m.w())
				setPos(r, n.Pos())
				m.replace(c, r)
				m.changes++
				break
			}
			// By the package the name resolves to, under any import name
			// (gosync "sync": [renamed-imports]).
			if id, ok := n.X.(*ast.Ident); ok && m.pkgName(id) == atomicPath {
				m.atomicType(id, n)
				break
			}
			if id, ok := n.X.(*ast.Ident); ok && m.pkgName(id) != "" {
				switch m.pkgName(id) + "." + n.Sel.Name {
				case "sync.Mutex", "sync.RWMutex", "sync.WaitGroup", "sync.Once", "sync.Cond", "sync.NewCond", "sync.Pool",
					"sync.OnceFunc", "sync.OnceValue", "sync.OnceValues":
					// sync.NewCond(l) is dst.NewCond(l): the Cond fields
					// become dst.Cond, so their constructor must too.
					id.Name = "dst"
					m.changes++
				case "io.PipeReader", "io.PipeWriter":
					if _, isType := m.info.Uses[n.Sel].(*types.TypeName); isType {
						id.Name = "dst"
						m.changes++
					}
				case "time.Timer", "time.Ticker":
					if _, isType := m.info.Uses[n.Sel].(*types.TypeName); isType {
						id.Name = "dst"
						m.changes++
					}
				}
			}
		}
		return true
	})
}

// reportedRows are the substitutions page's rows whose entries have no
// rewrite and no case of their own here: noWorldForm reports them.
var reportedRows = map[string]bool{"tls": true, "protocols": true, "interfaces": true, "real-files": true,
	"http-real": true, "processes": true, "stdin": true, "sql": true, "clock": true, "syscall-io": true}

// noWorldForm reports a use of a library entry point the World has no
// rewrite for ([reports-no-world-form]).
func (m *migrator) noWorldForm(s *ast.SelectorExpr) {
	obj := m.info.Uses[s.Sel]
	if obj == nil || obj.Pkg() == nil {
		return
	}
	recv := ""
	if fn, ok := obj.(*types.Func); ok {
		if sig := fn.Type().(*types.Signature); sig.Recv() != nil {
			t := sig.Recv().Type()
			if p, ok := t.(*types.Pointer); ok {
				t = p.Elem()
			}
			if n, ok := t.(*types.Named); ok {
				recv = n.Obj().Name()
			}
		}
	} else if v, ok := obj.(*types.Var); ok && v.IsField() {
		return
	}
	e, ok := subst.Lookup(obj.Pkg().Path(), recv, obj.Name())
	// os's functions are fileCall's to report.
	if !ok || e.Migrate != subst.Report || !slices.ContainsFunc(e.Rows, func(r string) bool { return reportedRows[r] }) ||
		e.Pkg == "os" && e.Kind == subst.Func {
		return
	}
	name := obj.Pkg().Name() + "." + obj.Name()
	if recv != "" {
		name = obj.Pkg().Name() + "." + recv + "." + obj.Name()
	}
	m.warn(s, name+" has no rewrite; kept, it still escapes the World: "+e.Use)
}

// warnExported reports each channel type in d's exported API that the
// migration retypes: the package's callers see the change
// ([warns-exported-channels]).
func (m *migrator) warnExported(d ast.Node) {
	warn := func(what string, t ast.Expr) {
		ast.Inspect(t, func(n ast.Node) bool {
			ct, ok := n.(*ast.ChanType)
			if !ok || m.keep[ct] {
				return true
			}
			lost := ""
			if ct.Dir != ast.SEND|ast.RECV {
				lost = ", losing its direction"
			}
			m.warn(ct, "exported "+what+": its "+m.exprString(ct)+" becomes a dst.Chan"+lost+
				"; callers must change too, and an interface that asks for the channel (context.Context's Done) is no longer satisfied")
			return false
		})
	}
	switch d := d.(type) {
	case *ast.FuncDecl:
		if !d.Name.IsExported() || d.Recv != nil && !ast.IsExported(recvType(d.Recv.List[0].Type)) {
			return
		}
		warn(d.Name.Name, d.Type)
	case *ast.GenDecl:
		for _, spec := range d.Specs {
			switch s := spec.(type) {
			case *ast.TypeSpec:
				if !s.Name.IsExported() {
					continue
				}
				st, ok := s.Type.(*ast.StructType)
				if !ok {
					warn("type "+s.Name.Name, s.Type)
					continue
				}
				for _, f := range st.Fields.List {
					for _, id := range f.Names {
						if id.IsExported() {
							warn("field "+s.Name.Name+"."+id.Name, f.Type)
						}
					}
				}
			case *ast.ValueSpec:
				for _, id := range s.Names {
					if id.IsExported() && s.Type != nil {
						warn("variable "+id.Name, s.Type)
					}
				}
			}
		}
	}
}

// gotoTo reports whether d holds a goto to label.
func gotoTo(d ast.Node, label string) bool {
	found := false
	ast.Inspect(d, func(n ast.Node) bool {
		if b, ok := n.(*ast.BranchStmt); ok && b.Tok == token.GOTO && b.Label != nil && b.Label.Name == label {
			found = true
		}
		return !found
	})
	return found
}

// recvStmt reports whether a is v = <-c, v, ok = <-c (or :=): the
// assignment becomes v, ok = c.Recv(). Any other assignment holding a
// receive (x += <-c, a, b := <-c, 2) takes only its value, dstRecv(c).
func recvStmt(a *ast.AssignStmt) bool {
	if len(a.Rhs) != 1 || len(a.Lhs) > 2 || (a.Tok != token.ASSIGN && a.Tok != token.DEFINE) {
		return false
	}
	u, ok := a.Rhs[0].(*ast.UnaryExpr)
	return ok && u.Op == token.ARROW
}

// inComm reports whether c is a select case's communication (not a
// statement in its body).
func inComm(c *astutil.Cursor) bool {
	_, ok := c.Parent().(*ast.CommClause)
	return ok && c.Name() == "Comm"
}

// replace puts n in place of c's node, at its position (so the printer
// keeps comments around it where they were).
func (m *migrator) replace(c *astutil.Cursor, n ast.Node) {
	setPos(n, c.Node().Pos())
	c.Replace(n)
}

func (m *migrator) zeroChan(ch ast.Expr) ast.Expr {
	// Parenthesized: a composite literal in an if or for condition must be.
	return &ast.ParenExpr{X: &ast.CompositeLit{Type: &ast.IndexExpr{X: sel(ast.NewIdent("dst"), "Chan"), Index: expr(m.chanElem(ch))}}}
}

// nilChanArgs rewrites f(nil) where the parameter is a channel (plain or
// variadic) to the zero dst.Chan.
func (m *migrator) nilChanArgs(n *ast.CallExpr) {
	sig, ok := m.info.TypeOf(n.Fun).(*types.Signature)
	if !ok || m.info.Types[n.Fun].IsType() {
		return // a conversion or a builtin
	}
	params := sig.Params()
	for i, a := range n.Args {
		if !isNil(a) || params.Len() == 0 {
			continue
		}
		var pt types.Type
		switch {
		case sig.Variadic() && i >= params.Len()-1:
			if n.Ellipsis.IsValid() {
				continue
			}
			pt = params.At(params.Len() - 1).Type().(*types.Slice).Elem()
		case i < params.Len():
			pt = params.At(i).Type()
		default:
			continue
		}
		if ch, ok := pt.Underlying().(*types.Chan); ok && m.retypes(pt) {
			z := &ast.CompositeLit{Type: &ast.IndexExpr{X: sel(ast.NewIdent("dst"), "Chan"), Index: expr(m.typeString(ch.Elem()))}}
			setPos(z, a.Pos()) // where nil was, so comments stay put
			n.Args[i] = z
			m.changes++
		}
	}
}

// nilChanElems rewrites nil where a composite literal's field or element
// is a channel (T{ch: nil}, T{nil}, []chan T{nil}) to the zero dst.Chan.
func (m *migrator) nilChanElems(n *ast.CompositeLit) {
	t := m.info.TypeOf(n)
	if t == nil {
		return
	}
	at := func(i int, key ast.Expr) types.Type {
		switch u := t.Underlying().(type) {
		case *types.Struct:
			if id, ok := key.(*ast.Ident); ok {
				for f := range u.Fields() {
					if f.Name() == id.Name {
						return f.Type()
					}
				}
				return nil
			}
			if key == nil && i < u.NumFields() {
				return u.Field(i).Type()
			}
		case *types.Slice:
			return u.Elem()
		case *types.Array:
			return u.Elem()
		case *types.Map:
			return u.Elem()
		}
		return nil
	}
	for i, e := range n.Elts {
		var key ast.Expr
		val := &n.Elts[i]
		if kv, ok := e.(*ast.KeyValueExpr); ok {
			key, val = kv.Key, &kv.Value
		}
		if !isNil(*val) {
			continue
		}
		ft := at(i, key)
		if ft == nil {
			continue
		}
		if ch, ok := ft.Underlying().(*types.Chan); ok && m.retypes(ft) {
			z := &ast.CompositeLit{Type: &ast.IndexExpr{X: sel(ast.NewIdent("dst"), "Chan"), Index: expr(m.typeString(ch.Elem()))}}
			setPos(z, (*val).Pos())
			*val = z
			m.changes++
		}
	}
}

func isNil(e ast.Expr) bool { id, ok := e.(*ast.Ident); return ok && id.Name == "nil" }

func (m *migrator) callExpr(c *astutil.Cursor, n *ast.CallExpr) {
	pos := n.Pos() // before any rewrite replaces n.Fun, which has it
	if id, ok := n.Fun.(*ast.Ident); ok {
		switch id.Name {
		case "make":
			size := ast.Expr(&ast.BasicLit{Kind: token.INT, Value: "0"})
			if len(n.Args) > 1 {
				size = n.Args[1]
			}
			if ct, ok := n.Args[0].(*ast.ChanType); ok && !m.keep[n] {
				m.replace(c, call(&ast.IndexExpr{X: sel(ast.NewIdent("dst"), "MakeChan"), Index: ct.Value}, m.w(), size))
				m.changes++
			} else if named, ok := m.namedChan(m.info.TypeOf(n.Args[0])); ok && !m.keep[n] && m.aliasable(named) {
				// make(Events, n): the type becomes an alias of
				// dst.Chan[Event], which MakeChan makes ([named-chan-types]).
				elem := named.Underlying().(*types.Chan).Elem()
				m.replace(c, call(&ast.IndexExpr{X: sel(ast.NewIdent("dst"), "MakeChan"), Index: expr(m.typeString(elem))}, m.w(), size))
				m.changes++
			}
		case "close":
			if len(n.Args) == 1 && m.isChan(n.Args[0]) {
				m.replace(c, call(sel(n.Args[0], "Close")))
				m.changes++
			}
		case "len", "cap":
			if len(n.Args) == 1 && m.isChan(n.Args[0]) {
				m.replace(c, call(sel(n.Args[0], map[string]string{"len": "Len", "cap": "Cap"}[id.Name])))
				m.changes++
			}
		}
		return
	}
	s, ok := n.Fun.(*ast.SelectorExpr)
	if !ok {
		return
	}
	if m.mapCall(c, n, s) {
		return
	}
	if m.waitGroupGo(n, s) {
		return
	}
	if !m.realFS {
		m.fileMethod(c, n)
	}
	m.grpcMethod(n, s)
	if m.httpServerMethod(n, s, pos) {
		return
	}
	if m.atomicCall(c, n, s) {
		return
	}
	pkg, ok := s.X.(*ast.Ident)
	if !ok {
		return
	}
	obj, ok := m.info.Uses[pkg].(*types.PkgName)
	if !ok {
		return
	}
	switch obj.Imported().Path() {
	case "time":
		if m.keep[n] {
			break // a raw select's (keepRawSelectTimers)
		}
		switch s.Sel.Name {
		case "Now", "Since", "Until", "Sleep", "After", "AfterFunc", "NewTimer", "NewTicker", "Tick":
			n.Fun = sel(m.w(), s.Sel.Name)
			setPos(n, pos)
			m.changes++
		}
	case "math/rand":
		// v1's functions, by the same names, on the World's MathRand
		// (math/rand's own functions in the real World: Seed and the
		// GODEBUGs keep their meaning).
		switch s.Sel.Name {
		case "Int", "Intn", "Int31", "Int31n", "Int63", "Int63n", "Uint32", "Uint64", "Float32", "Float64",
			"ExpFloat64", "NormFloat64", "Perm", "Shuffle", "Read", "Seed":
			n.Fun = sel(call(sel(m.w(), "MathRand")), s.Sel.Name)
			setPos(n, pos)
			m.changes++
		}
	case "math/rand/v2":
		switch s.Sel.Name {
		case "Int", "IntN", "Int32", "Int32N", "Int64", "Int64N", "Uint", "UintN", "Uint32", "Uint32N",
			"Uint64", "Uint64N", "Float32", "Float64", "ExpFloat64", "NormFloat64", "Perm", "Shuffle":
			n.Fun = sel(call(sel(m.w(), "Rand")), s.Sel.Name)
			setPos(n, pos)
			m.changes++
		case "N":
			// rand.N(n), generic: dst.N(w.Rand(), n), rand.N itself in the
			// real World.
			n.Fun = sel(ast.NewIdent("dst"), "N")
			n.Args = append([]ast.Expr{call(sel(m.w(), "Rand"))}, n.Args...)
			setPos(n, pos)
			m.changes++
		}
	case "context":
		switch s.Sel.Name {
		case "AfterFunc":
			// context.AfterFunc(ctx, f): dst.AfterDone(ctx, f), which a
			// simulated context's cancel also runs in a goroutine of its own.
			n.Fun = sel(ast.NewIdent("dst"), "AfterDone")
			setPos(n, pos)
			m.changes++
		case "WithCancel", "WithTimeout", "WithDeadline", "WithCancelCause", "WithTimeoutCause", "WithDeadlineCause":
			// The World's (each the std call in the real World): a simulated
			// World waits on its own contexts only.
			n.Fun = sel(ast.NewIdent("dst"), s.Sel.Name)
			n.Args = append([]ast.Expr{m.w()}, n.Args...)
			setPos(n, pos)
			m.changes++
		}
	case "os", "io/ioutil":
		if obj.Imported().Path() == "os" && worldProcess[s.Sel.Name] {
			n.Fun = sel(m.w(), s.Sel.Name) // [process-calls]
			setPos(n, pos)
			m.changes++
		} else if !m.realFS {
			m.fileCall(n, s, obj.Imported().Path())
		}
	case "path/filepath":
		switch s.Sel.Name {
		case "Walk", "WalkDir", "Glob", "Abs":
			if !m.realFS {
				// filepath's own in the production World (dst.WalkDir).
				n.Fun = sel(ast.NewIdent("dst"), s.Sel.Name)
				n.Args = append([]ast.Expr{call(sel(m.w(), "FS"))}, n.Args...)
				setPos(n, pos)
				m.changes++
			}
		case "EvalSymlinks":
			if !m.realFS {
				e, _ := subst.Lookup("path/filepath", "", "EvalSymlinks")
				m.warn(n, "filepath.EvalSymlinks has no World equivalent; kept, it still uses the real process's: "+e.Use)
			}
		}
	case "io":
		if s.Sel.Name == "Pipe" {
			r := call(sel(ast.NewIdent("dst"), "Pipe"), m.w())
			setPos(r, pos)
			m.replace(c, r)
			m.changes++
		}
	case "net":
		switch s.Sel.Name {
		case "Dial", "Listen", "ListenPacket":
			n.Fun = sel(call(sel(m.w(), "Net")), s.Sel.Name)
			setPos(n, pos)
			m.changes++
		case "DialTimeout":
			n.Fun = sel(ast.NewIdent("dst"), "DialTimeout")
			n.Args = append([]ast.Expr{m.w()}, n.Args...)
			setPos(n, pos)
			m.changes++
		case "Pipe":
			r := call(sel(ast.NewIdent("dst"), "NetPipe"), m.w())
			setPos(r, pos)
			m.replace(c, r)
			m.changes++
		case "ListenTCP", "DialTCP", "ListenUDP", "DialUDP", "ListenUnix", "DialUnix", "ListenIP", "DialIP", "FileConn", "FileListener":
			m.warn(n, "net."+s.Sel.Name+" has no World equivalent (it returns net's concrete types); use Listen, Dial or ListenPacket")
		}
	case "net/http":
		switch s.Sel.Name {
		case "Get", "Post", "Head", "PostForm":
			n.Fun = sel(call(sel(ast.NewIdent("dsthttp"), "DefaultClient"), m.w()), s.Sel.Name)
			m.need(dsthttpPath)
			setPos(n, pos)
			m.changes++
		case "Serve", "ServeTLS":
			// http.Serve(ln, h) and ServeTLS(ln, h, cert, key): the server
			// is &http.Server{Handler: h}, the rest of the call kept.
			server := serverLit(n.Args[1], nil)
			n.Fun = sel(ast.NewIdent("dsthttp"), s.Sel.Name)
			n.Args = append([]ast.Expr{m.w(), server, n.Args[0]}, n.Args[2:]...)
			m.need(dsthttpPath)
			setPos(n, pos)
			m.changes++
		case "ListenAndServe", "ListenAndServeTLS":
			// http.ListenAndServe(addr, h) and ListenAndServeTLS(addr,
			// cert, key, h): the server is &http.Server{Addr: addr,
			// Handler: h} (the TLS form's handler is last).
			h, rest := n.Args[1], n.Args[2:]
			if s.Sel.Name == "ListenAndServeTLS" {
				h, rest = n.Args[3], n.Args[1:3]
			}
			server := serverLit(h, n.Args[0])
			n.Fun = sel(ast.NewIdent("dsthttp"), s.Sel.Name)
			n.Args = append([]ast.Expr{m.w(), server}, rest...)
			m.need(dsthttpPath)
			setPos(n, pos)
			m.changes++
		}
	case grpcPath:
		m.grpcCall(n, s, pos)
	case "runtime":
		if s.Sel.Name == "Gosched" {
			// A spin waiting for another goroutine: in a simulation only
			// World.Yield lets that goroutine run. Unless -gosched names
			// the function: a turn for others in a loop that makes its own
			// progress, where Yield would wait for a step no one owes.
			fn := "Yield"
			if m.gosched[m.funcName] {
				fn = "Gosched"
			} else {
				m.warn(n, "runtime.Gosched became w.Yield, right for a spin waiting on another goroutine; in a loop that makes its own progress it should be w.Gosched: name the function with -gosched")
			}
			n.Fun = sel(m.w(), fn)
			setPos(n, pos)
			m.changes++
		}
		switch {
		case s.Sel.Name == "NumCPU":
			n.Fun = sel(m.w(), "NumCPU")
			setPos(n, pos)
			m.changes++
		case s.Sel.Name == "GOMAXPROCS" && len(n.Args) == 1:
			if tv := m.info.Types[n.Args[0]]; tv.Value != nil && tv.Value.String() == "0" {
				n.Fun, n.Args = sel(m.w(), "GOMAXPROCS"), nil
				setPos(n, pos)
				m.changes++
			} else {
				m.warn(n, "runtime.GOMAXPROCS(n) sets the process's count: left as a hint (a simulated World reports its seed's draw; read it with w.GOMAXPROCS())")
			}
		}
	case "crypto/rand":
		switch s.Sel.Name {
		case "Read":
			n.Fun = sel(call(sel(m.w(), "Rand")), "CryptoRead")
			setPos(n, pos)
			m.changes++
		case "Text":
			n.Fun = sel(ast.NewIdent("dst"), "CryptoText")
			n.Args = []ast.Expr{m.w()}
			setPos(n, pos)
			m.changes++
		}
	}
}

// valueOnly are the functions whose calls the migration rewrites into a
// form a function value can't take (the World as an argument, a helper
// of another shape): used as values, they are reported ([func-values]).
var valueOnly = map[string]map[string]bool{
	"context":       {"WithCancel": true, "WithTimeout": true, "WithDeadline": true, "WithCancelCause": true, "WithTimeoutCause": true, "WithDeadlineCause": true, "AfterFunc": true},
	"path/filepath": {"Walk": true, "WalkDir": true, "Glob": true, "Abs": true},
	"io":            {"Pipe": true},
	"net":           {"DialTimeout": true, "Pipe": true},
	"net/http":      {"ListenAndServe": true, "Serve": true},
	"math/rand/v2":  {"N": true},
	"crypto/rand":   {"Text": true},
	"sync":          {"NewCond": true, "OnceFunc": true, "OnceValue": true, "OnceValues": true},
	"runtime":       {"GOMAXPROCS": true},
	grpcPath:        {"NewServer": true, "NewClient": true, "Dial": true, "DialContext": true},
}

// funcValue rewrites a function the migration rewrites when called, used
// as a value instead (clock{now: time.Now}), to the World's function of
// the same signature, bound now (w.Now): time's clock functions, math/rand's
// and math/rand/v2's on the World's sources, crypto/rand.Read, NumCPU,
// Gosched, net.Dial, Listen and ListenPacket, the os functions the
// World's FS has, http.Get and its kin. One whose call takes another
// shape (context.WithTimeout, os.ReadFile, a -map function) is reported
// ([func-values]).
func (m *migrator) funcValue(c *astutil.Cursor, s *ast.SelectorExpr) {
	if p, ok := c.Parent().(*ast.CallExpr); ok && p.Fun == s {
		return // a call: callExpr's
	}
	pkg, ok := s.X.(*ast.Ident)
	if !ok {
		return
	}
	pn, ok := m.info.Uses[pkg].(*types.PkgName)
	if !ok {
		return
	}
	if _, ok := m.info.Uses[s.Sel].(*types.Func); !ok {
		return
	}
	if key, _ := m.mapKey(s); key != "" && m.maps[key].fn != "" {
		m.warn(s, key+" used as a value: -map rewrites its calls only; call it in a function literal (func() { ... }) and migrate again")
		return
	}
	path, name := pn.Imported().Path(), s.Sel.Name
	var r ast.Expr
	switch path {
	case "time":
		switch name {
		case "Now", "Since", "Until", "Sleep", "After", "AfterFunc", "NewTimer", "NewTicker", "Tick":
			r = sel(m.w(), name)
		}
	case "math/rand":
		switch name {
		case "Int", "Intn", "Int31", "Int31n", "Int63", "Int63n", "Uint32", "Uint64", "Float32", "Float64",
			"ExpFloat64", "NormFloat64", "Perm", "Shuffle", "Read", "Seed":
			r = sel(call(sel(m.w(), "MathRand")), name)
		}
	case "math/rand/v2":
		switch name {
		case "Int", "IntN", "Int32", "Int32N", "Int64", "Int64N", "Uint", "UintN", "Uint32", "Uint32N",
			"Uint64", "Uint64N", "Float32", "Float64", "ExpFloat64", "NormFloat64", "Perm", "Shuffle":
			r = sel(call(sel(m.w(), "Rand")), name)
		}
	case "crypto/rand":
		if name == "Read" {
			r = sel(call(sel(m.w(), "Rand")), "CryptoRead")
		}
	case "runtime":
		switch name {
		case "NumCPU":
			r = sel(m.w(), "NumCPU")
		case "Gosched":
			fn := "Yield"
			if m.gosched[m.funcName] {
				fn = "Gosched"
			} else {
				m.warn(s, "runtime.Gosched became w.Yield, right for a spin waiting on another goroutine; in a loop that makes its own progress it should be w.Gosched: name the function with -gosched")
			}
			r = sel(m.w(), fn)
		}
	case "net":
		switch name {
		case "Dial", "Listen", "ListenPacket":
			r = sel(call(sel(m.w(), "Net")), name)
		}
	case "net/http":
		switch name {
		case "Get", "Post", "Head", "PostForm":
			r = sel(call(sel(ast.NewIdent("dsthttp"), "DefaultClient"), m.w()), name)
			m.need(dsthttpPath)
		}
	case "os":
		if worldProcess[name] {
			r = sel(m.w(), name) // [process-calls]
		} else if !m.realFS && fsMethods[name] != "" {
			r = sel(call(sel(m.w(), "FS")), fsMethods[name])
		} else if !m.realFS && (fsHelpers[name] != "" || fsMissing[name]) {
			m.warn(s, "os."+name+" used as a value: the migration rewrites its calls only; call it in a function literal (func(...) { ... }) and migrate again")
		}
	case "io/ioutil":
		if !m.realFS && ioutilHelpers[name] != "" {
			m.warn(s, "ioutil."+name+" used as a value: the migration rewrites its calls only; call it in a function literal (func(...) { ... }) and migrate again")
		}
	}
	if r != nil {
		setPos(r, s.Pos())
		m.replace(c, r)
		m.changes++
		return
	}
	if valueOnly[path][name] {
		m.warn(s, path+"."+name+" used as a value: the migration rewrites its calls only; call it in a function literal (func(...) { ... }) and migrate again")
	}
}

// The file and process rewrites come from the substitution table
// (internal/subst): its os, io/ioutil entries.
var (
	// worldProcess are os's process identity, environment and exit
	// functions, which the World has as methods of the same name and
	// signature ([process-calls]).
	worldProcess = map[string]bool{}
	// fsMethods are the package os functions the World's FS has, with the
	// same signature. Lstat isn't one: the real World's Stat follows
	// symbolic links, so code that detects or skips them would change
	// meaning in production (it is reported instead).
	fsMethods = map[string]string{}
	// fsHelpers are the os functions package dst has as helpers taking the
	// FS first.
	fsHelpers = map[string]string{}
	// ioutilHelpers are io/ioutil's functions that are os's under other
	// names, mapped to dst's helper for the os one.
	ioutilHelpers = map[string]string{}
	// fsMissing are os functions that touch the filesystem but have no
	// World equivalent: left as they are, with a warning.
	fsMissing = map[string]bool{}
)

func init() {
	for _, e := range subst.Entries {
		if e.Kind != subst.Func || len(e.World) == 0 && e.Migrate != subst.Report {
			continue
		}
		w := ""
		if len(e.World) > 0 {
			w = e.World[0]
		}
		switch {
		case e.Pkg == "os" && e.Migrate == subst.Report:
			fsMissing[e.Name] = true
		case e.Pkg == "os" && e.Migrate == subst.Rewrite && slices.Contains(e.Rows, "process"):
			worldProcess[e.Name] = true
		case e.Pkg == "os" && e.Migrate == subst.Rewrite && w == "World.FS":
			fsMethods[e.Name] = e.Name
		case e.Pkg == "os" && e.Migrate == subst.Rewrite:
			fsHelpers[e.Name] = w
		case e.Pkg == "io/ioutil" && e.Migrate == subst.Rewrite:
			ioutilHelpers[e.Name] = w
		}
	}
}

// fileCall rewrites a filesystem call of package os (or io/ioutil) to
// the World's FS: os.Rename(a, b) to w.FS().Rename(a, b), os.Open(name)
// to dst.Open(w.FS(), name). Names are passed through unchanged (the
// production real World's FS is the os package).
func (m *migrator) fileCall(n *ast.CallExpr, s *ast.SelectorExpr, pkg string) {
	name := s.Sel.Name
	pos := n.Pos() // before the rewrite: the new Fun has none
	fsys := func() ast.Expr { return call(sel(m.w(), "FS")) }
	switch {
	case pkg == "os" && fsMethods[name] != "":
		n.Fun = sel(fsys(), fsMethods[name])
	case pkg == "os" && fsHelpers[name] != "":
		n.Fun = sel(ast.NewIdent("dst"), fsHelpers[name])
		n.Args = append([]ast.Expr{fsys()}, n.Args...)
	case pkg == "io/ioutil" && ioutilHelpers[name] != "":
		n.Fun = sel(ast.NewIdent("dst"), ioutilHelpers[name])
		n.Args = append([]ast.Expr{fsys()}, n.Args...)
	case pkg == "io/ioutil" && name == "ReadDir":
		m.warn(n, "ioutil.ReadDir returns FileInfos; use the World's FS ReadDir (DirEntries) by hand")
		return
	case pkg == "os" && fsMissing[name]:
		switch name {
		case "Lstat":
			m.warn(n, "os.Lstat has no World equivalent; it still uses the real filesystem (w.FS().Stat would do where no symbolic link can be: the real World's Stat follows them)")
		default:
			e, _ := subst.Lookup(pkg, "", name)
			m.warn(n, pkg+"."+name+" has no World equivalent; kept, it still uses the real process's: "+e.Use)
		}
		return
	default:
		return
	}
	// The generated nodes take the call's position, or the printer lets
	// the comments after the call drift into its argument list.
	setPos(n, pos)
	m.changes++
}

// fileMethod handles a method call on a file the migration makes a
// dst.File: WriteString becomes io.WriteString, and methods dst.File
// lacks are reported.
func (m *migrator) fileMethod(c *astutil.Cursor, n *ast.CallExpr) {
	s, ok := n.Fun.(*ast.SelectorExpr)
	if !ok || !m.isOSFile(m.info.TypeOf(s.X)) {
		return
	}
	switch s.Sel.Name {
	case "Read", "Write", "ReadAt", "WriteAt", "Seek", "Close", "Name", "Stat", "Sync", "Truncate", "ReadDir":
	case "WriteString":
		m.replace(c, call(sel(ast.NewIdent("io"), "WriteString"), append([]ast.Expr{s.X}, n.Args...)...))
		m.changes++
	case "Chmod", "Readdir", "Readdirnames":
		// dst's helpers: the *os.File's own methods in the real World.
		fn := map[string]string{"Chmod": "FileChmod", "Readdir": "Readdir", "Readdirnames": "Readdirnames"}[s.Sel.Name]
		m.replace(c, call(sel(ast.NewIdent("dst"), fn), append([]ast.Expr{s.X}, n.Args...)...))
		m.changes++
	default:
		m.warn(n, "(*os.File)."+s.Sel.Name+" isn't part of dst.File")
	}
}

// isOSFile reports whether t is *os.File.
func (m *migrator) isOSFile(t types.Type) bool {
	p, ok := t.(*types.Pointer)
	if !ok {
		return false
	}
	named, ok := p.Elem().(*types.Named)
	return ok && named.Obj().Name() == "File" && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == "os"
}

// goStmt: go f(a, b) evaluates f, a and b now; w.Go(func() { f(a, b) })
// would evaluate them later, so whatever could change in between is
// bound first: every operand but constants, function literals,
// functions, and local variables the file never changes (see mutated).
// A method's receiver is bound as Go evaluates it: a pointer or an
// interface is copied; otherwise (a value receiver, which go copies now,
// or a method on an addressable value) the method value itself is bound.
func (m *migrator) goStmt(g *ast.GoStmt) ast.Stmt {
	if fl, ok := g.Call.Fun.(*ast.FuncLit); ok && len(g.Call.Args) == 0 {
		return &ast.ExprStmt{X: call(sel(m.w(), "Go"), fl)}
	}
	var pre []ast.Stmt
	force := func(e ast.Expr) ast.Expr {
		m.selN++
		name := ast.NewIdent(fmt.Sprintf("goArg%d", m.selN))
		pre = append(pre, &ast.AssignStmt{Lhs: []ast.Expr{name}, Tok: token.DEFINE, Rhs: []ast.Expr{e}})
		return ast.NewIdent(name.Name)
	}
	bind := func(e ast.Expr) ast.Expr {
		if m.stable(e) || m.worldArgs[e] {
			return e
		}
		return force(e)
	}
	fn := g.Call.Fun
	switch f := fn.(type) {
	case *ast.FuncLit:
	case *ast.SelectorExpr:
		if id, ok := f.X.(*ast.Ident); ok {
			if _, isPkg := m.info.Uses[id].(*types.PkgName); isPkg {
				break // pkg.F
			}
			if m.info.Uses[id] == nil && (id.Name == "dst" || id.Name == "dsthttp") {
				break // a function this migration just wrote (dsthttp.Serve)
			}
		}
		selection := m.info.Selections[f]
		recvT := m.info.TypeOf(f.X)
		switch {
		case selection != nil && selection.Kind() == types.MethodVal && recvT != nil && (isPointer(recvT) || types.IsInterface(recvT)) && !(isPointer(recvT) && !ptrRecv(selection)):
			fn = &ast.SelectorExpr{X: bind(f.X), Sel: f.Sel} // copy the pointer or interface now
		case m.stable(f.X):
			if selection != nil && selection.Kind() == types.MethodVal && isPointer(recvT) && !ptrRecv(selection) {
				fn = force(f) // *p is copied now
			}
		default:
			fn = force(f) // the method value or the func field, now
		}
	default:
		fn = bind(fn)
	}
	args := make([]ast.Expr, len(g.Call.Args))
	for i, a := range g.Call.Args {
		args[i] = bind(a)
	}
	body := &ast.BlockStmt{List: []ast.Stmt{&ast.ExprStmt{X: &ast.CallExpr{Fun: fn, Args: args, Ellipsis: g.Call.Ellipsis}}}}
	stmt := &ast.ExprStmt{X: call(sel(m.w(), "Go"), &ast.FuncLit{Type: &ast.FuncType{Params: &ast.FieldList{}}, Body: body})}
	if len(pre) == 0 {
		return stmt
	}
	return &ast.BlockStmt{List: append(pre, stmt)}
}

func isPointer(t types.Type) bool { _, ok := t.Underlying().(*types.Pointer); return ok }

// ptrRecv reports whether a method selection's method has a pointer
// receiver.
func ptrRecv(s *types.Selection) bool {
	sig, ok := s.Obj().Type().(*types.Signature)
	return ok && sig.Recv() != nil && isPointer(sig.Recv().Type())
}

// stable reports whether e has the same value when a goroutine started
// now runs as it has now: a constant, a function literal, a function or
// type, nil, or a local variable the file never changes.
func (m *migrator) stable(e ast.Expr) bool {
	if tv, ok := m.info.Types[e]; ok && tv.Value != nil {
		return true
	}
	switch e := e.(type) {
	case *ast.BasicLit, *ast.FuncLit:
		return true
	case *ast.ParenExpr:
		return m.stable(e.X)
	case *ast.Ident:
		switch obj := m.info.Uses[e].(type) {
		case *types.Var:
			return obj.Parent() != nil && obj.Parent() != m.pkg.Scope() && !m.mutated[obj]
		case *types.Nil, *types.Const, *types.Func, *types.TypeName, *types.Builtin:
			return true
		}
	}
	return false
}

// mutatedIn returns the variables f may change after they are declared:
// assigned (including by := alongside a new name), incremented, ranged
// into, address-taken, or given to a pointer method (an implicit &),
// directly or through a field or element.
func (m *migrator) mutatedIn(f *ast.File) map[types.Object]bool {
	mut := map[types.Object]bool{}
	// mark records e's variable as changed. A change through a pointer,
	// or to a slice's or map's element, leaves the variable itself (the
	// pointer, the slice header, the map) as it was: the walk stops there.
	mark := func(e ast.Expr) {
		indirect := func(x ast.Expr) bool {
			t := m.info.TypeOf(x)
			if t == nil {
				return false
			}
			switch t.Underlying().(type) {
			case *types.Pointer, *types.Slice, *types.Map:
				return true
			}
			return false
		}
		for {
			switch x := e.(type) {
			case *ast.Ident:
				if obj := m.info.ObjectOf(x); obj != nil {
					mut[obj] = true
				}
				return
			case *ast.SelectorExpr:
				if indirect(x.X) {
					return
				}
				e = x.X
			case *ast.IndexExpr:
				if indirect(x.X) {
					return
				}
				e = x.X
			case *ast.StarExpr:
				return // *p = v changes what p points to, not p
			case *ast.ParenExpr:
				e = x.X
			case *ast.SliceExpr:
				if indirect(x.X) {
					return
				}
				e = x.X
			default:
				return
			}
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			for _, l := range n.Lhs {
				if id, ok := l.(*ast.Ident); ok && n.Tok == token.DEFINE && m.info.Defs[id] != nil {
					continue // declared here
				}
				mark(l)
			}
		case *ast.IncDecStmt:
			mark(n.X)
		case *ast.RangeStmt:
			if n.Tok == token.ASSIGN {
				if n.Key != nil {
					mark(n.Key)
				}
				if n.Value != nil {
					mark(n.Value)
				}
			}
		case *ast.UnaryExpr:
			if n.Op == token.AND {
				mark(n.X)
			}
		case *ast.SelectorExpr:
			if s := m.info.Selections[n]; s != nil && s.Kind() == types.MethodVal && ptrRecv(s) {
				if t := m.info.TypeOf(n.X); t != nil && !isPointer(t) {
					mark(n.X)
				}
			}
		}
		return true
	})
	return mut
}

// selectPlan is what the text pass needs to rewrite one select that it
// can't get from the syntax alone: the World and the cases' element
// types (from the original type information).
type selectPlan struct {
	pos   token.Pos
	raw   bool // the select stays a select statement
	world string
	elems []string // per case: the channel's element type ("" for default)
	// wrap marks the cases receiving from a channel that stays raw (another
	// package's): dst.RecvOnly adapts it, so the select still builds and
	// waits on it in the real World, though a simulated World can't.
	wrap []bool
}

// rawChans finds f's channel variables that must stay raw channels
// ([foreign-by-type]): one set from another package's channel (done :=
// ctx.Done(), a library's), or passed to another package's function
// whose parameter is a channel (signal.Notify(c, ...)), and any set from
// such a variable; with the make calls and channel types that declare
// them, which stay as they are.
func (m *migrator) rawChans(f *ast.File) (map[types.Object]bool, map[ast.Node]bool) {
	raw := map[types.Object]bool{}
	maps.Copy(raw, m.pkgRaw)
	isChanVar := func(e ast.Expr) types.Object {
		id, ok := ast.Unparen(e).(*ast.Ident)
		if !ok {
			return nil
		}
		obj := m.info.ObjectOf(id)
		if v, ok := obj.(*types.Var); !ok || v.Pkg() != m.pkg {
			return nil
		} else if _, ok := v.Type().Underlying().(*types.Chan); !ok {
			return nil
		}
		return obj
	}
	type set struct {
		lhs types.Object
		rhs ast.Expr
	}
	var sets []set
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			if len(n.Lhs) == len(n.Rhs) {
				for i, l := range n.Lhs {
					if o := isChanVar(l); o != nil {
						sets = append(sets, set{o, n.Rhs[i]})
					}
				}
			}
		case *ast.ValueSpec:
			if len(n.Names) == len(n.Values) {
				for i, id := range n.Names {
					if o := isChanVar(id); o != nil {
						sets = append(sets, set{o, n.Values[i]})
					}
				}
			}
		case *ast.CallExpr:
			fn, ok := typeutilCallee(m.info, n).(*types.Func)
			if !ok || fn.Pkg() == nil || fn.Pkg() == m.pkg {
				return true
			}
			for i, a := range n.Args {
				if o := isChanVar(a); o != nil && !raw[o] && takesChan(fn, i) && !m.retypedParam(fn, i) {
					raw[o] = true
					m.warn(a, ast.Unparen(a).(*ast.Ident).Name+" is handed to "+fn.Pkg().Name()+"."+fn.Name()+", which takes a raw channel: it stays one, and waiting on it can't be simulated"+
						map[bool]string{true: " (signal.Notify: use dst.NotifyContext)"}[fn.Pkg().Path() == "os/signal"])
				}
			}
		}
		return true
	})
	// A parameter, a result, or a variable also set from the package's own
	// channel is retyped: a context's Done set in it becomes dst.Done.
	retyped := map[types.Object]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		if ft, ok := n.(*ast.FuncType); ok {
			for _, l := range []*ast.FieldList{ft.Params, ft.Results} {
				if l == nil {
					continue
				}
				for _, x := range l.List {
					for _, id := range x.Names {
						retyped[m.info.Defs[id]] = true
					}
				}
			}
		}
		return true
	})
	for _, st := range sets {
		if isMakeChan(st.rhs) || isChanVar(st.rhs) != nil {
			retyped[st.lhs] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for _, st := range sets {
			if raw[st.lhs] || retyped[st.lhs] && m.ctxDone(st.rhs) != "" {
				continue
			}
			from := isChanVar(st.rhs)
			if from != nil && raw[from] || from == nil && !isNil(st.rhs) && m.foreignExpr(st.rhs) {
				raw[st.lhs], changed = true, true
			}
		}
	}
	keep := map[ast.Node]bool{}
	if len(raw) == 0 {
		return raw, keep
	}
	keepMake := func(e ast.Expr) {
		if c, ok := ast.Unparen(e).(*ast.CallExpr); ok {
			if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "make" && len(c.Args) > 0 {
				keep[c] = true
				ast.Inspect(c.Args[0], func(n ast.Node) bool {
					if ct, ok := n.(*ast.ChanType); ok {
						keep[ct] = true
					}
					return true
				})
			}
		}
	}
	keepTypes := func(e ast.Expr) {
		ast.Inspect(e, func(n ast.Node) bool {
			if ct, ok := n.(*ast.ChanType); ok {
				keep[ct] = true
			}
			return true
		})
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			if len(n.Lhs) == len(n.Rhs) {
				for i, l := range n.Lhs {
					if o := m.chanObj(l); o != nil && raw[o] {
						keepMake(n.Rhs[i])
					}
				}
			}
		case *ast.KeyValueExpr:
			if id, ok := n.Key.(*ast.Ident); ok && m.info.Uses[id] != nil && raw[m.info.Uses[id]] {
				keepMake(n.Value)
			}
		case *ast.Field:
			for _, id := range n.Names {
				if o := m.info.Defs[id]; o != nil && raw[o] {
					keepTypes(n.Type)
				}
			}
		case *ast.ValueSpec:
			for i, id := range n.Names {
				if o := isChanVar(id); o == nil || !raw[o] {
					continue
				}
				if n.Type != nil {
					ast.Inspect(n.Type, func(n ast.Node) bool {
						if ct, ok := n.(*ast.ChanType); ok {
							keep[ct] = true
						}
						return true
					})
				}
				if i < len(n.Values) {
					keepMake(n.Values[i])
				}
			}
		}
		return true
	})
	return raw, keep
}

// foreignExpr is foreign without isChan's side effects: e is a channel
// another package hands out (a call of its function or method, its
// type's field, a context's Done).
func (m *migrator) foreignExpr(e ast.Expr) bool {
	if _, ok := ast.Unparen(e).(*ast.Ident); ok {
		return false
	}
	return m.foreign(e)
}

// takesChan reports whether fn's parameter for argument i is declared a
// channel: one of type any, or a type parameter, takes a dst.Chan as it
// takes anything.
func takesChan(fn *types.Func, i int) bool {
	sig := fn.Origin().Type().(*types.Signature)
	n := sig.Params().Len()
	var t types.Type
	switch {
	case sig.Variadic() && i >= n-1:
		s, ok := sig.Params().At(n - 1).Type().Underlying().(*types.Slice)
		if !ok {
			return false // append([]byte, string...)
		}
		t = s.Elem()
	case i < n:
		t = sig.Params().At(i).Type()
	default:
		return false
	}
	if _, param := types.Unalias(t).(*types.TypeParam); param {
		return false
	}
	_, isChan := t.Underlying().(*types.Chan)
	return isChan
}

// isMakeChan reports whether e makes a channel.
func isMakeChan(e ast.Expr) bool {
	c, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok || len(c.Args) == 0 {
		return false
	}
	id, ok := c.Fun.(*ast.Ident)
	_, lit := c.Args[0].(*ast.ChanType)
	return ok && id.Name == "make" && lit
}

// keepOutsideMakes marks, in f, the channels made to be a value of a
// type that stays what it is (ginkgo.Done(make(chan any)), var d
// ginkgo.Done = make(...)): they stay raw.
func (m *migrator) keepOutsideMakes(f *ast.File) {
	keep := func(e ast.Expr, t types.Type) {
		if t == nil || m.outsideChan(t) == nil || !isMakeChan(e) {
			return
		}
		c := ast.Unparen(e).(*ast.CallExpr)
		m.keep[c], m.keep[c.Args[0]] = true, true
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CallExpr:
			if tv := m.info.Types[n.Fun]; tv.IsType() && len(n.Args) == 1 {
				keep(n.Args[0], tv.Type)
			}
		case *ast.ValueSpec:
			if n.Type != nil {
				for _, v := range n.Values {
					keep(v, m.info.TypeOf(n.Type))
				}
			}
		case *ast.AssignStmt:
			if len(n.Lhs) == len(n.Rhs) {
				for i, l := range n.Lhs {
					keep(n.Rhs[i], m.info.TypeOf(l))
				}
			}
		}
		return true
	})
}

// typeutilCallee is the function or method a call calls, or nil (a
// conversion, a builtin, a func value).
func typeutilCallee(info *types.Info, call *ast.CallExpr) types.Object {
	switch f := ast.Unparen(call.Fun).(type) {
	case *ast.Ident:
		return info.Uses[f]
	case *ast.SelectorExpr:
		return info.Uses[f.Sel]
	case *ast.IndexExpr:
		if s, ok := f.X.(*ast.SelectorExpr); ok {
			return info.Uses[s.Sel]
		}
		if id, ok := f.X.(*ast.Ident); ok {
			return info.Uses[id]
		}
	}
	return nil
}

// ctxDone returns the context's source if e is ctx.Done() on a
// context.Context (a select case on it becomes dst.OnDone), else "".
func (m *migrator) ctxDone(e ast.Expr) string {
	c, ok := e.(*ast.CallExpr)
	if !ok || len(c.Args) != 0 {
		return ""
	}
	s, ok := c.Fun.(*ast.SelectorExpr)
	if !ok || s.Sel.Name != "Done" {
		return ""
	}
	if t := m.info.TypeOf(s.X); t == nil || !isContext(t) {
		return ""
	}
	var b bytes.Buffer
	printer.Fprint(&b, m.fset, s.X)
	return b.String()
}

// isContext reports whether t has a context's Done and Err: Done() <-chan
// struct{} and Err() error.
func isContext(t types.Type) bool {
	has := func(name string) *types.Signature {
		obj, _, _ := types.LookupFieldOrMethod(t, true, nil, name)
		fn, ok := obj.(*types.Func)
		if !ok {
			return nil
		}
		return fn.Type().(*types.Signature)
	}
	done, errm := has("Done"), has("Err")
	if done == nil || errm == nil || done.Params().Len() != 0 || done.Results().Len() != 1 {
		return false
	}
	ch, ok := done.Results().At(0).Type().(*types.Chan)
	return ok && ch.Dir() == types.RecvOnly && types.Identical(ch.Elem(), types.NewStruct(nil, nil))
}

// planSelect plans s's rewrite; ok is false if it can't be rewritten (a
// send on another package's channel: [foreign-select]).
func (m *migrator) planSelect(s *ast.SelectStmt) (p selectPlan, ok bool) {
	m.wUses++ // the plan writes the World expression, as m.w() does
	p = selectPlan{pos: s.Pos(), world: m.world}
	for _, cl := range s.Body.List {
		elem, wrap := "", false
		switch comm := cl.(*ast.CommClause).Comm.(type) {
		case *ast.ExprStmt:
			if ctx := m.ctxDone(comm.X.(*ast.UnaryExpr).X); ctx != "" {
				elem = "ctx:" + ctx // case <-ctx.Done(): dst.OnDone
				break
			}
			elem = m.chanElem(comm.X.(*ast.UnaryExpr).X)
			wrap = !m.isChan(comm.X.(*ast.UnaryExpr).X)
		case *ast.AssignStmt:
			elem = m.chanElem(comm.Rhs[0].(*ast.UnaryExpr).X)
			wrap = !m.isChan(comm.Rhs[0].(*ast.UnaryExpr).X)
		case *ast.SendStmt:
			if m.whyRawSend(comm.Chan) != "" {
				return p, false
			}
			// Named only when the value has another type (the send converts
			// it): naming it always fails where a variable shadows the
			// type's name (logFuture := &logFuture{...}).
			if !types.Identical(m.info.TypeOf(comm.Value), m.info.TypeOf(comm.Chan).Underlying().(*types.Chan).Elem()) {
				elem = m.chanElem(comm.Chan)
			}
		}
		p.elems = append(p.elems, elem)
		p.wrap = append(p.wrap, wrap)
	}
	return p, true
}

// spliceSelects rewrites src's selects (in source order, plans[i] for the
// i-th) as text: a generated header, then a switch whose cases are the
// original case bodies copied verbatim, comments and all. Innermost (last)
// first, re-parsing after each.
func spliceSelects(name string, src []byte, plans []selectPlan) ([]byte, error) {
	for i := len(plans) - 1; i >= 0; i-- {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, name, src, parser.ParseComments)
		if err != nil {
			return nil, err
		}
		var sels []*ast.SelectStmt
		labels := map[*ast.SelectStmt]*ast.LabeledStmt{}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectStmt:
				sels = append(sels, n)
			case *ast.LabeledStmt:
				if s, ok := n.Stmt.(*ast.SelectStmt); ok {
					labels[s] = n
				}
			}
			return true
		})
		if plans[i].raw {
			continue
		}
		// The planned ones after i are spliced already; raw ones stay.
		left := i + 1
		for _, p := range plans[i+1:] {
			if p.raw {
				left++
			}
		}
		if len(sels) != left {
			return nil, fmt.Errorf("%d selects left in the rewritten file, want %d (of %d planned)", len(sels), left, len(plans))
		}
		off := func(p token.Pos) int { return fset.Position(p).Offset }
		text := func(n ast.Node) string { return string(src[off(n.Pos()):off(n.End())]) }
		s, plan := sels[i], plans[i]
		id := fmt.Sprintf("sel%d", i+1)
		var head, ops, body strings.Builder
		fmt.Fprintf(&head, "{\nvar %s int\n", id)
		clauses := s.Body.List
		if len(clauses) > 0 {
			// A comment before the first case goes before the Select.
			if lead := strings.TrimSpace(string(src[off(s.Body.Lbrace)+1 : off(clauses[0].Pos())])); lead != "" {
				head.WriteString(lead + "\n")
			}
		}
		for k, cl := range clauses {
			cc := cl.(*ast.CommClause)
			n := k + 1
			end := off(s.Body.Rbrace)
			if k+1 < len(clauses) {
				end = off(clauses[k+1].Pos())
			}
			caseBody := string(src[off(cc.Colon)+1 : end])
			// A raw channel (another package's) is adapted by
			// dst.RecvOnly ([foreign-select]).
			recvChan := func(ch ast.Expr) string {
				if plan.wrap[k] {
					return "dst.RecvOnly[" + plan.elems[k] + "](" + text(ch) + ")"
				}
				return text(ch)
			}
			fmt.Fprintf(&body, "case %d:", n)
			switch comm := cc.Comm.(type) {
			case nil:
				fmt.Fprintf(&ops, "dst.Default(func() { %s = %d }),\n", id, n)
			case *ast.SendStmt:
				typeArg := ""
				if plan.elems[k] != "" {
					typeArg = "[" + plan.elems[k] + "]"
				}
				fmt.Fprintf(&ops, "dst.OnSend%s(%s, %s, func() { %s = %d }),\n", typeArg, text(comm.Chan), text(comm.Value), id, n)
			case *ast.ExprStmt:
				if ctx, ok := strings.CutPrefix(plan.elems[k], "ctx:"); ok {
					fmt.Fprintf(&ops, "dst.OnDone(%s, func() { %s = %d }),\n", ctx, id, n)
					break
				}
				fmt.Fprintf(&ops, "dst.OnRecv(%s, func(_ %s, _ bool) { %s = %d }),\n", recvChan(comm.X.(*ast.UnaryExpr).X), plan.elems[k], id, n)
			case *ast.AssignStmt:
				v, ok := fmt.Sprintf("%sv%d", id, n), fmt.Sprintf("%sok%d", id, n)
				fmt.Fprintf(&head, "var %s %s\n", v, plan.elems[k])
				var lhs []string
				for _, l := range comm.Lhs {
					lhs = append(lhs, text(l))
				}
				if len(comm.Lhs) == 2 {
					fmt.Fprintf(&head, "var %s bool\n", ok)
					fmt.Fprintf(&ops, "dst.OnRecv(%s, func(v %s, ok bool) { %s = %d; %s, %s = v, ok }),\n", recvChan(comm.Rhs[0].(*ast.UnaryExpr).X), plan.elems[k], id, n, v, ok)
					fmt.Fprintf(&body, "\n%s %s %s, %s", strings.Join(lhs, ", "), comm.Tok, v, ok)
				} else {
					fmt.Fprintf(&ops, "dst.OnRecv(%s, func(v %s, _ bool) { %s = %d; %s = v }),\n", recvChan(comm.Rhs[0].(*ast.UnaryExpr).X), plan.elems[k], id, n, v)
					fmt.Fprintf(&body, "\n%s %s %s", lhs[0], comm.Tok, v)
				}
			}
			body.WriteString(caseBody)
		}
		// A labeled select's label moves to the switch, the statement
		// its case bodies now break out of ([labeled-select]).
		start, label := off(s.Pos()), ""
		if l := labels[s]; l != nil {
			start, label = off(l.Pos()), l.Label.Name+":\n"
		}
		// The default never runs (one case always fires); it keeps a
		// select whose cases all return a terminating statement.
		repl := head.String() + "dst.Select(" + plan.world + ",\n" + ops.String() + ")\n" + label + "switch " + id + " {\n" + body.String() +
			"default:\npanic(\"dstmigrate: no select case ran\")\n}\n}"
		src = append(append(append([]byte{}, src[:start]...), repl...), src[off(s.End()):]...)
	}
	return src, nil
}

func funcLit(params *ast.FieldList, stmts ...ast.Stmt) ast.Expr {
	if params == nil {
		params = &ast.FieldList{}
	}
	return &ast.FuncLit{Type: &ast.FuncType{Params: params}, Body: &ast.BlockStmt{List: stmts}}
}

func call(fn ast.Expr, args ...ast.Expr) *ast.CallExpr { return &ast.CallExpr{Fun: fn, Args: args} }
func sel(x ast.Expr, name string) *ast.SelectorExpr {
	return &ast.SelectorExpr{X: x, Sel: ast.NewIdent(name)}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "dstmigrate:", err)
	os.Exit(1)
}

// matchAny reports whether name matches one of the comma-separated
// path.Match patterns.
func matchAny(patterns, name string) bool {
	for _, p := range strings.Split(patterns, ",") {
		if p = strings.TrimSpace(p); p != "" {
			if ok, _ := path.Match(p, name); ok {
				return true
			}
		}
	}
	return false
}

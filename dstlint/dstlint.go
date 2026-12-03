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
//   - current: a use of dst.Current
//   - ctx-watcher: a goroutine started outside the World that waits on a context
//   - real-clock: a library method that reads the real clock
//   - shared-primitive: a package-level waiting primitive
//   - pooled-world-value: a pooled value holding a World's channel or timer
//   - now-sub: a comparison of a World's Now with a monotonic time
//   - unset-world: a struct literal leaving its World unset
//   - mutable-global: a package-level variable written outside init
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
//   - run-order: in a _test.go file, a run made only on some paths, which
//     a sweep's worker can't match to its Runner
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
// excuses only the rules named. The -disable flag
// (-disable=now-sub,unset-world) turns rules off for the whole run.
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
//     timers); a declaration of type *http.Client is not.
//   - [server-advice] (*http.Server).Serve, ListenAndServe, ServeTLS and
//     ListenAndServeTLS are reported in an opted-in package, with advice
//     that keeps the server's timeouts and Shutdown in production
//     (dsthttp.Serve in simulation; excuse the production path); the
//     http.Server type itself is not reported.
//   - [respects-opt-in] A package is reported only when it is in scope
//     (InScope: a non-test file imports dst, or a file says
//     //dst:simulated, and none says //dst:real), except for dst.Current.
//   - [says-scope] -scope prints, for each package, whether it is
//     checked and why (//dst:real, //dst:simulated, a non-test file
//     importing dst, or none); cmd/dstlint says on standard error when
//     none of the packages it was given is in scope.
//   - [flags-current] Every use of dst.Current is reported, in every
//     package: it is the last resort for code no World reaches; so is a
//     dot import of dst, which would hide one.
//   - [respects-ok] A //dst:ok comment with a reason suppresses the
//     reports on its own line, and, alone on its line, on the next line;
//     a trailing one never reaches the next line. "rule[,rule]: reason"
//     suppresses only those rules. A //dst:ok with no reason, or naming
//     an unknown rule, suppresses nothing and is itself reported;
//     //dst:okay and the like aren't excuses.
//   - [names-rules] Every report ends with its rule's name in brackets,
//     and -disable=rule[,rule] turns exactly those rules off (an unknown
//     name is an error).
//   - [flags-ctx-watcher] In an opted-in package, a go statement whose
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
//   - [flags-shared-primitive] In an opted-in package, a package-level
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
//     literal's field doesn't either). The rule is flow-insensitive: a
//     set in a branch that may not run counts. Such a literal's nil World
//     panics on use, or, behind an adopter's dst.Current() fallback, is
//     the caller's World: right inside a simulated task, the real World
//     outside one, and the missing wiring never shows.
//   - [flags-mutable-global] In an opted-in package's non-test files, a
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
//     makes one, transitively) is reported, as are sync.Map.Range and
//     reflect.Value's MapRange and MapKeys. A map range whose body only
//     computes, logs or reads the clock is not.
//   - [flags-setup-state] In a _test.go file of any package, a setup
//     given to dsttest.Run, Sweep or Explore, or a Runner's Run (a
//     function literal, a function of the package, a local variable
//     holding a literal, or what a factory returns), that writes a
//     variable declared outside it (the test function's, or a package's:
//     assigns, increments, appends to, sets an element or field of,
//     deletes from or clears, changes through sync/atomic or a sync.Map,
//     or hands its address, or itself if a pointer or map, to a function
//     of the package that writes through it, at any depth) is reported,
//     also from a goroutine it starts, when the test function reads the
//     variable after the run (later, in a defer, or in a loop around the
//     run) or, for a package's variable, another test reads it. Not
//     reported: state the setup makes, a variable never read after the
//     run, a package variable only the package's code reads, a helper
//     that rebinds its parameter or only reads through it, RunSeed and
//     RunPath (one seed, in this process), a non-test file.
//   - [flags-run-order] In a _test.go file of any package, a call to
//     dsttest.Run, Sweep or Explore, or a Runner's Run, inside a range
//     over a map, or inside an if, switch or loop whose condition reads a
//     dsttest Report or Result, is reported, up to the subtest (testing's
//     Run) it is in; so is a t.Fatal*, FailNow, Skip*, runtime.Goexit or
//     return under an if reading a Report or Result when the same
//     function makes a run after it (a worker sees earlier reports
//     empty). Not reported: the call in an if's init, under a
//     condition that reads no result, or in a subtest run per map entry.
//   - [flags-hidden-order] In an opted-in package, maphash.MakeSeed,
//     runtime.NumGoroutine and an ordering comparison (<, <=, >, >=) of
//     uintptr(unsafe.Pointer(...)) are reported; an equality of addresses
//     is not.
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
)

// The rules, by the name reports and excuses use.
const (
	ruleEscape     = "escape"
	ruleCurrent    = "current"
	ruleCtxWatcher = "ctx-watcher"
	ruleRealClock  = "real-clock"
	ruleShared     = "shared-primitive"
	rulePooled     = "pooled-world-value"
	ruleNowSub     = "now-sub"
	ruleUnsetWorld = "unset-world"
	ruleMutable    = "mutable-global"
)

// Rules lists every rule's name.
var Rules = []string{ruleEscape, ruleCurrent, ruleCtxWatcher, ruleRealClock, ruleShared, rulePooled, ruleNowSub, ruleUnsetWorld, ruleMutable,
	ruleExit, ruleIterPull, ruleCgo, ruleGCTiming, ruleProcess, ruleMapOrder, ruleHidden, ruleSetupState, ruleRunOrder}

// Analyzer reports World escapes in simulated packages (InScope).
var Analyzer = &analysis.Analyzer{
	Name: "dstlint",
	Doc:  "report code in simulated packages (importing dst, or marked //dst:simulated) that escapes the dst World",
	Run:  run,
}

// disable is the -disable flag: rules not to report.
var disable string

// showScope is the -scope flag: say, for each package, whether it is
// simulated code and why.
var showScope bool

func init() {
	Analyzer.Flags.StringVar(&disable, "disable", "", "comma-separated rules not to report: "+strings.Join(Rules, ", "))
	Analyzer.Flags.BoolVar(&showScope, "scope", false, "print, for each package, whether it is simulated code (checked) and why")
}

// goschedAdvice is runtime.Gosched's replacement, which depends on the loop.
const goschedAdvice = "w.Yield in a spin waiting for another goroutine, w.Gosched in a loop that makes its own progress"

// noEquivalent is the advice for what the World has no replacement for.
const noEquivalent = "nothing in the World stands for it: keep it out of simulated code, or excuse it (//dst:ok escape: why)"

// funcs maps package path -> function name -> the World replacement.
var funcs = map[string]map[string]string{
	"time": {
		"Now": "w.Now()", "Sleep": "w.Sleep", "Since": "w.Since", "Until": "w.Until",
		"After": "w.After", "Tick": "w.Tick", "NewTimer": "w.NewTimer",
		"NewTicker": "w.NewTicker", "AfterFunc": "w.AfterFunc",
	},
	"context": {
		"WithTimeout": "dst.WithTimeout", "WithDeadline": "dst.WithDeadline",
		"WithTimeoutCause": "dst.WithTimeoutCause", "WithDeadlineCause": "dst.WithDeadlineCause",
		"WithCancel": "dst.WithCancel", "WithCancelCause": "dst.WithCancelCause",
		"AfterFunc": "dst.AfterDone",
	},
	"math/rand": {
		"Int": "w.MathRand()", "Intn": "w.MathRand()", "Int63": "w.MathRand()", "Int63n": "w.MathRand()",
		"Int31": "w.MathRand()", "Int31n": "w.MathRand()", "Uint32": "w.MathRand()", "Uint64": "w.MathRand()",
		"Float64": "w.MathRand()", "Float32": "w.MathRand()", "Perm": "w.MathRand()", "Shuffle": "w.MathRand()",
		"Read": "w.MathRand()", "ExpFloat64": "w.MathRand()", "NormFloat64": "w.MathRand()", "Seed": "w.MathRand()",
	},
	"math/rand/v2": {
		"Int": "w.Rand()", "IntN": "w.Rand()", "Int64": "w.Rand()", "Int64N": "w.Rand()",
		"Int32": "w.Rand()", "Int32N": "w.Rand()", "Uint32": "w.Rand()", "Uint64": "w.Rand()",
		"Uint32N": "w.Rand()", "Uint64N": "w.Rand()", "UintN": "w.Rand()", "N": "dst.N(w.Rand(), n)", "Uint": "w.Rand()",
		"Float64": "w.Rand()", "Float32": "w.Rand()", "Perm": "w.Rand()", "Shuffle": "w.Rand()",
		"ExpFloat64": "w.Rand()", "NormFloat64": "w.Rand()",
	},
	"io":          {"Pipe": "dst.Pipe(w)"},
	"sync":        {"NewCond": "dst.NewCond", "OnceFunc": "dst.OnceFunc", "OnceValue": "dst.OnceValue", "OnceValues": "dst.OnceValues"},
	"runtime":     {"Gosched": goschedAdvice, "NumCPU": "w.NumCPU", "GOMAXPROCS": "w.GOMAXPROCS to read it (a set is a hint a simulation ignores: excuse it)"},
	"crypto/rand": {"Read": "w.Rand().CryptoRead", "Int": "crypto/rand.Int(dst.CryptoReader(w), max)", "Text": "dst.CryptoText(w)"},
	"os/signal": {"NotifyContext": "dst.NotifyContext", "Notify": "dst.NotifyContext",
		"Ignore": signalAdvice, "Reset": signalAdvice, "Stop": signalAdvice},
	"os": {
		"Open": "dst.Open(w.FS(), ...)", "Create": "dst.Create(w.FS(), ...)", "OpenFile": "w.FS().OpenFile",
		"ReadFile": "dst.ReadFile(w.FS(), ...)", "WriteFile": "dst.WriteFile(w.FS(), ...)",
		"Remove": "w.FS().Remove", "RemoveAll": "w.FS().RemoveAll", "Rename": "w.FS().Rename",
		"Mkdir": "w.FS().Mkdir", "MkdirAll": "w.FS().MkdirAll", "ReadDir": "w.FS().ReadDir",
		"Stat": "w.FS().Stat", "Lstat": "w.FS().Stat where no symbolic link can be (the real World's Stat follows them)", "Truncate": "dst.Truncate(w.FS(), ...)", "Link": "dst.Link(w.FS(), ...)",
		"Chmod": "dst.Chmod(w.FS(), ...)", "Chtimes": "dst.Chtimes(w.FS(), ...)", "MkdirTemp": "dst.MkdirTemp(w.FS(), ...)",
		"CreateTemp": "dst.CreateTemp(w.FS(), ...)", "DirFS": "dst.DirFS(w.FS(), dir)",
		"Pipe": "dst.Pipe(w)", "OpenRoot": "w.FS() (rooted with realworld.Options.Dir)", "OpenInRoot": "w.FS() (rooted with realworld.Options.Dir)",
		"Chdir":   "names relative to w.FS()'s root (the working directory is the process's, shared by every simulated host)",
		"Getwd":   "names relative to w.FS()'s root (the working directory is the process's, shared by every simulated host)",
		"Symlink": noEquivalent, "Readlink": noEquivalent, "Chown": noEquivalent, "Lchown": noEquivalent,
		"CopyFS": noEquivalent, "NewFile": noEquivalent,
	},
	"os/exec":       {"Command": noEquivalent + " (a real process, on the real clock)", "CommandContext": noEquivalent + " (a real process, on the real clock)"},
	"path/filepath": {"Walk": "dst.Walk(w.FS(), ...)", "WalkDir": "dst.WalkDir(w.FS(), ...)", "Glob": "dst.Glob(w.FS(), ...)"},
	"io/ioutil":     {"ReadFile": "dst.ReadFile(w.FS(), ...)", "WriteFile": "dst.WriteFile(w.FS(), ...)", "TempDir": "dst.MkdirTemp(w.FS(), ...)", "TempFile": "dst.CreateTemp(w.FS(), ...)"},
	"net": {
		"Dial": "w.Net().Dial", "DialTimeout": "dst.DialTimeout(w, ...)", "Listen": "w.Net().Listen", "Pipe": "dst.NetPipe(w)",
		"ListenTCP": "w.Net().Listen", "DialTCP": "w.Net().Dial", "ListenPacket": "w.Net().ListenPacket",
		"ListenUDP": "w.Net().ListenPacket", "DialUDP": "w.Net().Dial",
		"DialIP": noEquivalent, "ListenIP": noEquivalent, "ListenMulticastUDP": noEquivalent,
		"DialUnix": noEquivalent, "ListenUnix": noEquivalent, "ListenUnixgram": noEquivalent,
		"FileConn": noEquivalent, "FileListener": noEquivalent, "FilePacketConn": noEquivalent,
		"LookupHost": resolveAdvice, "LookupIP": resolveAdvice, "LookupAddr": resolveAdvice, "LookupCNAME": resolveAdvice,
		"LookupMX": resolveAdvice, "LookupNS": resolveAdvice, "LookupSRV": resolveAdvice, "LookupTXT": resolveAdvice,
		"LookupPort": resolveAdvice, "ResolveTCPAddr": resolveAdvice, "ResolveUDPAddr": resolveAdvice, "ResolveIPAddr": resolveAdvice,
	},
	"net/http": {
		"ListenAndServe": "dsthttp.ListenAndServe(w, ...)", "Serve": "dsthttp.Serve(w, ...)", "Get": "dsthttp.DefaultClient(w).Get",
		"Post": "dsthttp.DefaultClient(w).Post", "Head": "dsthttp.DefaultClient(w).Head", "PostForm": "dsthttp.DefaultClient(w).PostForm",
		"ListenAndServeTLS": "dsthttp.ListenAndServe(w, ...) in simulation (it has no TLS); " + noEquivalent,
		"ServeTLS":          "dsthttp.Serve(w, ...) in simulation (it has no TLS); " + noEquivalent,
		"TimeoutHandler":    "a context from dst.WithTimeout(w, r.Context(), d) in the handler (TimeoutHandler's timer is real)",
	},
	"net/http/httptest": {
		"NewServer":          "dsthttp.Serve(w, ln, h) on ln from w.Net().Listen",
		"NewUnstartedServer": "dsthttp.Serve(w, ln, h) on ln from w.Net().Listen",
		"NewTLSServer":       "dsthttp.Serve(w, ln, h) on ln from w.Net().Listen",
	},
	"google.golang.org/grpc": {
		"NewServer": "dstgrpc.NewServerExact(w, ...)", "NewClient": "dstgrpc.NewClientExact(w, ...)", "Dial": "grpc.NewClient, as dstgrpc.NewClientExact(w, ...)",
		"DialContext": "grpc.NewClient, as dstgrpc.NewClientExact(w, ...)",
	},
}

// signalAdvice is the advice for os/signal beyond NotifyContext: a
// simulation sends only SIGTERM, only through dst.NotifyContext.
const signalAdvice = "dst.NotifyContext (a simulation sends SIGTERM only, only to it: an ignored or reset signal is invisible there, " +
	"and the process dies at once where production would not)"

// resolveAdvice is the advice for name resolution.
const resolveAdvice = "a host name dialed through w.Net() (the World's network resolves names itself; the real resolver asks real DNS)"

// types maps package path -> type name -> the World replacement.
var typeNames = map[string]map[string]string{
	"sync": {
		"Mutex": "dst.Mutex", "RWMutex": "dst.RWMutex", "WaitGroup": "dst.WaitGroup",
		"Once": "dst.Once", "Cond": "dst.Cond", "Pool": "dst.Pool",
	},
	"time": {"Timer": "dst.Timer", "Ticker": "dst.Ticker"},
	"net":  {"Dialer": "w.Net().DialContext", "ListenConfig": "w.Net().Listen", "Resolver": resolveAdvice},
}

// methodEscape is a library method that escapes the World.
type methodEscape struct {
	rule, why, use string
}

// methods maps package path -> type name -> method name -> how it
// escapes: library methods that read or wait on the real clock, and
// http.Server's serving methods.
var methods = map[string]map[string]map[string]methodEscape{
	"golang.org/x/time/rate": {
		"Limiter": {
			"Wait":     {ruleRealClock, "reads the real clock", "contrib/rate's Limiter (x/time/rate on the World's clock)"},
			"WaitN":    {ruleRealClock, "reads the real clock", "contrib/rate's Limiter"},
			"Allow":    {ruleRealClock, "reads the real clock", "contrib/rate's Limiter, or AllowN(w.Now(), 1)"},
			"Reserve":  {ruleRealClock, "reads the real clock", "contrib/rate's Limiter, or ReserveN(w.Now(), 1)"},
			"Tokens":   {ruleRealClock, "reads the real clock", "contrib/rate's Limiter, or TokensAt(w.Now())"},
			"SetLimit": {ruleRealClock, "reads the real clock", "contrib/rate's Limiter, or SetLimitAt(w.Now(), r)"},
			"SetBurst": {ruleRealClock, "reads the real clock", "contrib/rate's Limiter, or SetBurstAt(w.Now(), b)"},
		},
		"Reservation": {
			"Delay":  {ruleRealClock, "reads the real clock", "DelayFrom(w.Now())"},
			"Cancel": {ruleRealClock, "reads the real clock", "CancelAt(w.Now())"},
		},
	},
	"net/http": {"Server": {
		"Serve":             {ruleEscape, "serves outside the World (net/http's own goroutines and timers)", serverAdvice},
		"ServeTLS":          {ruleEscape, "serves outside the World (net/http's own goroutines and timers)", serverAdvice},
		"ListenAndServe":    {ruleEscape, "serves outside the World (net/http's own goroutines and timers)", serverAdvice},
		"ListenAndServeTLS": {ruleEscape, "serves outside the World (net/http's own goroutines and timers)", serverAdvice},
	}},
}

// serverAdvice is the advice for an http.Server's serving methods: the
// simulation serves with dsthttp, production keeps the server.
const serverAdvice = "dsthttp.Serve(w, ln, srv.Handler) in simulated code; http.Server's timeouts and Shutdown have no simulated equivalent, " +
	"so a production path that needs them keeps srv and excuses this line (//dst:ok escape: why)"

// vars maps package path -> variable name -> the World replacement.
var vars = map[string]map[string]string{
	"net/http":    {"DefaultClient": "dsthttp.DefaultClient(w)", "DefaultTransport": "dsthttp.Transport(w)"},
	"crypto/rand": {"Reader": "dst.CryptoReader(w)"},
	"net":         {"DefaultResolver": resolveAdvice},
}

const dstPath = "github.com/prince776/go-dst-kit/dst"

// reporter reports under one rule.
type reporter func(pos token.Pos, format string, args ...any)

func run(pass *analysis.Pass) (any, error) {
	off := map[string]bool{}
	if disable != "" {
		for _, r := range strings.Split(disable, ",") {
			r = strings.TrimSpace(r)
			if !slices.Contains(Rules, r) {
				return nil, fmt.Errorf("dstlint: -disable: unknown rule %q (rules: %s)", r, strings.Join(Rules, ", "))
			}
			off[r] = true
		}
	}
	simulated := optedIn(pass)
	var setters map[types.Object]bool
	if simulated {
		setters = worldSetters(pass)
	}
	var globals map[*ast.Ident]token.Pos
	var worldFns map[types.Object]bool
	if simulated {
		globals = mutableGlobals(pass)
		worldFns = worldFuncs(pass)
	}
	writeFns := writers(pass)
	for _, f := range pass.Files {
		simulated := simulated && fileInScope(pass, f)
		ex := excuses(pass, f)
		// report makes rule's reporter: excusable unless the rule is
		// ctx-watcher, which //dst:ok can't make deterministic.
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
			runtimeRules(pass, f, worldFns, report)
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
			case *ast.GoStmt:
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

// listed reports whether a package has anything dstlint reports.
func listed(path string) bool {
	return funcs[path] != nil || typeNames[path] != nil || vars[path] != nil || methods[path] != nil
}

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
	escape := report(ruleEscape)
	obj := pass.TypesInfo.Uses[id]
	if obj == nil || obj.Pkg() == nil {
		return
	}
	path, name := obj.Pkg().Path(), obj.Name()
	switch obj.(type) {
	case *types.Func:
		if sig, _ := obj.Type().(*types.Signature); sig != nil && sig.Recv() != nil {
			if m, found := methods[path][recvName(sig.Recv().Type())][name]; found {
				report(m.rule)(id.Pos(), "%s.%s.%s %s; use %s", lastElem(path), recvName(sig.Recv().Type()), name, m.why, m.use)
			}
			return // other methods are judged by their receiver's type
		}
		if repl, found := funcs[path][name]; found {
			escape(id.Pos(), "%s.%s escapes the World; use %s", lastElem(path), name, repl)
		}
	case *types.TypeName:
		if repl, found := typeNames[path][name]; found {
			escape(id.Pos(), "%s.%s escapes the World; use %s", lastElem(path), name, repl)
		}
	case *types.Var:
		if repl, found := vars[path][name]; found && !obj.(*types.Var).IsField() {
			escape(id.Pos(), "%s.%s escapes the World; use %s", lastElem(path), name, repl)
		}
	}
}

// optedIn reports whether the package's files are simulated code (see
// InScope).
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
	in := InScope(real, marked, imports)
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

// fileInScope reports whether a file of a simulated package is checked:
// every non-test file, and a _test.go file that imports a go-dst-kit
// package (a simulation test; a package's ordinary tests run in the real
// World).
func fileInScope(pass *analysis.Pass, f *ast.File) bool {
	if !strings.HasSuffix(pass.Fset.Position(f.Pos()).Filename, "_test.go") {
		return true
	}
	for _, imp := range f.Imports {
		if p := strings.Trim(imp.Path.Value, `"`); p == kitPath || strings.HasPrefix(p, kitPath+"/") {
			return true
		}
	}
	return false
}

// kitPath is the go-dst-kit module's path.
const kitPath = "github.com/prince776/go-dst-kit"

// InScope is the rule for which packages are simulated code, given
// whether any of a package's files has a //dst:real comment, any has a
// //dst:simulated comment, and any of its non-test files imports dst:
// //dst:real opts a package out; otherwise it is in if it is marked or
// imports dst.
func InScope(real, marked, importsDst bool) bool {
	return !real && (marked || importsDst)
}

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
var scoped = regexp.MustCompile(`^([a-z]+(?:-[a-z]+)*(?:,[a-z]+(?:-[a-z]+)*)*):(?:\s|$)`)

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
			if m := scoped.FindStringSubmatch(reason); m != nil {
				x = &lineExcuse{rules: map[string]bool{}}
				for _, r := range strings.Split(m[1], ",") {
					if !slices.Contains(Rules, r) {
						e.bad = append(e.bad, badExcuse{c.Pos(), fmt.Sprintf("//dst:ok names an unknown rule %q (rules: %s); it excuses nothing", r, strings.Join(Rules, ", "))})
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
// hold, a primitive goroutines wait on ([flags-shared-primitive]).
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
						"keep the World in the value and remake the %s when the World changes (docs/migrating.md)", what, what)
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

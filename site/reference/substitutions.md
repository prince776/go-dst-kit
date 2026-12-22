# Substitutions

Everything that waits or is nondeterministic, and its World form.
[`dstmigrate`](/guides/migrating) makes these substitutions; this list
is for reading its output and for what it leaves to you.

One table (`dstlint/internal/subst`) is the single source: `dstlint`
reports what it lists, `dstmigrate` rewrites from it, and the table
below is generated from it. Its tests hold them together: every
exported function, type and World method of `dst` replaces something
the table names or is listed as replacing nothing ([table-covers-dst]);
every rewrite the table claims appears in `dstmigrate`'s tests
([table-rewrites-tested]); and this page is the table, rendered
([page-generated]).

<!-- generated: dstlint/internal/subst (go test -run TestPage -update) -->
| Go | World | Notes |
|---|---|---|
| `go f()` | `w.Go(f)` | `w.GoNamed("name", f)` names it in reports |
| `make(chan T, n)` | `dst.MakeChan[T](w, n)` | the zero `Chan` is a nil channel |
| `c <- v`, `v, ok := <-c`, `close(c)` | `c.Send(v)`, `v, ok := c.Recv()`, `c.Close()` | same panics as Go (send on closed, close twice) |
| `for v := range c` | `for v := range c.All()` |  |
| `select` | `dst.Select(w, cases...)` | see [select](/guides/migrating#select) |
| `<-ctx.Done()` | `dst.Done(ctx).Recv()` or `dst.OnDone(ctx, fn)` |  |
| `time.Now`, `Since`, `Until` | `w.Now()`, `w.Since(t)`, `w.Until(t)` | `time.Time` and `time.Duration` are unchanged |
| `time.Sleep(d)` | `w.Sleep(d)` |  |
| `time.NewTimer`, `After`, `AfterFunc`, `NewTicker`, `Tick` | `w.NewTimer(d)`, `w.After(d)`, `w.AfterFunc(d, f)`, `w.NewTicker(d)`, `w.Tick(d)` | timers' `.C` channels are `dst.Chan`s |
| `sync.Mutex`, `RWMutex`, `WaitGroup`, `Once`, `Pool` | `dst.Mutex`, `dst.RWMutex`, `dst.WaitGroup`, `dst.Once`, `dst.Pool` | zero values work; `wg.Go(w, f)`, `TryLock`, `TryRLock`, `RLocker` too |
| `sync.OnceFunc`, `OnceValue`, `OnceValues` | `dst.OnceFunc(f)`, `dst.OnceValue(f)`, `dst.OnceValues(f)` | work in a simulation even when made outside one (a package-level var) |
| `sync.NewCond(l)`, `sync.Cond` | `dst.NewCond(l)`, `dst.Cond{L: l}` | same semantics: a Signal with no waiter is lost |
| `context.WithCancel`, `WithTimeout`, `WithDeadline` | `dst.WithCancel(w, ctx)`, `dst.WithTimeout(w, ctx, d)`, `dst.WithDeadline(w, ctx, t)` | `Background`, `WithValue` stay |
| `context.WithCancelCause`, `WithTimeoutCause`, `WithDeadlineCause` | `dst.WithCancelCause(w, ctx)`, ... | `context.Cause` works on them |
| `context.AfterFunc` | `dst.AfterDone(ctx, f)` | f runs in its own goroutine, as with `context.AfterFunc` |
| `runtime.Gosched` (a spin waiting for another goroutine) | `w.Yield()` | in simulation it returns once another goroutine has progressed or time has advanced; a spin no one can end is a deadlock |
| `runtime.Gosched` (a turn for others, in a loop that makes its own progress) | `w.Gosched()` | a plain scheduling point; the goroutine stays runnable. dstmigrate writes `w.Yield()` for every Gosched; mark these with `-gosched`. Rule: a loop whose exit depends on another goroutine is a spin (Yield); one that ends by its own work, Gosched. Wrong choice: each turn takes simulated time, more and more of it, and the run hangs if that reaches its end |
| `runtime.GOMAXPROCS(0)`, `runtime.NumCPU()` | `w.GOMAXPROCS()`, `w.NumCPU()` | in a simulation the seed draws 1, 2, 4 or 8 (NumCPU at least that), exploring shard counts and pool sizes; the runtime's in the real World. `runtime.GOMAXPROCS(n)` stays: a simulation ignores it |
| `os.Getenv`, `LookupEnv`, `Setenv`, `Unsetenv`, `Environ`, `Clearenv`, `ExpandEnv`, `Getpid`, `Getppid`, `Hostname`, `os.Exit` | `w.Getenv(k)`, ..., `w.Exit(code)` | os's in the real World; in a simulation each process has its own environment, pid and host name, and `Exit` ends only its process |
| `signal.NotifyContext`, `signal.Notify` | `dst.NotifyContext(w, ctx, sigs...)` | a simulation sends only SIGTERM (`process.terminate`), only to a `NotifyContext`; dstlint reports the rest |
| `math/rand/v2` (`rand.N`) | `w.Rand()`, same names (`dst.N(w.Rand(), n)`) | seeded per machine in simulation |
| `math/rand` (v1) | `w.MathRand()`, same names | math/rand itself in the real World: `Seed` and the GODEBUGs keep their meaning |
| `crypto/rand.Read`, `Reader`, `Text` | `w.Rand().CryptoRead`, `dst.CryptoReader(w)`, `dst.CryptoText(w)` | crypto/rand in the real World; seeded in simulation. Crypto key generation doesn't replay whatever the reader: give simulated machines fixed keys |
| `os.OpenFile`, `Rename`, `Remove`, `Mkdir`, `Stat`, `ReadDir` | `w.FS().OpenFile`, ... | names reach os unchanged in production; a simulated disk is rooted (names relative to it) |
| `os.ReadFile`, `WriteFile`, `Create`, `Open` | `dst.ReadFile(w.FS(), ...)`, ... | `dst.SyncDir(fsys, dir)` to fsync a directory |
| `os.Chmod`, `Chtimes`, `Truncate`, `MkdirTemp`, `CreateTemp`, `DirFS` | `dst.Chmod(w.FS(), ...)`, ... | os's own in production; simulated temporary names come from a counter, `MkdirTemp("", ...)` goes in `tmp`; modes and times aren't crash-modelled |
| `filepath.Walk`, `WalkDir`, `Glob` | `dst.Walk(w.FS(), ...)`, ... | filepath's own in production (symbolic links as there) |
| `os.Getwd`, `os.Chdir`, `filepath.Abs` | `dst.Getwd(w.FS())`, `dst.Chdir(w.FS(), dir)`, `dst.Abs(w.FS(), name)` | os's and filepath's own in production; on a simulated disk each process has a working directory of its own (the disk's root at first, moved by `dst.Chdir`), `Abs` joins a name against it, cleaned, and an absolute name is still rejected |
| `(*os.File).Chmod`, `Readdir`, `Readdirnames` | `dst.FileChmod(f, m)`, `dst.Readdir(f, n)`, `dst.Readdirnames(f, n)` | the `*os.File`'s own methods in production |
| `os.Link` (a hard link) | `dst.Link(w.FS(), old, new)` | like a create, durable once its directory is synced |
| `syscall.Flock(fd, LOCK_EX\|LOCK_NB)` on a lock file (gofrs/flock's `TryLock`) | `unlock, err := dst.LockFile(w.FS(), name)` | `dst.ErrLocked` when held; released by `unlock` or the process's death; unix only in the real World |
| `syscall.Fdatasync`, `Fallocate`, `Statfs`, `Mmap` | `dst.Fdatasync(f)`, `dst.Preallocate(f, off, n)`, `dst.FreeSpace(w.FS())`, `dst.MmapRead(f)` | the syscall in the real World; simulated on the World's disk |
| `net.Listen`, `net.Dial`, `DialContext`, `DialTimeout` | `w.Net().Listen`, `w.Net().Dial`, `w.Net().DialContext`, `dst.DialTimeout(w, ...)` | returns ordinary `net.Listener` and `net.Conn` |
| `c.(*net.TCPConn).SetNoDelay`, `SetKeepAlive`..., `SetLinger`, `SetReadBuffer`...; `(*net.UDPConn).ReadFromUDP`, `WriteToUDP` and the `AddrPort` forms; `(*net.TCPListener).SetDeadline` | `dst.SetNoDelay(c, on)`, ..., `dst.ReadFromUDP(pc, b)`, ..., `dst.SetAcceptDeadline(ln, t)` | the socket's own method in production; `errors.ErrUnsupported` from a socket without it; the typed UDP forms need a host named by an IP (`dst.ErrHostNotIP`) |
| `c.(*net.TCPConn).CloseWrite()`, `CloseRead()` | `dst.CloseWrite(c)`, `dst.CloseRead(c)` | the connection's own method in production; a simulated connection is no `*net.TCPConn`, so the type assertion fails there |
| `io.Pipe`, `net.Pipe` | `dst.Pipe(w)`, `dst.NetPipe(w)` | io's and net's own pipes in the real World |
| `http.Serve`, `ListenAndServe`, `srv.Serve`, `srv.Shutdown`, `http.Get` (`Post`, ...), `http.DefaultClient` | `dsthttp.Serve(w, srv, ln)`, `dsthttp.ListenAndServe(w, srv)`, `dsthttp.Shutdown(w, srv, ctx)`, `dsthttp.DefaultClient(w).Get`, `dsthttp.DefaultClient(w)` | handlers and the `*http.Server` are unchanged; the real World is the net/http call with the objects given; `DefaultClient` is `http.DefaultClient` in the real World |
| `grpc.NewServer`, `grpc.NewClient` | `dstgrpc.NewServer(w, opts...)`, `dstgrpc.NewClient(w, target, opts...)` | grpc's own in the real World (no default credentials); dstmigrate writes interceptor options as `dstgrpc.UnaryInterceptorOption` and kin; generated stubs are unchanged |
| `atomic.AddInt64(&x, d)`, `LoadInt64`, ... and `atomic.Int64`, `Bool`, `Pointer[T]`, `Value` | `x.Add(d)` on a `dst.Int64` field, ..., `dst.Int64`, `dst.Bool`, `dst.Pointer[T]`, `dst.Value` | a scheduling point at each operation, so a lost update across a Load and a Store is found; dstmigrate retypes a variable only when every use is an atomic call and it is declared without a value or with a constant zero (`n := int32(0)` becomes `var n dst.Int32`); otherwise the variable and its calls stay, and dstlint reports them |
| `tls.Dial`, `DialWithDialer`, `tls.Dialer`, `tls.Listen` | `tls.Client` and `tls.NewListener` over `w.Net()`'s conns and listeners | by hand; dstlint reports these |
| `smtp.Dial`, `SendMail`, `textproto.Dial`, `net/rpc` (and `jsonrpc`), `log/syslog` | the package's constructor over a `w.Net()` conn where it starts no goroutine (`smtp.NewClient`, `textproto.NewConn`); else a [fake](/guides/fakes) | dstlint reports these |
| `net.Interfaces`, `InterfaceAddrs`, `InterfaceByName`, `InterfaceByIndex` | none | the real host's network cards |
| `tls.LoadX509KeyPair`, `http.ServeFile`, `http.Dir`, `zip.OpenReader`, `template.ParseFiles`, `ParseGlob`, `debug/*`'s `Open`, `plugin.Open` | the form that takes a reader or an `fs.FS`, over `w.FS()` (`dst.Open`, `dst.DirFS`) | they read the real disk while the program writes the World's; dstlint reports them |
| `httputil.ReverseProxy` and `NewSingleHostReverseProxy` without a `Transport` | `Transport: dsthttp.Transport(w)` | a nil Transport is the real network |
| `os.StartProcess`, `FindProcess`, `exec.LookPath`, `os/user`, `net/http/cgi`, `fcgi.Serve` | none | processes and the host's databases are the test process's; dstlint reports them |
| `os.Stdin`, `fmt.Scan`, `Scanf`, `Scanln` | an `io.Reader` the program is given | the test process's input |
| `sql.Open`, `OpenDB` | a [fake](/guides/fakes) behind your own interface | database/sql runs goroutines of its own and its driver does real I/O |
| `cookiejar.New` | none | the jar reads the real clock to expire cookies (rule `real-clock`) |
| `syscall`'s file, socket, process and time calls (`Open`, `Write`, `Socket`, `Kill`, `Syscall`, ...) | `w.FS()`, `w.Net()`, `w.Now()`, or none | a raw system call goes to the real kernel; dstlint reports them |
<!-- end generated -->

**Why `Yield` and `Gosched` both exist.** In the real World both are
`runtime.Gosched`. In a simulation time hardly moves while something can
run: a spin waiting for a sleeping goroutine must wait for progress
(`Yield`), while a loop doing its own work must not (`Gosched`). See
[the scheduler](/internals/scheduler#atomics-and-spin-waits).

What doesn't wait needs no change: `sync.Map`, encoding, `strings`,
`errors`, computation. `sync/atomic` works, but the simulation never
switches goroutines between its operations, so dstlint reports it
(`[atomic]`) and dstmigrate rewrites what it can to dst's typed
atomics.

## What still escapes

Map iteration order, libraries that wait on their own, raw blocking,
package-level primitives, pooled World objects, finalizers, and spin
loops on atomics: see [Step 3 of the migration
guide](/guides/migrating#step-3-find-and-fix-what-escaped).

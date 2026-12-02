# Substitutions

Everything that waits or is nondeterministic, and its World form.
[`dstmigrate`](/guides/migrating) makes these substitutions; this list
is for reading its output and for what it leaves to you.

| Go | World | Notes |
|---|---|---|
| `go f()` | `w.Go(f)` | `w.GoNamed("name", f)` names it in reports |
| `make(chan T, n)` | `dst.MakeChan[T](w, n)` | the zero `Chan` is a nil channel |
| `c <- v`, `v, ok := <-c`, `close(c)` | `c.Send(v)`, `v, ok := c.Recv()`, `c.Close()` | same panics as Go (send on closed, close twice) |
| `for v := range c` | `for v := range c.All()` | |
| `select` | `dst.Select(w, cases...)` | see [select](/guides/migrating#select) |
| `<-ctx.Done()` | `dst.Done(ctx).Recv()` or `dst.OnDone(ctx, fn)` | |
| `time.Now`, `Since`, `Until` | `w.Now()`, `w.Since(t)`, `w.Until(t)` | `time.Time` and `time.Duration` are unchanged |
| `time.Sleep(d)` | `w.Sleep(d)` | |
| `time.NewTimer`, `After`, `AfterFunc`, `NewTicker`, `Tick` | `w.NewTimer(d)`, `w.After(d)`, `w.AfterFunc(d, f)`, `w.NewTicker(d)`, `w.Tick(d)` | timers' `.C` channels are `dst.Chan`s |
| `sync.Mutex`, `RWMutex`, `WaitGroup`, `Once`, `Pool` | `dst.Mutex`, `dst.RWMutex`, `dst.WaitGroup`, `dst.Once`, `dst.Pool` | zero values work; `wg.Go(w, f)`, `TryLock`, `TryRLock`, `RLocker` too |
| `sync.OnceFunc`, `OnceValue`, `OnceValues` | `dst.OnceFunc(f)`, `dst.OnceValue(f)`, `dst.OnceValues(f)` | work in a simulation even when made outside one (a package-level var) |
| `sync.NewCond(l)`, `sync.Cond` | `dst.NewCond(l)`, `dst.Cond{L: l}` | same semantics: a Signal with no waiter is lost |
| `context.WithCancel`, `WithTimeout`, `WithDeadline` | `dst.WithCancel(w, ctx)`, `dst.WithTimeout(w, ctx, d)`, `dst.WithDeadline(w, ctx, t)` | `Background`, `WithValue` stay |
| `context.WithCancelCause`, `WithTimeoutCause`, `WithDeadlineCause` | `dst.WithCancelCause(w, ctx)`, ... | `context.Cause` works on them |
| `context.AfterFunc` | `dst.AfterDone(ctx, f)` | f runs in its own goroutine, as with `context.AfterFunc` |
| `runtime.Gosched` (a spin waiting for another goroutine) | `w.Yield()` | in simulation it returns once another goroutine has progressed or time has advanced; a spin no one can end is a deadlock |
| `runtime.Gosched` (a turn for others, in a loop that makes its own progress) | `w.Gosched()` | a plain scheduling point; the goroutine stays runnable. dstmigrate writes `w.Yield()` for every Gosched; mark these with `-gosched`. Rule: a loop whose exit depends on another goroutine is a spin (Yield); one that ends by its own work, Gosched. Wrong choice: simulated time jumps to the next timer, or the run hangs if that timer ends it |
| `runtime.GOMAXPROCS(0)`, `runtime.NumCPU()` | `w.GOMAXPROCS()`, `w.NumCPU()` | in a simulation the seed draws 1, 2, 4 or 8 (NumCPU at least that), exploring shard counts and pool sizes; the runtime's in the real World. `runtime.GOMAXPROCS(n)` stays: a simulation ignores it |
| `math/rand/v2` (`rand.N`) | `w.Rand()`, same names (`dst.N(w.Rand(), n)`) | seeded per machine in simulation |
| `math/rand` (v1) | `w.MathRand()`, same names | math/rand itself in the real World: `Seed` and the GODEBUGs keep their meaning |
| `crypto/rand.Read`, `Reader`, `Text` | `w.Rand().CryptoRead`, `dst.CryptoReader(w)`, `dst.CryptoText(w)` | crypto/rand in the real World; seeded in simulation. Crypto key generation doesn't replay whatever the reader: give simulated machines fixed keys |
| `os.OpenFile`, `Rename`, `Remove`, `Mkdir`, `Stat`, `ReadDir` | `w.FS().OpenFile`, ... | names reach os unchanged in production; a simulated disk is rooted (names relative to it) |
| `os.ReadFile`, `WriteFile`, `Create`, `Open` | `dst.ReadFile(w.FS(), ...)`, ... | `dst.SyncDir(fsys, dir)` to fsync a directory |
| `os.Chmod`, `Chtimes`, `Truncate`, `MkdirTemp`, `CreateTemp`, `DirFS` | `dst.Chmod(w.FS(), ...)`, ... | os's own in production; simulated temporary names come from a counter, `MkdirTemp("", ...)` goes in `tmp`; modes and times aren't crash-modelled |
| `filepath.Walk`, `WalkDir`, `Glob` | `dst.Walk(w.FS(), ...)`, ... | filepath's own in production (symbolic links as there) |
| `(*os.File).Chmod`, `Readdir`, `Readdirnames` | `dst.FileChmod(f, m)`, `dst.Readdir(f, n)`, `dst.Readdirnames(f, n)` | the `*os.File`'s own methods in production |
| `os.Link` (a hard link) | `dst.Link(w.FS(), old, new)` | like a create, durable once its directory is synced |
| `syscall.Flock(fd, LOCK_EX\|LOCK_NB)` on a lock file (gofrs/flock's `TryLock`) | `unlock, err := dst.LockFile(w.FS(), name)` | `dst.ErrLocked` when held; released by `unlock` or the process's death; unix only in the real World |
| `net.Listen`, `net.Dial`, `DialContext`, `DialTimeout` | `w.Net().Listen`, `w.Net().Dial`, `w.Net().DialContext`, `dst.DialTimeout(w, ...)` | returns ordinary `net.Listener` and `net.Conn` |
| `io.Pipe`, `net.Pipe` | `dst.Pipe(w)`, `dst.NetPipe(w)` | io's and net's own pipes in the real World |
| `http.Serve`, `ListenAndServe`, `http.Get` (`Post`, ...), `http.DefaultClient` | `dsthttp.Serve(w, ln, h)`, `dsthttp.ListenAndServe(w, addr, h)`, `dsthttp.DefaultClient(w).Get`, `dsthttp.DefaultClient(w)` | handlers are unchanged; `DefaultClient` is `http.DefaultClient` in the real World |
| `grpc.NewServer`, `grpc.NewClient` | `dstgrpc.NewServerExact(w, opts...)`, `dstgrpc.NewClientExact(w, target, opts...)` | grpc's own in the real World (no default credentials); dstmigrate writes interceptor options as `dstgrpc.UnaryInterceptorOption` and kin; generated stubs are unchanged |

What doesn't wait needs no change: `sync.Map`, encoding, `strings`,
`errors`, computation. `sync/atomic` works, but the simulation never
switches goroutines between its operations; where that race matters, use
dst's typed atomics.

## What still escapes

Map iteration order, libraries that wait on their own, raw blocking,
package-level primitives, pooled World objects, finalizers, and spin
loops on atomics: see [Step 3 of the migration
guide](/guides/migrating#step-3-find-what-escaped).

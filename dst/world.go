// Package dst is what code uses, instead of the language and the standard
// library, for everything that waits or is nondeterministic: goroutines,
// channels, select, sleeping, the clock, timers, locks, contexts,
// randomness, files and the network. A World provides them.
//
// In production the World is real (package realworld): every operation is
// the plain Go one. In tests the World is simulated (package dsttest): one
// seed decides every goroutine interleaving, delay and fault, so a failing
// seed replays exactly.
//
// Migrating code is a mechanical substitution:
//
//	go f()                  w.Go(f)
//	make(chan T, n)         dst.MakeChan[T](w, n)
//	c <- v / <-c / close    c.Send(v) / c.Recv() / c.Close()
//	for v := range c        for v := range c.All()
//	select { ... }          dst.Select(w, dst.OnRecv(c, ...), dst.OnSend(...), dst.Default(...))
//	time.Now / Sleep        w.Now() / w.Sleep(d)
//	time.NewTimer/After     w.NewTimer(d) / w.After(d) (time.Tick: w.Tick(d))
//	sync.Mutex/WaitGroup    dst.Mutex / dst.WaitGroup (zero values work)
//	sync.Cond               dst.Cond (dst.NewCond)
//	sync.OnceFunc/OnceValue dst.OnceFunc / dst.OnceValue / dst.OnceValues
//	context.WithTimeout     dst.WithTimeout(w, ctx, d) (and the Cause variants)
//	context.AfterFunc       dst.AfterDone(ctx, f)
//	runtime.Gosched         w.Yield() in a spin on another goroutine; w.Gosched() in a loop that progresses
//	atomic.Int64, Bool, ... dst.Int64, dst.Bool, ... (each operation a scheduling point)
//	math/rand/v2            w.Rand() (rand.N: dst.N(w.Rand(), n))
//	math/rand (v1)          w.MathRand()
//	crypto/rand.Read        w.Rand().CryptoRead (Reader: dst.CryptoReader(w), Text: dst.CryptoText(w))
//	os, net                 w.FS(), w.Net()
//	os.Link                 dst.Link(w.FS(), old, new)
//	os.Chdir                dst.Chdir(w.FS(), dir) (a simulated process's working directory; os.Chdir in production)
//	os.Chmod, Truncate, ... dst.Chmod(w.FS(), name, mode), ... (os's own in production)
//	filepath.WalkDir, Glob  dst.WalkDir(w.FS(), root, fn), dst.Glob(w.FS(), pattern)
//	io.Pipe / net.Pipe      dst.Pipe(w) / dst.NetPipe(w)
//	net.DialTimeout         dst.DialTimeout(w, network, address, d)
//
// Inside a simulated World, code must not block any other way: a raw
// channel, sync.Mutex held across a wait, time.Sleep or real I/O escapes
// the scheduler. The simulator reports such escapes (it doesn't hang), and
// the dstlint analyzer finds them before running.
//
// Verified:
//   - [same-code-both-worlds] The contract suite passes unchanged against
//     the real World and the simulated one.
//   - [unlocked-signal-may-miss] In a simulation, a Cond's Signal or
//     Broadcast by a goroutine that doesn't hold its L (a *Mutex or
//     *RWMutex) can miss a goroutine that began to wait at that instant,
//     if nobody has taken L since: in Go that goroutine may have checked
//     its condition and not be waiting yet. A Signal under L, or after
//     changing the condition under L (in a callback too), never misses,
//     nor does one by a crash hook or after asking what the goroutines
//     wait on (Host.Waiting).
//   - [cond-wakes-within-step] In a simulation, a Cond's Signal and
//     Broadcast wake its waiters from a goroutine, from a callback the
//     scheduler runs between steps (a timer, a crash hook), and from a
//     goroutine's deferred end; a goroutine in WaitAs shows its why in
//     Host.Waiting; WaitAsFor returns once d has passed by the
//     caller's host's clock, unwoken.
//   - [notify-context] In a simulation, NotifyContext's context is
//     canceled (context.Canceled, as signal.NotifyContext's in Go 1.25)
//     when a fault sends its process one of its signals, any if it named
//     none, and by stop, which also ends the registration; a crash or
//     kill ends it too. A process with no registration for SIGTERM left
//     dies when sent it. In the real World it is signal.NotifyContext.
//   - [since-is-monotonic] In a simulation whose clocks may be stepped
//     (clock.step), Now jumps with each step, but Since and Until of a
//     time from the host's own Now, a context's deadline and a
//     connection's, follow its local clock as if no step happened; a time
//     without its era (t.UTC(), parsed, another host's) is measured on
//     the wall clock, as Go does for a time without a monotonic reading.
//     With no clock-stepping fault on, times are in time.UTC and every
//     run is what it was.
//   - [select-picks-ready] Select runs exactly one case, preferring ready
//     ones. A ready case is chosen at random among the ready ones; with
//     none ready it runs Default if there is one, else waits for the first
//     to become ready.
//   - [nil-case-is-empty] A Select case with a nil body (OnRecv, OnSend,
//     OnDone, Default) is an empty one, as `case <-c:` is: it receives
//     (or sends), runs nothing, and the select returns, in both Worlds
//     and through Select, Select2 and Select3.
//   - [nil-func-panics] In a simulation, a nil function given to Go,
//     GoNamed, AfterFunc, WaitGroup.Go or AfterDone panics in the caller at that call, naming the API, rather than
//     later in a goroutine of its own; OnceFunc, OnceValue and OnceValues
//     do in both Worlds, and Once.Do does when it would run the function
//     (as sync.Once: a done Once ignores it). (dsttest's Host, Go, Always and
//     Final do too; its optional hooks take nil as none.)
//   - [ctx-carries-world] A context made with WithWorld carries its
//     World: FromContext of it, and of a standard child of it (a
//     context.WithValue or WithCancel), returns that World; WithWorld(ctx,
//     nil) is ctx. In a simulation a context the kit makes with a World
//     (WithCancel, WithTimeout, WithDeadline and their Cause variants,
//     NotifyContext) carries that World, whatever its parent carries; in
//     the real World those are the context package's own and carry none.
//   - [from-context-falls-back] FromContext of a context carrying no
//     World (nil included) falls back as a nil World does: the real World
//     outside a simulation, and on a simulated goroutine its process's
//     World, the run recording the site (dsttest's warning: the context
//     was most likely made with context.Background or TODO, not derived
//     from the one the code was given).
//   - [from-context-real-cost] In the real World, with no simulation
//     running, FromContext asks its context for one Value lookup, loads
//     one process-wide flag (is a simulation running?), and allocates
//     nothing.
//   - [ctx-world-is-the-callers] In a simulation, FromContext fails the
//     run (a MisuseError) when the World it finds isn't the calling
//     goroutine's own: another process's or host's, another run's, or
//     the real World's; and a goroutine no World started that finds a
//     simulated World fails its run, as any World operation from it
//     does.
//   - [ctx-helper-world-wins] A kit context constructor (WithCancel,
//     WithTimeout, WithDeadline, their Cause variants, NotifyContext,
//     WithWorld) given an explicit World and a parent context carrying
//     another is reported as misuse and fails the run, in a simulation,
//     and in the real World while one runs; the new context carries the
//     explicit World.
//   - [timers-follow-world-clock] Timers, tickers, Sleep and context
//     deadlines fire by the World's clock, in deadline order.
//   - [raw-is-the-channel] In the real World, Chan.Raw is the native
//     channel values flow through; on a simulated channel it panics.
//   - [real-never-injects] In the real World, Inject always returns None,
//     Do and Call always run their operation, and Buggify is always false.
//   - [call-fail-never-runs] On Fail, Call doesn't run its operation and
//     returns the Before error.
//   - [call-fail-after-runs] On FailAfter, Call runs its operation once
//     and returns the After error, not its result.
//   - [call-latency-honours-ctx] Injected latency ends when the caller's
//     context does: Call returns its error then, having run the operation
//     unless the request was refused. For a call to a service host the
//     operation runs on in a goroutine of the service host's process: it
//     lands after the caller gave up, or dies with the service host (a
//     fault on the service host interrupts work already in flight; a crash
//     of the caller's host doesn't).
//   - [call-done-ctx-never-runs] In a simulation, Call with a context
//     already done doesn't run its operation and returns the context's
//     error, whether or not the run has fault points.
//   - [steps-stop-there] A call chosen to stop (Point.Stop) stops at one
//     of its operation's Steps: Call returns its Before error and the
//     operation's effects are those before that Step (if the operation
//     returns Step's error); a call no Step stopped ends as FailAfter. A
//     stop that crashes the service host kills its process: the caller
//     gets no reply (its context's error).
//   - [step-quiet] A Step outside a Call's operation, or in a call not
//     chosen to stop, returns nil and draws nothing: a run whose
//     operations take Steps that don't stop is the run without them.
//   - [step-real] In the real World Step returns nil.
//   - [work-keeps-busy] In a simulation Work takes simulated time, in
//     which other goroutines run, timers fire and the locks the caller
//     holds stay held; a crash of its host ends it there, and a pause
//     makes it longer by the pause.
//   - [work-real] In the real World Work returns at once.
//   - [real-is-std] In the real World every primitive is its std
//     counterpart plus at most one branch on a process-wide flag (is any
//     simulation running?): no shadow state is read or written there, and
//     each operation allocates exactly what std's does, but for the
//     documented exceptions (a Timer or Ticker is one wrapper more; a
//     Pipe's two ends one value more; Select2 and Select3 callbacks that
//     capture variables one each; Select uses reflection).
//
// Mixing Worlds: a primitive a simulation used works in the real World
// after the simulation ends. Real and simulated goroutines sharing one
// primitive at once is a bug in the test: a WaitGroup reports it as
// misuse; a lock or Cond a real goroutine releases doesn't wake simulated
// waiters, which the run reports as a deadlock (and the determinism
// check, as nondeterminism). The same holds between simulations running
// at once (a sweep's parallel seeds): one can't wake another's waiters,
// so a package-level lock they block on ends a run in a deadlock naming
// it; seeds must not share state they wait on.
//
// Children: World, Current, Chan, Select, Mutex, RWMutex, WaitGroup, Once, OnceFunc,
// OnceValue, OnceValues, Cond, Pool, Timer, Ticker, WithCancel, WithCancelCause,
// WithTimeout, WithTimeoutCause, WithDeadline, WithDeadlineCause, NotifyContext, AfterDone, WithWorld, FromContext, Rand, N,
// MathRand, CryptoReader, CryptoText, Pipe, NetPipe, DialTimeout, Inject, Do, Call, Buggify
// Depends on: internal/resourcetrack, internal/sched (the simulator's engine),
// internal/worldhook
package dst

import (
	"reflect"
	"runtime"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/internal/links"
	"github.com/prince776/go-dst-kit/internal/resourcetrack"
	"github.com/prince776/go-dst-kit/internal/runhook"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/worldhook"
)

// World provides goroutines, time, randomness, files and the network,
// either for real or simulated. Code takes a *World and uses nothing else
// for these. A World is safe for concurrent use by the goroutines it
// started.
type World struct {
	s     *sched.Scheduler // nil in the real World
	m     *sched.Machine
	epoch time.Time
	rnd   Rand
	math  *simMathRand // MathRand's, made on first use (simulated Worlds)
	fs    FS
	net   Net
	// devices are the named devices (Device), by name.
	devices map[string]any
	// procs and cpus are a simulated World's GOMAXPROCS and NumCPU.
	procs, cpus int
	// osNet: net is the operating system's network (worldhook.Spec.OSNet).
	osNet bool
	// process is a real World's ProcessName (worldhook.Spec.Process).
	process string
}

// registry is the run's leak registry: nil when no detector is on and in
// the real World. Every simulated World sees it, a device's included.
func (w *World) registry() *resourcetrack.Registry {
	if w.s == nil || w.s.Resources == nil {
		return nil
	}
	r, _ := w.s.Resources.(*resourcetrack.Registry)
	return r
}

func init() {
	worldhook.RealDefault = func() any { return currentReal }
	worldhook.OSFS = func(dir string) any { return newOSFS(dir) }
	worldhook.OSNetwork = func() any { return osNetwork{} }
	worldhook.OSNet = func(w any) bool { return w.(*World).osNet }
	worldhook.NewWorld = func(sp worldhook.Spec) any { return newWorld(sp) }
	runhook.StepsOf = func(w any) (uint64, bool) {
		if x, ok := w.(*World); ok && x.s != nil {
			return x.s.Steps(), true
		}
		return 0, false
	}
	worldhook.CwdFS = func(fsys any, start string) any {
		c := newCwdFS(fsys.(FS), start)
		c.sim = true
		return c
	}
}

// newWorld is the World sp describes.
func newWorld(sp worldhook.Spec) *World {
	w := &World{s: sp.Sched, m: sp.Machine, epoch: sp.Epoch, procs: max(sp.Procs, 1), osNet: sp.OSNet, process: sp.Process}
	w.cpus = max(sp.CPUs, w.procs)
	if w.s != nil {
		w.rnd = newSimRand("machine/"+w.m.Name+"/rand", w.s.OwnedRand)
	} else {
		w.rnd = realRand{}
	}
	if sp.FS != nil {
		w.fs = sp.FS.(FS)
		if o, ok := w.fs.(*osFS); ok && o.dir != "" {
			// A rooted real filesystem (realworld.Options.Dir, a test
			// convenience) behaves like a simulated one: the World's own
			// working directory, at the root. A filesystem a program
			// supplies is never wrapped ([devices-plug-in]); the
			// unrooted production filesystem stays os's exactly
			// ([real-is-std]).
			w.fs = newCwdFS(o, "")
		}
	}
	if sp.Net != nil {
		w.net = sp.Net.(Net)
	}
	if w.s != nil && w.m != nil {
		// A simulated World with a registry: wrap the capabilities so
		// every handle they make is tracked (internal/resourcetrack).
		// The World holds the wrappers strongly; they are capabilities,
		// never scanned -- the weak pointers are to the handles the user
		// holds ([leak-unreachable-while-open]). The reg != nil check:
		// a producer's nil *Registry in the any field is non-nil here.
		// With race detection on, the same wrappers are its World-layer
		// boundary (trackrace.go), tracking on or off; with both off,
		// nothing is wrapped.
		reg, _ := sp.Resources.(*resourcetrack.Registry)
		var rs *sched.Scheduler
		if sched.RaceSim() {
			rs = w.s
		}
		lg, _ := sp.Links.(*links.Log) // the run's I/O links (a run that records its steps)
		if reg != nil || rs != nil || lg != nil {
			if w.fs != nil {
				tf := newTrackFS(w.fs, reg, w.m, rs)
				tf.th.lg = lg
				w.fs = tf
				if rs != nil {
					w.fs = &trackRaceFS{tf}
				}
			}
			if w.net != nil {
				tn := newTrackNet(w.net, reg, w.m, rs)
				tn.th.lg = lg
				w.net = tn
			}
		}
	}
	w.devices = sp.Devices
	if sp.Machine != nil {
		sp.Machine.World = w
	}
	return w
}

// Current returns the World of the calling goroutine, for code that no
// World can reach. It is a last resort: pass a World (as a field, a
// parameter, an option) wherever one is reachable, and use Current only
// in leaf code with no owner to hand it one, such as a package-level
// helper called from everywhere. dstlint reports every use.
//
// For a goroutine a simulated World started, Current is that process's
// World. For any other goroutine (one a raw go statement started, a
// finalizer, the test's own goroutine) it is the real World, even while
// a simulation runs: such a goroutine gets real randomness and the real
// clock, and nothing reports it. The determinism check is the backstop:
// a seed whose runs differ because of it is reported as
// nondeterministic. Outside a simulation the World Current returns is
// the real World, with the os filesystem and network, whether or not the
// program links the realworld package (realworld.Default() is this
// World).
//
// Verified:
//   - [current-is-the-callers] A goroutine a simulated World started gets
//     its own process's World (even with other processes and other
//     simulations running at once); a goroutine no World started gets the
//     real World.
//   - [real-without-realworld] In a program that never links realworld,
//     Current() and Or(nil) outside a simulation are the real World all
//     the same: its filesystem and network are the os and net packages'.
func Current() *World {
	if t := sched.CurrentTask(); t != nil {
		if w, ok := t.Machine.World.(*World); ok {
			return w
		}
	}
	return currentReal
}

// Or is w, or, if w is nil, Current(): for code that takes a World that
// may be unset (a Config field, an option), so a caller that sets none
// gets the World it runs on. Production pays one nil check.
//
//	w := dst.Or(cfg.World)
//
// Inside a simulation a nil World is most likely a mistake (a field never
// set, or wiped by a later struct assignment), harmless only because of
// the fallback: so when it happens on a simulated goroutine, the run
// records where (the first frame outside go-dst-kit), and dsttest reports
// each site once, as a warning (Result.NilWorlds). Prefer it to falling
// back to realworld.Default(), which inside a simulation silently runs
// the real World.
//
// Verified:
//   - [or-falls-back] Or(w) is w. Or(nil) on a simulated goroutine is that
//     goroutine's World, and the run records Or's caller by file and line
//     (through a wrapper, the wrapper's line); on any other goroutine,
//     even while a simulation runs, it is the real World and nothing is
//     recorded.
func Or(w *World) *World {
	if w != nil {
		return w
	}
	if t := sched.CurrentTask(); t != nil {
		if sw, ok := t.Machine.World.(*World); ok {
			t.Sched().NoteNilWorld(false)
			return sw
		}
	}
	return currentReal
}

// currentReal is Current's real World, and realworld.Default(): the os
// filesystem (no root) and network, whatever the program links, made
// when dst is initialized (before any package that imports it).
var currentReal = newWorld(worldhook.Spec{FS: newOSFS(""), Net: osNetwork{}, OSNet: true})

// Simulated reports whether w is a simulated World. A nil w is Or's: the
// calling goroutine's World (recorded in a simulation, as Or records it).
//
// Verified:
//   - [simulated-takes-nil] Simulated(nil) is false outside a simulation;
//     inside one it is true, the nil recorded at the caller's file and
//     line, as Or(nil)'s is.
func Simulated(w *World) bool { return Or(w).s != nil }

// Go starts fn in a new goroutine, as `go fn()` does.
func (w *World) Go(fn func()) {
	if w.s == nil {
		go fn()
		return
	}
	nilFunc(fn == nil, "World.Go")
	w.GoNamed(funcName(fn), fn)
}

// GoNamed is Go with a name for the goroutine, shown in deadlock reports
// and event logs.
func (w *World) GoNamed(name string, fn func()) {
	if w.s == nil {
		go fn()
		return
	}
	nilFunc(fn == nil, "World.GoNamed")
	w.deadUse("start a goroutine")
	w.s.Current()
	if sched.RaceSim() {
		fn = devGoBody(w, fn)
	}
	t := w.s.Spawn(w.m, name, fn)
	if w.s.Resources != nil {
		inheritCall(w, t) // a goroutine an op starts hands out what the op hands out
	}
	w.s.Yield()
}

// nilFunc panics, in the caller, for a nil function given to api: where
// the real World would fail (a `go` of nil panics at once; a nil
// time.AfterFunc or WaitGroup.Go only when it runs, in another
// goroutine), a simulation fails at the call that registered it
// ([nil-func-panics]).
func nilFunc(isNil bool, api string) {
	if isNil {
		panic("dst: " + api + " with a nil func")
	}
}

// Yield lets other goroutines run, as runtime.Gosched does in a spin. Use
// it where code waits for another goroutine without any World operation
// in between, such as a loop spinning on an atomic:
//
//	for flag.Load() == 0 {
//		w.Yield()
//	}
//
// In a simulated World only one goroutine runs at a time, so such a loop
// would otherwise never let the other one run. There Yield returns only
// after another goroutine has taken a step or time has moved: the
// goroutine waited for runs, time advances while it sleeps (a microsecond
// a turn at first, more the longer the spin goes on), and a spin that
// nothing can ever end is reported as a deadlock.
//
// Verified:
// Yield or Gosched? A loop whose exit condition depends on another
// goroutine is a spin and takes Yield. A loop that makes its own progress
// and only offers others a turn (evicting a batch of entries per lock
// hold, say) takes Gosched. Yield in a self-progressing loop is wrong when
// nothing else can run: each turn takes simulated time, more and more of
// it, so a loop of hundreds of turns can reach the next timer, and if that
// is far off (the end of the run) it shows as a liveness hang.
//
// Verified:
//   - [yield-waits-for-progress] In a simulated World, Yield returns only
//     after another goroutine has taken a step or time has advanced; a
//     spin waiting for a sleeping goroutine ends at its wake-up after
//     some hundred iterations, and a spin no one can end is a deadlock.
func (w *World) Yield() {
	if w.s == nil {
		runtime.Gosched()
		return
	}
	w.s.YieldToOthers()
}

// Gosched is a plain scheduling point, as runtime.Gosched is outside a
// spin: the goroutine stays runnable, and another runnable one may run
// first. In the real World it is runtime.Gosched. Use it in a loop that
// makes its own progress and only offers others a turn; a loop waiting
// for another goroutine takes Yield (see Yield for telling them apart).
//
// Verified:
//   - [gosched-stays-runnable] Gosched never waits for time to advance:
//     a self-progressing loop calling it finishes at the same simulated
//     instant, and another runnable goroutine may run before it goes on.
func (w *World) Gosched() {
	if w.s == nil {
		runtime.Gosched()
		return
	}
	w.s.Yield()
}

// Sleep pauses the goroutine for d, as time.Sleep does.
func (w *World) Sleep(d time.Duration) {
	if w.s == nil {
		time.Sleep(d)
		return
	}
	w.deadUse("sleep")
	if d <= 0 {
		w.s.Sleep(d) // a scheduling point
		return
	}
	w.s.Sleep(sched.SatSub(w.m.TrueAfter(d), w.s.Now())) // d by this host's clock
}

// Now is time.Now. In a simulation it is the host's wall clock: its
// local clock plus the steps taken (clock.step), in a Location naming its
// era when steps may happen ("UTC", offset 0), else time.UTC.
func (w *World) Now() time.Time {
	if w.s == nil {
		return time.Now()
	}
	if !w.s.Reads() { // a foreign goroutine: the run fails ([foreign-reads-fail])
		return w.epoch
	}
	w.s.ClockRead()
	return w.simNow()
}

func (w *World) simNow() time.Time {
	if e := w.m.Era(); e.Loc != nil {
		return w.epoch.Add(w.m.LocalNow() + e.Steps).In(e.Loc)
	}
	return w.epoch.Add(w.m.LocalNow())
}

// Since is time.Since. In a simulation it is monotonic, as Go's is for a
// time from Now: a time from this host's Now is measured on its local
// clock, which a step doesn't move; one without its era (stripped by UTC
// or In, parsed, another host's) by the wall clock, as Go does for a
// time without a monotonic reading ([since-is-monotonic]).
func (w *World) Since(t time.Time) time.Duration {
	if w.s == nil {
		return time.Since(t)
	}
	if !w.s.Reads() {
		return 0
	}
	w.s.ClockRead()
	return sched.SatSub(w.simNow().Sub(t), w.m.Era().Steps-w.m.StepsOf(t.Location()))
}

// Until is time.Until, monotonic as Since is.
func (w *World) Until(t time.Time) time.Duration {
	if w.s == nil {
		return time.Until(t)
	}
	if !w.s.Reads() {
		return 0
	}
	w.s.ClockRead()
	return sched.SatSub(t.Sub(w.simNow()), w.m.StepsOf(t.Location())-w.m.Era().Steps)
}

// local is the host's local clock reading a wall time of it stands for:
// its era's steps taken off (saturating, as Sub does).
func (w *World) local(t time.Time) time.Duration {
	return sched.SatSub(t.Sub(w.epoch), w.m.StepsOf(t.Location()))
}

// Rand is the World's randomness, for math/rand and crypto/rand uses that
// decide behaviour (IDs, jitter, election timeouts).
func (w *World) Rand() Rand { return w.rnd }

// FS is the World's filesystem.
func (w *World) FS() FS {
	if w.fs == nil {
		panic("dst: this World has no filesystem")
	}
	return w.fs
}

// Net is the World's network.
func (w *World) Net() Net {
	if w.net == nil {
		panic("dst: this World has no network")
	}
	if w.s != nil {
		w.deadUse("use the network")
	}
	return w.net
}

// deadUse fails the run as misuse when w is a dead host's World (powered
// off, or its process killed and not yet restarted): of that World only
// its FS (the disk as the crash left it), the clock and randomness may
// be used, by the test or another host's goroutine ([dead-world-fs-only]).
// A goroutine started there would never run, a timer never fire, and a
// listener would serve a host that is off. Only in a simulation.
func (w *World) deadUse(what string) {
	if w.m != nil && w.m.Dead() && w.s.Owns() {
		w.s.Misuse("tried to " + what + " on the World of " + w.m.Name + ", which is down (powered off or killed): only its FS may be used, to read or prepare what its disk holds; power it on (Host.PowerOn) and use the World its boot gets")
	}
}

// Logf writes to w's simulation's event log (shown when replaying a seed
// verbosely). It does nothing in the real World.
func Logf(w *World, format string, args ...any) {
	if w.s != nil {
		w.s.Logf(format, args...)
	}
}

// funcName is a short readable name for fn ("pool.(*Pool).worker").
func funcName(fn func()) string {
	f := runtime.FuncForPC(reflect.ValueOf(fn).Pointer())
	if f == nil {
		return "goroutine"
	}
	name := f.Name()
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	return name
}

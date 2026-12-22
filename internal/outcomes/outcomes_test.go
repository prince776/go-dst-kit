package outcomes

import (
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
	"github.com/prince776/go-dst-kit/realworld"
)

var (
	largest  = flag.Int("largest", 40, "skip a program with more outcomes than this: the rarest take too many seeds")
	programs = flag.Int("programs", 0, "how many programs per family (0: a default)")
	firstOne = flag.Uint64("first", 1, "the first program's seed")
	maxSeeds = flag.Uint64("seeds", 200_000, "how many seeds may look for an outcome")
)

// run is the program on w, a unit of its times being u; pause, if set,
// is called before each operation. It returns the outcome.
func (p program) run(w *dst.World, u time.Duration, pause func()) string {
	var (
		mu    [2]dst.Mutex
		rw    dst.RWMutex
		wg    dst.WaitGroup
		once  dst.Once
		at    dst.Int64
		all   dst.WaitGroup // the goroutines, and the AfterFuncs that will run
		raw   sync.Mutex    //dst:ok held for an append only
		notes strings.Builder
	)
	cond := dst.NewCond(&mu[0])
	note := func(format string, a ...any) { raw.Lock(); fmt.Fprintf(&notes, format+" ", a...); raw.Unlock() }
	logs := make([]strings.Builder, len(p.g))
	wg.Add(p.wg)
	for i, ops := range p.g {
		all.Add(1)
		w.Go(func() {
			defer all.Done()
			ok := false
			var tm *dst.Timer
			log := func(format string, a ...any) { fmt.Fprintf(&logs[i], format+" ", a...) }
			try := func(got bool) { ok = got; log("%v", got) }
			for _, o := range ops {
				if o.try && !ok {
					continue
				}
				if pause != nil {
					pause()
				}
				d := time.Duration(o.n) * u
				switch o.k {
				case kLock:
					mu[o.n].Lock()
				case kUnlock:
					mu[o.n].Unlock()
				case kTryLock:
					try(mu[o.n].TryLock())
				case kRLock:
					rw.RLock()
				case kRUnlock:
					rw.RUnlock()
				case kTryRLock:
					try(rw.TryRLock())
				case kWLock:
					rw.Lock()
				case kWUnlock:
					rw.Unlock()
				case kTryWLock:
					try(rw.TryLock())
				case kNote:
					note("%d", i)
				case kAdd:
					log("%d", at.Add(1))
				case kLoad:
					log("=%d", at.Load())
				case kDone:
					wg.Done()
				case kWait:
					wg.Wait()
				case kCondWait:
					cond.Wait()
				case kSignal:
					cond.Signal()
				case kBroadcast:
					cond.Broadcast()
				case kOnce:
					once.Do(func() { note("once%d", i) })
				case kSleep:
					w.Sleep(d)
				case kAfterFunc:
					all.Add(1)
					tm = w.AfterFunc(d, func() { note("f%d", i); all.Done() })
				case kStop:
					stopped := tm.Stop()
					log("stop=%v", stopped)
					if stopped {
						all.Done()
					}
				case kSelect:
					dst.Select(w,
						dst.OnRecv(w.After(d), func(time.Time, bool) { log("arm1") }),
						dst.OnRecv(w.After(time.Duration(o.m)*u), func(time.Time, bool) { log("arm2") }))
				}
			}
		})
	}
	all.Wait()
	raw.Lock()
	defer raw.Unlock()
	return outcome("ok", notes.String(), func(i int) string { return logs[i].String() }, len(logs))
}

// simulate is the program's outcome for a seed. In the even seeds work
// takes time; in the others time is exact.
func (p program) simulate(seed uint64) (string, error) {
	o := simworld.Options{Seed: seed}
	if seed%2 == 0 {
		o.WorkChance, o.WorkMax = 0.05, 3*time.Millisecond
	}
	out := ""
	r := simworld.Run(o, func(w *dst.World) { out = p.run(w, time.Millisecond, nil) })
	var dead *sched.DeadlockError
	switch {
	case r.Err == nil:
		return out, nil
	case errors.As(r.Err, &dead):
		return "deadlock", nil
	case strings.Contains(r.Err.Error(), "negative WaitGroup counter"):
		return "panic", nil
	}
	return "", r.Err
}

// short makes every deadlock one outcome: the simulation reports it as
// the run's failure.
func short(set map[string]bool) map[string]bool {
	out := map[string]bool{}
	for o := range set {
		if strings.HasPrefix(o, "deadlock") {
			o = "deadlock"
		}
		out[o] = true
	}
	return out
}

func keys(set map[string]bool) []string {
	var out []string
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func count(def int) int {
	switch {
	case *programs > 0:
		return *programs
	case raceBuild:
		return def / 20
	case testing.Short():
		return def / 4
	}
	return def
}

var families = []string{"mutex", "rwmutex", "wait", "atomic", "time", "held"}

// Verifies: [sync-matches-go] [timers-match-go] [lock-is-a-scheduling-point] [unlocked-signal-yields]
// Fails if: a small program of locks, a WaitGroup, a Cond, a Once, an
// atomic or timers has an outcome in a simulation that Go's rules don't
// allow (in a seed with exact time, one that would need time to pass
// during work), or no seed finds one that they do: every order of its
// operations, for a lock's releases only once a Try was called on it, and
// not around a finished Once's Do or a Wait at zero.
// (The model it is compared with is held to real Go by
// TestModelMatchesRealGo.)
func TestOutcomesMatchGo(t *testing.T) {
	for _, family := range families {
		t.Run(family, func(t *testing.T) {
			t.Parallel()
			kept, runs, sizes, bad := 0, 0, 0, 0
			for n := range uint64(count(200)) {
				p := gen(rand.New(rand.NewPCG(*firstOne+n, 1)), family)
				must := short(model{p, false}.outcomes())
				exact := family == "held" // exact time only: what may happen otherwise is too much to list
				may := must
				if !exact {
					may = short(model{p, true}.outcomes())
				}
				if len(must) > *largest || len(must) == 0 || len(may) == 0 {
					continue
				}
				for o := range must {
					if !may[o] {
						t.Fatalf("the model contradicts itself: %q of %v", o, p)
					}
				}
				kept++
				sizes += len(must)
				missing := len(must)
				seen := map[string]bool{}
				seeds := *maxSeeds
				for seed := uint64(1); seed <= 40 || missing > 0 && seed <= seeds; seed++ {
					if exact && seed%2 == 0 {
						continue
					}
					runs++
					o, err := p.simulate(seed)
					if err != nil {
						t.Fatalf("program %d: %v, seed %d: %v", *firstOne+n, p, seed, err)
					}
					if seed%2 == 1 && !must[o] {
						t.Errorf("program %d: %v\nseed %d: %q, which can't happen when time passes only while all wait; these can:\n  %s", *firstOne+n, p, seed, o, strings.Join(keys(must), "\n  "))
						bad++
						break
					}
					if seen[o] {
						continue
					}
					seen[o] = true
					if must[o] {
						missing--
					}
					if !may[o] {
						t.Errorf("program %d: %v\nseed %d: %q, which Go can't do; it can:\n  %s", *firstOne+n, p, seed, o, strings.Join(keys(may), "\n  "))
						bad++
						break
					}
				}
				if missing > 0 {
					bad++
					for _, o := range keys(must) {
						if !seen[o] {
							t.Errorf("program %d: %v\n%d seeds never gave %q (of %d outcomes)", *firstOne+n, p, seeds, o, len(must))
						}
					}
				}
				if bad >= 4 {
					t.FailNow()
				}
			}
			t.Logf("%d programs, %d outcomes, %d runs", kept, sizes, runs)
		})
	}
}

// Verifies: [sync-matches-go] [timers-match-go] (their model)
// Fails if: such a program, run on real Go with goroutines held up at
// random between its operations, has an outcome the model doesn't list;
// or real Go shows under a tenth of those it lists (it would test little).
func TestModelMatchesRealGo(t *testing.T) {
	w := realworld.New(realworld.Options{})
	for _, family := range families {
		if family == "held" {
			continue // a real machine's clock is never exact
		}
		t.Run(family, func(t *testing.T) {
			seen, possible := 0, 0
			for n := range uint64(count(120)) {
				p := gen(rand.New(rand.NewPCG(*firstOne+n, 1)), family)
				may := model{p, true}.outcomes()
				if may == nil || slices.ContainsFunc(keys(may), func(o string) bool { return !strings.HasPrefix(o, "ok") }) {
					continue // it would hang, or end the process
				}
				rounds, u := 300, time.Millisecond
				if family == "time" {
					rounds, u = 6, 200*time.Microsecond
				}
				got := map[string]bool{}
				for range rounds {
					o := p.run(w, u, func() {
						switch rand.IntN(4) {
						case 0:
							runtime.Gosched()
						case 1:
							for range rand.IntN(400) {
								runtime.KeepAlive(p)
							}
						}
					})
					if !may[o] {
						t.Fatalf("program %d: %v\nreal Go: %q, which the model doesn't allow; it allows:\n  %s", *firstOne+n, p, o, strings.Join(keys(may), "\n  "))
					}
					got[o] = true
				}
				seen += len(got)
				possible += len(may)
			}
			if seen*10 < possible {
				t.Errorf("real Go showed %d of the model's %d outcomes", seen, possible)
			}
			t.Logf("real Go showed %d of the model's %d outcomes", seen, possible)
		})
	}
}

package dsttest

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/bundle"
)

// stepVal is one look between steps: the step just ended, the task that
// took it, and what the watched things were.
type stepVal struct {
	step        uint64
	task        string
	count       int
	level       int64
	state       uint64
	long        string
	calls, hits int
}

// watchRun is what a run of watchProgram leaves: every look between
// steps (the brute-force log), and how often the watch function ran.
type watchRun struct {
	looks      []stepVal
	watchCalls int
}

// watchProgram counts on two goroutines (one count each step it takes,
// sometimes), and watches the count, a progress level and a state; it
// marks "start" twice and keeps a brute-force log of the count after each
// step. A second watch's value is 300 characters long.
func watchProgram(out *watchRun) func(h *Harness) {
	return func(h *Harness) {
		count := 0
		h.Host("a", func(w *dst.World) {
			for i := range 2 {
				w.Go(func() {
					for j := 0; j < 20; j++ {
						w.Sleep(time.Duration(1+i) * time.Millisecond)
						if (j+i)%3 != 0 {
							count++
						}
					}
				})
			}
		})
		long := func() string { return strings.Repeat(fmt.Sprint(count%10), 300) }
		h.Watch("count", func() any { out.watchCalls++; return count })
		h.Watch("long", func() any { return long() })
		h.Progress("level", func() int64 { return int64(count / 4) })
		h.State(func() uint64 { return uint64(count % 3) })
		h.Always("brute-force log", func() error {
			s := h.sim.S
			v := stepVal{step: s.Steps(), count: count, level: int64(count / 4), long: long()}
			v.state = (uint64(count%3) ^ 0) * 0xbf58476d1ce4e5b9
			if log := s.StepLog(); len(log) > 0 {
				v.task = log[len(log)-1].Task
			}
			out.looks = append(out.looks, v)
			return nil
		})
		h.Go(func(w *dst.World) {
			h.Mark("start")
			w.Sleep(5 * time.Millisecond)
			h.Mark("start")
		})
	}
}

var watchOpts = Options{FaultPhase: 40 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1}

// recorded runs seed as a failing seed's bundle rerun does: recording its
// steps and events.
func recorded(seed uint64) (*watchRun, *recorder, Result) {
	var out watchRun
	rec := newRecorder()
	o := watchOpts
	o.recordSteps = true
	r := runPathRec(Path{Seed: seed}, o, watchProgram(&out), nil, rec)
	return &out, rec, r
}

func eventsOf(rec *recorder, kind, name string) []bundle.Event {
	var out []bundle.Event
	for _, e := range rec.events {
		if e.Kind == kind && e.Attrs["name"] == name {
			out = append(out, e)
		}
	}
	return out
}

// Verifies: [watch-changes]
// Fails if: for a recorded run (3 seeds), the events of a watch, of a
// progress quantity and of a state aren't exactly the changes a log of
// every step's values shows (each change's step, old value, new value and
// the goroutine that ran the step; none for a step that changed nothing;
// the first look being the baseline), if the count watch has no changes
// at all (the program must move it), if a value of 300 characters isn't
// cut to 200 in its message and whole in its attributes, or if a marker's
// events don't number its hits.
func TestWatchChanges(t *testing.T) {
	for _, seed := range []uint64{1, 2, 3} {
		out, rec, r := recorded(seed)
		if r.Err != nil {
			t.Fatalf("seed %d: %v", seed, r.Err)
		}
		type want struct {
			step     uint64
			old, new string
			task     string
		}
		var count, level, state, long []want
		for i := 1; i < len(out.looks); i++ {
			p, c := out.looks[i-1], out.looks[i]
			if p.count != c.count {
				count = append(count, want{c.step, fmt.Sprint(p.count), fmt.Sprint(c.count), c.task})
			}
			if p.level != c.level {
				level = append(level, want{c.step, fmt.Sprint(p.level), fmt.Sprint(c.level), c.task})
			}
			if p.state != c.state {
				state = append(state, want{c.step, fmt.Sprintf("%016x", p.state), fmt.Sprintf("%016x", c.state), c.task})
			}
			if p.long != c.long {
				long = append(long, want{c.step, p.long, c.long, c.task})
			}
		}
		if len(count) < 5 || len(level) < 2 || len(state) < 2 {
			t.Fatalf("seed %d: the program moves the count %d, level %d, state %d times: too few to tell", seed, len(count), len(level), len(state))
		}
		for name, ws := range map[string][]want{"count": count, "progress level": level, "state #0": state, "long": long} {
			evs := eventsOf(rec, "watch", name)
			if len(evs) != len(ws) {
				t.Errorf("seed %d, %s: %d events, the brute-force log has %d changes", seed, name, len(evs), len(ws))
				continue
			}
			for i, e := range evs {
				w := ws[i]
				_, gname := bundle.SplitTask(w.task)
				if e.Step != w.step || e.Attrs["old"] != w.old || e.Attrs["new"] != w.new || e.Goroutine != gname || e.Host != "a" && e.Host != "test" {
					t.Errorf("seed %d, %s, change %d: event %+v, want step %d %s -> %s by %s", seed, name, i+1, e, w.step, w.old, w.new, w.task)
					break
				}
				if want := "watch: " + name + ": " + cut(w.old) + " -> " + cut(w.new); e.Msg != want {
					t.Errorf("seed %d, %s: message %q, want %q", seed, name, e.Msg, want)
					break
				}
			}
		}
		for _, e := range eventsOf(rec, "watch", "long") {
			if len(e.Attrs["new"]) != 300 || len(e.Msg) > len("watch: long: ")+2*(200+20)+len(" -> ") {
				t.Errorf("seed %d: a long value's event: message %d bytes, attribute %d bytes", seed, len(e.Msg), len(e.Attrs["new"]))
				break
			}
		}
		marks := eventsOf(rec, "mark", "start")
		if len(marks) != 2 || marks[0].Attrs["count"] != "1" || marks[1].Attrs["count"] != "2" || marks[0].Step >= marks[1].Step {
			t.Errorf("seed %d: marker events %+v, want two, counted 1 and 2, in step order", seed, marks)
		}
	}
}

// Verifies: [watch-not-in-sweeps]
// Fails if: a run that records no events (a sweep's, a plain seed's) calls
// a watch function, logs a marker or a watch (the recorder's calls), or
// allocates in Mark; a run that records events doesn't call the watch
// function after every step; or recording the events moves the run (its
// fingerprint differs).
func TestWatchNotInSweeps(t *testing.T) {
	for _, seed := range []uint64{1, 2, 3} {
		var plain watchRun
		before := recorders.Load()
		rp := runSeed(seed, watchOpts, watchProgram(&plain), nil)
		if plain.watchCalls != 0 || recorders.Load() != before {
			t.Errorf("seed %d: a run with no events called the watch function %d times", seed, plain.watchCalls)
		}
		out, rec, rr := recorded(seed)
		if out.watchCalls < 50 || out.watchCalls != 2*len(out.looks) {
			t.Errorf("seed %d: a recorded run called the watch function %d times, for %d looks between steps (each read twice)", seed, out.watchCalls, len(out.looks))
		}
		if rp.Fingerprint != rr.Fingerprint || rp.Steps != rr.Steps {
			t.Errorf("seed %d: recording moved the run: fingerprint %016x vs %016x", seed, rp.Fingerprint, rr.Fingerprint)
		}
		if len(rec.events) == 0 {
			t.Errorf("seed %d: no events", seed)
		}
	}
	// Mark in a run that records no events allocates nothing.
	var allocs float64
	runSeed(1, watchOpts, func(h *Harness) {
		h.Go(func(w *dst.World) {
			h.Mark("warm")
			allocs = testing.AllocsPerRun(100, func() { h.Mark("warm") })
		})
	}, nil)
	if allocs != 0 {
		t.Errorf("Mark allocates %v in a run that records no events", allocs)
	}
}

// Verifies: [watch-names-are-checked]
// Fails if: a second Watch of a name, or a name that is one of the
// runner's own ("progress ...", "state #..."), doesn't fail the run
// naming it (setup's panic is the run's error).
func TestWatchNames(t *testing.T) {
	for _, name := range []string{"x", "progress p", "state #1"} {
		r := runSeed(1, watchOpts, func(h *Harness) {
			h.Watch("x", func() any { return 1 })
			h.Watch(name, func() any { return 1 })
		}, nil)
		if r.Err == nil || !strings.Contains(r.Err.Error(), strconv.Quote(name)) {
			t.Errorf("Watch(%q) twice or reserved: %v", name, r.Err)
		}
	}
}

// Verifies: [watch-is-deterministic]
// Fails if: a watch whose value is a slice built from a map's iteration
// order (different each time it is read) is logged as changes instead of
// being turned off with a warning naming it (the run going on, unfailed);
// a map value (which fmt.Sprint sorts) or a sorted slice is turned off;
// or two recordings of one seed log different watch events.
func TestWatchIsDeterministic(t *testing.T) {
	setup := func(bad bool) func(h *Harness) {
		return func(h *Harness) {
			m := map[string]int{}
			for i := range 12 {
				m[fmt.Sprint("k", i)] = i
			}
			h.Host("a", func(w *dst.World) { w.Sleep(time.Millisecond) })
			h.Watch("fine map", func() any { return m })
			h.Watch("sorted keys", func() any {
				var ks []string
				for k := range m {
					ks = append(ks, k)
				}
				slices.Sort(ks)
				return ks
			})
			if bad {
				// A map's order, made to differ at every read: two of a
				// real map's reads are now and then the same.
				reads := 0
				h.Watch("keys in map order", func() any {
					ks := slices.Sorted(maps.Keys(m))
					reads++
					i := reads % len(ks)
					return slices.Concat(ks[i:], ks[:i])
				})
			}
		}
	}
	rec := func(bad bool) (*recorder, Result) {
		r := newRecorder()
		o := watchOpts
		o.recordSteps = true
		return r, runPathRec(Path{Seed: 1}, o, setup(bad), nil, r)
	}
	if _, r := rec(false); r.Err != nil || len(r.watchProblems) != 0 {
		t.Errorf("a map and a sorted slice failed or were turned off: %v %q", r.Err, r.watchProblems)
	}
	bad, r := rec(true)
	if r.Err != nil || len(r.watchProblems) != 1 || !strings.Contains(r.watchProblems[0], `Watch("keys in map order") returned [`) || !strings.Contains(r.watchProblems[0], "the watch is off") {
		t.Errorf("a slice in map order: %v, warnings %q; want no failure and one warning naming the watch", r.Err, r.watchProblems)
	}
	if evs := eventsOf(bad, "watch", "keys in map order"); len(evs) != 0 {
		t.Errorf("the watch in map order logged %d changes", len(evs))
	}
	a, _ := rec(false)
	b, _ := rec(false)
	if !slices.EqualFunc(a.events, b.events, func(x, y bundle.Event) bool { return x.Step == y.Step && x.Msg == y.Msg }) {
		t.Errorf("two recordings of one seed logged different events")
	}
	// In a run that records no events the watch isn't read, so nothing fails.
	if r := runSeed(1, watchOpts, setup(true), nil); r.Err != nil {
		t.Errorf("a sweep's run read the watch: %v", r.Err)
	}
}

// Verifies: [watch-never-fails-the-run]
// Fails if, for the review's reproduction (a host counts to 50, an Always
// fails at 30) with a watch in map order, and again with a watch that
// panics until something exists (a nil pointer read): the bundle's rerun
// doesn't reproduce the sweep's run (its failure, fingerprint and steps)
// and write the bundle; the bundle's manifest (extra "watches"), its event
// log and the seed's report line (bundleWarnings) don't name the watch; a
// -dst.v replay (a run with a log) doesn't end with the sweep's failure at
// its step; or a well-behaved watch beside it stops logging its changes.
func TestWatchNeverFailsTheRun(t *testing.T) {
	for _, kind := range []string{"map order", "panics"} {
		setup := func(h *Harness) {
			n := 0
			var leader *int
			m := map[string]int{}
			for i := range 12 {
				m[fmt.Sprint("k", i)] = i
			}
			h.Host("a", func(w *dst.World) {
				for n < 50 {
					w.Sleep(time.Millisecond)
					n++
					if n == 10 {
						leader = &n
					}
				}
			})
			h.Watch("count", func() any { return n })
			if kind == "map order" {
				h.Watch("bad", func() any {
					var ks []string
					for k := range m {
						ks = append(ks, k)
					}
					return ks
				})
			} else {
				h.Watch("bad", func() any { return *leader }) // nil until step ~20
			}
			h.Always("count", func() error {
				if n >= 30 {
					return fmt.Errorf("count is %d", n)
				}
				return nil
			})
		}
		sweep := runSeed(1, watchOpts, setup, nil)
		if sweep.Err == nil || !strings.Contains(sweep.Err.Error(), "count is 30") {
			t.Fatalf("%s: the sweep's run: %v, want the Always at 30", kind, sweep.Err)
		}
		dir := t.TempDir()
		rr, err := bundleAt("TestWatchNeverFailsTheRun", watchOpts, setup, Path{Seed: 1}, sweep.Fingerprint, dir, nil)
		if err != nil || rr.Fingerprint != sweep.Fingerprint || rr.Steps != sweep.Steps || rr.Err == nil || rr.Err.Error() != sweep.Err.Error() {
			t.Fatalf("%s: the bundle's rerun: %v (%v, %d steps), want the sweep's %v (%d steps)", kind, err, rr.Err, rr.Steps, sweep.Err, sweep.Steps)
		}
		b, err := bundle.Read(dir)
		if err != nil {
			t.Fatal(err)
		}
		w := b.Manifest.Extra["watches"]
		if !strings.Contains(w, `Watch("bad")`) || !strings.Contains(w, "the watch is off") || !strings.Contains(bundleWarnings(dir), w) {
			t.Errorf("%s: the bundle's warning: %q, the report's %q", kind, w, bundleWarnings(dir))
		}
		if kind == "panics" && !strings.Contains(w, "panicked: runtime error: invalid memory address") {
			t.Errorf("the panic isn't named: %q", w)
		}
		logged, counted := false, 0
		for _, e := range b.Events {
			logged = logged || strings.Contains(e.Msg, `Watch("bad")`)
			if e.Kind == "watch" && e.Attrs["name"] == "count" {
				counted++
			}
		}
		if !logged || counted < 25 {
			t.Errorf("%s: the event log: warning logged %v, the good watch's changes %d", kind, logged, counted)
		}
		var lines []string
		rv := RunPath(Path{Seed: 1}, watchOpts, setup, func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) })
		if rv.Err == nil || rv.Err.Error() != sweep.Err.Error() || rv.Steps != sweep.Steps || len(rv.watchProblems) != 1 {
			t.Errorf("%s: the -dst.v replay: %v at %d steps (warnings %q), want the sweep's %v at %d", kind, rv.Err, rv.Steps, rv.watchProblems, sweep.Err, sweep.Steps)
		}
	}
}

// Verifies: [watch-first-look-is-baseline]
// Fails if a watch registered after the run's first look (here, from a
// goroutine that sleeps first; a setup that waits does the same) logs its
// first value as a change from nothing, or misses its later changes.
func TestWatchRegisteredLateStartsAtItsFirstLook(t *testing.T) {
	var rec *recorder
	var late int
	program := func(h *Harness) {
		h.Go(func(w *dst.World) {
			w.Sleep(5 * time.Millisecond)
			h.Watch("late", func() any { return late })
			for i := 1; i <= 3; i++ {
				w.Sleep(time.Millisecond)
				late = i
			}
		})
	}
	rec = newRecorder()
	o := watchOpts
	o.recordSteps = true
	if r := runPathRec(Path{Seed: 1}, o, program, nil, rec); r.Err != nil {
		t.Fatal(r.Err)
	}
	evs := eventsOf(rec, "watch", "late")
	if len(evs) != 3 {
		t.Fatalf("the late watch has %d events, want its 3 changes (0 -> 1 -> 2 -> 3): %+v", len(evs), evs)
	}
	for i, e := range evs {
		if e.Attrs["old"] != fmt.Sprint(i) || e.Attrs["new"] != fmt.Sprint(i+1) {
			t.Errorf("change %d is %q -> %q, want %d -> %d", i+1, e.Attrs["old"], e.Attrs["new"], i, i+1)
		}
	}
}

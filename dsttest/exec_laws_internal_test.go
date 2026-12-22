package dsttest

import (
	"encoding/gob"
	"errors"
	"flag"
	"fmt"
	"log"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"reflect"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/execution"
	"github.com/prince776/go-dst-kit/internal/execution/wire"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// needWorkers skips a test of the workers where they can't run.
func needWorkers(t *testing.T) {
	t.Helper()
	if *flagInProcess || !execution.Supported() {
		t.Skip("worker processes are off (-dst.inprocess) or unsupported here")
	}
}

// rich is a workload that fills most of a Result: features, coverage,
// markers, states, progress, fault events, a failure on some seeds.
func rich(h *Harness) {
	count := 0
	fast := h.Feature("fast")
	h.State(func() uint64 { return uint64(count % 5) })
	h.Progress("count", func() int64 { return int64(count) })
	tens := h.Sometimes("tens")
	for _, name := range []string{"a", "b"} {
		h.Host(name, func(w *dst.World) {
			for range 30 {
				d := time.Duration(1+w.Rand().IntN(3)) * time.Millisecond
				if fast {
					d = time.Millisecond
				}
				w.Sleep(d)
				count++
				if count%10 == 0 {
					tens()
				}
			}
		})
	}
	h.Always("not 47 on a seed divisible by 3", func() error {
		if count == 47 && h.Seed()%3 == 0 {
			return fmt.Errorf("count is 47")
		}
		return nil
	})
	h.Final("done", func(*dst.World) error {
		h.Note("count", count)
		h.Note("kv", noteKV{K: "fast", N: map[bool]int{false: 0, true: 1}[fast]})
		return nil
	})
}

// noteKV is a type of the test's own a note carries (registered).
type noteKV struct {
	K string
	N int
}

func init() { gob.Register(noteKV{}) }

var richOpts = Options{Faults: DefaultFaults(), FaultPhase: 300 * time.Millisecond, RecoveryPhase: 300 * time.Millisecond}

// comparable is r without what measures real time (Wall, Warnings), with
// Err as its type and text.
func comparable(r Result) (Result, string) {
	e := ""
	if r.Err != nil {
		e = fmt.Sprintf("%T: %s", r.Err, r.Err)
	}
	r.Err, r.Wall, r.Warnings, r.stepLog = nil, 0, nil, nil
	return r, e
}

// Verifies: [exec-same]
// Fails if a path's Result differs, in any field but those measuring real
// time (Wall, Warnings), between running it in this process (1 or 3 at
// once), in worker processes (1 or 3), and RunPath: for 30 seeds of
// every default fault, some failing, and forked paths (strikes, a
// dropped fault event); or if the paths have no failure, fork or feature
// (against vacuity).
func TestExecSame(t *testing.T) {
	needWorkers(t)
	paths := make([]Path, 0, 40)
	for s := uint64(1); s <= 30; s++ {
		paths = append(paths, Path{Seed: s})
	}
	ref := RunPath(Path{Seed: 4}, richOpts, rich, nil)
	if at, ok := ref.firstMarks["tens"]; !ok || at == 0 {
		t.Fatalf("vacuous: seed 4 never reached the marker: %v", ref.firstMarks)
	}
	for k := range 6 {
		p := Path{Seed: 4}.Then(Fork{Marker: "tens", N: 1, Seed: uint64(100 + k), Strike: k%2 == 0})
		if k == 5 {
			p.Drop = []int{1}
		}
		paths = append(paths, p)
	}
	type how struct {
		name    string
		in      bool
		workers int
	}
	var want []Result
	var wantErr []string
	for _, p := range paths {
		r, e := comparable(RunPath(p, richOpts, rich, nil))
		want, wantErr = append(want, r), append(wantErr, e)
	}
	failed, forked, featured := 0, 0, 0
	for i := range want {
		if wantErr[i] != "" {
			failed++
		}
		if want[i].forked > 0 {
			forked++
		}
		if len(want[i].Features) > 0 {
			featured++
		}
	}
	if failed == 0 || forked == 0 || featured == 0 {
		t.Fatalf("vacuous: %d failing, %d forked, %d with features", failed, forked, featured)
	}
	// Every runner first, then the comparisons: a worker serving a later
	// runner gets empty results from the earlier ones (see the package doc's "Worker processes").
	hows := []how{{"in-process 1", true, 1}, {"in-process 3", true, 3}, {"workers 1", false, 1}, {"workers 3", false, 3}}
	gots := make([][]Result, len(hows))
	for k, c := range hows {
		o := richOpts
		o.Parallel, o.inProcess = c.workers, c.in
		r := newRunner(t, o, rich)
		gots[k] = r.Run(paths, variant{})
		r.Close()
	}
	for k, c := range hows {
		for i := range paths {
			g, e := comparable(gots[k][i])
			if e != wantErr[i] || !reflect.DeepEqual(g, want[i]) {
				t.Fatalf("%s: path %v differs from RunPath's:\n got %+v %s\nwant %+v %s", c.name, paths[i], g, e, want[i], wantErr[i])
			}
		}
	}
}

// fill sets every exported field reachable from v to a value that isn't
// its zero (interfaces left alone).
func fill(v reflect.Value, n int) {
	switch v.Kind() {
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(int64(n + 1))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(uint64(n + 1))
	case reflect.Float32, reflect.Float64:
		v.SetFloat(float64(n) + 0.5)
	case reflect.String:
		v.SetString("s" + strconv.Itoa(n))
	case reflect.Slice:
		s := reflect.MakeSlice(v.Type(), 1, 1)
		fill(s.Index(0), n+1)
		v.Set(s)
	case reflect.Map:
		m := reflect.MakeMap(v.Type())
		k, e := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		fill(k, n+1)
		fill(e, n+2)
		m.SetMapIndex(k, e)
		v.Set(m)
	case reflect.Struct:
		if v.Type() == reflect.TypeOf(time.Time{}) {
			v.Set(reflect.ValueOf(time.Date(2031, 2, 3, 4, 5, 6, 7, time.UTC)))
			return
		}
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				fill(v.Field(i), n+i)
			}
		}
	case reflect.Pointer:
		p := reflect.New(v.Type().Elem())
		fill(p.Elem(), n+1)
		v.Set(p)
	}
}

// Verifies: [exec-same] (the encoding)
// Fails if a Result whose every exported field is set (filled by
// reflection, so a field added later is covered) doesn't come back
// equal from the encoding a run's Result crosses processes in, or if
// one of the kit's errors (bare or wrapped in the program's) doesn't come
// back as its type, with its text, its Signature and its Kind (a bare one
// with every field: an inner error as its text), or a program's error as
// its text.
func TestResultEncoding(t *testing.T) {
	var r Result
	fill(reflect.ValueOf(&r).Elem(), 0)
	r.checks = []string{"c"}
	got, err := decodeResult(encodeResult(resultRecord{R: r, Checks: r.checks}))
	if err != nil {
		t.Fatal(err)
	}
	got.R.checks = got.Checks
	if !reflect.DeepEqual(got.R, r) {
		t.Fatalf("a filled Result came back different:\n got %+v\nwant %+v", got.R, r)
	}
	kit := []error{
		&InvariantError{Name: "inv", Err: errors.New("broken 3")},
		&FinalError{Name: "fin", Err: errors.New("bad")},
		&StuckError{Stuck: []string{"a"}, Slow: []string{"b"}},
		&StuckError{},
		&EscapeError{Message: "escaped", Stack: "s"},
		&StallError{Warning: Warning{Kind: "blocked", What: "select", Task: "t", Site: "x.go:1", Held: time.Second, Stack: "s"}},
		&DeadlockError{Message: "deadlock: all blocked"},
		&PanicError{Task: "t", Value: "boom", Stack: "s"},
		&EndedError{Seed: 3, How: "exit status 3", Output: "bye"},
		&MisuseError{Message: "a World operation from a raw goroutine", Stack: "s"},
		&LimitError{Message: "didn't finish within 9 steps"},
	}
	for _, e := range append(kit, fmt.Errorf("the program's: %w", kit[0]), errors.New("the program's own 7")) {
		got, err := decodeResult(encodeResult(resultRecord{R: Result{Err: e}}))
		if err != nil {
			t.Fatal(err)
		}
		d := got.R.Err
		if d == nil || d.Error() != e.Error() || Signature(d) != Signature(e) || failureOf(d).Kind != failureOf(e).Kind {
			t.Fatalf("%T %q came back as %T %v", e, e, d, d)
		}
		for _, k := range kit {
			target := reflect.New(reflect.TypeOf(k)).Interface()
			if errors.As(e, target) != errors.As(d, target) {
				t.Fatalf("%T %q came back as %T: errors.As(%T) %v, was %v", e, e, d, k, errors.As(d, target), errors.As(e, target))
			}
		}
		if slices.Contains(kit, e) && !reflect.DeepEqual(fields(d), fields(e)) {
			t.Fatalf("%T came back with other fields:\n got %#v\nwant %#v", e, fields(d), fields(e))
		}
	}
}

// fields is a kit error's fields, an inner error as its text.
func fields(err error) any {
	switch e := err.(type) {
	case *InvariantError:
		return [2]string{e.Name, e.Err.Error()}
	case *FinalError:
		return [2]string{e.Name, e.Err.Error()}
	}
	return reflect.ValueOf(err).Elem().Interface()
}

// Verifies: [notes-cross-processes]
// Fails if a sweep's notes (an int and a registered struct, from every
// run) differ between running it in this process and in workers, or
// aren't one per run in seed order; or if a note whose value can't cross
// processes (a func) doesn't fail its run, saying so.
func TestNotesCrossProcesses(t *testing.T) {
	needWorkers(t)
	o := richOpts
	o.Seeds, o.KeepGoing = 12, true
	in := o
	in.inProcess = true
	// Both sweeps first (see the package doc's "Worker processes").
	got := map[bool]Report{false: Sweep(t, o, rich), true: Sweep(t, in, rich)}
	bad := RunSeed(1, Options{}, func(h *Harness) {
		h.Go(func(w *dst.World) { h.Note("f", func() {}) })
	}, nil)
	for _, inProcess := range []bool{false, true} {
		rep := got[inProcess]
		counts, kvs := NotesOf[int](rep, "count"), NotesOf[noteKV](rep, "kv")
		passed := rep.Runs - len(rep.Failed) // a failing run never reaches the Final that notes
		if passed == 0 || len(rep.Failed) == 0 || len(counts) != passed || len(kvs) != passed {
			t.Fatalf("in-process %v: %d counts, %d kvs, want one for each of the %d passing runs (of %d)", inProcess, len(counts), len(kvs), passed, rep.Runs)
		}
		k := 0
		for _, r := range rep.Results {
			if r.Err != nil {
				continue
			}
			if len(r.Notes) != 2 || r.Notes[0].Key != "count" || r.Notes[0].Value != counts[k] || r.Notes[1].Value != kvs[k] {
				t.Fatalf("in-process %v: seed %d's notes %v, not in order (%v %v)", inProcess, r.Seed, r.Notes, counts, kvs)
			}
			k++
		}
	}
	if !reflect.DeepEqual(got[false].Notes("count"), got[true].Notes("count")) || !reflect.DeepEqual(got[false].Notes("kv"), got[true].Notes("kv")) {
		t.Fatalf("the notes differ: workers %v %v, in-process %v %v", got[false].Notes("count"), got[false].Notes("kv"), got[true].Notes("count"), got[true].Notes("kv"))
	}
	if bad.Err == nil || !strings.Contains(bad.Err.Error(), "can't cross processes") || len(bad.Notes) != 0 {
		t.Fatalf("a func noted: err %v, notes %v", bad.Err, bad.Notes)
	}
}

// Verifies: [path-roundtrip]
// Fails if a random path (forks by marker or step, strikes, dropped fault
// events, swaps of goroutines whose names hold "/", "#", spaces, quotes
// and "~") doesn't parse back from its string as itself.
func TestPathRoundTrip(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	markers := []string{"m", "a b", `q"uote`, "x/y", "t~1", "#:"}
	goroutines := []string{"main#0", "kv/kv.main#2", "index/serve index.add#1233", `h/it's "q"#4`, "a~1#2", "x/@3=y#1"}
	for range 2000 {
		p := Path{Seed: 1 + r.Uint64()>>1}
		for range r.IntN(4) {
			f := Fork{Seed: 1 + r.Uint64()>>1, Strike: r.IntN(2) == 0}
			if r.IntN(2) == 0 {
				f.Marker, f.N = markers[r.IntN(len(markers))], 1+r.IntN(5)
			} else {
				f.Step = 1 + r.Uint64N(1e6)
			}
			p.Forks = append(p.Forks, f)
		}
		for range r.IntN(3) {
			p.Drop = append(p.Drop, 1+r.IntN(20))
		}
		for range r.IntN(3) {
			p.DropCalls = append(p.DropCalls, 1+r.IntN(20))
		}
		step := uint64(0)
		for range r.IntN(3) {
			step += 1 + r.Uint64N(1000)
			p.Swaps = append(p.Swaps, Swap{Step: step, Goroutine: goroutines[r.IntN(len(goroutines))]})
		}
		q, err := ParsePath(p.String())
		if err != nil || !reflect.DeepEqual(q, p) {
			t.Fatalf("%#v: %q parsed as %#v (%v)", p, p.String(), q, err)
		}
	}
}

// ending is a workload whose seed decides how its run ends the process.
const endingEnv = "DSTTEST_ENDING"

func ending(h *Harness) {
	h.Host("a", func(w *dst.World) {
		w.Sleep(time.Millisecond)
		switch h.Seed() {
		case 1:
			os.Exit(3)
		case 2:
			log.Fatal("log-fatal-marker")
		case 3:
			os.Exit(0)
		case 4:
			debug.SetMaxStack(1 << 20)
			var deep func(int) int
			deep = func(n int) int { return deep(n+1) + 1 }
			deep(0)
		case 5:
			killSelf(syscall.SIGSEGV)
			time.Sleep(time.Second)
		case 6:
			killSelf(syscall.SIGKILL) // as the OOM killer does
			time.Sleep(time.Second)
		}
	})
}

// endingWays is what each ending seed's failure says.
var endingWays = map[uint64]string{
	1: "(exit status 3)",
	2: "log-fatal-marker",
	3: "(exit status 0)",
	4: "stack overflow",
	5: "SIGSEGV",
	6: "signal: killed",
}

// Verifies: [process-end-is-one-seed]
// Fails if, in a sweep whose seeds 1-6 each end their worker a different
// way (os.Exit(3), log.Fatal, os.Exit(0), a stack overflow, SIGSEGV,
// SIGKILL as the OOM killer sends) and seeds 7-10 pass, an ending seed
// isn't exactly one failure saying "seed N ended the process", how, and
// its replay line, or a passing seed fails, or the sweep stops; or if,
// without KeepGoing, it goes on past the first. It runs the sweep both
// under go test's -test.paniconexit0 and from a test binary run without it
// (os.Exit(0) passes in neither).
func TestProcessEndIsOneSeed(t *testing.T) {
	needWorkers(t)
	// The same, in a child without -test.paniconexit0 (from the test's own
	// process, not from its workers).
	child := ""
	if os.Getenv(endingEnv) == "" && !execution.IsWorker() {
		cmd := exec.Command(os.Args[0], "-test.run=^TestProcessEndIsOneSeed$", "-test.count=1", "-test.v")
		cmd.Env = append(os.Environ(), endingEnv+"=child")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "ending sweep checked") {
			child = fmt.Sprintf("without -test.paniconexit0: %v\n%s", err, tail(string(out), 4000))
		}
	}
	opts := Options{Seeds: 10, FaultPhase: 50 * time.Millisecond, RecoveryPhase: 50 * time.Millisecond, KeepGoing: true, Parallel: 3}
	ft := &fakeTB{TB: t}
	rep := Run(ft, opts, ending)
	stopping := opts
	stopping.KeepGoing, stopping.Parallel = false, 1
	first := Sweep(t, stopping, ending)
	if child != "" {
		t.Fatal(child)
	}
	if len(rep.Failed) != len(endingWays) || rep.Runs != 10 {
		t.Fatalf("%d of %d seeds failed, want %d of 10: %v", len(rep.Failed), rep.Runs, len(endingWays), rep.Failed)
	}
	for _, f := range rep.Failed {
		var end *EndedError
		if !errors.As(f.Err, &end) || f.Kind != "ended" || !strings.Contains(f.Err.Error(), fmt.Sprintf("seed %d ended the process", f.Seed)) || !strings.Contains(f.Err.Error(), endingWays[f.Seed]) {
			t.Fatalf("seed %d: %T kind %q: %v", f.Seed, f.Err, f.Kind, f.Err)
		}
	}
	reported := strings.Join(ft.errs, "\n")
	for seed := range endingWays {
		if !strings.Contains(reported, fmt.Sprintf("seed %d failed: seed %d ended the process", seed, seed)) {
			t.Fatalf("seed %d's failure isn't reported:\n%s", seed, reported)
		}
	}
	if strings.Count(reported, "replay: ") < len(endingWays) || len(rep.Nondeterministic) > 0 {
		t.Fatalf("%d replay lines, %d nondeterministic:\n%s", strings.Count(reported, "replay: "), len(rep.Nondeterministic), reported)
	}
	if first.Runs != 1 || len(first.Failed) != 1 {
		t.Fatalf("without KeepGoing: %d runs, %d failed, want the first only", first.Runs, len(first.Failed))
	}
	t.Log("ending sweep checked")
}

// Verifies: [worker-recycle]
// Fails if a worker isn't replaced once its runs left its budget of
// parked goroutines, or of heap, or of runs: with seeds that each leave
// 20 goroutines parked for good (holding 4 MiB each seed), a budget of 60
// parked goroutines, 24 MiB of heap, or 3 runs, never has a worker
// report more than budget plus one seed's, and uses more than one worker.
func TestWorkerRecycle(t *testing.T) {
	needWorkers(t)
	const k = 20
	leaky := func(h *Harness) {
		h.Host("a", func(w *dst.World) { // a host's goroutines may block for good
			c := dst.MakeChan[int](w, 0)
			hold := make([]byte, 4<<20)
			for i := range k {
				w.Go(func() {
					c.Recv() // never: parked for good at the end
					hold[i]++
				})
			}
			w.Sleep(time.Millisecond)
		})
	}
	cases := []struct {
		name string
		b    execution.Budget
		ok   func(parked int64, heap uint64, jobs int) bool
	}{
		{"parked", execution.Budget{Parked: 3 * k}, func(p int64, _ uint64, _ int) bool { return p < 4*k }},
		{"heap", execution.Budget{Heap: 24 << 20}, func(_ int64, h uint64, _ int) bool { return h < (24+4)<<20+16<<20 }},
		{"runs", execution.Budget{Jobs: 3}, func(_ int64, _ uint64, j int) bool { return j <= 3 }},
	}
	var paths []Path
	for s := uint64(1); s <= 12; s++ {
		paths = append(paths, Path{Seed: s})
	}
	// Every runner first (see the package doc's "Worker processes"), then the checks.
	res := make([][]Result, len(cases))
	used := make([]map[int]wire.Usage, len(cases))
	for i, c := range cases {
		r := newRunner(t, Options{Parallel: 1, FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, budget: &c.b}, leaky)
		res[i] = r.Run(paths, variant{})
		used[i] = execution.UsageOf(r.ex)
		r.Close()
	}
	for i, c := range cases {
		for _, x := range res[i] {
			if x.Err != nil {
				t.Fatalf("%s: seed %d: %v", c.name, x.Seed, x.Err)
			}
		}
		if len(used[i]) < 2 {
			t.Fatalf("%s: one worker ran all 12 seeds: %+v", c.name, used[i])
		}
		for w, u := range used[i] {
			if !c.ok(u.Parked, u.Heap, u.Jobs) || u.Parked != int64(k*u.Jobs) {
				t.Fatalf("%s: worker %d over its budget: %+v", c.name, w, u)
			}
		}
	}
}

const coordinatorEnv = "DSTTEST_COORDINATOR_PID"

// markCoordinator records the test's process for notIn (in the test's
// own process: its workers, running the test again, inherit it).
func markCoordinator(t *testing.T) {
	if os.Getenv(coordinatorEnv) == "" {
		t.Setenv(coordinatorEnv, strconv.Itoa(os.Getpid()))
	}
}

// notIn is setup, failing a run that runs in the coordinator.
func notIn(setup func(h *Harness)) func(h *Harness) {
	return func(h *Harness) {
		setup(h)
		h.Final("not in the coordinator", func(*dst.World) error {
			if strconv.Itoa(os.Getpid()) == os.Getenv(coordinatorEnv) {
				return errors.New("a seed ran in the coordinator")
			}
			return nil
		})
	}
}

var notHere = notIn(rich)

// Verifies: [no-seed-in-coordinator]
// Fails if, under workers, any run of a sweep (its determinism reruns and
// a failing seed's bundle rerun), an exploration, a corpus replay or a
// runner's paths runs in the test's own process: each run checks its
// process isn't the test's.
func TestNoSeedInCoordinator(t *testing.T) {
	needWorkers(t)
	markCoordinator(t)
	opts := Options{Seeds: 12, Faults: DefaultFaults(), FaultPhase: 300 * time.Millisecond, RecoveryPhase: 300 * time.Millisecond, KeepGoing: true, Corpus: t.TempDir(), DeterminismChecks: 5}
	ft := &fakeTB{TB: t}
	rep := Run(ft, opts, notHere) // sweep, reruns, the bundle's rerun
	ft2 := &fakeTB{TB: t}
	saveFailures(ft2, t.Name(), opts, rep)
	opts.Explore.Runs = 20
	ex := Run(ft, opts, notHere) // the corpus saved above, then exploring
	r := newRunner(t, opts, notHere)
	res := r.Run([]Path{{Seed: 1}, {Seed: 2}}, variant{Off: []string{"link.cut"}})
	r.Close()
	for _, x := range append(append(rep.Results, ex.Results...), res...) {
		if x.Err != nil && strings.Contains(x.Err.Error(), "ran in the coordinator") {
			t.Fatalf("seed %d ran in the coordinator", x.Seed)
		}
	}
	if len(rep.Failed) == 0 || len(ex.Results) == 0 || !strings.Contains(strings.Join(ft.errs, "\n"), "bundle: ") {
		t.Fatalf("vacuous: %d failed, %d explored, errors %q", len(rep.Failed), len(ex.Results), ft.errs)
	}
	for _, e := range ft.errs {
		if strings.Contains(e, "coordinator") {
			t.Fatal(e)
		}
	}
}

// A test's earlier Run calls return their reports in a worker serving a
// later one, without failing the test again or running a seed there, so
// the test reaches the later one (even with a check: Sometimes). Fails if
// the second call's seeds don't run, in workers, or either call fails
// the test.
func TestEarlierCallsSkipInWorkers(t *testing.T) {
	needWorkers(t)
	markCoordinator(t)
	opts := Options{Seeds: 4, FaultPhase: 50 * time.Millisecond, RecoveryPhase: 50 * time.Millisecond}
	expecting := func(h *Harness) {
		breakSetup(h)
		h.Sometimes("never in an empty report")()
	}
	Run(t, opts, notIn(expecting))
	if second := Run(t, opts, notIn(breakSetup)); second.Runs != 4 {
		t.Fatalf("the second Run ran %d seeds", second.Runs)
	}
}

// Workers find a subtest whose name has spaces and the pattern language's
// special characters. Fails if its sweep can't run in workers.
func TestWorkersFindSubtests(t *testing.T) {
	needWorkers(t)
	markCoordinator(t)
	t.Run("a b (c) [d] {e} ^$ .*+? |x| \\y", func(t *testing.T) {
		t.Run("nested/level", func(t *testing.T) {
			if rep := Run(t, Options{Seeds: 3, FaultPhase: 50 * time.Millisecond, RecoveryPhase: 50 * time.Millisecond}, notIn(breakSetup)); rep.Runs != 3 {
				t.Fatalf("%d runs", rep.Runs)
			}
		})
	})
}

var _ = sched.Parked

// fatalTB records a Fatalf and stops the call (a panic the test catches).
type fatalTB struct {
	testing.TB
	fatal string
}

func (f *fatalTB) Fatalf(format string, args ...any) {
	f.fatal = fmt.Sprintf(format, args...)
	panic(f)
}

// Verifies: [worker-same-call]
// Fails if a worker that reached its runner with other options than the
// test's (the test takes another path in a new process) answers for it,
// rather than the sweep failing, saying so.
func TestWorkerSameCall(t *testing.T) {
	needWorkers(t)
	seeds := 4
	if execution.IsWorker() {
		seeds = 3 // another path in a new process
	}
	ft := &fatalTB{TB: t}
	func() {
		defer func() {
			if r := recover(); r != nil && r != ft {
				panic(r)
			}
		}()
		Sweep(ft, Options{Seeds: seeds, FaultPhase: 50 * time.Millisecond, RecoveryPhase: 50 * time.Millisecond}, breakSetup)
	}()
	if !strings.Contains(ft.fatal, "reached a different call") {
		t.Fatalf("a worker with other options answered: %q", ft.fatal)
	}
}

// Verifies: [worker-gomaxprocs]
// Fails if a worker of 2, the environment not setting GOMAXPROCS, runs
// with other than 1 (on a machine of more than 2 Ps, P/2 would be more);
// or one of the default P workers with other than 1; or one whose environment sets GOMAXPROCS=3
// with other than 3; or a worker refuses its sweep because its Parallel's
// default (its GOMAXPROCS) differs from this process's.
func TestWorkerGOMAXPROCS(t *testing.T) {
	needWorkers(t)
	p := runtime.GOMAXPROCS(0)
	if p < 4 && !execution.IsWorker() { // a worker's own is 1: it goes on to the sweeps
		t.Skip("with GOMAXPROCS under 4 two workers of P/2 would get 1 too")
	}
	if f := flag.Lookup("test.cpu"); f != nil && f.Value.String() != "" {
		t.Skip("-test.cpu chooses the workers' GOMAXPROCS")
	}
	procs := func(h *Harness) {
		h.Host("a", func(w *dst.World) { w.Sleep(time.Millisecond) })
		h.Final("procs", func(*dst.World) error { h.Note("procs", runtime.GOMAXPROCS(0)); return nil })
	}
	o := Options{Seeds: 4, Parallel: 2, FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1}
	// Both sweeps first, then the checks.
	t.Setenv("GOMAXPROCS", "")
	os.Unsetenv("GOMAXPROCS")
	shared := Sweep(t, o, procs)
	byDefault := o
	byDefault.Parallel = 0 // P workers
	one := Sweep(t, byDefault, procs)
	t.Setenv("GOMAXPROCS", "3")
	chosen := Sweep(t, byDefault, procs)
	for _, c := range []struct {
		name string
		rep  Report
		want int
	}{{"unset", shared, 1}, {"unset, default Parallel", one, 1}, {"GOMAXPROCS=3", chosen, 3}} {
		got := NotesOf[int](c.rep, "procs")
		if len(got) != o.Seeds {
			t.Fatalf("%s: %d notes, want %d: %+v", c.name, len(got), o.Seeds, c.rep.Failed)
		}
		for _, g := range got {
			if g != c.want {
				t.Errorf("%s: a worker ran with GOMAXPROCS %d, want %d (this process: %d)", c.name, g, c.want, p)
			}
		}
	}
}

// processBegan is about when this process began (the package's init).
var processBegan = time.Now()

// Verifies: [hung-seed-says-so]
// Fails if: with 3s of -test.timeout left, a seed whose run blocks for
// good outside the World (a raw receive, sooner than the scheduler's
// watchdog would fail it) isn't one failed seed saying "seed N hung, or
// needs more time than it had: its
// worker gave no answer before the test's timeout" with the worker's
// goroutines (the blocked one among them); or it is reported as having
// ended the process; or the seed beside it fails.
func TestHungSeedSaysSo(t *testing.T) {
	needWorkers(t)
	f := flag.Lookup("test.timeout")
	prev := f.Value.String()
	defer f.Value.Set(prev)
	f.Value.Set((time.Since(processBegan) + 3*time.Second).String())
	// The runner's deadline, to match: 3s from now.
	prevStart := procStart
	defer func() { procStart = prevStart }()
	procStart = time.Now()
	t.Setenv(envTestTimeout, "3")
	ft := &fakeTB{TB: t}
	rep := Run(ft, Options{Seeds: 2, Parallel: 2, KeepGoing: true, DeterminismChecks: -1, FaultPhase: 50 * time.Millisecond, RecoveryPhase: 50 * time.Millisecond}, func(h *Harness) {
		h.Host("a", func(w *dst.World) {
			if h.Seed() == 1 {
				hangsForGood()
			}
			w.Sleep(time.Millisecond)
		})
	})
	if len(rep.Failed) != 1 || rep.Failed[0].Seed != 1 {
		t.Fatalf("failed seeds %+v, want seed 1 alone", rep.Failed)
	}
	var end *EndedError
	msg := rep.Failed[0].Err.Error()
	if !errors.As(rep.Failed[0].Err, &end) || !strings.Contains(msg, "seed 1 hung, or needs more time than it had: its worker gave no answer before the test's timeout") ||
		!regexp.MustCompile(`It had been running for [0-9.]+m?s\.`).MatchString(msg) ||
		!strings.Contains(msg, "hangsForGood") || strings.Contains(msg, "ended the process") {
		t.Fatalf("seed 1: %T: %.600s", rep.Failed[0].Err, msg)
	}
	if reported := strings.Join(ft.errs, "\n"); !strings.Contains(reported, "seed 1 failed: seed 1 hung, or needs more time") {
		t.Fatalf("the hang isn't reported:\n%.600s", reported)
	}
}

// hangsForGood blocks outside the World (a name to find in the stacks).
func hangsForGood() { <-make(chan struct{}) }

// Verifies: [seed-range-no-wrap]
// Fails if: a sweep of 3 seeds from 2^64-2 (the third would wrap to 0, a
// seed that marks a run not started) or an exploration whose fresh seeds
// would wrap runs instead of failing the test saying it wraps; or, the
// negative case, 3 seeds from 2^64-3, ending at 2^64-1, don't all run.
func TestSeedRangeNoWrap(t *testing.T) {
	quick := Options{Seeds: 3, FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, inProcess: true}
	idle := func(h *Harness) { h.Go(func(*dst.World) {}) }
	fatal := func(run func(tb testing.TB)) string {
		ft := &fatalTB{TB: t}
		func() {
			defer func() {
				if r := recover(); r != nil && r != ft {
					panic(r)
				}
			}()
			run(ft)
		}()
		return ft.fatal
	}
	wrap := quick
	wrap.FirstSeed = math.MaxUint64 - 1
	if msg := fatal(func(tb testing.TB) { Sweep(tb, wrap, idle) }); !strings.Contains(msg, "wrap to 0") {
		t.Errorf("a sweep that wraps: %q; want it refused", msg)
	}
	ex := wrap
	ex.Explore.Runs = 3
	if msg := fatal(func(tb testing.TB) { Explore(tb, ex, idle) }); !strings.Contains(msg, "wrap to 0") {
		t.Errorf("an exploration that wraps: %q; want it refused", msg)
	}
	last := quick
	last.FirstSeed = math.MaxUint64 - 2
	rep := Sweep(t, last, idle)
	var seeds []uint64
	for _, r := range rep.Results {
		seeds = append(seeds, r.Seed)
	}
	if want := []uint64{math.MaxUint64 - 2, math.MaxUint64 - 1, math.MaxUint64}; !slices.Equal(seeds, want) || len(rep.Failed) > 0 {
		t.Errorf("3 seeds ending at 2^64-1: ran %v (failed %v), want %v", seeds, rep.Failed, want)
	}
}

// Verifies: [sweep-honours-deadline], [hung-seed-says-so] (at the deadline)
// Fails if: in a sweep cut by its deadline, a healthy seed still running
// when its worker is ended is reported as a failed (hung) seed, or isn't
// counted and named as not run; or a seed that hangs for good in the same
// sweep isn't the one failed seed, saying it hung.
func TestCutSeedsAreNotHung(t *testing.T) {
	needWorkers(t)
	const began = "DSTTEST_TEST_CUT_BEGAN" // the workers run this function again
	if !execution.IsWorker() {
		t.Setenv(began, strconv.FormatInt(time.Now().UnixNano(), 10))
		prevStart := procStart
		t.Cleanup(func() { procStart = prevStart })
		procStart = time.Now()
		t.Setenv(envTestTimeout, "6") // cutoff at 5s, workers ended at 5.5s
	}
	ns, _ := strconv.ParseInt(os.Getenv(began), 10, 64)
	t0 := time.Unix(0, ns)
	ft := &fakeTB{TB: t}
	rep := Run(ft, Options{Seeds: 1000, Parallel: 3, KeepGoing: true, DeterminismChecks: -1, FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond}, func(h *Harness) {
		h.Host("a", func(w *dst.World) {
			if h.Seed() == 1 {
				hangsForGood()
			}
			// A seed that starts just before the cutoff runs past the
			// workers' end.
			d := 100 * time.Millisecond
			if time.Since(t0) > 4700*time.Millisecond {
				d = 900 * time.Millisecond
			}
			for s := time.Now(); time.Since(s) < d; {
			}
		})
	})
	reported := strings.Join(ft.errs, "\n")
	if len(rep.Failed) != 1 || rep.Failed[0].Seed != 1 || !strings.Contains(rep.Failed[0].Err.Error(), "seed 1 hung") {
		t.Fatalf("failed seeds: want seed 1 hung alone:\n%.2000s", reported)
	}
	if rep.NotRun != 1000-rep.Runs || rep.NotRun == 0 {
		t.Fatalf("Runs %d, NotRun %d of 1000", rep.Runs, rep.NotRun)
	}
	if !strings.Contains(reported, "cut short") || !strings.Contains(reported, "counted as not run, not as hung: seeds ") {
		t.Fatalf("the report doesn't say which seeds were cut off:\n%.2000s", reported)
	}
	// Rerunning the hung seed for a bundle would outlast the test.
	if !strings.Contains(reported, "bundle: none: the seed was still running when the test's time was up") {
		t.Fatalf("the hung seed was run again for its bundle:\n%.2000s", reported[max(0, len(reported)-2000):])
	}
}

// Verifies: [sweep-honours-deadline] (which ended seeds hung)
// Fails if: a run ended by its worker's timeout after the cutoff that had
// run briefly is called hung, or one that had run for the whole margin and
// four times the slowest, or ended before the cutoff, or by its own exit,
// is set aside as not run.
func TestOutOfTime(t *testing.T) {
	now := time.Now()
	r := &runner{cutoff: now.Add(-time.Second), deadline: now.Add(time.Second), slowest: time.Second}
	for _, c := range []struct {
		timedOut bool
		ran      time.Duration
		at       time.Time
		want     bool
	}{
		{true, 0, now, true},
		{true, 3900 * time.Millisecond, now, true}, // under 4x the slowest
		{true, 4 * time.Second, now, false},
		{false, 0, now, false},
		{true, 0, now.Add(-2 * time.Second), false},
	} {
		if got := r.outOfTime(&execution.Crash{TimedOut: c.timedOut, Ran: c.ran}, c.at); got != c.want {
			t.Errorf("timed out %v after %v at %v: out of time %v, want %v", c.timedOut, c.ran, c.at.Sub(now), got, c.want)
		}
	}
	r.slowest = 0
	if r.outOfTime(&execution.Crash{TimedOut: true, Ran: 2 * time.Second}, now) {
		t.Error("a run as long as the whole margin, with nothing slower, is not set aside")
	}
}

// Verifies: [hung-seed-says-so] (what it says)
// Fails if: a seed ended at its worker's timeout is said to have hung for
// sure, or how long it had run is left out or lost in a record; or that
// time changes the failure's Signature.
func TestHungMessageSaysHowLong(t *testing.T) {
	end := func(ran time.Duration) error {
		return &EndedError{Seed: 88, Output: "panic: test timed out after 11s", ran: ran}
	}
	// As a later run's workers get it: the kit's error, rebuilt.
	var back *EndedError
	if !errors.As(encodeErr(end(5200*time.Millisecond)).decode(), &back) {
		t.Fatal("the record lost the EndedError")
	}
	msg := back.Error()
	if !strings.Contains(msg, "seed 88 hung, or needs more time than it had") || !strings.Contains(msg, "It had been running for 5.2s.") {
		t.Errorf("the message: %s", msg)
	}
	if a, b := Signature(end(900*time.Millisecond)), Signature(end(2*time.Minute)); a != b {
		t.Errorf("the signature varies with the time: %q and %q", a, b)
	}
}

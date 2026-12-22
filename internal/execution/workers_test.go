package execution

import (
	"flag"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/internal/execution/wire"
)

// fakeEnv names how TestFakeWorker, run as a worker, behaves.
const fakeEnv = "DST_EXECUTION_FAKE"

// TestFakeWorker is the worker of this file's tests: a process that
// speaks the protocol as fakeEnv says, well or badly. Run as a test it
// does nothing.
func TestFakeWorker(t *testing.T) {
	mode := os.Getenv(fakeEnv)
	if mode == "" || !IsWorker() {
		return
	}
	echo := func(b []byte) []byte { return append([]byte("echo:"), b...) }
	if mode == "slow" { // each job takes 30ms
		echo = func(b []byte) []byte { time.Sleep(30 * time.Millisecond); return append([]byte("echo:"), b...) }
	}
	if mode == "first-only" { // the first worker serves, the others hang before their hello
		f, err := os.OpenFile(os.Getenv(fakeEnv+"_MARK"), os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			select {}
		}
		f.Close()
	}
	if mode == "serve" || mode == "slow" || mode == "first-only" {
		if err := Serve("tag", echo, nil); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(3)
		}
		os.Exit(0)
	}
	if mode == "tempdir" || mode == "tempdir-crash" {
		// Report the worker's TMPDIR (set by the coordinator) and create
		// a temp dir in it, as a test's t.TempDir would; the parent checks
		// the TMPDIR is gone after the worker exits (normally or killed).
		tmp := os.TempDir()
		t.TempDir()
		handler := func(b []byte) []byte { return []byte(tmp) }
		if mode == "tempdir-crash" {
			handler = func(b []byte) []byte {
				fmt.Fprintf(os.Stderr, "TMPDIR=%s\n", tmp)
				os.Exit(1)
				return nil
			}
		}
		if err := Serve("tag", handler, nil); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(3)
		}
		os.Exit(0)
	}
	in, out := os.NewFile(3, "jobs"), os.NewFile(4, "results")
	w, r := wire.NewWriter(out), wire.NewReader(in)
	hello := wire.Msg{Type: wire.Hello, V: wire.Version, PID: os.Getpid(), Tag: "tag"}
	switch mode {
	case "no-hello":
		fmt.Println("boom: this worker never got ready")
		os.Exit(3)
	case "hang-before-hello":
		select {}
	case "bad-version":
		hello.V = "dsttest-wire/0"
	case "bad-tag":
		hello.Tag = "another call"
	}
	w.Send(hello)
	for {
		m, err := r.Next()
		if err != nil || m.Type == wire.Bye {
			os.Exit(0)
		}
		done := wire.Msg{Type: wire.Done, ID: m.ID, Body: echo(m.Body), Usage: &wire.Usage{}}
		switch mode {
		case "garble": // not a message, and the worker lives on, waiting for its next job
			fmt.Fprintln(out, "this is not a message")
		case "truncate": // dies in the middle of its answer
			fmt.Fprint(out, `{"t":"done","id":`)
			os.Exit(0)
		case "out-of-turn": // answers a job it wasn't given, then its own
			w.Send(wire.Msg{Type: wire.Done, ID: m.ID + 1000, Body: []byte("not mine")})
			w.Send(done)
		case "race-late": // counts a race in its answer; the report comes down the other pipe after it
			done.Usage.Races = 1
			w.Send(done)
			time.Sleep(300 * time.Millisecond)
			fmt.Fprintln(os.Stderr, "==================\nWARNING: DATA RACE\nWrite at 0x1 by goroutine 9:\n==================")
		case "race-silent": // counts a race and prints nothing
			done.Usage.Races = 1
			w.Send(done)
		case "hang": // never answers, never ends
			fmt.Println("this worker hangs on its job")
			select {}
		default: // bad-version, bad-tag: a worker that answers all the same
			w.Send(done)
		}
	}
}

// result is what a Do of the fake workers gave.
type result struct {
	outcomes []Outcome
	err      error
	hung     bool // Do hadn't returned after the wait
}

// do runs jobs "1".."jobs" on n workers of the mode, waiting at most wait
// for Do to return, then closes the executor (waiting as long).
func do(t *testing.T, mode string, n, jobs int, wait time.Duration) result {
	t.Helper()
	ex := Workers(Spawn{Test: "TestFakeWorker", Env: []string{fakeEnv + "=" + mode}, Tag: "tag"}, n, Budget{})
	var js []Job
	for i := 1; i <= jobs; i++ {
		js = append(js, Job{ID: uint64(i), Body: []byte(fmt.Sprint(i))})
	}
	var res result
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		res.err = ex.Do(js, func(o Outcome) ([]Job, bool) { res.outcomes = append(res.outcomes, o); return nil, false })
		ex.Close()
	}()
	select {
	case <-returned:
	case <-time.After(wait):
		// Leave Do where it is; end what it started, so the test's
		// process has no children left.
		for _, w := range ex.(*workers).live {
			w.cmd.Process.Kill()
		}
		return result{hung: true}
	}
	sort.Slice(res.outcomes, func(i, j int) bool { return res.outcomes[i].ID < res.outcomes[j].ID })
	return res
}

const patience = 10 * time.Second // for a Do that should return in well under one

// Verifies: [breach-never-hangs] (its positive case)
// Fails if: with workers that speak the protocol, a job's answer isn't
// its handler's, or a job is lost.
func TestWorkersAnswer(t *testing.T) {
	if !Supported() {
		t.Skip("no worker processes here")
	}
	r := do(t, "serve", 2, 5, patience)
	if r.hung || r.err != nil || len(r.outcomes) != 5 {
		t.Fatalf("hung %v, err %v, %d outcomes (want 5)", r.hung, r.err, len(r.outcomes))
	}
	for i, o := range r.outcomes {
		if o.Crash != nil || string(o.Body) != fmt.Sprintf("echo:%d", i+1) {
			t.Errorf("job %d: %+v", i+1, o)
		}
	}
}

// Verifies: [breach-never-hangs], [refused-worker-is-silent], [unready-worker-fails-do]
// Fails if, for a worker that
//   - dies in the middle of its answer (truncate): the job isn't a
//     crashed job, or the other jobs don't run;
//   - sends what isn't a message and lives on (garble): Do waits for it
//     for good, or the job isn't a crashed job saying so;
//   - says hello in another version, or for another call (bad-version,
//     bad-tag): Do doesn't fail saying so, waits for it, or gives its
//     answers out;
//   - answers a job it wasn't given (out-of-turn): Do doesn't fail
//     saying so;
//   - ends before its hello (no-hello): Do doesn't fail with what it
//     printed, or gives an outcome for a job that never started.
func TestWorkersBreakingTheProtocol(t *testing.T) {
	if !Supported() {
		t.Skip("no worker processes here")
	}
	t.Run("truncate", func(t *testing.T) {
		r := do(t, "truncate", 2, 3, patience)
		if r.hung || r.err != nil || len(r.outcomes) != 3 {
			t.Fatalf("hung %v, err %v, %d outcomes (want 3 crashed jobs)", r.hung, r.err, len(r.outcomes))
		}
		for _, o := range r.outcomes {
			if o.Crash == nil || o.Body != nil {
				t.Errorf("job %d: %+v, want a crash", o.ID, o)
			}
		}
	})
	t.Run("garble", func(t *testing.T) {
		r := do(t, "garble", 1, 2, patience)
		if r.hung {
			t.Fatal("Do waits for good on a worker that sent what isn't a message")
		}
		if r.err != nil || len(r.outcomes) != 2 {
			t.Fatalf("err %v, %d outcomes (want 2 crashed jobs)", r.err, len(r.outcomes))
		}
		for _, o := range r.outcomes {
			if o.Crash == nil || !strings.Contains(o.Crash.How, "not a message of the protocol") {
				t.Errorf("job %d: %+v, want a crash saying the worker sent what isn't a message", o.ID, o.Crash)
			}
		}
	})
	for mode, want := range map[string]string{
		"bad-version": `the worker speaks "dsttest-wire/0"`,
		"bad-tag":     "reached a different call",
	} {
		t.Run(mode, func(t *testing.T) {
			r := do(t, mode, 2, 4, patience)
			if r.hung {
				t.Fatal("Do waits on a worker it refused")
			}
			if r.err == nil || !strings.Contains(r.err.Error(), want) {
				t.Fatalf("err %v, want one saying %q", r.err, want)
			}
			if len(r.outcomes) != 0 {
				t.Errorf("a refused worker's answers were given out: %+v", r.outcomes)
			}
		})
	}
	t.Run("out-of-turn", func(t *testing.T) {
		r := do(t, "out-of-turn", 1, 2, patience)
		if r.hung || r.err == nil || !strings.Contains(r.err.Error(), "out of turn") {
			t.Fatalf("hung %v, err %v, want one saying out of turn", r.hung, r.err)
		}
		for _, o := range r.outcomes {
			if string(o.Body) == "not mine" {
				t.Errorf("the answer to a job not given was given out: %+v", o)
			}
		}
	})
	t.Run("no-hello", func(t *testing.T) {
		r := do(t, "no-hello", 2, 3, patience)
		if r.hung || r.err == nil || !strings.Contains(r.err.Error(), "ended before it was ready") || !strings.Contains(r.err.Error(), "boom: this worker never got ready") {
			t.Fatalf("hung %v, err %v, want the worker's end before it was ready, with what it printed", r.hung, r.err)
		}
		if len(r.outcomes) != 0 {
			t.Errorf("jobs that never started have outcomes: %+v", r.outcomes)
		}
	})
}

// Verifies: [unready-worker-fails-do]
// Fails if: a worker that can't be started (no such binary) doesn't fail
// Do saying so, or Do or Close then waits.
func TestWorkerSpawnFailure(t *testing.T) {
	if !Supported() {
		t.Skip("no worker processes here")
	}
	self := os.Args[0]
	os.Args[0] = self + "-no-such-binary"
	defer func() { os.Args[0] = self }()
	r := do(t, "serve", 2, 3, patience)
	if r.hung || r.err == nil || !strings.Contains(r.err.Error(), "starting a worker") || len(r.outcomes) != 0 {
		t.Fatalf("hung %v, err %v, outcomes %+v; want Do failing to start a worker", r.hung, r.err, r.outcomes)
	}
}

// Verifies: [hung-worker-is-one-job], [unready-worker-fails-do] (hung before its hello)
// Fails if: with 3s of this process's -test.timeout left, a worker that
// never answers and never ends isn't ended before that time is up (it
// keeps Do waiting, or outlives this process's own deadline, as a worker
// given the same timeout would); or its job isn't a crashed job saying
// the test timed out, with what the worker printed.
func TestHungWorkerIsOneJob(t *testing.T) {
	if !Supported() {
		t.Skip("no worker processes here")
	}
	f := flag.Lookup("test.timeout")
	prev := f.Value.String()
	defer f.Value.Set(prev)
	total := time.Since(started) + 3*time.Second
	f.Value.Set(total.String())
	deadline := started.Add(total) // when this process's own timeout would end it
	r := do(t, "hang", 1, 1, patience)
	back := time.Now()
	if r.hung {
		t.Fatal("Do waits for good on a worker that hangs on its job")
	}
	if r.err != nil || len(r.outcomes) != 1 {
		t.Fatalf("err %v, %d outcomes (want 1 crashed job)", r.err, len(r.outcomes))
	}
	if o := r.outcomes[0]; o.Crash == nil || !strings.Contains(o.Crash.How, "test timed out") || !strings.Contains(o.Crash.Output, "this worker hangs on its job") {
		t.Errorf("the job: %+v, want a crash saying the test timed out, with the worker's output", o.Crash)
	}
	if !back.Before(deadline) {
		t.Errorf("the hung worker's job came back %v after this process's own deadline: nobody would be left to report it", back.Sub(deadline))
	}
	// One that hangs before it is ready fails Do, saying it hung.
	total = time.Since(started) + 3*time.Second
	f.Value.Set(total.String())
	r = do(t, "hang-before-hello", 1, 1, patience)
	if r.hung || r.err == nil || !strings.Contains(r.err.Error(), "hung before it was ready") || !strings.Contains(r.err.Error(), "goroutine ") || len(r.outcomes) != 0 {
		t.Errorf("a worker hung before its hello: hung %v, err %.300v, outcomes %+v; want Do failing, saying it hung, with its goroutines", r.hung, r.err, r.outcomes)
	}
}

// Verifies: [worker-races-reported] (the relay: dsttest's test has the
// race detector itself)
// Fails if: a job whose worker counted a data race comes back with no
// report when the report's text reaches this process after the answer
// (two pipes, two goroutines: under load the answer wins), or with none
// at all when the text never comes: a counted race must never be
// dropped. Or, the negative case, a job of a worker that counted none
// has one.
func TestRaceReportIsNeverDropped(t *testing.T) {
	if !Supported() {
		t.Skip("no worker processes here")
	}
	r := do(t, "race-late", 1, 1, patience)
	if r.hung || r.err != nil || len(r.outcomes) != 1 || !strings.Contains(r.outcomes[0].Race, "WARNING: DATA RACE\nWrite at 0x1") {
		t.Fatalf("a report that arrives after the answer: hung %v, err %v, outcomes %+v; want the job's Race to hold it", r.hung, r.err, r.outcomes)
	}
	defer func(d time.Duration) { raceReportWait = d }(raceReportWait)
	raceReportWait = 200 * time.Millisecond
	r = do(t, "race-silent", 1, 1, patience)
	if r.hung || r.err != nil || len(r.outcomes) != 1 || !strings.Contains(r.outcomes[0].Race, "reported a DATA RACE in this job") {
		t.Fatalf("a race counted with no report: hung %v, err %v, outcomes %+v; want the job's Race to say so", r.hung, r.err, r.outcomes)
	}
	r = do(t, "serve", 1, 1, patience)
	if r.hung || r.err != nil || len(r.outcomes) != 1 || r.outcomes[0].Race != "" {
		t.Fatalf("no race counted: hung %v, err %v, outcomes %+v", r.hung, r.err, r.outcomes)
	}
}

// Verifies: [fresh-first]
// Fails if: a Fresh follow-up asked for by the first of 24 slow jobs on 2
// workers doesn't start ahead of the jobs not yet started (it finishes
// among the last few, after the sweep, as it did when idle workers took
// every other job first); or a job whose NotAfter has passed starts (it
// has an outcome), in a worker or in this process; or, the negative
// case, one whose NotAfter is ahead doesn't run.
func TestFreshFirst(t *testing.T) {
	if !Supported() {
		t.Skip("no worker processes here")
	}
	const n = 24
	ex := Workers(Spawn{Test: "TestFakeWorker", Env: []string{fakeEnv + "=slow"}, Tag: "tag"}, 2, Budget{})
	defer ex.Close()
	var js []Job
	for i := 1; i <= n; i++ {
		js = append(js, Job{ID: uint64(i), Body: []byte(fmt.Sprint(i))})
	}
	var order []uint64
	asked := false
	err := ex.Do(js, func(o Outcome) ([]Job, bool) {
		order = append(order, o.ID)
		if asked {
			return nil, false
		}
		asked = true
		return []Job{{ID: 100, Body: []byte("fresh"), Fresh: true, Avoid: o.Worker}}, false
	})
	if err != nil {
		t.Fatal(err)
	}
	at := slices.Index(order, 100)
	if at < 0 || len(order) != n+1 {
		t.Fatalf("outcomes %v: want all %d jobs and the fresh one", order, n)
	}
	if after := len(order) - 1 - at; after < n/3 {
		t.Fatalf("the fresh job finished with only %d jobs after it (order %v): it waited behind the ordinary jobs", after, order)
	}

	past, ahead := time.Now().Add(-time.Second), time.Now().Add(time.Hour)
	for _, ex := range []Executor{ex, InProcess(2, func(b []byte) []byte { return b })} {
		var got []uint64
		err := ex.Do([]Job{{ID: 1, Body: []byte("1")}}, func(o Outcome) ([]Job, bool) {
			got = append(got, o.ID)
			if o.ID == 1 {
				return []Job{{ID: 2, Body: []byte("2"), Fresh: true, NotAfter: past}, {ID: 3, Body: []byte("3"), Fresh: true, NotAfter: ahead}}, false
			}
			return nil, false
		})
		if err != nil {
			t.Fatal(err)
		}
		if slices.Sort(got); !slices.Equal(got, []uint64{1, 3}) {
			t.Errorf("%T: outcomes %v, want 1 and 3 (2's NotAfter had passed)", ex, got)
		}
	}
}

// Verifies: [worker-tempdir-cleaned]
// Fails if: a worker that creates a t.TempDir() leaves its TMPDIR behind
// after it exits normally (its os.Exit skips the testing package's
// cleanups); or, the negative case, the worker's TMPDIR doesn't differ
// from this process's (the coordinator didn't set one).
func TestWorkerTempDirCleaned(t *testing.T) {
	if !Supported() {
		t.Skip("no worker processes here")
	}
	ex := Workers(Spawn{Test: "TestFakeWorker", Env: []string{fakeEnv + "=tempdir"}, Tag: "tag"}, 1, Budget{})
	var tmp string
	err := ex.Do([]Job{{ID: 1, Body: []byte("1")}}, func(o Outcome) ([]Job, bool) {
		tmp = string(o.Body)
		return nil, false
	})
	if err != nil {
		t.Fatal(err)
	}
	ex.Close()
	if tmp == "" || tmp == os.TempDir() {
		t.Fatalf("the worker's TMPDIR is %q, want one set by the coordinator (not this process's %q)", tmp, os.TempDir())
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Errorf("the worker's TMPDIR %q is still there after the worker exited (its t.TempDir leaked)", tmp)
	}
}

// Verifies: [worker-tempdir-cleaned]
// Fails if: a worker that crashes (os.Exit(1)) after creating a
// t.TempDir() leaves its TMPDIR behind.
func TestWorkerTempDirCleanedOnCrash(t *testing.T) {
	if !Supported() {
		t.Skip("no worker processes here")
	}
	ex := Workers(Spawn{Test: "TestFakeWorker", Env: []string{fakeEnv + "=tempdir-crash"}, Tag: "tag"}, 1, Budget{})
	var tmp string
	ex.Do([]Job{{ID: 1, Body: []byte("1")}}, func(o Outcome) ([]Job, bool) {
		if o.Crash != nil {
			for _, l := range strings.Split(o.Crash.Output, "\n") {
				if s, ok := strings.CutPrefix(l, "TMPDIR="); ok {
					tmp = s
				}
			}
		}
		return nil, false
	})
	ex.Close()
	if tmp == "" || tmp == os.TempDir() {
		t.Fatalf("the crashed worker's TMPDIR is %q, want one set by the coordinator (not this process's %q)", tmp, os.TempDir())
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Errorf("the crashed worker's TMPDIR %q is still there (its t.TempDir leaked)", tmp)
	}
}

// Verifies: [hung-worker-is-one-job] (Spawn.Ends, and a worker started late)
// Fails if: a worker isn't ended at Spawn.Ends; its job's crash doesn't
// say it timed out and how long it ran; or a worker ended before its
// hello, when another had got ready, fails Do rather than giving its job
// back as timed out without having run.
func TestWorkersEndAtEnds(t *testing.T) {
	if !Supported() {
		t.Skip("no worker processes here")
	}
	run := func(mode string, n, jobs int) []Outcome {
		t.Setenv(fakeEnv, mode)
		t.Setenv(fakeEnv+"_MARK", t.TempDir()+"/first")
		e := Workers(Spawn{Test: "TestFakeWorker", Tag: "tag", Ends: time.Now().Add(3 * time.Second)}, n, Budget{})
		defer e.Close()
		var js []Job
		for i := range jobs {
			js = append(js, Job{ID: uint64(i + 1)})
		}
		var out []Outcome
		if err := e.Do(js, func(o Outcome) ([]Job, bool) { out = append(out, o); return nil, false }); err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
		return out
	}
	start := time.Now()
	out := run("hang", 1, 1)
	if took := time.Since(start); len(out) != 1 || out[0].Crash == nil || !out[0].Crash.TimedOut || out[0].Crash.Ran < time.Second || took > 8*time.Second {
		t.Fatalf("a hung job, after %v: %+v", took, out)
	}
	out = run("first-only", 2, 2)
	var answered, late int
	for _, o := range out {
		switch {
		case o.Crash == nil:
			answered++
		case o.Crash.TimedOut && o.Crash.Ran == 0:
			late++
		}
	}
	if answered != 1 || late != 1 {
		t.Fatalf("one worker ready, one never: %d answered, %d out of time of %+v", answered, late, out)
	}
}

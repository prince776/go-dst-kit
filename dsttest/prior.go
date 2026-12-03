package dsttest

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unsafe"
)

// A worker runs the test function again up to the run it serves. The
// runs before it (the test's Run, Sweep, Explore and Plants calls, and
// a shrinker's runners) return there the reports the test's own process
// got from them ([worker-replays-earlier]), so the test takes the same
// path: an assertion on an earlier report, or a run made only if an
// earlier one failed, behaves as it did. The test's process writes them
// to a file when it makes a runner with workers, for the runs it made
// before on the worker's path: in the test the runner is in, in the
// tests that one is a subtest of, and in its own subtests (the ones
// -test.run lets the worker run). The worker checks that it meets the
// same runs, in the same order and with the same options, and refuses
// to serve otherwise ([worker-same-path]).

// priorEnv names the file of a worker's earlier reports.
const priorEnv = "DSTTEST_PRIOR"

// priorLimit bounds the reports one file holds, encoded. A report past it
// isn't handed over: in a worker its call returns an empty report, and
// if the test then stops before the run the worker serves, the worker
// says so ([worker-explains-early-end]).
var priorLimit = 64 << 20

// priorRun is one runner of the test's, as the workers of a later one
// see it.
type priorRun struct {
	Name    string // its test's name
	Index   int    // its number among its test's runners, from 0
	Tag     string // its options (optionsTag)
	At      string // file:line of the test's call
	Failed  bool   // the call failed the test
	Reports []json.RawMessage
	Big     int // the reports weren't handed over: their size, encoded

	// In the test's process only:
	owner   any              // the top-level test's common (else realTB of the runner's test)
	chain   []unsafe.Pointer // its test's testing.common, then its parents'
	reports []Report
	enc     []json.RawMessage // reports, encoded
}

var (
	priorMu   sync.Mutex
	priorRuns []*priorRun
	priorOwns = map[any]bool{} // tests with a Cleanup dropping their runs
)

// recordPrior starts the record of runner r (index n of its test), in the
// test's process.
func recordPrior(r *runner, n int) {
	t := r.t
	p := &priorRun{Name: t.Name(), Index: n, Tag: optionsTag(r.opts), At: callerOutside(), owner: realTB(t), chain: commonChain(t)}
	// The runs are kept until the top-level test ends: a later run of
	// its own may be on their path, after the subtest they are in ended.
	// Cleanup is testing.common's, so a *testing.T over the top-level
	// test's common (the first field of T, B and F) calls the right one.
	cleanup := t.Cleanup
	if c := p.chain; len(c) >= 2 {
		p.owner = c[len(c)-2]
		cleanup = (*testing.T)(c[len(c)-2]).Cleanup
	}
	r.prior = p
	r.failed0 = t.Failed()
	priorMu.Lock()
	defer priorMu.Unlock()
	priorRuns = append(priorRuns, p)
	if !priorOwns[p.owner] {
		priorOwns[p.owner] = true
		owner := p.owner
		cleanup(func() { // its runs and its subtests' are done
			priorMu.Lock()
			defer priorMu.Unlock()
			delete(priorOwns, owner)
			kept := priorRuns[:0]
			for _, q := range priorRuns {
				if q.owner != owner {
					kept = append(kept, q)
				}
			}
			clear(priorRuns[len(kept):])
			priorRuns = kept
		})
	}
}

// done records rep as a report runner r returned to the test (in the
// test's process), and returns it.
func (r *runner) done(rep Report) Report {
	if p := r.prior; p != nil {
		priorMu.Lock()
		p.reports = append(p.reports, rep)
		p.Failed = !r.failed0 && r.t.Failed()
		priorMu.Unlock()
	}
	return rep
}

// writePrior writes the reports of the runs before runner r on its
// workers' path to a file, and returns its name ("" if there are none).
func writePrior(r *runner) (string, error) {
	self := r.prior
	priorMu.Lock()
	var runs []priorRun
	size := 0
	for _, p := range priorRuns {
		if p == self || !onPath(p, self) {
			continue
		}
		for len(p.enc) < len(p.reports) { // each report encoded once, for every later runner
			p.enc = append(p.enc, encodeReport(p.reports[len(p.enc)]))
		}
		q := *p
		n := 0
		for _, b := range p.enc {
			n += len(b)
		}
		if size+n > priorLimit {
			q.Big = n
		} else {
			size += n
			q.Reports = p.enc
		}
		runs = append(runs, q)
	}
	priorMu.Unlock()
	if len(runs) == 0 {
		return "", nil
	}
	f, err := os.CreateTemp("", "dsttest-prior-*.json")
	if err != nil {
		return "", err
	}
	err = json.NewEncoder(f).Encode(runs)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// onPath reports whether a worker for runner self meets runner p: p's
// test is self's, one self's is a subtest of, or a subtest of self's,
// by name (what the worker goes by: a testing.TB may give another
// test's) and, where both have one, by the testing.T behind them (this
// execution of the test, not an earlier one with -count).
func onPath(p, self *priorRun) bool {
	if !namesOnPath(p.Name, self.Name) {
		return false
	}
	if p.chain != nil && self.chain != nil {
		return p.chain[0] == self.chain[0] || containsPtr(self.chain, p.chain[0]) || containsPtr(p.chain, self.chain[0])
	}
	return true
}

func containsPtr(chain []unsafe.Pointer, p unsafe.Pointer) bool {
	for _, c := range chain {
		if c == p {
			return true
		}
	}
	return false
}

// namesOnPath reports whether test name runs in a worker for a runner of
// test target: the same test, one target is a subtest of, or a subtest
// of target.
func namesOnPath(name, target string) bool {
	return name == target || strings.HasPrefix(target, name+"/") || strings.HasPrefix(name, target+"/")
}

// commonChain is tb's testing.common (through realTB), then its parent
// test's, and so on; nil if tb has no *testing.T, B or F behind it.
func commonChain(tb testing.TB) []unsafe.Pointer {
	real := realTB(tb)
	switch real.(type) {
	case *testing.T, *testing.B, *testing.F:
	default:
		return nil
	}
	c := reflect.ValueOf(real).Elem().FieldByName("common")
	if !c.IsValid() || c.Kind() != reflect.Struct {
		return nil
	}
	ct := c.Type()
	chain := []unsafe.Pointer{unsafe.Pointer(c.UnsafeAddr())}
	for range 64 {
		parent := reflect.NewAt(ct, chain[len(chain)-1]).Elem().FieldByName("parent")
		if !parent.IsValid() || parent.Kind() != reflect.Pointer || parent.Type().Elem() != ct || parent.IsNil() {
			break
		}
		chain = append(chain, parent.UnsafePointer())
	}
	return chain
}

// reportRecord is a Report as it crosses to a worker: its Results by the
// records they cross the pipe in.
type reportRecord struct {
	Report
	FailedR  []json.RawMessage
	ResultsR []json.RawMessage
}

func encodeReport(rep Report) json.RawMessage {
	rec := reportRecord{Report: rep}
	rec.Failed, rec.Results = nil, nil
	for _, r := range rep.Failed {
		rec.FailedR = append(rec.FailedR, encodeResult(resultRecord{R: r}))
	}
	for _, r := range rep.Results {
		rec.ResultsR = append(rec.ResultsR, encodeResult(resultRecord{R: r}))
	}
	b, err := json.Marshal(rec)
	if err != nil {
		panic("dsttest: encoding a report: " + err.Error())
	}
	return b
}

func decodeReport(b []byte) (Report, error) {
	var rec reportRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		return Report{}, err
	}
	rep := rec.Report
	for _, list := range []struct {
		from []json.RawMessage
		to   *[]Result
	}{{rec.FailedR, &rep.Failed}, {rec.ResultsR, &rep.Results}} {
		for _, b := range list.from {
			rr, err := decodeResult(b)
			if err != nil {
				return Report{}, err
			}
			*list.to = append(*list.to, rr.R)
		}
	}
	return rep, nil
}

// The worker's side.

var (
	workerPriorOnce sync.Once
	workerPrior     map[string][]*workerRun // by test name, in index order
	workerPriorErr  error
)

type workerRun struct {
	priorRun
	met bool
}

func loadPrior() (map[string][]*workerRun, error) {
	workerPriorOnce.Do(func() {
		workerPrior = map[string][]*workerRun{}
		name := os.Getenv(priorEnv)
		if name == "" {
			return
		}
		b, err := os.ReadFile(name)
		if err != nil {
			workerPriorErr = err
			return
		}
		var runs []priorRun
		if err := json.Unmarshal(b, &runs); err != nil {
			workerPriorErr = fmt.Errorf("%s: %v", name, err)
			return
		}
		for _, p := range runs {
			workerPrior[p.Name] = append(workerPrior[p.Name], &workerRun{priorRun: p})
		}
	})
	return workerPrior, workerPriorErr
}

// meetPrior is a worker meeting runner n of test t, which isn't the one
// it serves (run want of test target): it returns the reports the test's
// own call returned, or why it has none ("" when it has them). A run off
// the worker's path (another test's: a testing.TB that names one) has
// no reports and no reason.
func meetPrior(t testing.TB, n int, tag, target string, want int) ([]Report, string) {
	if !namesOnPath(t.Name(), target) {
		return nil, ""
	}
	prior, err := loadPrior()
	if err != nil {
		pathDiverged(t, target, want, fmt.Sprintf("its earlier runs' reports can't be read: %v", err))
	}
	for _, p := range prior[t.Name()] {
		if p.Index != n {
			continue
		}
		if p.Tag != tag {
			pathDiverged(t, target, want, fmt.Sprintf("its run %d of %s (%s) has other options than the test's run %d there (%s)", n+1, t.Name(), callerOutside(), n+1, p.At))
		}
		p.met = true
		if p.Failed {
			t.Fail()
		}
		if p.Big > 0 {
			return nil, fmt.Sprintf("returned an empty report: the test's was too large to hand over (%s of reports, over the %s the workers get)", size(p.Big), size(priorLimit))
		}
		var reps []Report
		for _, b := range p.Reports {
			rep, err := decodeReport(b)
			if err != nil {
				pathDiverged(t, target, want, fmt.Sprintf("the report of run %d of %s can't be read: %v", n+1, t.Name(), err))
			}
			reps = append(reps, rep)
		}
		return reps, ""
	}
	pathDiverged(t, target, want, fmt.Sprintf("it made run %d of %s (%s), which the test's process hadn't made before that run", n+1, t.Name(), callerOutside()))
	return nil, ""
}

// checkPriorMet is a worker reaching the run it serves (run want of test
// target): every earlier run the test's process made on its path must
// have been met.
func checkPriorMet(target string, want int) {
	prior, err := loadPrior()
	if err != nil {
		pathDiverged(nil, target, want, fmt.Sprintf("its earlier runs' reports can't be read: %v", err))
	}
	var missed []string
	for _, runs := range prior {
		for _, p := range runs {
			if !p.met {
				missed = append(missed, fmt.Sprintf("run %d of %s (%s)", p.Index+1, p.Name, p.At))
			}
		}
	}
	if len(missed) > 0 {
		pathDiverged(nil, target, want, "it reached that run without making "+strings.Join(missed, ", ")+", which the test's process made before it")
	}
}

// pathDiverged ends a worker whose test took another path than in the test's
// process ([worker-same-path]): the sweep fails, showing this.
func pathDiverged(t testing.TB, target string, want int, why string) {
	name := target
	if t != nil {
		name = t.Name()
	}
	fmt.Fprintf(os.Stderr, "dsttest: this worker ran %s again to serve its run %s of %s, but the test took another path than in the test's process: %s. "+
		"The runs a test makes before a sweep must not depend on what differs between processes (the time, randomness, the environment, a map's order) ([worker-same-path]).\n",
		strings.SplitN(name, "/", 2)[0], strconv.Itoa(want+1), target, why)
	os.Exit(3)
}

// size is n bytes, for a person.
func size(n int) string {
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%d KiB", (n+1<<10-1)>>10)
	}
	return fmt.Sprintf("%d MiB", (n+1<<20-1)>>20)
}

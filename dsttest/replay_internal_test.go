package dsttest

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/execution"
)

// fillAll sets every exported field reachable from v (an addressable value)
// to a non-zero value: one element in each slice and map, errors a kit
// error (an InvariantError), other interfaces a string.
func fillAll(v reflect.Value, depth int) {
	if depth > 8 {
		return
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(fmt.Sprintf("s%d", depth))
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(int64(3 + depth))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		v.SetUint(uint64(5 + depth))
	case reflect.Float32, reflect.Float64:
		v.SetFloat(1.5)
	case reflect.Slice:
		s := reflect.MakeSlice(v.Type(), 1, 1)
		fillAll(s.Index(0), depth+1)
		v.Set(s)
	case reflect.Map:
		m := reflect.MakeMap(v.Type())
		k, e := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		fillAll(k, depth+1)
		fillAll(e, depth+1)
		m.SetMapIndex(k, e)
		v.Set(m)
	case reflect.Pointer:
		p := reflect.New(v.Type().Elem())
		fillAll(p.Elem(), depth+1)
		v.Set(p)
	case reflect.Interface:
		if v.Type() == reflect.TypeFor[error]() {
			v.Set(reflect.ValueOf(&InvariantError{Name: "inv", Err: textError("broken")}))
		} else {
			v.Set(reflect.ValueOf("value"))
		}
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[time.Time]() {
			v.Set(reflect.ValueOf(time.Date(2030, 5, 17, 13, 54, 42, 396160576, time.UTC)))
			return
		}
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				fillAll(v.Field(i), depth+1)
			}
		}
	}
}

// diff lists where a and b differ in exported fields (errors by type and
// text, times by Equal), and the exported fields zero in a.
func diff(a, b reflect.Value, path string, out *[]string) {
	if a.Kind() == reflect.Interface && a.Type() == reflect.TypeFor[error]() {
		ea, _ := a.Interface().(error)
		eb, _ := b.Interface().(error)
		if (ea == nil) != (eb == nil) || ea != nil && (reflect.TypeOf(ea) != reflect.TypeOf(eb) || ea.Error() != eb.Error()) {
			*out = append(*out, fmt.Sprintf("%s: %#v != %#v", path, ea, eb))
		}
		if ea == nil {
			*out = append(*out, path+": zero in the sample")
		}
		return
	}
	if a.IsZero() {
		*out = append(*out, path+": zero in the sample")
	}
	switch a.Kind() {
	case reflect.Struct:
		if ta, ok := a.Interface().(time.Time); ok {
			if !ta.Equal(b.Interface().(time.Time)) {
				*out = append(*out, fmt.Sprintf("%s: %v != %v", path, ta, b.Interface()))
			}
			return
		}
		for i := range a.NumField() {
			if f := a.Type().Field(i); f.IsExported() {
				diff(a.Field(i), b.Field(i), path+"."+f.Name, out)
			}
		}
	case reflect.Slice:
		if a.Len() != b.Len() {
			*out = append(*out, fmt.Sprintf("%s: %d elements != %d", path, a.Len(), b.Len()))
			return
		}
		for i := range a.Len() {
			diff(a.Index(i), b.Index(i), fmt.Sprintf("%s[%d]", path, i), out)
		}
	case reflect.Map:
		if a.Len() != b.Len() {
			*out = append(*out, fmt.Sprintf("%s: %d entries != %d", path, a.Len(), b.Len()))
			return
		}
		for _, k := range a.MapKeys() {
			if !b.MapIndex(k).IsValid() {
				*out = append(*out, fmt.Sprintf("%s[%v]: missing", path, k))
				continue
			}
			diff(a.MapIndex(k), b.MapIndex(k), fmt.Sprintf("%s[%v]", path, k), out)
		}
	case reflect.Pointer, reflect.Interface:
		if a.IsNil() || b.IsNil() {
			if a.IsNil() != b.IsNil() {
				*out = append(*out, path+": nil on one side")
			}
			return
		}
		diff(a.Elem(), b.Elem(), path, out)
	default:
		if !reflect.DeepEqual(a.Interface(), b.Interface()) {
			*out = append(*out, fmt.Sprintf("%s: %v != %v", path, a.Interface(), b.Interface()))
		}
	}
}

// Verifies: [worker-replays-earlier] (the report's crossing)
// Fails if: a Report with every exported field set (down through its
// Results, Failed, divergences, escapes and nil Worlds, a field added
// later included) comes back from the worker's file with any field
// different or lost; or errors.As finds a kit error type in a decoded
// Result's Err (plain, or wrapped in the program's error) that it found
// before. The comparison can fail: a field changed after the crossing
// is reported, and so is a field zero in the sample.
func TestReportRoundTrip(t *testing.T) {
	var rep Report
	fillAll(reflect.ValueOf(&rep).Elem(), 0)
	got, err := decodeReport(encodeReport(rep))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	diff(reflect.ValueOf(rep), reflect.ValueOf(got), "Report", &out)
	if len(out) > 0 {
		t.Errorf("the report changed crossing to a worker:\n%s", strings.Join(out, "\n"))
	}

	// The comparison itself: a change and a zero field are both seen.
	got.Results[0].Faults[0].Name += "!"
	got.Steps = 0
	out = nil
	diff(reflect.ValueOf(got), reflect.ValueOf(rep), "Report", &out)
	if s := strings.Join(out, "\n"); !strings.Contains(s, "Results[0].Faults[0].Name") || !strings.Contains(s, "Report.Steps: zero in the sample") {
		t.Errorf("the comparison missed a changed and a zero field:\n%s", s)
	}

	kit := []error{
		&InvariantError{Name: "n", Err: errors.New("x")}, &FinalError{Name: "n", Err: errors.New("x")},
		&StuckError{Stuck: []string{"a"}}, &EscapeError{Message: "m", Stack: "s"}, &StallError{Warning: Warning{Kind: "blocked"}},
		&DeadlockError{Message: "m"}, &PanicError{Task: "t", Value: 1, Stack: "s"}, &EndedError{Seed: 1, How: "exit"},
		&MisuseError{Message: "m"}, &LimitError{Message: "m"}, &RaceError{Seed: 1, Report: "r"},
	}
	for _, e := range kit {
		for _, err := range []error{e, fmt.Errorf("the program's: %w", e)} {
			back, derr := decodeReport(encodeReport(Report{Failed: []Result{{Seed: 1, Err: err}}}))
			if derr != nil {
				t.Fatal(derr)
			}
			target := reflect.New(reflect.TypeOf(e)) // a **T
			if got := back.Failed[0].Err; !errors.As(got, target.Interface()) || got.Error() != err.Error() {
				t.Errorf("%T (%q) came back as %T (%q): errors.As doesn't find it", err, err, got, got)
			}
		}
	}
}

// bugAt is a setup failing every seed unless fixed: a planted bug and its
// fix, as a test switches them.
func bugAt(fixed bool) func(h *Harness) {
	return func(h *Harness) {
		h.Host("a", func(w *dst.World) {
			w.Sleep(time.Millisecond)
			if !fixed {
				h.Failf("the bug")
			}
		}, NeverCrash())
	}
}

var replayOpts = Options{Seeds: 3, FaultPhase: 20 * time.Millisecond, RecoveryPhase: 20 * time.Millisecond, DeterminismChecks: -1}

// wrapTB is a helper's own testing.TB around the test's.
type wrapTB struct{ testing.TB }

// Verifies: [worker-replays-earlier]
// Fails if: in the workers of a later sweep, an earlier Sweep, Run,
// Explore or Plants call doesn't return the report it returned in the
// test's process (here: one that failed), so the test stops on it before
// the later sweep: a sweep that must fail, an assertion, then the sweep
// with the fix on, which must pass (the yamux worked example's shape); in
// a subtest, in a parallel subtest, through a helper's own testing.TB,
// and with the report of a run in the test a subtest is in. Or a
// worker's t.Failed() differs from the test's after an earlier Run that
// failed it.
func TestWorkerReplaysEarlier(t *testing.T) {
	needWorkers(t)
	shape := func(t testing.TB, first func(testing.TB, Options, func(*Harness)) Report) {
		rep := first(t, replayOpts, bugAt(false))
		if len(rep.Failed) == 0 { // in a worker with an empty report, the test would stop here
			t.Fatalf("the planted bug's sweep didn't fail: %d runs", rep.Runs)
		}
		if fixed := Sweep(t, replayOpts, bugAt(true)); !fixed.OK() || fixed.Runs != replayOpts.Seeds {
			t.Fatalf("the fixed sweep: %d runs, %d failed", fixed.Runs, len(fixed.Failed))
		}
	}
	shape(t, Sweep)
	shape(t, func(t testing.TB, o Options, s func(*Harness)) Report { o.Explore.Runs = 3; return Explore(t, o, s) })
	shape(wrapTB{t}, Sweep)
	outer := Sweep(t, replayOpts, bugAt(false))
	t.Run("sub", func(t *testing.T) {
		if outer.OK() {
			t.Fatal("the outer test's sweep came back passing")
		}
		shape(t, Sweep)
	})
	t.Run("parallel", func(t *testing.T) {
		t.Parallel()
		shape(t, Sweep)
	})
	t.Run("failed", func(t *testing.T) {
		ft := &failTB{TB: t}
		Run(ft, replayOpts, bugAt(false))
		if !ft.Failed() {
			t.Fatal("the Run didn't fail the test")
		}
		if fixed := Sweep(t, replayOpts, bugAt(true)); !fixed.OK() {
			t.Fatal("the fixed sweep failed")
		}
	})
}

// failTB keeps a Run's failure to itself, so the test can go on.
type failTB struct {
	testing.TB
	failed bool
}

func (f *failTB) Errorf(string, ...any) { f.failed = true }
func (f *failTB) Error(...any)          { f.failed = true }
func (f *failTB) Fail()                 { f.failed = true }
func (f *failTB) Failed() bool          { return f.failed }

// Verifies: [worker-same-path]
// Fails if: a worker whose test, before the run it serves, makes a run
// the test's process didn't make, skips one it made, or makes one with
// other options, serves anyway rather than the sweep failing, saying
// which run differed; or (the negative) the same path is refused.
func TestWorkerSamePath(t *testing.T) {
	needWorkers(t)
	o := replayOpts
	other := o
	other.Seeds = 2
	// local is a run in the test's process alone: no worker of its own
	// sees the path differ, the later sweep's do.
	local := other
	local.inProcess = true
	// catch runs test, returning the Fatalf it stopped on ("" if none).
	catch := func(t *testing.T, test func(tb testing.TB)) string {
		ft := &fatalTB{TB: t}
		func() {
			defer func() {
				if r := recover(); r != nil && r != ft {
					panic(r)
				}
			}()
			test(ft)
		}()
		return ft.fatal
	}
	inner := func(t *testing.T) string { // a subtest's sweep, after its test's runs
		var got string
		t.Run("inner", func(t *testing.T) { got = catch(t, func(tb testing.TB) { Sweep(tb, o, bugAt(true)) }) })
		return got
	}
	for _, c := range []struct {
		name, want string
		test       func(t *testing.T, tb testing.TB) string
	}{
		{"extra", "which the test's process hadn't made before that run", func(t *testing.T, tb testing.TB) string {
			if execution.IsWorker() {
				Sweep(tb, other, bugAt(true))
			}
			return inner(t)
		}},
		{"missing", "without making run 1 of TestWorkerSamePath/missing", func(t *testing.T, tb testing.TB) string {
			if !execution.IsWorker() {
				Sweep(tb, local, bugAt(true))
			}
			return inner(t)
		}},
		{"options", "has other options than the test's run 1", func(t *testing.T, tb testing.TB) string {
			if execution.IsWorker() {
				Sweep(tb, o, bugAt(true))
			} else {
				Sweep(tb, local, bugAt(true))
			}
			Sweep(tb, o, bugAt(true))
			return ""
		}},
		{"same", "", func(t *testing.T, tb testing.TB) string {
			Sweep(tb, other, bugAt(true))
			Sweep(tb, o, bugAt(true))
			return inner(t)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var got string
			got += catch(t, func(tb testing.TB) { got += c.test(t, tb) })
			if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
				t.Errorf("got %q, want it to say %q", got, c.want)
			}
		})
	}
}

// TestEarlyEndBigHelper, run as a subprocess, hands its workers no
// report (a limit of 1 byte): its second sweep's workers see the first
// sweep's report empty, and stop on the assertion.
func TestEarlyEndBigHelper(t *testing.T) {
	if os.Getenv("DSTTEST_HELPER") != "1" {
		t.Skip("subprocess helper for TestWorkerExplainsEarlyEnd")
	}
	defer func(n int) { priorLimit = n }(priorLimit)
	priorLimit = 1
	if rep := Sweep(t, replayOpts, bugAt(false)); len(rep.Failed) == 0 {
		t.Fatal("the first sweep must fail")
	}
	Sweep(t, replayOpts, bugAt(true))
}

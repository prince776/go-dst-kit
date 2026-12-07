package main

import (
	"errors"
	"flag"
	"slices"
	"strings"
	"testing"
)

// Checks: a -dst.* flag a cell keeps is forwarded to the go test children
// (-dst.parallel, -dst.bundle); one dstbench sets itself or that replays
// a single run is rejected naming the flag, as is one the maps don't
// know; and dstbench's own flags aren't forwarded. Fails if -dst.parallel
// is silently dropped, a set -dst.seeds passes, or a -dst.* flag dsttest
// registers (in the binary's real flag set) is unclassified — one added
// to dsttest must be forwarded or rejected here, not dropped.
//
// Verifies: [dst-flags-forwarded-or-refused]
func TestDstArgs(t *testing.T) {
	saved := flag.CommandLine
	defer func() { flag.CommandLine = saved }()
	run := func(args ...string) ([]string, error) {
		fs := flag.NewFlagSet("dstbench", flag.ContinueOnError)
		fs.Int("dst.parallel", 0, "")
		fs.String("dst.bundle", "", "")
		fs.Int("dst.seeds", 0, "")
		fs.Bool("dst.keepgoing", false, "")
		fs.Int("dst.newthing", 0, "") // one the maps don't know
		fs.Int("seeds", 300, "")      // dstbench's own
		if err := fs.Parse(args); err != nil {
			t.Fatal(err)
		}
		flag.CommandLine = fs
		return dstArgs()
	}

	fwd, err := run()
	if err != nil || len(fwd) != 0 {
		t.Errorf("no -dst flags set: %v, %v", fwd, err)
	}
	fwd, err = run("-dst.parallel=4", "-dst.bundle=off", "-seeds=10")
	if err != nil || !slices.Equal(fwd, []string{"-dst.bundle=off", "-dst.parallel=4"}) {
		t.Errorf("-dst.parallel=4 -dst.bundle=off -seeds=10: %v, %v", fwd, err)
	}
	for _, args := range [][]string{{"-dst.seeds=5"}, {"-dst.keepgoing"}, {"-dst.newthing=1"}} {
		name, _, _ := strings.Cut(args[0], "=")
		if _, err := run(args...); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v, want an error naming the flag", args[0], err)
		}
	}

	saved.VisitAll(func(f *flag.Flag) {
		if strings.HasPrefix(f.Name, "dst.") && !dstForward[f.Name] && dstWhyNot[f.Name] == "" {
			t.Errorf("-%s is registered by dsttest and neither forwarded nor rejected", f.Name)
		}
	})
}

// The feature split flags real differences, not small-count noise. Fails
// if 1/141 against 7/159 (seen on llm-tor) counts, or 0/148 against
// 152/152 doesn't.
func TestSignificant(t *testing.T) {
	for _, c := range []struct {
		sp   split
		want bool
	}{
		{split{FailOn: 1, On: 141, FailOff: 7, Off: 159}, false},
		{split{FailOn: 0, On: 148, FailOff: 152, Off: 152}, true},
		{split{FailOn: 143, On: 146, FailOff: 0, Off: 154}, true},
		{split{FailOn: 7, On: 148, FailOff: 2, Off: 152}, false},
		{split{FailOn: 0, On: 10, FailOff: 0, Off: 10}, false},
	} {
		if got := significant(c.sp); got != c.want {
			t.Errorf("%+v: %v, want %v", c.sp, got, c.want)
		}
	}
}

func recs(paths []string, failed []bool) []record {
	var rs []record
	for i, p := range paths {
		rs = append(rs, record{Index: i, Path: p, Failed: failed[i], Error: "boom"})
	}
	return rs
}

// Verifies: [partial-is-flagged], [baseline-failure-exits]
// Fails if: a sweep with fewer records than asked for isn't Partial (or
// a full one is), report calls a partial or a failing baseline sound (or
// a clean one unsound), or a sweep that exited with an error but no
// failing run makes a cell instead of an error.
func TestPartialAndBaseline(t *testing.T) {
	full, err := summarize("", "TestX", "", recs([]string{"1", "2", "3"}, []bool{false, false, false}), 1, 3, false, nil)
	if err != nil || full.Partial {
		t.Fatalf("a full sweep: %+v, %v", full, err)
	}
	if !report([]cell{full}, 3) {
		t.Errorf("a clean baseline reported unsound")
	}
	part, err := summarize("bug", "TestX", "", recs([]string{"1", "2"}, []bool{false, true}), 1, 3, false, errors.New("exit status 1"))
	if err != nil || !part.Partial {
		t.Fatalf("a partial sweep: %+v, %v", part, err)
	}
	part.ExpectedFailures = true
	if report([]cell{full, part}, 3) {
		t.Errorf("a partial cell reported sound")
	}
	failing, _ := summarize("", "TestX", "", recs([]string{"1", "2", "3"}, []bool{false, true, false}), 1, 3, false, errors.New("exit status 1"))
	if report([]cell{failing}, 3) {
		t.Errorf("a failing baseline reported sound")
	}
	if _, err := summarize("", "TestX", "", recs([]string{"1"}, []bool{false}), 1, 3, false, errors.New("signal: killed")); err == nil {
		t.Errorf("a sweep that crashed with no failing run made a cell")
	}
}

// Verifies: [explore-counts-roots]
// Fails if: with -explore, a cell's rate and interval count runs (6 of
// 8 here, all forked from one root) instead of root seeds (1 of 2).
func TestExploreCountsRoots(t *testing.T) {
	c, err := summarize("bug", "TestX", "", recs(
		[]string{"7", "7/a", "7/b", "7/c", "7/d", "7/e", "7/f", "9"},
		[]bool{true, true, true, true, true, true, false, false}), 1, 8, true, errors.New("exit status 1"))
	if err != nil {
		t.Fatal(err)
	}
	lo, hi := wilson(1, 2)
	if c.RootsRun != 2 || c.Roots != 1 || c.Rate != 0.5 || c.Low != lo || c.High != hi {
		t.Errorf("explore cell: %d of %d roots, rate %v [%v, %v], want 1 of 2, 0.5 [%v, %v]", c.Roots, c.RootsRun, c.Rate, c.Low, c.High, lo, hi)
	}
}

// parseRecords keeps the seed records of -dst.json, skips the summary,
// and refuses another schema. Fails if a record's failure is lost, the
// summary is read as a seed, or a schema mismatch passes.
func TestParseRecords(t *testing.T) {
	in := `{"kind":"seed","schema":2,"seed":7,"index":0,"path":"7","outcome":"fail","failure":{"kind":"final","check":"c","message":"boom"},"wall_ns":5}
{"kind":"seed","schema":2,"seed":8,"index":1,"path":"8","outcome":"pass","wall_ns":6}
{"kind":"summary","schema":2,"runs":2,"failures":1}
`
	recs, err := parseRecords(strings.NewReader(in))
	if err != nil || len(recs) != 2 || !recs[0].Failed || recs[0].Error != "boom" || recs[1].Failed || recs[1].WallNS != 6 {
		t.Fatalf("got %+v, %v", recs, err)
	}
	if _, err := parseRecords(strings.NewReader(`{"kind":"seed","schema":3,"seed":7}`)); err == nil {
		t.Fatal("schema 3 was read")
	}
}

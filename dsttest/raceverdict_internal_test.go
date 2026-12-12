package dsttest

import (
	"errors"
	"testing"
)

// Verifies: [race-two-pass]
// Fails if: race detection's findings (a filtered RaceError) lose the
// seed's own failure, or don't come after it, across the worker pipe (the
// record's encode and decode): alone, joined to a check's failure, joined
// with lock-order findings; or errors.As stops finding each, the Seed is
// lost, or the Kind isn't the own failure's (race alone: "race"). Or a
// determinism rerun differing from its run only in race detection's
// findings is called nondeterministic (the race detector's verdict on a
// race depends on what its process ran before), while one differing in
// anything else still is.
func TestRaceFindingsJoin(t *testing.T) {
	report := "data race: write by a.f (a.go:1) vs read by a.g (a.go:2)\nrace detection: 3 race reports in the seed's race pass, 1 kept"
	own := &FinalError{Name: "sum", Err: errors.New("bad sum")}
	for _, c := range []struct {
		name string
		err  error
		kind string
	}{
		{"alone", &RaceError{Seed: 7, Report: report, filtered: true}, "race"},
		{"with a check's failure", &RaceError{Seed: 7, Report: report, err: own, filtered: true}, "final"},
		{"with lock-order findings", &RaceError{Seed: 7, Report: report, err: joinFinding(own, "lockorder", "cycle a -> b -> a"), filtered: true}, "final"},
		{"with lock-order findings alone", &RaceError{Seed: 7, Report: report, err: joinFinding(nil, "lockorder", "cycle a -> b -> a"), filtered: true}, "lockorder"},
	} {
		rr, err := decodeResult(encodeResult(resultRecord{R: Result{Seed: 7, Err: c.err}}))
		if err != nil {
			t.Fatal(err)
		}
		got := rr.R.Err
		var re *RaceError
		if !errors.As(got, &re) || !re.filtered || re.Seed != 7 || re.Report != report {
			t.Errorf("%s: the race after the pipe: %#v", c.name, re)
		}
		if got.Error() != c.err.Error() {
			t.Errorf("%s: the text changed across the pipe:\n%s\nwant\n%s", c.name, got.Error(), c.err.Error())
		}
		if k := failureOf(got).Kind; k != c.kind {
			t.Errorf("%s: kind %q, want %q", c.name, k, c.kind)
		}
		if inner := c.err.(*RaceError).err; inner != nil && got.Error() != inner.Error()+raceJoins+report {
			t.Errorf("%s: the own failure must come first, the race last:\n%s", c.name, got.Error())
		}
		var fin *FinalError
		if c.kind == "final" && (!errors.As(got, &fin) || fin.Name != "sum") {
			t.Errorf("%s: the check's failure is lost: %v", c.name, got)
		}
	}
	// Determinism reruns.
	race := &RaceError{Seed: 1, Report: report, filtered: true}
	pass := Result{Seed: 1, Fingerprint: 42}
	failed := Result{Seed: 1, Fingerprint: 42, Err: race}
	if d := compare(failed, pass); d != nil {
		t.Errorf("a run failed by race detection alone, its rerun passing: called nondeterministic (%v)", d)
	}
	ownToo := Result{Seed: 1, Fingerprint: 42, Err: &RaceError{Seed: 1, Report: report, err: own, filtered: true}}
	if d := compare(ownToo, Result{Seed: 1, Fingerprint: 42, Err: own}); d != nil {
		t.Errorf("the same own failure, one run's with a race: called nondeterministic (%v)", d)
	}
	if d := compare(ownToo, pass); d == nil {
		t.Errorf("a run with its own failure against a passing rerun: not called nondeterministic")
	}
	if d := compare(failed, Result{Seed: 1, Fingerprint: 43}); d == nil {
		t.Errorf("another fingerprint: not called nondeterministic")
	}
	if d := compare(Result{Seed: 1, Fingerprint: 42, Err: &RaceError{Seed: 1, Report: "r"}}, pass); d == nil {
		t.Errorf("a race found without race detection (in a worker, main's path) against a passing rerun: not called nondeterministic")
	}
}

package dsttest

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/dst"
)

// A KeepGoing sweep reports every seed in Results, in seed order, and
// -dst.json writes one line per seed with its position and outcome. Fails
// if a seed is missing, out of order, or its failure or nil-World site
// (nil_worlds) is lost.
func TestSweepResultsAndJSON(t *testing.T) {
	opts := Options{Seeds: 12, FirstSeed: 40, KeepGoing: true, FaultPhase: 10_000_000, RecoveryPhase: 10_000_000}
	rep := Sweep(t, opts, func(h *Harness) {
		ran := h.Sometimes("ran")
		h.Host("m", func(w *dst.World) {
			ran()
			if h.Seed()%2 == 0 {
				dst.Or(nil) // a nil World: in nil_worlds
			}
			if h.Seed()%3 == 0 {
				h.Fail(errors.New("multiple of three"))
			}
		})
	})
	if len(rep.Results) != 12 {
		t.Fatalf("%d results, want 12", len(rep.Results))
	}
	path := filepath.Join(t.TempDir(), "seeds.jsonl")
	if err := writeJSON(path, "TestX", 0, rep, nil); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	n := 0
	for n < 12 && sc.Scan() {
		var rec SeedRecord
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			t.Fatal(err)
		}
		if rec.Seed != 40+uint64(n) || rec.Index != n || rec.Test != "TestX" {
			t.Fatalf("line %d: seed %d index %d test %q", n, rec.Seed, rec.Index, rec.Test)
		}
		if want := rec.Seed%3 == 0; (rec.Outcome == "fail") != want || (want && (rec.Failure == nil || rec.Failure.Message == "")) {
			t.Fatalf("seed %d: outcome %v (%+v), want failed %v", rec.Seed, rec.Outcome, rec.Failure, want)
		}
		if got := len(rec.NilWorlds); got != int(1-rec.Seed%2) || (got == 1 && rec.NilWorlds[0].Times != 1) {
			t.Fatalf("seed %d: nil_worlds %+v", rec.Seed, rec.NilWorlds)
		}
		if rec.Coverage["ran"] != 1 || rec.WallNS <= 0 {
			t.Fatalf("seed %d: coverage %v, wall %d", rec.Seed, rec.Coverage, rec.WallNS)
		}
		n++
	}
	if n != 12 || !sc.Scan() || !strings.HasPrefix(sc.Text(), `{"kind":"summary"`) || sc.Scan() {
		t.Fatalf("%d seed lines, want 12, then the summary", n)
	}
}

// Verifies: [json-records-compatible]
// Fails if: a record an earlier release wrote (the fixture directories of
// internal/compat/testdata) has a field SeedRecord or SummaryRecord no
// longer names (renamed or dropped), or reads with its seed, outcome,
// failure, fingerprint or counts wrong, or has a schema newer than
// JSONSchema.
func TestJSONRecordsOfEveryRelease(t *testing.T) {
	for d, x := range compatDirs(t) {
		f, err := os.Open(filepath.Join(d, "seeds.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(f)
		var seeds []SeedRecord
		var sums []SummaryRecord
		for sc.Scan() {
			dec := json.NewDecoder(strings.NewReader(sc.Text()))
			dec.DisallowUnknownFields() // every field the old release wrote is still a field
			var kind struct {
				Kind string `json:"kind"`
			}
			json.Unmarshal([]byte(sc.Text()), &kind)
			var err error
			switch kind.Kind {
			case "seed":
				var r SeedRecord
				err = dec.Decode(&r)
				seeds = append(seeds, r)
			case "summary":
				var r SummaryRecord
				err = dec.Decode(&r)
				sums = append(sums, r)
			default:
				t.Fatalf("%s: a record of kind %q", d, kind.Kind)
			}
			if err != nil {
				t.Errorf("%s: %s: %v", d, sc.Text(), err)
			}
		}
		f.Close()
		if len(seeds) != 1 || len(sums) != 1 {
			t.Fatalf("%s: %d seed records and %d summaries, want 1 and 1", d, len(seeds), len(sums))
		}
		s, m := seeds[0], sums[0]
		if s.Schema < 1 || s.Schema > JSONSchema || m.Schema != s.Schema || s.Test != x.Test || s.Seed != x.Seed || s.Path != x.Path || s.Outcome != "fail" || s.Failure == nil ||
			s.Failure.Kind != x.Kind || s.Failure.Check != x.Check || s.Fingerprint != x.Fingerprint || s.Steps != x.Steps || len(s.Coverage) == 0 {
			t.Errorf("%s: seed record read as %+v (failure %+v)", d, s, s.Failure)
		}
		if m.Runs != 1 || m.Failures != 1 || m.OK || m.FirstSeed != x.Seed || m.Steps != x.Steps {
			t.Errorf("%s: summary read as %+v", d, m)
		}
	}
}

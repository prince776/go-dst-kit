package dsttest

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

// JSONSchema is the version of the records -dst.json writes. It changes
// when a field changes meaning or goes away; a new field leaves it as it
// is, so a reader ignores the fields it doesn't know.
const JSONSchema = 2

// SeedRecord is one line of -dst.json: one seed run of a Run, Sweep,
// Explore or Plants call. Such a call writes one per run, in the order of Report.Results, then one
// SummaryRecord. -dst.json=FILE appends the lines to FILE; -dst.json=-
// writes them to standard output, among go test's own lines (each record
// is one line starting with `{"kind":`).
type SeedRecord struct {
	Kind   string `json:"kind"`   // "seed"
	Schema int    `json:"schema"` // JSONSchema
	Test   string `json:"test"`   // the test's name
	Call   int    `json:"call"`   // which call in the test (0 is the first)
	Index  int    `json:"index"`  // position in the sweep (0 is the first run)
	Seed   uint64 `json:"seed"`
	Path   string `json:"path"` // the seed, with its forks for an exploration: -dst.path's value
	// Outcome is "pass" or "fail".
	Outcome string       `json:"outcome"`
	Failure *JSONFailure `json:"failure,omitempty"` // with "fail"
	// Replay is the command that reruns this seed with its event log.
	Replay string `json:"replay"`
	// Bundle is the directory of the run's bundle (dst explain DIR), for
	// the seed the report printed one for.
	Bundle      string `json:"bundle,omitempty"`
	Fingerprint string `json:"fingerprint"` // the run's, in hex (Result.Fingerprint)
	Steps       uint64 `json:"steps"`
	SimNS       int64  `json:"sim_ns"`  // simulated time
	WallNS      int64  `json:"wall_ns"` // real time
	// Coverage counts the run's markers (Sometimes, Mark, the runner's);
	// Features is its feature settings.
	Coverage  map[string]int  `json:"coverage,omitempty"`
	Features  map[string]bool `json:"features,omitempty"`
	NilWorlds []NilWorld      `json:"nil_worlds,omitempty"` // dst.Or sites
	// UseAfterClose lists the run's use-after-close groups
	// (-dst.useafterclose, reporting only: the outcome is unchanged), in
	// a fixed order: the same seed writes the same list. Absent without
	// events. An additive field: JSONSchema stays 2.
	UseAfterClose []JSONUseAfterClose `json:"use_after_close,omitempty"`
}

// JSONFailure is why a run failed. Kind is one of: always, final (a
// check: Check names it), stuck, unfinished, deadlock, escape, panic,
// race, leak (Options.Leaks), ended (the process ended), misuse, limit,
// lockorder (lock-order detection found inversions), or fail (h.Fail,
// and any other error).
// Message is the error, as the report prints it (lines and all).
type JSONFailure struct {
	Kind    string `json:"kind"`
	Check   string `json:"check,omitempty"`
	Message string `json:"message"`
}

// SummaryRecord is the last line a Run, Sweep, Explore or Plants call writes to -dst.json.
// Failures counts the "fail" seed records; OK is true when the call found
// nothing wrong (Report.OK).
type SummaryRecord struct {
	Kind             string           `json:"kind"`   // "summary"
	Schema           int              `json:"schema"` // JSONSchema
	Test             string           `json:"test"`
	Call             int              `json:"call"`
	FirstSeed        uint64           `json:"first_seed"`
	Runs             int              `json:"runs"`
	Failures         int              `json:"failures"`
	OK               bool             `json:"ok"`
	Nondeterministic []JSONDivergence `json:"nondeterministic,omitempty"`
	NeverHappened    []string         `json:"never_happened,omitempty"` // Sometimes-declared names no run reached
	Steps            uint64           `json:"steps"`
	SimNS            int64            `json:"sim_ns"`
	WallNS           int64            `json:"wall_ns"`
}

// JSONDivergence is a seed whose runs differed (Divergence): A and B are
// each run's outcome, Step roughly where they diverged.
type JSONDivergence struct {
	Seed uint64 `json:"seed"`
	Step uint64 `json:"step"`
	A    string `json:"a"`
	B    string `json:"b"`
}

// writeJSON writes rep's records (see SeedRecord) to path, "-" for
// standard output; bundles maps a path (Path.String) to its bundle.
func writeJSON(path, test string, call int, rep Report, bundles map[string]string) error {
	var w io.Writer = os.Stdout
	if path != "-" {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		w = f
	}
	var b strings.Builder // one write: the lines stay together
	enc := json.NewEncoder(&b)
	sum := SummaryRecord{Kind: "summary", Schema: JSONSchema, Test: test, Call: call, FirstSeed: rep.FirstSeed,
		Runs: len(rep.Results), OK: rep.OK(), NeverHappened: rep.NeverHappened}
	for i, r := range rep.Results {
		p := r.Path.String()
		rec := SeedRecord{Kind: "seed", Schema: JSONSchema, Test: test, Call: call, Index: i, Seed: r.Seed, Path: p,
			Outcome: "pass", Replay: replayCommand(test, call+1, r.Path, r.detection), Bundle: bundles[p], Fingerprint: fmt.Sprintf("%016x", r.Fingerprint),
			Steps: r.Steps, SimNS: int64(r.SimTime), WallNS: int64(r.Wall), Coverage: r.Coverage, Features: r.Features, NilWorlds: r.NilWorlds, UseAfterClose: jsonUAC(r)}
		if r.Err != nil {
			f := failureOf(r.Err)
			rec.Outcome = "fail"
			rec.Failure = &JSONFailure{Kind: f.Kind, Check: f.Check, Message: r.Err.Error()}
			sum.Failures++
		}
		sum.Steps += r.Steps
		sum.SimNS += int64(r.SimTime)
		sum.WallNS += int64(r.Wall)
		if err := enc.Encode(rec); err != nil {
			return err
		}
	}
	for _, d := range rep.Nondeterministic {
		sum.Nondeterministic = append(sum.Nondeterministic, JSONDivergence{Seed: d.Seed, Step: d.Step, A: d.A, B: d.B})
	}
	if rep.Wall > 0 {
		sum.WallNS = int64(rep.Wall)
	}
	if err := enc.Encode(sum); err != nil {
		return err
	}
	_, err := io.WriteString(w, b.String())
	return err
}

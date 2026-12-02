package dsttest

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/sim"
)

// NilWorld is a site where a nil World fell back to the simulated one
// (dst.Or): "file.go:LINE (pkg.Func)", in how many runs, how many times
// in all. Most likely a World field never set, or wiped.
type NilWorld struct {
	Site  string `json:"site"`
	Seeds int    `json:"seeds"`
	Times int    `json:"times"`
}

func nilWorlds(sites []sched.NilWorldSite) []NilWorld {
	var out []NilWorld
	for _, s := range sites {
		out = append(out, NilWorld{Site: s.Site, Seeds: 1, Times: s.Times})
	}
	return out
}

// nilWorldWarnings is the sweep's warning for each nil-World site.
func nilWorldWarnings(rep Report) []string {
	var out []string
	for _, n := range rep.NilWorlds {
		out = append(out, fmt.Sprintf("dsttest: warning: a nil World fell back to the simulated one at %s in %d of %d seeds (%d times): a World field left unset? (dst.Or)", n.Site, n.Seeds, rep.Runs, n.Times))
	}
	return out
}

// describe collects the devices' descriptions of their draws
// (sim.Describer).
func (h *Harness) describe() []string {
	var out []string
	if d, ok := dst.As[sim.Describer](h.sim.Net); ok {
		out = append(out, "network: "+d.Describe())
	}
	for _, m := range h.machines {
		for i, disk := range m.m.Disks {
			if d, ok := dst.As[sim.Describer](disk); ok {
				out = append(out, m.Name()+" disk"+mountNote(m.m.Dirs[i])+": "+d.Describe())
			}
		}
		for _, c := range m.m.Comps {
			if d, ok := dst.As[sim.Describer](c.Value); ok {
				out = append(out, m.Name()+"/"+c.Name+": "+d.Describe())
			}
		}
	}
	return out
}

// Report is the outcome of a sweep.
type Report struct {
	FirstSeed        uint64
	Runs             int
	Failed           []Result
	Nondeterministic []Divergence
	Coverage         map[string]int
	// CoverageSeeds is, for each coverage marker, how many runs reached it
	// at least once: sums hide thin coverage (531 torn writes can be 18%
	// of the seeds).
	CoverageSeeds map[string]int
	NeverHappened []string         // Expect-ed behaviours no seed reached
	States        int              // distinct abstract states the runs reached (Harness.State)
	Progress      map[string]int64 // each progress quantity's highest value in any run (Harness.Progress)
	NilWorlds     []NilWorld       // every run's, by site: Seeds the runs that had it (dst.Or)
	Escapes       []Escape         // every run's stall warnings, by kind and site
	SimTime       time.Duration
	Steps         uint64
	Wall          time.Duration
	Results       []Result // every seed run, in seed order
}

// Escape is a stall warning (Options.StallWarn) the runs of a sweep had
// at one site: Seeds how many runs, First the first of them.
type Escape struct {
	Warning
	Seeds int
	First uint64
}

// OK reports whether the sweep found nothing wrong.
func (r Report) OK() bool {
	return len(r.Failed) == 0 && len(r.Nondeterministic) == 0 && len(r.NeverHappened) == 0
}

// coverageTable lists each marker with the seeds that reached it (and
// their share of the runs) and the times, summed over seeds.
func coverageTable(rep Report) string {
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(rep.Coverage)) {
		n := rep.CoverageSeeds[k]
		fmt.Fprintf(&b, "\n  %-48s %5d seeds (%5.1f%%) %8d times", k, n, 100*float64(n)/float64(max(rep.Runs, 1)), rep.Coverage[k])
	}
	return b.String()
}

// aggregate builds a Report from runs in order (skipping those not run).
func aggregate(opts Options, results []Result, divs []*Divergence) Report {
	rep := Report{FirstSeed: opts.FirstSeed, Coverage: map[string]int{}, CoverageSeeds: map[string]int{}}
	expect := map[string]bool{}
	states := map[uint64]bool{}
	for i, r := range results {
		if r.Seed == 0 {
			continue // not run (stopped early)
		}
		rep.Runs++
		rep.Results = append(rep.Results, r)
		rep.SimTime += r.SimTime
		rep.Steps += r.Steps
		for _, w := range r.Warnings {
			if i := slices.IndexFunc(rep.Escapes, func(e Escape) bool { return e.Kind == w.Kind && e.Site == w.Site }); i >= 0 {
				rep.Escapes[i].Seeds++
			} else {
				rep.Escapes = append(rep.Escapes, Escape{Warning: w, Seeds: 1, First: r.Seed})
			}
		}
		for _, n := range r.NilWorlds {
			if i := slices.IndexFunc(rep.NilWorlds, func(x NilWorld) bool { return x.Site == n.Site }); i >= 0 {
				rep.NilWorlds[i].Seeds++
				rep.NilWorlds[i].Times += n.Times
			} else {
				rep.NilWorlds = append(rep.NilWorlds, n)
			}
		}
		for k, v := range r.Coverage {
			rep.Coverage[k] += v
			if v > 0 {
				rep.CoverageSeeds[k]++
			}
		}
		for _, e := range r.Expect {
			expect[e] = true
		}
		for k := range r.FirstStates {
			states[k] = true
		}
		for k, v := range r.ProgressMax {
			if rep.Progress == nil {
				rep.Progress = map[string]int64{}
			}
			rep.Progress[k] = max(rep.Progress[k], v)
		}
		if r.Err != nil {
			rep.Failed = append(rep.Failed, r)
		}
		if divs[i] != nil {
			rep.Nondeterministic = append(rep.Nondeterministic, *divs[i])
		}
	}
	slices.SortFunc(rep.NilWorlds, func(a, b NilWorld) int { return strings.Compare(a.Site, b.Site) })
	rep.States = len(states)
	if len(rep.Failed) == 0 {
		for _, e := range slices.Sorted(maps.Keys(expect)) {
			if rep.Coverage[e] == 0 {
				rep.NeverHappened = append(rep.NeverHappened, e)
			}
		}
	}
	return rep
}

// featureList is "\nfeatures: a on, b off", or "" with no features.
// deviceList is the report's line for the test's own devices.
func deviceList(d []string) string {
	if len(d) == 0 {
		return ""
	}
	return "\ndevices: " + strings.Join(d, "; ")
}

func featureList(f map[string]bool) string {
	if len(f) == 0 {
		return ""
	}
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(f)) {
		v := "off"
		if f[k] {
			v = "on"
		}
		parts = append(parts, k+" "+v)
	}
	return "\nfeatures: " + strings.Join(parts, ", ")
}

// seedRecord is one line of -dst.json.
type seedRecord struct {
	Test     string          `json:"test"`
	Call     int             `json:"call"` // which call of Run in the test (0 is the first)
	Seed     uint64          `json:"seed"`
	Trace    string          `json:"trace"` // the run's fingerprint, in hex
	Index    int             `json:"index"` // position in the sweep (0 is the first run)
	Path     string          `json:"path"`
	Failed   bool            `json:"failed"`
	Error    string          `json:"error,omitempty"`
	Steps    uint64          `json:"steps"`
	SimNS    int64           `json:"sim_ns"`
	WallNS   int64           `json:"wall_ns"`
	Coverage map[string]int  `json:"coverage,omitempty"`
	Features map[string]bool `json:"features,omitempty"`
	// NilWorlds are the run's nil-World sites (dst.Or).
	NilWorlds []NilWorld `json:"nil_worlds,omitempty"`
}

// writeJSON appends a line per run of rep to path.
func writeJSON(path, test string, call int, rep Report) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	for i, r := range rep.Results {
		rec := seedRecord{Test: test, Call: call, Trace: fmt.Sprintf("%016x", r.Fingerprint), Seed: r.Seed, Index: i, Path: r.Path.String(), Failed: r.Err != nil,
			Steps: r.Steps, SimNS: int64(r.SimTime), WallNS: int64(r.Wall), Coverage: r.Coverage, Features: r.Features, NilWorlds: r.NilWorlds}
		if r.Err != nil {
			rec.Error = strings.SplitN(r.Err.Error(), "\n", 2)[0]
		}
		if err := enc.Encode(rec); err != nil {
			f.Close()
			return err
		}
	}
	return f.Close()
}

// Notes are the values the sweep's runs recorded under key (Harness.Note),
// every run's in seed order (run order, for an exploration), each run's in
// the order it recorded them.
func (r Report) Notes(key string) []any {
	var out []any
	for _, res := range r.Results {
		for _, n := range res.Notes {
			if n.Key == key {
				out = append(out, n.Value)
			}
		}
	}
	return out
}

// NotesOf is Report.Notes, each value a T. It panics on a value of
// another type, naming it.
func NotesOf[T any](r Report, key string) []T {
	var out []T
	for _, v := range r.Notes(key) {
		t, ok := v.(T)
		if !ok {
			var want T
			panic(fmt.Sprintf("dsttest: NotesOf[%T](%q): a note is a %T", want, key, v))
		}
		out = append(out, t)
	}
	return out
}

// SumNotes is the sum of the sweep's notes under key, each an N: the
// common "count across seeds" (Harness.Note per run, SumNotes after).
func SumNotes[N ~int | ~int32 | ~int64 | ~uint | ~uint32 | ~uint64 | ~float64](r Report, key string) N {
	var sum N
	for _, v := range NotesOf[N](r, key) {
		sum += v
	}
	return sum
}

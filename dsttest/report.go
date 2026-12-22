package dsttest

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/devmark"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/sim"
)

// NilWorld is a site where a nil World fell back to the simulated one
// (dst.Or): "file.go:LINE (pkg.Func)", in how many runs, how many times
// in all. Most likely a World field never set, or wiped. Context is set
// when the site is a dst.FromContext whose context carried no World:
// most likely a context made with context.Background() or TODO() instead
// of derived from the one the code was given.
type NilWorld struct {
	Site    string `json:"site"`
	Seeds   int    `json:"seeds"`
	Times   int    `json:"times"`
	Context bool   `json:"context,omitempty"`
}

func nilWorlds(sites []sched.NilWorldSite) []NilWorld {
	var out []NilWorld
	for _, s := range sites {
		out = append(out, NilWorld{Site: s.Site, Seeds: 1, Times: s.Times, Context: s.Context})
	}
	return out
}

// nilWorldWarnings is the sweep's warning for each nil-World site.
func nilWorldWarnings(rep Report) []string {
	var out []string
	for _, n := range rep.NilWorlds {
		if n.Context {
			out = append(out, fmt.Sprintf("dsttest: warning: dst.FromContext fell back to the simulated World at %s in %d of %d seeds (%d times): the context carried no World: was it made with context.Background() or TODO()? Derive it from the context the code was given, or make it with dst.WithWorld", n.Site, n.Seeds, rep.Runs, n.Times))
			continue
		}
		out = append(out, fmt.Sprintf("dsttest: warning: a nil World fell back to the simulated one at %s in %d of %d seeds (%d times): a World field left unset? (dst.Or)", n.Site, n.Seeds, rep.Runs, n.Times))
	}
	return out
}

// describe collects the devices' descriptions of their draws
// (sim.Describer).
func (h *Harness) describe() []string {
	var out []string
	if d, ok := dst.As[sim.Describer](h.sim.Net); ok {
		if sched.RaceSim() {
			out = append(out, "network: "+devmark.Ret0(h.sim.S, d.Describe)) // race detection: device code
		} else {
			out = append(out, "network: "+d.Describe())
		}
	}
	for _, m := range h.hosts {
		for i, disk := range m.m.Disks {
			if d, ok := dst.As[sim.Describer](disk); ok {
				if sched.RaceSim() {
					out = append(out, m.Name()+" disk"+mountNote(m.m.Dirs[i])+": "+devmark.Ret0(h.sim.S, d.Describe))
				} else {
					out = append(out, m.Name()+" disk"+mountNote(m.m.Dirs[i])+": "+d.Describe())
				}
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
	NeverHappened []string         // behaviours Sometimes declared that no seed reached, and names Options.Faults enables that are nothing's
	States        int              // distinct abstract states the runs reached (Harness.State)
	Progress      map[string]int64 // each progress quantity's highest value in any run (Harness.Progress)
	NilWorlds     []NilWorld       // every run's, by site: Seeds the runs that had it (dst.Or)
	Stalls        []Stall          // every run's stall warnings, by kind and site
	SimTime       time.Duration
	Steps         uint64
	Wall          time.Duration
	// NotRun is how many seeds (or guided runs) the sweep never started
	// because the test's deadline came (-test.timeout, Bazel's
	// TEST_TIMEOUT), 0 for a sweep that ran them all. The sweep also fails
	// the test: seeds not run are not seeds passed.
	NotRun  int
	Results []Result // every seed run, in seed order

	// What emptySweepNotes reads (unfired.go).
	unfired  []string // faults on in some seed that fired in none, sorted
	anyFired bool     // some fault fired in some seed
	requires bool     // some behaviour was declared with Sometimes
}

// Stall is a stall warning (Options.StallWarn) the runs of a sweep had
// at one site: Seeds how many runs, First the first of them.
type Stall struct {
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
	quiet := map[string]bool{}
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
			if i := slices.IndexFunc(rep.Stalls, func(e Stall) bool { return e.Kind == w.Kind && e.Site == w.Site }); i >= 0 {
				rep.Stalls[i].Seeds++
			} else {
				rep.Stalls = append(rep.Stalls, Stall{Warning: w, Seeds: 1, First: r.Seed})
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
		for _, e := range r.expect {
			expect[e] = true
		}
		for _, f := range r.unfired {
			quiet[f] = true
		}
		for k := range r.firstStates {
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
	for e := range expect {
		rep.requires = rep.requires || !strings.HasPrefix(e, patternPrefix)
	}
	for k, n := range rep.Coverage {
		// Fault points and Buggify points count under names of their own.
		rep.anyFired = rep.anyFired || n > 0 && (strings.HasPrefix(k, "fault: ") || strings.HasPrefix(k, "point ") || strings.HasPrefix(k, "buggify "))
	}
	for _, f := range slices.Sorted(maps.Keys(quiet)) {
		if rep.Coverage["fault: "+f] == 0 {
			rep.unfired = append(rep.unfired, f)
		}
	}
	if len(rep.Failed) == 0 {
		for _, e := range slices.Sorted(maps.Keys(expect)) {
			if rep.Coverage[e] == 0 {
				rep.NeverHappened = append(rep.NeverHappened, e)
			}
		}
	}
	return rep
}

// lockdepSummary is the sweep's lockdep numbers across its seeds'
// records (Result's unexported lockdep stats): the high-water marks for
// the one-line summary and the edge cap's and stale excuses' notes.
type lockdepSummary struct {
	On          bool // detection ran for at least one seed
	Seeds       int
	MaxLocks    int // the most distinct locks in one seed
	MaxOrders   int // the most recorded orders in one seed
	Findings    int // every seed's findings summed
	Excused     int // every seed's excused cycles summed
	Capped      int // seeds that reached the edge cap
	FirstCapped uint64
	Cap         int // the edge cap the capped seeds hit
	// Stale are the excuse entries that excused nothing in any seed:
	// add collects what each detection-on seed reported as unused, and
	// finalize drops the entries any seed used -- a seed that never
	// reaches the cycle doesn't make the entry stale.
	Stale     []string
	staleSeen map[string]bool // Stale, deduplicated in the seeds' order
	used      map[string]bool // the entries any seed used
}

// finalize drops from Stale the entries some seed used: an entry a seed
// never reaches (its cycle is seed-dependent) is not stale while another
// seed excused it.
func (s *lockdepSummary) finalize() {
	if len(s.used) == 0 {
		return
	}
	s.Stale = slices.DeleteFunc(s.Stale, func(e string) bool { return s.used[e] })
}

func (s *lockdepSummary) add(r Result) {
	if !r.lockdep.On {
		return
	}
	s.On = true
	s.Seeds++
	s.MaxLocks = max(s.MaxLocks, r.lockdep.Locks)
	s.MaxOrders = max(s.MaxOrders, r.lockdep.Orders)
	s.Findings += r.lockdep.Findings
	s.Excused += r.lockdep.Excused
	s.Cap = r.lockdep.Cap
	if r.lockdep.Capped {
		s.Capped++
		if s.Capped == 1 {
			s.FirstCapped = r.Seed
		}
	}
	for _, e := range r.lockdepStale {
		if s.staleSeen == nil {
			s.staleSeen = map[string]bool{}
		}
		if !s.staleSeen[e] {
			s.staleSeen[e] = true
			s.Stale = append(s.Stale, e)
		}
	}
	for _, e := range r.lockdepUsed {
		if s.used == nil {
			s.used = map[string]bool{}
		}
		s.used[e] = true
	}
}

// lockdepLines is Run's lockdep lines for a sweep when detection was on
// for any of its seeds: the one-line summary (max locks, max orders in
// a seed, findings and excused), and -- when a seed reached the edge cap
// -- the note that its later orders went unrecorded, once per sweep
// whether the seeds failed or not ([lockdep-report-caps]); plus one note
// per excuse entry that excused nothing in the sweep, as a plant's
// KnownBase reports its stale entries ([lockdep-excuse-stale]). nil when
// detection was off.
// lockdepStalePrefix starts a stale excuse's note (Plants leaves it out).
const lockdepStalePrefix = "lockdep: the excuse "

func lockdepLines(rep Report) []string {
	var s lockdepSummary
	for _, r := range rep.Results {
		s.add(r)
	}
	if !s.On {
		return nil
	}
	s.finalize()
	lines := []string{fmt.Sprintf("lockdep: %d seeds: max %d locks, %d orders in a seed; %d findings, %d excused", s.Seeds, s.MaxLocks, s.MaxOrders, s.Findings, s.Excused)}
	if s.Capped > 0 {
		lines = append(lines, fmt.Sprintf("lockdep: %d of %d seeds hit the cap of %d orders (first %d): later lock orders were not recorded, so inversions after that point may be missed; raise it with Options.LockdepMaxOrders or -dst.lockdepmax", s.Capped, s.Seeds, s.Cap, s.FirstCapped))
	}
	for _, e := range s.Stale {
		lines = append(lines, fmt.Sprintf(lockdepStalePrefix+"%q excused nothing in the sweep (stale: a typo, or the cycle it covered is gone)", e))
	}
	return lines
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

// leakLines is Run's leak-detection lines for a sweep when detection was
// on for any of its seeds: one summary line (seeds checked, handles
// leaked or left open at a clean exit, over how many seeds), and -- when
// a seed's registry hit its cap -- the note that handles past it went
// untracked, once per sweep whether the seeds failed or not
// ([leaks-report-caps]). nil when detection was off.
func leakLines(rep Report) []string {
	var seeds, leaked, exit, bad, capped int
	var firstCapped uint64
	capN := 0
	for _, r := range rep.Results {
		if !r.leaks.On {
			continue
		}
		seeds++
		leaked += r.leaks.Leaked
		exit += r.leaks.Exit
		if r.leaks.Leaked+r.leaks.Exit > 0 {
			bad++
		}
		if r.leaks.Capped {
			capped++
			if capped == 1 {
				firstCapped = r.Seed
			}
			capN = r.leaks.Cap
		}
	}
	if seeds == 0 {
		return nil
	}
	lines := []string{fmt.Sprintf("leaks: %d seeds: %d handles leaked, %d open at a clean exit, in %d seeds", seeds, leaked, exit, bad)}
	if capped > 0 {
		lines = append(lines, fmt.Sprintf("leaks: %d of %d seeds hit the registry's cap of %d handles (first %d): handles opened past it were not tracked, so leaks among them may be missed; the cap alone fails no seed", capped, seeds, capN, firstCapped))
	}
	return lines
}

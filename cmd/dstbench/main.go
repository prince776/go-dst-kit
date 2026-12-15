// Command dstbench measures how well simulation sweeps find known bugs.
//
// A target lists, in dstbench.json, bugs it can re-insert (by a switch
// compiled only under a build tag, selected by an environment variable)
// and the sweeps that should catch each. dstbench runs every (bug, sweep)
// cell with `go test -tags <tag> -dst.keepgoing -dst.json=...` and reports,
// per cell, the failure rate per seed (with a 95% Wilson interval), the
// seeds and CPU time to the first failure, and how often the bug's
// precondition was reached (a marker, when the config names
// one). A baseline runs the sweeps with no bug: it must not fail.
//
// The benchmark is a floor for judging changes to exploration, not a
// target: bugs marked held_out are skipped unless -held-out is given, and
// are meant to be looked at only to check a change at the end.
//
// Usage, from the target's directory:
//
//	dstbench                      # every bug not held out, and the baseline
//	dstbench -seeds 1000 -bug lost-update
//	dstbench -held-out -out results.json
//
// The -dst.* flags a sweep keeps (-dst.parallel, -dst.strict,
// -dst.leaks, -dst.leaksatexit, -dst.useafterclose, -dst.budget,
// -dst.exploreby, -dst.bundle, -dst.freshpools, -dst.lockdep,
// -dst.lockdepmax) are forwarded to every cell; setting any
// other -dst.* flag is an error, not a no-op.
//
// It exits 1 when the baseline failed or a cell's numbers are incomplete.
//
// Verified:
//   - [partial-is-flagged] A cell whose sweep recorded fewer runs than it
//     asked for (killed by -timeout, say) is marked Partial and reported,
//     and dstbench exits 1; a sweep that exited with an error but
//     recorded no failing run (a build error, a crash, a timeout) is an
//     error, not a cell.
//   - [dst-flags-forwarded-or-refused] The -dst.* flags a sweep keeps
//     (-dst.parallel, -dst.strict, -dst.leaks, -dst.leaksatexit,
//     -dst.useafterclose, -dst.budget, -dst.exploreby, -dst.bundle,
//     -dst.freshpools, -dst.lockdep, -dst.lockdepmax) are forwarded to
//     every cell's go test, and setting any other -dst.* flag is an
//     error naming the flag, not a silent no-op.
//   - [baseline-failure-exits] A baseline cell with failures makes
//     dstbench exit 1.
//   - [explore-counts-roots] With -explore, a cell's interval is over its
//     root seeds (a root fails if any run forked from it failed), not its
//     runs: forked runs aren't independent trials.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"

	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/prince776/go-dst-kit/dsttest"
)

type config struct {
	Package  string   `json:"package"`  // the package holding the sweeps, e.g. "./src/svc"
	Tags     string   `json:"tags"`     // the build tag that compiles the switches in
	Env      string   `json:"env"`      // the variable naming the bug to re-insert
	Baseline []string `json:"baseline"` // sweeps run with no bug: they must pass
	Bugs     []bug    `json:"bugs"`
}

type bug struct {
	Name    string   `json:"name"`
	Tests   []string `json:"tests"`             // the sweeps to run it under
	Reached string   `json:"reached,omitempty"` // a marker for its precondition
	HeldOut bool     `json:"held_out,omitempty"`
	Note    string   `json:"note,omitempty"`
}

// record is what a cell needs of a seed record.
type record struct {
	Seed     uint64
	Index    int
	Failed   bool
	Error    string // the failure message's first line
	WallNS   int64
	Path     string
	Coverage map[string]int
	Features map[string]bool
}

// parseRecords reads -dst.json's seed records (dsttest.SeedRecord),
// skipping the summaries, and refuses a schema it doesn't know.
func parseRecords(r io.Reader) ([]record, error) {
	var recs []record
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 1<<26)
	for sc.Scan() {
		var s dsttest.SeedRecord
		if err := json.Unmarshal(sc.Bytes(), &s); err != nil {
			return nil, err
		}
		if s.Schema != dsttest.JSONSchema {
			return nil, fmt.Errorf("-dst.json schema %d, want %d (dstbench and the kit differ in version)", s.Schema, dsttest.JSONSchema)
		}
		if s.Kind != "seed" {
			continue
		}
		rec := record{Seed: s.Seed, Index: s.Index, WallNS: s.WallNS, Path: s.Path, Coverage: s.Coverage, Features: s.Features}
		if s.Failure != nil {
			rec.Failed, rec.Error = true, strings.SplitN(s.Failure.Message, "\n", 2)[0]
		}
		recs = append(recs, rec)
	}
	return recs, sc.Err()
}

// split is a cell's failures among seeds with a feature on and off.
type split struct{ FailOn, On, FailOff, Off int }

// cell is one (bug, sweep) measurement.
type cell struct {
	Bug, Test        string
	Seeds, Failures  int
	Rate, Low, High  float64 // failure rate per seed and its 95% interval (per root with -explore)
	FirstFailure     int     // seeds run up to and including the first failure (0: none)
	CPUToFirst       float64 // seconds of seed runs up to the first failure
	Reached          float64 // share of seeds that reached the precondition (-1: no marker)
	FirstError       string
	Roots            int     // distinct root seeds among the failures (runs forked from one root aren't independent)
	RootsRun         int     // distinct root seeds run
	Partial          bool    // fewer runs were recorded than asked for
	Signatures       int     // distinct failure signatures (dsttest.Signature): probably distinct bugs
	Wall             float64 // the cell's wall-clock seconds
	HeldOut          bool
	ExpectedFailures bool             // false for the baseline
	Features         map[string]split // per workload feature (Harness.Feature)
}

func main() {
	cfgPath := flag.String("config", "dstbench.json", "the target's benchmark config")
	seeds := flag.Int("seeds", 300, "seeds per cell")
	first := flag.String("first", "1", `first seed of every sweep (a number, or "random")`)
	heldOut := flag.Bool("held-out", false, "also run the held-out bugs")
	only := flag.String("bug", "", "run only this bug")
	onlyTest := flag.String("test", "", "run only this sweep")
	noBaseline := flag.Bool("no-baseline", false, "skip the baseline")
	out := flag.String("out", "", "also write the cells as JSON to this file")
	explore := flag.Bool("explore", false, "run each cell as guided exploration (-dst.explore) of -seeds runs, not a sweep")
	flag.Parse()

	fwd, err := dstArgs()
	if err != nil {
		fatal(err)
	}

	data, err := os.ReadFile(*cfgPath)
	if err != nil {
		fatal(err)
	}
	var cfg config
	if err := json.Unmarshal(data, &cfg); err != nil {
		fatal(fmt.Errorf("%s: %w", *cfgPath, err))
	}
	dir := filepath.Dir(*cfgPath)
	if *first == "random" {
		*first = fmt.Sprint(1 + time.Now().UnixNano()%(1<<53))
		fmt.Printf("first seed %s\n", *first)
	}

	var cells []cell
	run := func(bugName, test, reached string, held, expect bool) {
		if *onlyTest != "" && test != *onlyTest {
			return
		}
		c, err := measure(dir, cfg, bugName, test, reached, *seeds, *first, *explore, fwd)
		if err != nil {
			fatal(fmt.Errorf("%s under %s: %w", orBaseline(bugName), test, err))
		}
		c.HeldOut, c.ExpectedFailures = held, expect
		cells = append(cells, c)
		fmt.Fprintf(os.Stderr, "  %-30s %-28s %4d/%d failed (%.1fs)\n", orBaseline(bugName), test, c.Failures, c.Seeds, c.Wall)
	}
	if !*noBaseline && *only == "" {
		for _, t := range cfg.Baseline {
			run("", t, "", false, false)
		}
	}
	for _, b := range cfg.Bugs {
		if (*only != "" && b.Name != *only) || (b.HeldOut && !*heldOut && *only != b.Name) {
			continue
		}
		for _, t := range b.Tests {
			run(b.Name, t, b.Reached, b.HeldOut, true)
		}
	}
	ok := report(cells, *seeds)
	if *out != "" {
		b, _ := json.MarshalIndent(cells, "", "  ")
		if err := os.WriteFile(*out, b, 0o644); err != nil {
			fatal(err)
		}
	}
	if !ok {
		os.Exit(1)
	}
}

func orBaseline(name string) string {
	if name == "" {
		return "(baseline: no bug)"
	}
	return name
}

// dstForward is the -dst.* flags that make sense for every cell's sweep:
// set on dstbench, they are forwarded to the go test children as set.
var dstForward = map[string]bool{
	"dst.parallel":      true,
	"dst.strict":        true,
	"dst.budget":        true,
	"dst.exploreby":     true,
	"dst.bundle":        true,
	"dst.freshpools":    true,
	"dst.leaks":         true,
	"dst.leaksatexit":   true,
	"dst.useafterclose": true,
	"dst.lockdep":       true,
	"dst.lockdepmax":    true,
}

// dstWhyNot is why a -dst.* flag set on dstbench isn't forwarded: the
// flag is dstbench's own call to make, or replays a single run.
var dstWhyNot = map[string]string{
	"dst.keepgoing":   "dstbench sets it: a cell needs every seed, not the first failures",
	"dst.corpus":      "dstbench sets -dst.corpus=false: a cell measures fresh seeds, not corpus replays",
	"dst.save":        "dstbench doesn't save: its failures are bugs it re-inserted, not corpus entries",
	"dst.json":        "dstbench sets it: a cell's records go to its own file",
	"dst.seeds":       "use dstbench's -seeds",
	"dst.first":       "use dstbench's -first",
	"dst.explore":     "use dstbench's -explore (and -seeds for the runs)",
	"dst.race":        "race detection needs a -race build, which dstbench's cells aren't: run a race sweep with go test -race -dst.race in the target",
	"dst.seed":        "a cell is a sweep; replay one seed with go test in the target",
	"dst.path":        "a cell is a sweep; replay one path with go test in the target",
	"dst.v":           "the event log is for one seed or path: replay it with go test in the target",
	"dst.breakat":     "the debugger stop is for one seed or path: replay it with go test in the target",
	"dst.momentsfrom": "the debugger stop is for one seed or path: dst debug BUNDLE MOMENT runs it",
	"dst.from":        "the debugger stop is for one seed or path: dst debug BUNDLE MOMENT runs it",
	"dst.at":          "the state at a step is for one seed or path: dst explain BUNDLE MOMENT runs it",
	"dst.athash":      "the state at a step is for one seed or path: dst explain BUNDLE MOMENT runs it",
	"dst.why":         "the search for when a failure became certain is for one failing seed: dst why BUNDLE runs it",
	"dst.inprocess":   "debugging a sweep in one process: run go test in the target",
	"dst.run":         "a cell is a sweep of its own test; picking one of a test's calls is for replaying a single run with go test in the target",
	"dst.shard":       "a cell measures every seed it asks for; slicing them across shards would leave cells short",
}

// dstArgs is the -dst.* flags the user set, as arguments for the go test
// children (importing dsttest registered them on dstbench's own flag set,
// which is why -h shows them). A flag that would mean nothing to a cell —
// one dstbench sets itself, or one for replaying a single run — is
// rejected, naming the flag, rather than silently dropped.
func dstArgs() ([]string, error) {
	var fwd []string
	var err error
	flag.Visit(func(f *flag.Flag) {
		if !strings.HasPrefix(f.Name, "dst.") {
			return
		}
		switch {
		case dstForward[f.Name]:
			fwd = append(fwd, "-"+f.Name+"="+f.Value.String())
		case dstWhyNot[f.Name] != "":
			err = errors.Join(err, fmt.Errorf("-%s is dropped by dstbench (%s)", f.Name, dstWhyNot[f.Name]))
		default:
			err = errors.Join(err, fmt.Errorf("-%s is unknown to dstbench (the kit and dstbench differ in version?)", f.Name))
		}
	})
	sort.Strings(fwd)
	return fwd, err
}

// measure runs one sweep with one bug re-inserted (none for ""), fwd the
// user's -dst.* flags (dstArgs).
func measure(dir string, cfg config, bugName, test, reached string, seeds int, first string, explore bool, fwd []string) (cell, error) {
	tmp, err := os.CreateTemp("", "dstbench-*.jsonl")
	if err != nil {
		return cell{}, err
	}
	tmp.Close()
	defer os.Remove(tmp.Name())
	args := []string{"test", "-count=1", "-timeout=2h", "-run", "^" + test + "$"}
	if cfg.Tags != "" {
		args = append(args, "-tags", cfg.Tags)
	}
	args = append(args, cfg.Package, "-dst.keepgoing", "-dst.corpus=false", "-dst.json="+tmp.Name(),
		fmt.Sprintf("-dst.seeds=%d", seeds), "-dst.first="+first)
	args = append(args, fwd...)
	if explore {
		args = append(args, fmt.Sprintf("-dst.explore=%d", seeds))
	}
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), cfg.Env+"="+bugName)
	var outBuf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &outBuf, &outBuf
	start := time.Now()
	runErr := cmd.Run() // a failing sweep exits non-zero: the records say why
	wall := time.Since(start).Seconds()

	f, err := os.Open(tmp.Name())
	if err != nil {
		return cell{}, err
	}
	defer f.Close()
	recs, err := parseRecords(f)
	if err != nil {
		return cell{}, err
	}
	if len(recs) == 0 {
		tail := outBuf.String()
		if len(tail) > 3000 {
			tail = tail[len(tail)-3000:]
		}
		return cell{}, fmt.Errorf("no seed records (%v):\n%s", runErr, tail)
	}
	return summarize(bugName, test, reached, recs, wall, seeds, explore, runErr)
}

// summarize makes a cell of a sweep's records: seeds runs asked for, runErr
// the go test command's error.
func summarize(bugName, test, reached string, recs []record, wall float64, seeds int, explore bool, runErr error) (cell, error) {
	sort.Slice(recs, func(i, j int) bool { return recs[i].Index < recs[j].Index })
	c := cell{Bug: bugName, Test: test, Seeds: len(recs), Wall: wall, Reached: -1, Partial: len(recs) < seeds}
	reachedN := 0
	cpu := 0.0
	sigs := map[string]bool{}
	for i, r := range recs {
		cpu += float64(r.WallNS) / 1e9
		if r.Failed {
			c.Failures++
			sigs[dsttest.Signature(errors.New(r.Error))] = true
			if c.FirstFailure == 0 {
				c.FirstFailure, c.CPUToFirst, c.FirstError = i+1, cpu, r.Error
			}
		}
		if reached != "" && r.Coverage[reached] > 0 {
			reachedN++
		}
	}
	// Features are per root seed: count each root once, failed if any of
	// its runs failed (a sweep has one run per root).
	type rootInfo struct {
		failed   bool
		features map[string]bool
	}
	roots := map[string]*rootInfo{}
	var order []string
	for _, r := range recs {
		root := strings.SplitN(r.Path, "/", 2)[0]
		if root == "" {
			root = fmt.Sprint(r.Seed)
		}
		ri := roots[root]
		if ri == nil {
			ri = &rootInfo{features: r.Features}
			roots[root] = ri
			order = append(order, root)
		}
		ri.failed = ri.failed || r.Failed
	}
	c.Signatures = len(sigs)
	for _, root := range order {
		r := roots[root]
		if r.failed {
			c.Roots++
		}
		for f, on := range r.features {
			if c.Features == nil {
				c.Features = map[string]split{}
			}
			sp := c.Features[f]
			if on {
				sp.On++
				if r.failed {
					sp.FailOn++
				}
			} else {
				sp.Off++
				if r.failed {
					sp.FailOff++
				}
			}
			c.Features[f] = sp
		}
	}
	if reached != "" {
		c.Reached = float64(reachedN) / float64(len(recs))
	}
	c.RootsRun = len(order)
	if runErr != nil && c.Failures == 0 {
		return cell{}, fmt.Errorf("the sweep failed with no failing run (a build error, a crash or a timeout?): %v", runErr)
	}
	c.Rate = float64(c.Failures) / float64(c.Seeds)
	c.Low, c.High = wilson(c.Failures, c.Seeds)
	if explore { // runs forked from one root aren't independent: count roots
		c.Rate = float64(c.Roots) / float64(c.RootsRun)
		c.Low, c.High = wilson(c.Roots, c.RootsRun)
	}
	return c, nil
}

// wilson is the 95% Wilson score interval for k successes in n trials.
func wilson(k, n int) (float64, float64) {
	if n == 0 {
		return 0, 1
	}
	const z = 1.96
	p, nf := float64(k)/float64(n), float64(n)
	d := 1 + z*z/nf
	mid := (p + z*z/(2*nf)) / d
	half := z * math.Sqrt(p*(1-p)/nf+z*z/(4*nf*nf)) / d
	return math.Max(0, mid-half), math.Min(1, mid+half)
}

// report prints the cells and reports whether they are sound: no baseline
// failed and no cell is partial.
func report(cells []cell, seeds int) bool {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "bug\tsweep\tfailed\trate per run (95%)\tfailing roots\tkinds\tfirst failure\tCPU to first\treached\t")
	found, total, bad, partial := 0, 0, 0, 0
	for _, c := range cells {
		name := orBaseline(c.Bug)
		if c.HeldOut {
			name += " (held out)"
		}
		ff, cpu := "never", "-"
		if c.FirstFailure > 0 {
			ff, cpu = fmt.Sprintf("run #%d", c.FirstFailure), fmt.Sprintf("%.1fs", c.CPUToFirst)
		}
		reached := "-"
		if c.Reached >= 0 {
			reached = fmt.Sprintf("%.0f%%", 100*c.Reached)
		}
		fmt.Fprintf(w, "%s\t%s\t%d/%d\t%.1f%% [%.1f, %.1f]\t%d\t%d\t%s\t%s\t%s\t\n", name, c.Test, c.Failures, c.Seeds,
			100*c.Rate, 100*c.Low, 100*c.High, c.Roots, c.Signatures, ff, cpu, reached)
		if !c.ExpectedFailures && c.Failures > 0 {
			bad++
		}
		if c.Partial {
			partial++
		}
	}
	w.Flush()
	// Features that change a bug's rate a lot: one that hides a bug needs
	// the seeds without it; one that exposes it, a larger share of seeds.
	var notes []string
	for _, c := range cells {
		for _, f := range sortedKeys(c.Features) {
			sp := c.Features[f]
			if sp.On == 0 || sp.Off == 0 {
				continue
			}
			on, off := float64(sp.FailOn)/float64(sp.On), float64(sp.FailOff)/float64(sp.Off)
			lo, hi := math.Min(on, off), math.Max(on, off)
			if hi >= 3*lo && significant(sp) { // 3x either way, and not chance
				notes = append(notes, fmt.Sprintf("  %s under %s: with %s on %d/%d failed, off %d/%d",
					orBaseline(c.Bug), c.Test, f, sp.FailOn, sp.On, sp.FailOff, sp.Off))
			}
		}
	}
	if len(notes) > 0 {
		fmt.Println("\nworkload features that change a bug's rate 3x or more (p < 0.01):")
		fmt.Println(strings.Join(notes, "\n"))
	}
	byBug := map[string]bool{}
	for _, c := range cells {
		if c.ExpectedFailures {
			if _, ok := byBug[c.Bug]; !ok {
				byBug[c.Bug] = false
				total++
			}
			if c.Failures > 0 && !byBug[c.Bug] {
				byBug[c.Bug] = true
				found++
			}
		}
	}
	fmt.Printf("\nfound %d of %d bugs in %d seeds per sweep", found, total, seeds)
	if bad > 0 {
		fmt.Printf("; the baseline FAILED in %d sweeps (a false positive or an unfixed bug)", bad)
	}
	fmt.Println()
	var missed []string
	for b, ok := range byBug {
		if !ok {
			missed = append(missed, b)
		}
	}
	sort.Strings(missed)
	if len(missed) > 0 {
		fmt.Printf("never found: %s\n", strings.Join(missed, ", "))
	}
	if partial > 0 {
		fmt.Printf("PARTIAL: %d cells recorded fewer runs than asked for; their numbers are incomplete\n", partial)
	}
	return bad == 0 && partial == 0
}

// significant reports whether a feature's on and off failure rates differ
// by more than chance: a two-proportion z test at p < 0.01 (|z| > 2.58).
func significant(sp split) bool {
	n1, n2 := float64(sp.On), float64(sp.Off)
	p := float64(sp.FailOn+sp.FailOff) / (n1 + n2)
	se := math.Sqrt(p * (1 - p) * (1/n1 + 1/n2))
	if se == 0 {
		return false
	}
	return math.Abs(float64(sp.FailOn)/n1-float64(sp.FailOff)/n2)/se > 2.58
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "dstbench:", err)
	os.Exit(1)
}

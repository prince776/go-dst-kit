package dsttest

import (
	"cmp"
	"flag"
	"maps"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

var (
	flagExplore   = flag.Int("dst.explore", 0, "explore with this many guided runs instead of sweeping seeds (see Explore)")
	flagExploreBy = flag.String("dst.exploreby", "", `what exploration steers by: a comma-separated set of "markers", "order", "pairs", "states" and "progress" (default all)`)
)

// Explore is guided exploration: instead of only fresh seeds, a share of
// runs continue from where some run first did something rare, with fresh
// randomness from there (a fork). A state the sweep rarely gets to is one
// a fresh seed would have to reach again to try what can happen next;
// going on from it many times tries that directly (Antithesis treats
// sometimes-assertions as checkpoints the same way; AFL keeps inputs that
// reach new coverage).
//
// What counts as rare is a feature of a run, by Explore.By:
//   - "markers": a marker reached (Sometimes, Mark). Forks go just after its first
//     hit (a marker anchor: stable as code changes).
//   - "order": two markers first reached one after the other, a then b.
//     Forks go just after b's first hit.
//   - "states": an abstract state the test reports (Harness.State), such as
//     a cluster's roles and configurations. Forks go just after the step a
//     run first reached it (a step anchor).
//   - "progress": a level of a progress quantity's high-water mark
//     (Harness.Progress): a run that pushed a quantity higher than before.
//     Forks go just after the step it first reached the level.
//   - "pairs": an interleaving pair (Result.firstPairs): one goroutine
//     handing off at one code site and the next resuming at another, an
//     ordering of the program's goroutines. Forks go just after the step
//     it first ran (a step anchor).
//
// Runs go in generations of Explore.Batch: each generation's paths are
// chosen from the results of the earlier ones only, so an exploration
// replays from its options alone, whatever the parallelism, and every run
// in it is a path that replays on its own. A run is a fresh seed with
// probability Explore.Fresh; otherwise a class of feature is drawn, progress
// first (weight 4), then states (2), then markers, order and pairs (1),
// among the classes with a feature open (moonpool's priority: progress over
// state novelty over coverage), and within it a feature with weight
// 1/(runs that had it), AFLFast's power schedule, among features forked
// from fewer than Explore.Budget times, and the run forks one of the first
// few runs that had it after their own last fork, from distinct root
// seeds (except for progress levels, where a lineage climbing level by
// level is the point). Fault-point firings are coverage only. Forks keep
// the root seed's fault mix and features; a share of them (Explore.Strike)
// strike, injecting a fault just after the fork (Fork.Strike: Legolas's
// faults aimed at states), so exploration doesn't dig into
// one root for long: a root is forked at most Explore.RootBudget times
// without result. A fork that reached something no earlier run had
// refunds its use, and one that climbed a progress level renews the
// root's budget (a climb may cost several barren forks per level). A run
// that fails the way an earlier one did (dsttest.Signature) closes its
// root: its forks would keep re-finding the same bug.
//
// It runs opts.Explore.Runs runs (default opts.Seeds) and reports as Sweep
// does, Results in run order. Like Sweep it runs opts as written but for
// -dst.explore and -dst.exploreby ([seed-flags-shape-run]).
func Explore(t testing.TB, opts Options, setup func(h *Harness)) Report {
	t.Helper()
	k, skip := beginCall(t, "Explore")
	if skip {
		return Report{}
	}
	opts.call = k
	keptOwnSeeds(t, "Explore", opts)
	r := newRunner(t, opts, setup)
	defer r.Close()
	if r.skip {
		return r.replayed()
	}
	rep := r.explore()
	r.surface(rep, true)
	return r.done(rep)
}

func (r *runner) explore() Report {
	opts := r.opts
	start := time.Now()
	n := opts.Explore.Runs
	if n <= 0 {
		n = opts.Seeds
	}
	// Under Bazel's shards each shard explores on its own: its share of
	// the runs, from fresh seeds of its own residue class, steered by its
	// own findings (a guided search can't be cut into disjoint pieces by
	// index; it can be run as several independent ones).
	n = r.shard.count(n)
	by := map[string]bool{}
	for _, k := range opts.Explore.By {
		by[strings.TrimSpace(k)] = true
	}
	opts.recordPairs = by["pairs"]
	rng := rand.New(rand.NewPCG(opts.FirstSeed, 0xe9a10e+uint64(r.shard.Index)))
	type carrier struct {
		path Path
		fork Fork   // where to fork it (Seed unset)
		at   uint64 // the step it reached the feature at
	}
	rootUses := map[uint64]int{}  // forks of each root seed that found nothing new
	failSigs := map[string]bool{} // the failures (by Signature) runs have had
	rootOpen := func(c carrier) bool { return rootUses[c.path.Seed] < opts.Explore.RootBudget }
	type feature struct {
		reached int       // runs that had it
		uses    int       // runs forked from it
		from    []carrier // the first few runs that had it after their last fork
	}
	feats := map[string]*feature{}
	step := uint64(max(r.shard.Total, 1))
	if err := seedRange(opts.FirstSeed+uint64(r.shard.Index), n, step); err != nil { // at most n fresh seeds
		r.t.Fatalf("%v", err)
	}
	nextSeed := opts.FirstSeed + uint64(r.shard.Index)
	fresh := func() Path { p := Path{Seed: nextSeed}; nextSeed += step; return p }
	open := func(f *feature) bool {
		return f.uses < opts.Explore.Budget && slices.ContainsFunc(f.from, rootOpen)
	}

	var results []Result
	var divs []*Divergence
	for gen := 0; len(results) < n; gen++ {
		batch := make([]Path, min(opts.Explore.Batch, n-len(results)))
		via := make([]string, len(batch)) // the feature each fork was drawn for
		names := slices.Sorted(mapsKeys(feats))
		for i := range batch {
			if gen == 0 || rng.Float64() < opts.Explore.Fresh {
				batch[i] = fresh()
				continue
			}
			// Draw a class (by priority, among those with a feature open),
			// then a feature in it: weight 1/reached, under budget.
			var classW [3]float64
			for _, name := range names {
				if open(feats[name]) {
					classW[featureClass(name)] = classWeight[featureClass(name)]
				}
			}
			cw := classW[0] + classW[1] + classW[2]
			if cw == 0 {
				batch[i] = fresh()
				continue
			}
			cls, y := 0, rng.Float64()*cw
			for cls < 2 && y >= classW[cls] {
				y -= classW[cls]
				cls++
			}
			total := 0.0
			for _, name := range names {
				if f := feats[name]; open(f) && featureClass(name) == cls {
					total += 1 / float64(f.reached)
				}
			}
			x := rng.Float64() * total
			for _, name := range names {
				f := feats[name]
				if !open(f) || featureClass(name) != cls {
					continue
				}
				if x -= 1 / float64(f.reached); x < 0 {
					f.uses++
					var from []carrier
					for _, c := range f.from {
						if rootOpen(c) {
							from = append(from, c)
						}
					}
					c := from[rng.IntN(len(from))]
					rootUses[c.path.Seed]++ // refunded if it finds something new
					fk := c.fork
					fk.Seed = rng.Uint64()>>1 + 1
					fk.Strike = rng.Float64() < opts.Explore.Strike
					batch[i] = c.path.Then(fk)
					via[i] = name
					break
				}
			}
			if batch[i].Seed == 0 { // rounding at the end of the walk
				batch[i] = fresh()
			}
		}
		checks := 0
		if gen == 0 {
			checks = opts.DeterminismChecks
		}
		rs, ds := r.runAll(batch, checks, opts.recordPairs)
		stop := false
		for i, r := range rs {
			if r.Seed == 0 {
				continue
			}
			r.via = viaString(via[i])
			results, divs = append(results, r), append(divs, ds[i])
			if r.Err != nil {
				stop = !opts.KeepGoing
			}
			last := uint64(0)
			if k := len(r.forkSteps); k > 0 {
				last = r.forkSteps[k-1]
			}
			novel := false
			note := func(name string, at uint64, fk Fork) {
				f := feats[name]
				if f == nil {
					f = &feature{}
					feats[name] = f
					novel = true
				}
				f.reached++
				// Keep a few runs that had it after their own last fork (a
				// fork applies only after the earlier ones) with forks to
				// spare: forks pick among them, so they don't all descend
				// from one root. Carriers from distinct roots, except
				// progress levels: a lineage climbing level by level is the
				// point of them. Once there are enough, a run that reached
				// it earlier replaces the latest: it leaves its forks the
				// most of the run (Go-Explore keeps a cell's best exemplar;
				// a late first arrival may be doomed).
				if at > last && len(r.Path.Forks) < maxForks &&
					(featureClass(name) == 0 || !slices.ContainsFunc(f.from, func(c carrier) bool { return c.path.Seed == r.Path.Seed })) {
					c := carrier{r.Path, fk, at}
					if len(f.from) < carriers {
						f.from = append(f.from, c)
					} else if late := slices.IndexFunc(f.from, func(x carrier) bool {
						return x.at == slices.MaxFunc(f.from, func(a, b carrier) int { return cmp.Compare(a.at, b.at) }).at
					}); at < f.from[late].at {
						f.from[late] = c
					}
				}
			}
			for _, ft := range runFeatures(r, by) {
				note(ft.name, ft.at, ft.fork)
			}
			// A fork that climbed (a progress level first reached after its
			// fork point) renews its root's budget: each level of a climb
			// may cost several barren forks. One that found any other
			// feature new refunds its own use.
			climbed := false
			for _, at := range r.firstProgress {
				climbed = climbed || at > last
			}
			// A failure of a kind already found finds nothing: its root's
			// forks would keep re-finding it, so the root closes. A new
			// kind is new.
			if r.Err != nil {
				sig := Signature(r.Err)
				if failSigs[sig] {
					rootUses[r.Path.Seed] = opts.Explore.RootBudget
					continue
				}
				failSigs[sig] = true
				novel = true
			}
			switch {
			case len(r.Path.Forks) == 0:
			case climbed:
				rootUses[r.Path.Seed] = 0
			case novel:
				rootUses[r.Path.Seed]--
			}
		}
		if stop || r.cut {
			break
		}
	}
	rep := aggregate(opts, results, divs)
	if r.shard.on() || rep.Runs == 1 {
		rep.NeverHappened = dropUnsure(rep.NeverHappened)
	}
	rep.Wall = time.Since(start)
	if r.cut && rep.Runs < n && (len(r.unfinished) > 0 || !(len(rep.Failed) > 0 && !opts.KeepGoing)) {
		rep.NotRun = n - rep.Runs
		r.t.Errorf("%s%s", cutNote(rep.Runs, n, 0, r.deadline), r.unfinishedNote())
	}
	return rep
}

// Feature classes, in priority order, and their draw weights.
var classWeight = [3]float64{4, 2, 1}

// viaString is a feature's name as a Result's via shows it: the internal
// NUL separators become words.
func viaString(name string) string {
	switch {
	case strings.HasPrefix(name, "o:"):
		return strings.Replace(name, "\x00", " then ", 1)
	case strings.HasPrefix(name, "g:"):
		if i := strings.LastIndexByte(name, 0); i >= 0 {
			return name[:i] + " at level " + name[i+1:]
		}
	}
	return name
}

// featureClass is a feature's class: 0 progress, 1 states, 2 the rest.
func featureClass(name string) int {
	switch {
	case strings.HasPrefix(name, "g:"):
		return 0
	case strings.HasPrefix(name, "s:"):
		return 1
	}
	return 2
}

type runFeature struct {
	name string
	at   uint64 // the step it first happened
	fork Fork   // where to fork to go on from it
}

// runFeatures is what a run did that exploration steers by, in a fixed
// order.
func runFeatures(r Result, by map[string]bool) []runFeature {
	var out []runFeature
	marks := slices.Sorted(mapsKeys(r.firstMarks))
	if by["markers"] {
		for _, m := range marks {
			out = append(out, runFeature{"m:" + m, r.firstMarks[m], Fork{Marker: m, N: 1}})
		}
	}
	if by["order"] && len(marks) > 1 {
		// Markers in the order first reached (ties by name).
		byStep := slices.Clone(marks)
		slices.SortStableFunc(byStep, func(a, b string) int { return cmp.Compare(r.firstMarks[a], r.firstMarks[b]) })
		for i := 1; i < len(byStep); i++ {
			a, b := byStep[i-1], byStep[i]
			out = append(out, runFeature{"o:" + a + "\x00" + b, r.firstMarks[b], Fork{Marker: b, N: 1}})
		}
	}
	if by["states"] {
		for _, k := range slices.Sorted(maps.Keys(r.firstStates)) {
			at := r.firstStates[k]
			out = append(out, runFeature{"s:" + strconv.FormatUint(k, 16), at, Fork{Step: at}})
		}
	}
	if by["progress"] {
		levels := slices.SortedFunc(maps.Keys(r.firstProgress), func(a, b levelMark) int { return cmp.Compare(a.key(), b.key()) })
		for _, k := range levels {
			at := r.firstProgress[k]
			out = append(out, runFeature{"g:" + k.key(), at, Fork{Step: at}})
		}
	}
	if by["pairs"] {
		for _, p := range slices.Sorted(maps.Keys(r.firstPairs)) {
			at := r.firstPairs[p]
			out = append(out, runFeature{"p:" + strconv.FormatUint(p, 16), at, Fork{Step: at}})
		}
	}
	return out
}

const (
	// maxForks bounds a path's forks, so exploration doesn't only dig deeper.
	maxForks = 8
	// carriers is how many runs that reached a marker forks choose among.
	carriers = 8
)

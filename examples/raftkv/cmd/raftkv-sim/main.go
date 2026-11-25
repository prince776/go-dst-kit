// Command raftkv-sim runs the raftkv cluster under deterministic
// simulation: sweeps of seeds, replay of one seed, and determinism checks.
//
//	raftkv-sim                           # sweep 100 seeds from a random start
//	raftkv-sim -seeds 1000 -start 42     # sweep seeds 42..1041
//	raftkv-sim -seed 1234 -v             # replay one seed with a full event log
//	raftkv-sim -seed 1234 -determinism   # run it twice and compare fingerprints
//	raftkv-sim -bug local-reads          # plant a known bug, watch it get caught
//
// Run it from the examples module: go run ./raftkv/cmd/raftkv-sim.
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit"
	"github.com/prince776/go-dst-kit/examples/raftkv/clustersim"
)

func main() {
	seed := flag.Uint64("seed", 0, "replay exactly this seed")
	start := flag.Uint64("start", 0, "first seed of a sweep (default: random)")
	seeds := flag.Int("seeds", 100, "number of seeds to sweep")
	verbose := flag.Bool("v", false, "log every simulation event (with -seed)")
	determinism := flag.Bool("determinism", false, "run every seed twice and compare fingerprints")
	bugs := flag.String("bug", "", "comma-separated known bugs to enable: local-reads, ack-before-commit, no-fsync, send-before-persist")
	par := flag.Int("j", 0, "seeds run in parallel (default: number of CPUs)")
	keepGoing := flag.Bool("keep-going", false, "don't stop the sweep at the first failure")
	flag.Parse()

	b, err := clustersim.ParseBugs(*bugs)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	tweak := func(o *clustersim.Options) { o.Bugs = b }
	replayCmd := func(s uint64) string {
		cmd := fmt.Sprintf("go run ./raftkv/cmd/raftkv-sim -seed %d", s)
		if *bugs != "" {
			cmd += " -bug " + *bugs
		}
		return cmd
	}

	single := false
	flag.Visit(func(f *flag.Flag) { single = single || f.Name == "seed" })
	if single {
		os.Exit(replay(*seed, tweak, *verbose, *determinism))
	}

	if *start == 0 {
		*start = uint64(time.Now().UnixNano())
	}
	fmt.Printf("sweeping %d seeds from %d (bugs: %q)\n", *seeds, *start, *bugs)
	rep := dstkit.Sweep(clustersim.Run(tweak), dstkit.SweepOptions{
		Start: *start, Count: *seeds, Parallel: *par,
		FailFast: !*keepGoing, CheckDeterminism: *determinism,
		OnOutcome: func(o dstkit.Outcome, d *dstkit.Divergence) {
			if o.Err != nil {
				fmt.Printf("FAIL seed=%d: %s\n  replay: %s\n", o.Seed, firstLine(o.Err), replayCmd(o.Seed))
			}
			if d != nil {
				fmt.Printf("NONDETERMINISTIC: %v\n  replay: %s -determinism\n", d, replayCmd(o.Seed))
			}
		},
	})
	fmt.Printf("\n%d seeds, %d failed, %d nondeterministic, %d inconclusive\n",
		rep.Runs, len(rep.Failed), len(rep.Nondeterministic), rep.Inconclusive)
	fmt.Printf("simulated %v in %v (%.0fx), %d events\n",
		rep.SimTime.Round(time.Second), rep.Wall.Round(time.Millisecond), rep.Speedup(), rep.Steps)
	fmt.Printf("coverage, summed over seeds (! never reached, + not in the expected list):\n%s",
		rep.Coverage.Report(clustersim.CoverageSites))
	if !rep.OK() {
		os.Exit(1)
	}
}

func replay(seed uint64, tweak func(*clustersim.Options), verbose, determinism bool) int {
	o := clustersim.DefaultOptions(seed)
	tweak(&o)
	sm := clustersim.New(seed, &o)
	fmt.Printf("seed %d\n%s", seed, o)
	if verbose {
		sm.Logf = func(f string, a ...any) { fmt.Printf(f+"\n", a...) }
	}
	t0 := time.Now()
	out := sm.Run()
	status := "PASS"
	if out.Err != nil {
		status = "FAIL"
	}
	fmt.Printf("%s seed=%d sim=%v wall=%v steps=%d %s fingerprint=%016x\n",
		status, seed, out.SimTime.Round(time.Millisecond), time.Since(t0).Round(time.Millisecond),
		out.Steps, sm.Ops, out.Fingerprint)
	if out.Err != nil {
		fmt.Printf("error: %v\n", out.Err)
	}
	if out.Detail != "" {
		fmt.Printf("%s\n", out.Detail)
	}
	code := 0
	if out.Err != nil {
		code = 1
	}
	if determinism {
		if _, d := dstkit.CheckDeterminism(clustersim.Run(tweak), seed); d != nil {
			fmt.Println(d)
			return 1
		}
		fmt.Printf("deterministic: both runs fingerprint %016x over %d steps\n", out.Fingerprint, out.Steps)
	}
	return code
}

func firstLine(err error) string {
	s, _, _ := strings.Cut(err.Error(), "\n")
	return s
}

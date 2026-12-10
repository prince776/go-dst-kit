//go:build race

package dst_test

// The race spike (step 3): callbacks between steps (an Always check, a
// State or Progress function: simworld's AfterStep) under the switch. By
// default they don't run; DST_RACESIM_CHECKS=1 runs them on the sink, a
// goroutine that takes every task's clock first and never gives its own
// back; DST_RACESIM_NOSINK=1 runs them on the loop. Each case runs in a
// child process per mode, with the detector's own deduplication off
// (suppress_equal_stacks=0, suppress_equal_addresses=0), so the number of
// reports is the number of races the detector found and paid a stack
// restore for.
//
// Run: go test -race -run '^TestRaceSink$' -v ./dst

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/racereport"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

type sinkCase struct {
	name string
	prog func(w *dst.World, b *[4]int)
	// racy: the two tasks race with each other (the check aside).
	racy bool
}

var sinkCases = []sinkCase{
	// Each task writes its own word once, then only the check reads it.
	{"write-once", func(w *dst.World, b *[4]int) {
		wait2(w, func() {
			b[0] = 1
			for range 10 {
				w.Sleep(time.Millisecond)
			}
		}, func() {
			b[1] = 1
			for range 10 {
				w.Sleep(time.Millisecond)
			}
		})
	}, false},
	// Each task rewrites its own word between checks.
	{"rewrite", func(w *dst.World, b *[4]int) {
		wait2(w, func() {
			for i := range 10 {
				b[0] = i
				w.Sleep(time.Millisecond)
			}
		}, func() {
			for i := range 10 {
				b[1] = i
				w.Sleep(time.Millisecond)
			}
		})
	}, false},
	// The tasks race on one word, with a check reading it between their
	// steps: the sink must not order one after the other.
	{"racy", func(w *dst.World, b *[4]int) {
		wait2(w, func() {
			b[2] = 1
			w.Sleep(time.Millisecond)
		}, func() {
			w.Sleep(2 * time.Millisecond)
			b[2] = 2
		})
	}, true},
}

const sinkCaseEnv = "DST_SINKCASE"

// sinkCheck is the check: it reads every word, every step.
//
//go:noinline
func sinkCheck(b *[4]int) int { return b[0] + b[1] + b[2] }

// What it pins (Go 1.25's race runtime):
//   - with no check (the default under the switch), the safe programs are
//     quiet and the racy one is reported;
//   - a check that reads the program's words, on the loop or on the sink,
//     makes the detector find races on them (each alternation of a task's
//     write and the check's read), and the sink's are no fewer: an
//     observer ordered after the tasks' writes (it took their clocks) but
//     not before their later writes (it never gives its clock back) only
//     moves the race to the later write. Ordering it both ways would order
//     every step before a check before every step after it (happens-before
//     is transitive), which hides every race;
//   - and the detector forgets a word's earlier accesses once it reports
//     a race on it, so the tasks' race on a word the check reads goes
//     unreported: why checks are off under the switch by default.
//
// Fails if: the default reports a race in a safe program or misses the
// racy one; the filter keeps a report on the sink's access; or the
// detector stops forgetting (the racy case caught with a check), which
// would let checks run under the switch again.
func TestRaceSink(t *testing.T) {
	if spec := os.Getenv(sinkCaseEnv); spec != "" {
		runSinkCase(spec)
		return
	}
	dir := t.TempDir()
	ru := racereport.Rules{Kit: "github.com/prince776/go-dst-kit", KeepHarness: true}
	counts := map[string]int{}
	for _, c := range sinkCases {
		for _, mode := range []string{"nocheck", "loop", "sink"} {
			sink := mode == "sink"
			checkSide, taskTask, keptCheck := 0, 0, 0
			for _, seed := range []uint64{1, 2, 3} {
				base := filepath.Join(dir, fmt.Sprintf("%s-%s-%d", c.name, mode, seed))
				cmd := exec.Command(os.Args[0], "-test.run=^TestRaceSink$", "-test.count=1")
				cmd.Env = append(os.Environ(), sinkCaseEnv+"="+c.name+"@"+fmt.Sprint(seed), "DST_RACESIM=1",
					"GORACE=log_path="+base+" halt_on_error=0 history_size=7 suppress_equal_stacks=0 suppress_equal_addresses=0")
				switch mode {
				case "loop":
					cmd.Env = append(cmd.Env, "DST_RACESIM_NOSINK=1")
				case "sink":
					cmd.Env = append(cmd.Env, "DST_RACESIM_CHECKS=1")
				}
				out, _ := cmd.CombinedOutput()
				if strings.Contains(string(out), "SINKCASE-ERR") {
					t.Fatalf("%s: %s", c.name, out)
				}
				files, _ := filepath.Glob(base + ".*")
				for _, f := range files {
					b, _ := os.ReadFile(f)
					for _, r := range racereport.Parse(string(b)) {
						if r.Err != nil {
							t.Fatalf("%s: %v", c.name, r.Err)
						}
						inCheck := strings.Contains(r.Text, "dst_test.sinkCheck")
						v := ru.Classify(r)
						if !inCheck && strings.HasSuffix(v.Sides[0].Frame.File, "racesink_race_test.go") && strings.HasSuffix(v.Sides[1].Frame.File, "racesink_race_test.go") {
							taskTask++
						}
						if inCheck {
							checkSide++
							if ru.Classify(r).Keep && sink {
								keptCheck++
								t.Errorf("%s: a report on the sink's access kept:\n%s", c.name, r.Text)
							}
						}
					}
				}
			}
			t.Logf("%-10s %-8s reports with the check's access: %3d; task vs task: %d", c.name, mode, checkSide, taskTask)
			counts[c.name+"/"+mode] = checkSide
			switch {
			case mode == "nocheck" && c.racy && taskTask == 0:
				t.Errorf("%s: the tasks' race went unreported with no check", c.name)
			case mode == "nocheck" && checkSide+taskTask > 0 && !c.racy:
				t.Errorf("%s: a report in a safe program with no check", c.name)
			case mode != "nocheck" && c.racy && taskTask > 0:
				t.Errorf("%s %s: the tasks' race was reported with a check reading its word: the detector no longer forgets; checks could run under the switch", c.name, mode)
			case mode != "nocheck" && checkSide == 0:
				t.Errorf("%s %s: no report on the check's reads: the case measures nothing", c.name, mode)
			}
		}
	}
	if counts["rewrite/sink"] < counts["rewrite/loop"] {
		t.Logf("the sink cut the check's races: %d -> %d", counts["rewrite/loop"], counts["rewrite/sink"])
	}
}

func runSinkCase(spec string) {
	name, seedStr, _ := strings.Cut(spec, "@")
	var seed uint64
	fmt.Sscan(seedStr, &seed)
	for _, c := range sinkCases {
		if c.name == name {
			b := &[4]int{}
			r := simworld.Run(simworld.Options{Seed: seed, AfterStep: func() error { sinkCheck(b); return nil }}, func(w *dst.World) { c.prog(w, b) })
			if r.Err != nil {
				fmt.Printf("SINKCASE-ERR %v\n", r.Err)
			}
			return
		}
	}
	fmt.Printf("SINKCASE-ERR no case %q\n", name)
}

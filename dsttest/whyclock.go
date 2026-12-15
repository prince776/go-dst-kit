package dsttest

import (
	"runtime"
	"time"
)

// whyProgressEvery is how often dst why says where it is.
const whyProgressEvery = 5 * time.Second

// whyClock paces dst why's runs ([why-wall-budget]): it passes them to the
// runner in chunks (of a few seconds of work each, so a small run is one
// chunk), says about every 5 s which stage it is in, how many runs are
// done of how many expected and how long it expects to take, and, once
// the wall budget is spent, starts no more runs: the ones it didn't run
// come back marked notRun. It is a whyRunner itself.
type whyClock struct {
	run      whyRunner
	t0       time.Time
	wall     time.Duration // 0: no limit
	workers  int
	progress func(format string, args ...any)
	now      func() time.Time // time.Now; a test's own clock

	stage      string
	stageRuns  int // runs done in the stage
	stageTotal int // runs expected in the stage, 0: unknown
	stageStart time.Time
	lastNote   time.Time
	runs       int           // all runs made
	spent      time.Duration // wall spent in runs
	hit        bool          // the budget ended some run
}

func newWhyClock(run whyRunner, wall time.Duration, workers int, progress func(string, ...any), clock func() time.Time) *whyClock {
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}
	now := clock()
	return &whyClock{run: run, t0: now, wall: wall, workers: workers, progress: progress, now: clock, lastNote: now}
}

// expired reports whether the wall budget is spent.
func (c *whyClock) expired() bool {
	return c.wall > 0 && c.now().Sub(c.t0) >= c.wall
}

// begin starts a stage, expecting total runs of it (0: unknown).
func (c *whyClock) begin(stage string, total int) {
	c.stage, c.stageRuns, c.stageTotal, c.stageStart = stage, 0, total, c.now()
}

func (c *whyClock) Run(paths []Path, v variant) []Result { return c.do(paths, v, false) }
func (c *whyClock) RunSteps(paths []Path, v variant) []Result {
	return c.do(paths, v, true)
}

func (c *whyClock) do(paths []Path, v variant, steps bool) []Result {
	out := make([]Result, len(paths))
	for i := 0; i < len(paths); {
		if c.expired() {
			c.hit = true
			for j := i; j < len(paths); j++ {
				out[j].notRun = true
			}
			return out
		}
		n := min(len(paths)-i, c.chunk())
		t := c.now()
		var rs []Result
		if steps {
			rs = c.run.RunSteps(paths[i:i+n], v)
		} else {
			rs = c.run.Run(paths[i:i+n], v)
		}
		copy(out[i:], rs)
		c.account(n, c.now().Sub(t))
		i += n
	}
	return out
}

// chunk is how many runs to hand over next: two per worker until a run's
// cost is known, then about two seconds of work (a batch that takes
// less goes in one piece).
func (c *whyClock) chunk() int {
	if c.runs == 0 || c.spent <= 0 {
		return 2 * c.workers
	}
	per := c.spent / time.Duration(c.runs) // wall per run, with the workers' parallelism in it
	if per <= 0 {
		return 1 << 20
	}
	return max(2*c.workers, int(2*time.Second/per))
}

func (c *whyClock) account(n int, d time.Duration) {
	c.runs += n
	c.stageRuns += n
	c.spent += d
	if c.now().Sub(c.lastNote) < whyProgressEvery {
		return
	}
	c.lastNote = c.now()
	el := c.now().Sub(c.t0).Round(time.Second)
	switch {
	case c.stageTotal > c.stageRuns && c.spent > 0:
		left := time.Duration(float64(c.spent) / float64(c.runs) * float64(c.stageTotal-c.stageRuns))
		c.progress("%s: %d of %d runs done, %v elapsed, about %v left in this stage%s", c.stage, c.stageRuns, c.stageTotal, el, left.Round(time.Second), c.budgetNote())
	default:
		c.progress("%s: %d runs done, %v elapsed%s", c.stage, c.stageRuns, el, c.budgetNote())
	}
}

func (c *whyClock) budgetNote() string {
	if c.wall <= 0 {
		return ""
	}
	return ", budget " + c.wall.String()
}

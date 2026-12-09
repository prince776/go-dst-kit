package escapes_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/examples/mistakes/escapes"
	"github.com/prince776/go-dst-kit/fault"
)

func harness(bugs escapes.Bugs) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		h.Host("db", func(w *dst.World) {
			w.Sleep(100 * time.Millisecond) // a slow start: the first dials are refused
			if ln, err := w.Net().Listen("tcp", "db:1"); err == nil {
				escapes.Serve(w, ln)
			}
		})
		unanswered := map[string]bool{}
		h.Go(func(w *dst.World) {
			c := escapes.NewClient(w, "db:1", bugs)
			for i := 0; h.Phase() == dsttest.Faulty; i++ {
				q := fmt.Sprint("q", i)
				unanswered[q] = true
				for try := 0; try < 20 && unanswered[q]; try++ {
					ctx, cancel := dst.WithTimeout(w, context.Background(), time.Second)
					if a, err := c.Query(ctx, q); err == nil && a == q {
						delete(unanswered, q)
					}
					cancel()
				}
				w.Sleep(100 * time.Millisecond) // a few queries a second, in simulated time
			}
		})
		h.Final("every query answered", func(*dst.World) error {
			if len(unanswered) > 0 {
				return fmt.Errorf("%d queries unanswered", len(unanswered))
			}
			return nil
		})
	}
}

func opts(seeds int, strict bool) dsttest.Options {
	return dsttest.Options{Seeds: seeds, Faults: fault.Enable("host.power-loss"), FaultPhase: 2 * time.Second, RecoveryPhase: 2 * time.Second, StrictEscapes: strict, DeterminismChecks: -1}
}

// Verifies: [queries-answered]
// Fails if: a query goes unanswered across the server's power losses, or
// the World's client (a World limiter, a World backoff, dst.AfterDone)
// is warned of an escape under StrictEscapes. The plants below show
// each escape is caught.
func TestEscapes(t *testing.T) {
	rep := dsttest.Run(t, opts(30, true), harness(escapes.Bugs{}))
	if len(rep.Stalls) > 0 {
		t.Fatalf("the World's client was warned of %d escapes: %v", len(rep.Stalls), rep.Stalls[0].Warning)
	}
}

// stalled checks a sweep failed on a StallError blocked in what, at site.
func stalled(t *testing.T, rep dsttest.Report, what, site string) {
	t.Helper()
	if len(rep.Failed) == 0 {
		t.Fatalf("%d seeds never failed", rep.Runs)
	}
	var st *dsttest.StallError
	if err := rep.Failed[0].Err; !errors.As(err, &st) || st.Warning.What != what || !strings.Contains(st.Warning.Site, site) {
		t.Fatalf("seed %d: %v; want a StallError blocked in %s at %s", rep.Failed[0].Seed, err, what, site)
	}
}

// x/time/rate's Wait sleeps on a real timer: blocked in a select inside
// rate.(*Limiter).wait. Strict fails it; without Strict it is a warning
// and the run passes.
func TestPlantedRealRateLimiter(t *testing.T) {
	strict := dsttest.Sweep(t, opts(2, true), harness(escapes.Bugs{RealRateLimiter: true}))
	o := opts(1, false)
	o.FaultPhase = time.Second // a few queries, each waiting 500ms of real time
	rep := dsttest.Sweep(t, o, harness(escapes.Bugs{RealRateLimiter: true}))
	// Both sweeps first, then the checks (see dsttest's "Worker processes").
	stalled(t, strict, "select", "rate.(*Limiter)")
	if !rep.OK() || len(rep.Stalls) == 0 || rep.Stalls[0].What != "select" {
		var err error
		if len(rep.Failed) > 0 {
			err = rep.Failed[0].Err
		}
		t.Fatalf("without Strict: failed %v, escapes %+v; want a pass with a select warning", err, rep.Stalls)
	}
}

// An AWS SDK-style retryer sleeping in real time between dials.
func TestPlantedRealBackoff(t *testing.T) {
	stalled(t, dsttest.Sweep(t, opts(2, true), harness(escapes.Bugs{RealBackoff: true})), "time.Sleep", "escapes.(*Client).dial")
}

// A pgx-style cancel watcher: a raw goroutine calling ctx.Done() on a
// simulated context fails the run, Strict or not. Under -race the watcher's
// conn.Close() can also race the run's teardown, and the race detector's
// report replaces the run's own failure ([worker-races-reported]); both
// forms name the watcher's goroutine, so either is the bug caught.
func TestPlantedCancelWatcher(t *testing.T) {
	rep := dsttest.Sweep(t, opts(5, false), harness(escapes.Bugs{CancelWatcher: true}))
	if len(rep.Failed) == 0 {
		t.Fatalf("%d seeds never failed", rep.Runs)
	}
	var esc *dsttest.EscapeError
	var race *dsttest.RaceError
	err := rep.Failed[0].Err
	switch {
	case errors.As(err, &esc) && strings.Contains(err.Error(), "called Done"):
		t.Logf("seed %d: the escape report", rep.Failed[0].Seed)
	case errors.As(err, &race) && strings.Contains(race.Report, "escapes.(*Client).watch"):
		t.Logf("seed %d: the race report, naming the watcher", rep.Failed[0].Seed)
	default:
		t.Fatalf("seed %d: %v; want an EscapeError at Done or a race naming the watcher", rep.Failed[0].Seed, err)
	}
}

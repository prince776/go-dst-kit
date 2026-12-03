//go:build race

package dsttest

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/execution"
)

var racy int // written by a seed's task and a raw goroutine it starts

// Verifies: [worker-races-reported]
// Fails if: in a -race build, a seed that makes a data race (a simulated
// goroutine and a raw goroutine writing one variable), run in a worker
// process, doesn't fail with a RaceError carrying the race detector's
// report, or another seed of that worker is blamed for it; or, the
// negative case, the same program without the raw goroutine fails.
func TestWorkerRacesReported(t *testing.T) {
	if !execution.Supported() {
		t.Skip("no worker processes here: seeds run in this process")
	}
	prog := func(raw bool) func(h *Harness) {
		return func(h *Harness) {
			h.Go(func(w *dst.World) {
				if raw && h.Seed() == 2 {
					done := make(chan struct{})
					go func() { racy++; close(done) }()
					racy++
					<-done
				}
				w.Sleep(time.Millisecond)
			})
		}
	}
	paths := []Path{{Seed: 1}, {Seed: 2}, {Seed: 3}}
	opts := Options{Parallel: 1, FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond}
	r := newRunner(t, opts, prog(true))
	res := r.Run(paths, variant{})
	r.Close()
	clean := newRunner(t, opts, prog(false))
	cres := clean.Run(paths, variant{})
	clean.Close()
	for i, x := range res {
		var re *RaceError
		switch {
		case x.Seed == 2 && (!errors.As(x.Err, &re) || !strings.Contains(re.Report, "DATA RACE")):
			t.Fatalf("seed 2 made a race: got %v, want a RaceError with the report", x.Err)
		case x.Seed != 2 && x.Err != nil:
			t.Fatalf("seed %d is blamed: %v", x.Seed, x.Err)
		case cres[i].Err != nil:
			t.Fatalf("without the race, seed %d: %v", cres[i].Seed, cres[i].Err)
		}
	}
}

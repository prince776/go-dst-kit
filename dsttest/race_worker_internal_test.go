//go:build race

package dsttest

import (
	"errors"
	"fmt"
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
// negative case, the same program without the raw goroutine fails. Or:
// a seed that fails a check and also races loses the check failure (the
// RaceError erases it), or errors.As can't find both, or the message
// shows only one.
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

// Verifies: [worker-races-reported]
// Fails if: a seed that fails a check and also makes a data race in a
// worker process doesn't report both — the RaceError erases the check
// failure, or errors.As can't find the InvariantError, or the message
// shows only one of them; or, the negative case, the same seed with no
// race doesn't fail with the InvariantError alone.
func TestRaceKeepsCheckFailure(t *testing.T) {
	if !execution.Supported() {
		t.Skip("no worker processes here: seeds run in this process")
	}
	prog := func(race bool) func(h *Harness) {
		return func(h *Harness) {
			h.Go(func(w *dst.World) {
				if race && h.Seed() == 2 {
					done := make(chan struct{})
					go func() { racy++; close(done) }()
					racy++
					<-done
				}
				w.Sleep(time.Millisecond)
			})
			h.Final("no bad state", func(w *dst.World) error {
				if h.Seed() == 2 {
					return fmt.Errorf("bad state on seed 2")
				}
				return nil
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
		if x.Seed != 2 {
			if x.Err != nil {
				t.Fatalf("seed %d is blamed: %v", x.Seed, x.Err)
			}
			continue
		}
		// Seed 2: both the race and the check failure must be there.
		var re *RaceError
		if !errors.As(x.Err, &re) {
			t.Fatalf("seed 2: no RaceError in %v", x.Err)
		}
		if !strings.Contains(re.Report, "DATA RACE") {
			t.Fatalf("seed 2: RaceError has no race report: %v", re.Report)
		}
		var fin *FinalError
		if !errors.As(x.Err, &fin) {
			t.Fatalf("seed 2: the check failure is lost in %v", x.Err)
		}
		if fin.Name != "no bad state" {
			t.Fatalf("seed 2: wrong check name %q", fin.Name)
		}
		msg := x.Err.Error()
		if !strings.Contains(msg, "DATA RACE") || !strings.Contains(msg, "bad state on seed 2") {
			t.Fatalf("seed 2: the message must show both failures, got:\n%s", msg)
		}
		if x.Kind != "race" {
			t.Fatalf("seed 2: Kind is %q, want race (the race poisons the worker)", x.Kind)
		}
		if cres[i].Err == nil || !strings.Contains(cres[i].Err.Error(), "bad state on seed 2") {
			t.Fatalf("without the race, seed 2 should fail with the check alone: %v", cres[i].Err)
		}
	}
}

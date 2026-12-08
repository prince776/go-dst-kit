package dst_test

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Verifies: [huge-durations-saturate]
// Fails if: in a simulation a timer, ticker, Sleep or context deadline of
// a duration std's runtime would saturate (grpc's keepalive "never",
// math.MaxInt64) fires within the run, or one just short of it doesn't
// fire at its true time, on a plain clock, one with an offset, or one
// with a drift; or a net deadline of a far-future time ever expires.
// (Reverting TrueAfter's SatAdd to LocalNow()+d fires every one of them
// at once: the addition overflows into the past and TrueAt clamps to now.)
func TestHugeDurationsSaturate(t *testing.T) {
	const huge = time.Duration(math.MaxInt64) // grpc's keepalive "never"
	clocks := map[string]sched.Clock{
		"plain":    {},
		"offset":   {Offset: 3600 * time.Second},
		"drifting": {Offset: time.Hour, Rate: 1.0001},
	}
	for name, clock := range clocks {
		t.Run(name, func(t *testing.T) {
			sim := simworld.New(simworld.Options{Seed: 1})
			m := sim.AddMachine("m", simworld.MachineOptions{Clock: clock})
			var got []string
			res := sim.RunOn(m, func(w *dst.World) {
				start := w.Now()
				fired := []string{}

				tm := w.NewTimer(huge)
				tk := w.NewTicker(time.Millisecond)
				ctx, cancel := dst.WithTimeout(w, context.Background(), huge)
				defer cancel()
				deadCtx, deadCancel := dst.WithDeadline(w, context.Background(), time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC))
				defer deadCancel()

				var sleeper string
				w.Go(func() {
					w.Sleep(huge)
					sleeper = "sleep fired"
				})
				w.Go(func() {
					tm.C.Recv()
					fired = append(fired, "timer fired")
				})
				w.Go(func() {
					dst.Done(ctx).Recv()
					fired = append(fired, "WithTimeout fired")
				})
				w.Go(func() {
					dst.Done(deadCtx).Recv()
					fired = append(fired, "WithDeadline fired")
				})

				// The ticker fires while true time advances: a few ticks
				// prove it isn't stuck, then Stop before the last one's
				// re-arm saturates.
				for i := 0; i < 3; i++ {
					tk.C.Recv()
				}
				tk.Stop()

				// Advancing far less than huge must fire nothing.
				w.Sleep(24 * time.Hour)
				if sleeper != "" {
					fired = append(fired, sleeper)
				}
				if len(fired) > 0 {
					got = append(got, strings.Join(fired, ", ")+" within 24h")
				}

				// A duration short of the bound by a small margin fires at
				// its true time: now + (huge - 24h - ε) is just inside the
				// representable true time. The sim's clock must reach it.
				near := w.NewTimer(huge - 24*time.Hour - time.Second)
				if _, _, got1 := near.C.TryRecv(); got1 {
					got = append(got, "the near-bound timer fired before its time")
				}
				w.Sleep(huge - 24*time.Hour - time.Second + time.Millisecond)
				if _, _, got2 := near.C.TryRecv(); !got2 {
					got = append(got, "the near-bound timer never fired")
				}

				// The sim's clock reads by the local clock: Now advanced by
				// the slept time (offset and drift shift the reading).
				if d := w.Since(start); d < 24*time.Hour {
					got = append(got, "the clock didn't advance with the sleeps: "+d.String())
				}
			})
			if res.Err != nil {
				t.Fatal(res.Err)
			}
			if len(got) > 0 {
				t.Fatal(strings.Join(got, "\n"))
			}
		})
	}
}

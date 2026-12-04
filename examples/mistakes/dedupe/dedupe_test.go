package dedupe_test

import (
	"errors"
	"fmt"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/examples/mistakes/dedupe"
	"github.com/prince776/go-dst-kit/examples/mistakes/wal"
)

const messages = 30

func diskErr(err error) bool { return errors.Is(err, syscall.EIO) || errors.Is(err, syscall.ENOSPC) }

func harness(bugs dedupe.Bugs) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		consumer := h.Host("consumer", func(w *dst.World) {
			c, err := dedupe.NewConsumer(w, bugs)
			// A disk error while recovering (an EIO reading the log, a
			// failed directory sync) fails this attempt, not the system:
			// retry, as a restarted process would.
			for attempt := 0; err != nil && diskErr(err) && attempt < 1000; attempt++ {
				w.Sleep(10 * time.Millisecond)
				c, err = dedupe.NewConsumer(w, bugs)
			}
			if err != nil {
				h.Failf("recover: %v", err)
				return
			}
			ln, err := w.Net().Listen("tcp", "consumer:9000")
			if err != nil {
				h.Failf("listen: %v", err)
				return
			}
			c.Serve(ln)
		})
		// Two producers deliver alternate messages concurrently.
		acked := map[string]bool{}
		for p := range 2 {
			h.Go(func(w *dst.World) {
				var s dedupe.Sender
				for i := p; i < messages; i += 2 {
					id := fmt.Sprintf("m%d", i)
					s.Deliver(w, "consumer:9000", id)
					acked[id] = true
					w.Sleep(time.Duration(w.Rand().IntN(50)) * time.Millisecond)
				}
			})
		}
		h.Final("every message applied exactly once", func(w *dst.World) error {
			consumer.PowerOff() // whatever is applied must be durable
			recs, err := wal.Read(consumer.World().FS(), dedupe.EffectsLog)
			if err != nil {
				return err
			}
			count := map[string]int{}
			for _, r := range recs {
				count[string(r)]++
			}
			for i := range messages {
				id := fmt.Sprintf("m%d", i)
				switch n := count[id]; {
				case n > 1:
					return fmt.Errorf("%s applied %d times", id, n)
				case n == 0 && acked[id]:
					return fmt.Errorf("%s was acknowledged but never applied", id)
				case n == 0:
					return fmt.Errorf("%s was never delivered", id)
				}
			}
			return nil
		})
	}
}

var opts = dsttest.Options{
	Seeds:      200,
	Faults:     dsttest.DefaultFaults(),
	FaultPhase: 5 * time.Second,
	// Retries back off up to ~2s, and on a slow network an attempt can
	// time out even without faults: give the workload room to finish.
	// (A 20,000-seed sweep found a 5s recovery phase too short. Gray
	// failure's slow links stay slow after the faults: at +256ms a
	// message takes ~600ms, so the 28 left when faults stop needed 10.7s;
	// 37 of 20,000 seeds failed a 10s phase, none of 20,000 at 15s or 20s.)
	RecoveryPhase: 20 * time.Second,
}

// Verifies: [exactly-once], [eventually-delivered]
// Fails if: a message is applied twice or lost, or delivery never finishes
// after faults stop (the workload would be stuck).
func TestExactlyOnce(t *testing.T) {
	dsttest.Run(t, opts, harness(dedupe.Bugs{}))
}

// Each planted bug must be caught, as a duplicate.
func TestPlantedBugs(t *testing.T) {
	for name, bugs := range map[string]dedupe.Bugs{
		"InMemorySeen":     {InMemorySeen: true},
		"SeparateSeenFile": {SeparateSeenFile: true},
	} {
		t.Run(name, func(t *testing.T) {
			o := opts
			o.DeterminismChecks = -1
			rep := dsttest.Sweep(t, o, harness(bugs))
			if len(rep.Failed) == 0 {
				t.Fatalf("%d seeds never caught %s", rep.Runs, name)
			}
			if err := rep.Failed[0].Err.Error(); !strings.Contains(err, "applied 2 times") {
				t.Fatalf("%s caught for the wrong reason: %v", name, err)
			}
			t.Logf("caught at seed %d: %v", rep.Failed[0].Seed, rep.Failed[0].Err)
		})
	}
}

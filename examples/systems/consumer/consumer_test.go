package consumer_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/examples/systems/consumer"
	"github.com/prince776/go-dst-kit/fault"
)

func harness(bugs consumer.Bugs) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		// The broker plays a reliable service: never crashed (it can
		// still be paused and partitioned).
		var b *consumer.Broker
		h.Host("broker", func(w *dst.World) {
			b = consumer.NewBroker(w)
			w.GoNamed("producer", func() { // a burst of messages now and then, in the fault phase
				for h.Phase() == dsttest.Faulty {
					b.Produce(consumer.BatchSize)
					w.Sleep(500 * time.Millisecond)
				}
			})
			ln, err := w.Net().Listen("tcp", "broker:1")
			if err != nil {
				h.Failf("listen: %v", err)
				return
			}
			b.Serve(ln)
		}, dsttest.NeverCrash())
		h.Host("worker", func(w *dst.World) {
			consumer.NewWorker(w, "broker:1", bugs).Start()
		})
		h.Final("every message is processed", func(*dst.World) error {
			if left := b.Unprocessed(); len(left) > 0 {
				return fmt.Errorf("%d messages never processed (the first %d), the offset at %d", len(left), left[0], b.Committed())
			}
			return nil
		})
	}
}

func opts(faults fault.Mix) dsttest.Options {
	return dsttest.Options{Seeds: 300, Faults: faults, FaultPhase: 5 * time.Second, RecoveryPhase: 5 * time.Second}
}

// every is what the correct worker survives.
var every = fault.Enable("process.terminate", "host.crash", "link.cut", "host.pause", "points.latency")

// Verifies: [every-message-processed]
// Fails if: a message the broker logged is never processed by the end of
// the recovery phase, under process.terminate, kills, power loss, pauses
// and partitions (CommitOnShutdown's plant shows the check can fail).
func TestConsumer(t *testing.T) {
	dsttest.Run(t, opts(every), harness(consumer.Bugs{}))
}

// CommitOnShutdown is caught by process.terminate, for the right reason.
func TestPlantedCommitOnShutdown(t *testing.T) {
	o := opts(fault.Enable("process.terminate", "points.latency"))
	o.DeterminismChecks = -1
	rep := dsttest.Sweep(t, o, harness(consumer.Bugs{CommitOnShutdown: true}))
	if len(rep.Failed) == 0 {
		t.Fatalf("%d seeds never caught CommitOnShutdown", rep.Runs)
	}
	f := rep.Failed[0]
	if !strings.Contains(f.Err.Error(), `"every message is processed"`) {
		t.Fatalf("caught at seed %d for another reason: %v", f.Seed, f.Err)
	}
	t.Logf("caught at seed %d: %v", f.Seed, f.Err)
}

// Kills and power loss never run the shutdown path: the plant passes
// without process.terminate.
func TestCommitOnShutdownNeedsTerminate(t *testing.T) {
	o := opts(fault.Enable("host.crash", "link.cut", "host.pause", "points.latency"))
	o.Seeds = 100 // a control: with the fault class it lacks, these 100 seeds catch the plant
	o.DeterminismChecks = -1
	if rep := dsttest.Sweep(t, o, harness(consumer.Bugs{CommitOnShutdown: true})); len(rep.Failed) > 0 {
		t.Fatalf("CommitOnShutdown failed without process.terminate: seed %d: %v", rep.Failed[0].Seed, rep.Failed[0].Err)
	}
}

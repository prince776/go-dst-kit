package heartbeat_test

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/examples/mistakes/heartbeat"
)

var workers = []string{"w0", "w1", "w2"}

// leaveAfter is when each worker leaves (0: never).
var leaveAfter = map[string]time.Duration{"w0": 1500 * time.Millisecond, "w1": 3 * time.Second}

func harness(bugs heartbeat.Bugs) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		sawLeave, crashedSuspected, heardTrusted := h.Sometimes("monitor saw a worker leave"), h.Sometimes("a crashed worker suspected"), h.Sometimes("a worker heard from is trusted")
		now := func() time.Time { return h.World().Now() } // true time
		var mon *heartbeat.Monitor
		var monRunning time.Time // since when the monitor has run unpaused
		monM := h.Host("monitor", func(w *dst.World) {
			m := heartbeat.NewMonitor(w, workers, bugs)
			m.OnStatus = func(name string, from, to heartbeat.Status) {
				if from == heartbeat.Leaving && to == heartbeat.Active {
					h.Failf("zombie: the monitor saw %s leave, then active again", name)
				}
				if to == heartbeat.Leaving {
					sawLeave()
				}
			}
			mon, monRunning = m, now()
			pc, err := w.Net().ListenPacket("udp", "monitor:9")
			if err != nil {
				h.Failf("listen: %v", err)
				return
			}
			m.Serve(pc)
		})
		live := map[string]*heartbeat.Worker{}
		machines := map[string]*dsttest.Host{}
		sent := map[string][]time.Time{} // each worker's heartbeats sent in the recovery phase, in true time
		for _, name := range workers {
			machines[name] = h.Host(name, func(w *dst.World) {
				wk := heartbeat.NewWorker(w, name, "monitor:9", bugs)
				wk.OnSend = func(uint64, heartbeat.Status) {
					if h.Phase() == dsttest.Recovery {
						sent[name] = append(sent[name], now())
					}
				}
				live[name] = wk
				wk.Run(leaveAfter[name])
			})
		}
		// [complete]: once a worker has been down for the worst network
		// delay and the monitor is idle, it has handled every heartbeat the
		// worker sent; it suspects the worker by Timeout later. (A monitor
		// that was paused, or whose work takes time, can have old
		// heartbeats still to read.)
		downSince, handled := map[string]time.Time{}, map[string]time.Time{}
		idle := func() bool { // the monitor waits for the next heartbeat
			ws := monM.Waiting() // "name: what it waits on", or "name" if it can run
			return len(ws) == 1 && strings.Contains(ws[0], ": ")
		}
		sw := h.Settings()
		// The worst delay includes the link's added latency when it is slow
		// (Gray), which h.Link reports.
		delay := func(worker string) time.Duration { // the worst delay of a heartbeat (latency is capped at 10x the mean)
			return sw.MinLatency + 10*sw.MeanLatency + h.Link(worker, "monitor").Extra + 10*time.Millisecond
		}
		h.Always("a worker down long enough is suspected", func() error {
			t := now()
			if monM.Dead() || monM.Paused() {
				monRunning = time.Time{}
				clear(handled)
			} else if monRunning.IsZero() {
				monRunning = t
			}
			for _, name := range workers {
				m := machines[name]
				if !m.Dead() {
					delete(downSince, name)
					delete(handled, name)
					continue
				}
				if _, ok := downSince[name]; !ok {
					downSince[name] = t
				}
				if mon == nil || monRunning.IsZero() {
					continue
				}
				if _, ok := handled[name]; !ok {
					if t.Sub(downSince[name]) < delay(name) || !idle() {
						continue
					}
					handled[name] = t
				}
				if t.Sub(handled[name]) > heartbeat.Timeout+10*time.Millisecond {
					if !mon.Suspected(name) {
						return fmt.Errorf("%s has been down for %v, the monitor running for %v, and it isn't suspected", name, t.Sub(downSince[name]), t.Sub(monRunning))
					}
					crashedSuspected()
				}
			}
			return nil
		})
		// [accurate]: once faults stop (no datagram is lost), a heartbeat sent
		// at s reaches a monitor running unpaused since s by s plus the worst
		// delay, and is newer than any it had: from then until s plus
		// Timeout, the worker is trusted. (Within 10ms of the edges the
		// monitor's own clock may disagree.)
		h.Always("a worker heard from is trusted", func() error {
			t := now()
			if h.Phase() != dsttest.Recovery || mon == nil || monRunning.IsZero() || monM.Dead() || monM.Paused() {
				return nil
			}
			for _, name := range workers {
				var s time.Time // the latest heartbeat that has surely arrived
				keep := sent[name][:0]
				for _, x := range sent[name] {
					if t.Sub(x) <= heartbeat.Timeout {
						keep = append(keep, x)
					}
					if t.Sub(x) >= delay(name) {
						s = x
					}
				}
				sent[name] = keep
				if s.IsZero() || s.Before(monRunning) || t.Sub(s) > heartbeat.Timeout-10*time.Millisecond {
					continue
				}
				if mon.Suspected(name) {
					return fmt.Errorf("%s is suspected though a heartbeat it sent %v ago (the worst delay is %v) reached the monitor", name, t.Sub(s), delay(name))
				}
				heardTrusted()
			}
			return nil
		})
		// [eventually-accurate]
		h.Final("every live worker is trusted, with its status", func(w *dst.World) error {
			for _, name := range workers {
				wk := live[name]
				if mon.Suspected(name) {
					return fmt.Errorf("%s is up but suspected", name)
				}
				if got, want := mon.Status(name), wk.Status(); got != want {
					return fmt.Errorf("the monitor has %s as %q, but it is %q", name, got, want)
				}
			}
			return nil
		})
	}
}

func opts() dsttest.Options {
	return dsttest.Options{
		Seeds:      300,
		Faults:     dsttest.DefaultFaults(),
		FaultPhase: 5 * time.Second,
		// A worker leaves leaveAfter (up to 3s) after its process starts,
		// so one restarted late in the fault phase leaves up to 3s into the
		// recovery phase: the phase must outlast that, plus the time the
		// monitor needs to hear of it over a slow link (Gray). 20,000
		// seeds: 17 failed a 2s phase, 23 a 3s one, none 5s or 6s.
		RecoveryPhase: 6 * time.Second,
	}
}

// Verifies: [no-zombies], [complete], [accurate], [eventually-accurate]
// Fails if: the correct detector breaks an invariant on any seed (the
// planted bugs below show each invariant can fail).
func TestHeartbeat(t *testing.T) {
	dsttest.Run(t, opts(), harness(heartbeat.Bugs{}))
}

// TestPlantedDemo runs the test with the bug HEARTBEAT_PLANT names planted,
// to watch it fail and keep its bundle (the guide's datagram wakers are
// recorded from it): HEARTBEAT_PLANT=NoSeq go test -run TestPlantedDemo
func TestPlantedDemo(t *testing.T) {
	name := os.Getenv("HEARTBEAT_PLANT")
	if name == "" {
		t.Skip("HEARTBEAT_PLANT names a bug to plant (a field of heartbeat.Bugs)")
	}
	var bugs heartbeat.Bugs
	f := reflect.ValueOf(&bugs).Elem().FieldByName(name)
	if !f.IsValid() || f.Kind() != reflect.Bool {
		t.Fatalf("heartbeat.Bugs has no bug %q", name)
	}
	f.SetBool(true)
	dsttest.Run(t, opts(), harness(bugs))
}

// Each planted bug must be caught, by the invariant it breaks.
func TestPlantedBugs(t *testing.T) {
	for name, c := range map[string]struct {
		bugs heartbeat.Bugs
		want string
	}{
		"NoSeq":         {heartbeat.Bugs{NoSeq: true}, "zombie"},
		"NoIncarnation": {heartbeat.Bugs{NoIncarnation: true}, "reached the monitor"},
		"LearnsMembers": {heartbeat.Bugs{LearnsMembers: true}, "isn't suspected"},
	} {
		t.Run(name, func(t *testing.T) {
			o := opts()
			o.DeterminismChecks = -1
			rep := dsttest.Sweep(t, o, harness(c.bugs))
			if len(rep.Failed) == 0 {
				t.Fatalf("%s not caught in %d seeds", name, rep.Runs)
			}
			if err := rep.Failed[0].Err.Error(); !strings.Contains(err, c.want) {
				t.Fatalf("caught for the wrong reason: %s", err)
			}
			t.Logf("caught at seed %d: %v", rep.Failed[0].Seed, rep.Failed[0].Err)
		})
	}
}

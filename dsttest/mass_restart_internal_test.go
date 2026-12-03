package dsttest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
)

// Verifies: [mass-restart]
// Fails if: (60 seeds of five crashable machines and a NeverCrash one,
// read from the machines' Downtime, not the injector's own counts) a seed
// whose machines go down never has at least half of them (3 of 5) go down
// within 10s (an event's longest spread); a machine goes down in the recovery phase, or isn't back by the
// end; the NeverCrash machine ever goes down; with the kill share set to
// 0 a machine is killed, or with 1 one loses power; or (against vacuity)
// fewer than 20 seeds have mass restarts, no instant has every crashable
// machine down, or kills or power losses never happen. And without the
// fault no machine ever goes down.
func TestMassRestart(t *testing.T) {
	crashable := []string{"a", "b", "c", "d", "e"}
	const faultPhase = 20 * time.Second
	var allDown, kills, losses, seedsWith int
	run := func(seed uint64, mix fault.Mix) (map[string][]span, map[string]string) {
		opts := Options{Faults: mix, FaultPhase: faultPhase, RecoveryPhase: time.Second}
		down := map[string][]span{}
		var log []string
		res := runSeed(seed, opts, func(h *Harness) {
			for _, n := range append(crashable, "z") {
				var o []HostOption
				if n == "z" {
					o = append(o, NeverCrash())
				}
				h.Host(n, func(w *dst.World) {
					for {
						w.Sleep(10 * time.Millisecond)
					}
				}, o...)
			}
			h.Final("record downtime", func(*dst.World) error {
				base := h.World().Now().Add(-h.sim.S.Now())
				for _, m := range h.Hosts() {
					for _, i := range h.Timeline().For(m.Name()).Of(Down).Intervals() {
						s := span{from: i.From.Sub(base), open: i.To.IsZero()}
						if !s.open {
							s.to = i.To.Sub(base)
						}
						down[m.Name()] = append(down[m.Name()], s)
					}
				}
				return nil
			})
		}, func(format string, args ...any) { log = append(log, fmt.Sprintf(format, args...)) })
		if res.Err != nil {
			t.Fatalf("seed %d: %v", seed, res.Err)
		}
		kind := map[string]string{} // machine@from: crash or kill (the scheduler's own lines)
		for _, l := range log {
			ts, ev, _ := strings.Cut(strings.TrimSpace(l), " ")
			at, err := time.ParseDuration(ts)
			if err != nil {
				continue
			}
			if fs := strings.Fields(ev); len(fs) >= 2 && (fs[0] == "crash" || fs[0] == "kill") {
				kind[fmt.Sprintf("%s@%v", fs[1], at)] = fs[0]
			}
		}
		return down, kind
	}
	seeds := uint64(60)
	if testing.Short() {
		seeds = 12
	}
	for seed := uint64(1); seed <= seeds; seed++ {
		killShare := float64(seed % 2)
		down, kind := run(seed, fault.Enable("host.mass-restart").Set("host.mass-restart", fault.Level(killShare, killShare)))
		if len(down["z"]) > 0 {
			t.Fatalf("seed %d: the NeverCrash machine went down: %v", seed, down["z"])
		}
		any, most := false, 0
		for _, m := range crashable {
			for _, s := range down[m] { // machines going down within 10s from here
				n := 0
				for _, o := range crashable {
					for _, x := range down[o] {
						if x.from >= s.from && x.from <= s.from+10*time.Second {
							n++
							break
						}
					}
				}
				most = max(most, n)
			}
		}
		for _, m := range crashable {
			for _, s := range down[m] {
				any = true
				if s.open {
					t.Fatalf("seed %d: %s never came back (down from %v)", seed, m, s.from)
				}
				if s.from >= faultPhase {
					t.Fatalf("seed %d: %s went down at %v, in the recovery phase", seed, m, s.from)
				}
				switch k := kind[fmt.Sprintf("%s@%v", m, s.from)]; {
				case k == "kill" && killShare == 0, k == "crash" && killShare == 1:
					t.Fatalf("seed %d (kill share %v): %s went down by a %s at %v", seed, killShare, m, k, s.from)
				case k == "kill":
					kills++
				case k == "crash":
					losses++
				default:
					t.Fatalf("seed %d: no crash or kill logged for %s at %v", seed, m, s.from)
				}
				at := 0 // machines down at this instant
				for _, o := range crashable {
					for _, x := range down[o] {
						if x.from <= s.from && x.to > s.from {
							at++
							break
						}
					}
				}
				if at == len(crashable) {
					allDown++
				}
			}
		}
		if any {
			seedsWith++
			if most < 3 {
				t.Fatalf("seed %d: machines went down, but never 3 of 5 within 10s (at most %d)", seed, most)
			}
		}
	}
	if seedsWith < int(seeds)/3 || allDown == 0 || kills == 0 || losses == 0 {
		t.Fatalf("vacuous: %d seeds with mass restarts, %d instants with every machine down, %d kills, %d power losses", seedsWith, allDown, kills, losses)
	}
	t.Logf("%d of %d seeds had mass restarts: %d instants with every machine down, %d kills, %d power losses", seedsWith, seeds, allDown, kills, losses)
	// Without the fault, none.
	for seed := uint64(1); seed <= 10; seed++ {
		down, _ := run(seed, fault.Enable("host.pause"))
		for m, d := range down {
			if len(d) > 0 {
				t.Fatalf("seed %d: %s went down without the fault: %v", seed, m, d)
			}
		}
	}
}

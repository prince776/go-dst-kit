package dsttest

import (
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
)

// Verifies: [quiet-is-complement]
// Fails if: Timeline.Quiet differs, on 2000 random timelines (entries on
// hosts, their disks, links one way, every link; lasting, open and
// instant), from a brute-force reading of them: a millisecond is quiet
// when no entry touching the hosts covers it, and windows are the runs of
// quiet milliseconds, split at each touching instant. Also if h.Quiet in a
// run isn't the run's Timeline().Quiet over the run, or (against vacuity)
// the random timelines never give a window split by an instant, or none
// with no window at all.
func TestQuietIsComplement(t *testing.T) {
	zero := time.Unix(1000, 0)
	at := func(ms int) time.Time { return zero.Add(time.Duration(ms) * time.Millisecond) }
	targets := []string{"a", "b", "c", "a/disk", "b/disk@/wal", "a>b", "b>a", "a>c", "c>b", "test>a", ""}
	r := rand.New(rand.NewPCG(1, 2))
	split, none := 0, 0
	for i := 0; i < 2000; i++ {
		const end = 100
		var tl Timeline
		for range r.IntN(6) {
			e := Entry{Target: targets[r.IntN(len(targets))], What: Down}
			from := r.IntN(end)
			e.From = at(from)
			switch r.IntN(4) {
			case 0: // open
			case 1: // instant
				e.To, e.What = e.From, Injected
			default:
				e.To = at(from + 1 + r.IntN(30)) // may outlast end
			}
			tl = append(tl, e)
		}
		hosts := [][]string{{"a"}, {"a", "b"}, {"b", "c"}, {"a", "b", "c"}, {"a", "test"}}[r.IntN(5)]
		got := tl.Quiet(at(0), at(end), hosts...)
		want := bruteQuiet(tl, hosts, end, at)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("timeline %v, hosts %v: Quiet %v, want %v", tl, hosts, got, want)
		}
		if len(want) == 0 {
			none++
		}
		for j := 1; j < len(want); j++ {
			if want[j].From.Equal(want[j-1].To) {
				split++
			}
		}
	}
	if split == 0 || none == 0 {
		t.Fatalf("vacuous: %d windows split by an instant, %d timelines with no window", split, none)
	}

	// In a run: h.Quiet is the timeline's, from the run's start to now.
	opts := Options{Faults: alwaysOn("host.power-loss", "link.cut", "host.pause"), FaultPhase: 2 * time.Second, RecoveryPhase: time.Second}
	windows := 0
	for seed := uint64(1); seed <= 10; seed++ {
		res := runSeed(seed, opts, func(h *Harness) {
			a := h.Host("a", func(w *dst.World) { w.Sleep(time.Hour) })
			b := h.Host("b", func(w *dst.World) { w.Sleep(time.Hour) })
			h.Final("quiet", func(*dst.World) error {
				start := h.World().Now().Add(-h.Elapsed())
				got, want := h.Quiet(a, b), h.Timeline().Quiet(start, h.World().Now(), "a", "b")
				if !reflect.DeepEqual(got, want) {
					return fmt.Errorf("h.Quiet %v, the timeline's %v", got, want)
				}
				windows += len(got)
				return nil
			})
		}, nil)
		if res.Err != nil {
			t.Fatalf("seed %d: %v", seed, res.Err)
		}
	}
	if windows == 0 {
		t.Fatal("vacuous: no quiet window in any run")
	}
}

// bruteQuiet reads tl a millisecond at a time.
func bruteQuiet(tl Timeline, hosts []string, end int, at func(int) time.Time) Intervals {
	in := func(h string) bool {
		for _, x := range hosts {
			if x == h {
				return true
			}
		}
		return false
	}
	touches := func(e Entry) bool {
		switch {
		case e.Target == "":
			return len(hosts) >= 2
		case strings.Contains(e.Target, ">"):
			a, b, _ := strings.Cut(e.Target, ">")
			return in(a) && in(b)
		default:
			h, _, _ := strings.Cut(e.Target, "/")
			return in(h)
		}
	}
	quiet := make([]bool, end) // millisecond k: [k, k+1)
	cuts := map[int]bool{}     // instants: windows split there
	for k := range quiet {
		quiet[k] = true
	}
	for _, e := range tl {
		if !touches(e) {
			continue
		}
		from := int(e.From.Sub(at(0)) / time.Millisecond)
		if e.To.Equal(e.From) {
			cuts[from] = true
			continue
		}
		to := end
		if !e.To.IsZero() {
			to = min(end, int(e.To.Sub(at(0))/time.Millisecond))
		}
		for k := from; k < to; k++ {
			quiet[k] = false
		}
	}
	var out []Interval
	start := -1
	for k := 0; k <= end; k++ {
		if start >= 0 && (k == end || !quiet[k] || cuts[k]) {
			out = append(out, Interval{at(start), at(k)})
			start = -1
		}
		if k < end && quiet[k] && start < 0 {
			start = k
		}
	}
	return out
}

// Verifies: [limits-hold]
// Fails if: with MaxDown(1) and MaxCut(2), over 60 seeds of every fault
// that takes a machine down or freezes it (power loss, kill, pause, loss,
// a mass restart, slow hosts, power loss inside I/O calls at a high rate)
// and of link.cut, any step has two machines down (crashed, killed, lost
// or frozen) or three links cut; or (against vacuity, the check failing
// without its limit) the same faults without the limits never have two
// down or three cut, the limits never refuse (a "skipped (MaxDown)",
// "skipped (MaxCut)" and a refused power loss inside an I/O call are each
// logged in some seed), a refused injection is a FaultLog event, or no
// seed ever has one machine down and two links cut.
func TestLimitsHold(t *testing.T) {
	mix := alwaysOn("host.power-loss", "process.kill", "host.pause", "host.lose", "link.cut", "disk.power-loss-in-io").Enable("host.mass-restart", "host.slow").
		Set("disk.power-loss-in-io", fault.Chance(0.05, 0.05))
	run := func(mix fault.Mix, seeds uint64) (maxDown, maxCut int, logged map[string]int) {
		logged = map[string]int{}
		opts := Options{Faults: mix, FaultPhase: 3 * time.Second, RecoveryPhase: time.Second}
		for seed := uint64(1); seed <= seeds; seed++ {
			var log []string
			res := runSeed(seed, opts, func(h *Harness) {
				for _, n := range []string{"a", "b", "c", "d"} {
					h.Host(n, func(w *dst.World) {
						for {
							dst.WriteFile(w.FS(), "f", []byte("x"), 0o644)
							w.Sleep(5 * time.Millisecond)
						}
					})
				}
				h.OnLoss(func(m *Host) bool { return m.Name() == "d" }, func(*Host) {})
				h.Always("count", func() error {
					down, cut := 0, 0
					for _, m := range h.Hosts() {
						if m.Dead() || m.Lost() || m.Paused() {
							down++
						}
					}
					for k := range h.cuts {
						if h.blocked(k[0], k[1]) {
							cut++
						}
					}
					maxDown, maxCut = max(maxDown, down), max(maxCut, cut)
					return nil
				})
			}, func(format string, args ...any) { log = append(log, fmt.Sprintf(format, args...)) })
			if res.Err != nil {
				t.Fatalf("seed %d: %v", seed, res.Err)
			}
			refused, last := map[int]bool{}, 0
			for _, l := range log {
				for _, k := range []string{"skipped (MaxDown)", "skipped (MaxCut)", "inside an I/O call: refused (MaxDown)"} {
					if strings.Contains(l, k) {
						logged[k]++
					}
				}
				if _, rest, ok := strings.Cut(l, "inject: fault event "); ok {
					fmt.Sscanf(rest, "%d", &last)
				}
				if strings.Contains(l, ": skipped (") {
					refused[last] = true
				}
			}
			for _, e := range res.FaultLog {
				if refused[e.N] {
					t.Fatalf("seed %d: event %d (%s) was refused, but is in the FaultLog", seed, e.N, e.Class)
				}
			}
		}
		return
	}
	limited, unlimited := uint64(60), uint64(20)
	if testing.Short() {
		limited, unlimited = 15, 5
	}
	d, c, logged := run(mix.Limit(fault.MaxDown(1), fault.MaxCut(2)), limited)
	if d > 1 || c > 2 {
		t.Fatalf("with MaxDown(1), MaxCut(2): %d machines down and %d links cut at once", d, c)
	}
	if d < 1 || c < 2 {
		t.Fatalf("vacuous: at most %d down and %d cut with the limits", d, c)
	}
	for _, k := range []string{"skipped (MaxDown)", "skipped (MaxCut)", "inside an I/O call: refused (MaxDown)"} {
		if logged[k] == 0 {
			t.Errorf("vacuous: no seed logged %q (%v)", k, logged)
		}
	}
	if d, c, _ := run(mix, unlimited); d < 2 || c < 3 {
		t.Fatalf("vacuous: without the limits at most %d down and %d cut: the check can't fail", d, c)
	}
	t.Logf("refusals logged: %v", logged)
}

// Verifies: [cap-holds]
// Fails if: with Cap("link.slow", 20ms) (link.slow on every link, every
// run), a link's added latency (h.Link's Extra) is ever above 20ms over 30
// seeds; or (against vacuity) no link is slow, or without the cap none is
// above 20ms.
func TestCapHolds(t *testing.T) {
	const capMax = 20 * time.Millisecond
	mix := alwaysOn("link.slow").Set("link.slow", fault.Chance(1, 1))
	run := func(mix fault.Mix) (slow int, top time.Duration) {
		opts := Options{Faults: mix, FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond}
		for seed := uint64(1); seed <= 30; seed++ {
			res := runSeed(seed, opts, func(h *Harness) {
				names := []string{"a", "b", "c"}
				for _, n := range names {
					h.Host(n, func(w *dst.World) { w.Sleep(time.Hour) })
				}
				h.Final("links", func(*dst.World) error {
					for _, x := range names {
						for _, y := range names {
							if x != y {
								if e := h.Link(x, y).Extra; e > 0 {
									slow++
									top = max(top, e)
								}
							}
						}
					}
					return nil
				})
			}, nil)
			if res.Err != nil {
				t.Fatalf("seed %d: %v", seed, res.Err)
			}
		}
		return
	}
	slow, top := run(mix.Limit(fault.Cap("link.slow", capMax)))
	if top > capMax {
		t.Fatalf("with Cap(link.slow, %v): a link adds %v", capMax, top)
	}
	if slow == 0 {
		t.Fatal("vacuous: no slow link")
	}
	if _, top := run(mix); top <= capMax {
		t.Fatalf("vacuous: without the cap no link adds more than %v (most %v)", capMax, top)
	}
}

// Verifies: [timeline-periods]
// Fails if: over 30 seeds with disk.full, disk.slow and the link
// properties on, a full disk's Full entry isn't named disk.full with its
// event's number, starting at that event and ending when the fault phase
// does; a link is Slow, Lossy or UDPBlocked on the timeline other than
// exactly when h.Link says it adds latency, loses, or drops datagrams
// (Slow all run, the other two ending with the fault phase), each named
// by its property; a disk is Slow on the timeline (one entry, all run,
// named disk.slow) other than exactly when its fsyncs, timed by its
// host, show it slow (those outside its stalls averaging over 3x the
// run's SyncLatency, or 1ms); a latency spike isn't one Slow entry on every link
// (target "") from the start, open, exactly when the network's latency is
// the run's x20; a disk's Stalled entries aren't exactly the stalls the
// event log shows ("disk D stalls for d"), merged when one begins before
// the last ends, cut short by the disk's power loss ("disk D crashed")
// or the fault phase's end, open while one lasts; or (against vacuity)
// none of these is ever on it, or no stall is ever merged or cut short
// by a crash.
func TestTimelinePeriods(t *testing.T) {
	mix := alwaysOn("disk.full", "disk.slow", "host.power-loss", "link.slow", "link.lossy", "link.udp-block", "link.latency-spike").
		Set("disk.slow", fault.Chance(0.5, 0.5)).Set("link.udp-block", fault.Chance(0.5, 0.5)).Set("link.latency-spike", fault.Chance(0.5, 0.5)).
		Enable("disk.stall") // on in half the runs (not Settable)
	opts := Options{Faults: mix, FaultPhase: 3 * time.Second, RecoveryPhase: 500 * time.Millisecond}
	seen := map[string]int{}
	lo, hi := math.Inf(1), 0.0 // the margins of the slow-disk verdicts
	for seed := uint64(1); seed <= 30; seed++ {
		var failure error
		var log []string
		syncs := map[string][]span{} // each host's fsyncs that returned (true time), across its boots
		res := runSeed(seed, opts, func(h *Harness) {
			names := []string{"a", "b", "c"}
			for _, n := range names {
				h.Host(n, func(w *dst.World) {
					for i := 0; ; i++ {
						name := fmt.Sprint("f", i%5)
						dst.WriteFile(w.FS(), name, make([]byte, 100), 0o644)
						if f, err := w.FS().OpenFile(name, os.O_WRONLY, 0); err == nil {
							start := h.sim.S.Now()
							if f.Sync() == nil {
								syncs[n] = append(syncs[n], span{from: start, to: h.sim.S.Now()})
							}
							f.Close()
						}
						w.Sleep(20 * time.Millisecond)
					}
				})
			}
			h.Final("periods", func(*dst.World) error {
				base := h.World().Now().Add(-h.sim.S.Now())
				phaseEnd := base.Add(h.inject.Start() + opts.FaultPhase)
				tl := h.Timeline()
				events := map[int]FaultEvent{}
				for _, e := range h.faultsDone {
					events[e.N] = e
				}
				for _, e := range tl.Of(Full) {
					ev, ok := events[e.N]
					if e.Fault != "disk.full" || !ok || ev.Class != "disk.full" || !e.From.Equal(base.Add(h.inject.Start()+ev.At)) || !e.To.Equal(phaseEnd) {
						return fmt.Errorf("full entry %+v (event %+v, the phase ends %v)", e, ev, phaseEnd)
					}
					seen["full"]++
				}
				for _, m := range h.Hosts() {
					var got []span
					for _, e := range tl.For(m.Name() + "/disk").Of(Stalled) {
						s := span{from: e.From.Sub(base), open: e.To.IsZero()}
						if !s.open {
							s.to = e.To.Sub(base)
						}
						got = append(got, s)
					}
					// The log names the main disk by its device, "HOST/root".
					want2 := stallsFromLog(log, m.Name()+"/root", h.inject.Start()+opts.FaultPhase, h.sim.S.Now(), seen)
					if !reflect.DeepEqual(got, want2) {
						return fmt.Errorf("%s: stalled entries %v, the log's stalls %v", m.Name(), got, want2)
					}
					seen[Stalled] += len(got)
					// A slow disk, as its fsyncs show it: a Sync sleeps an
					// exponential time of mean SyncLatency (capped at 10x),
					// and disk.slow makes that mean max(SyncLatency, 1ms)
					// times 10 to 100. The fsyncs outside its stalls (which
					// lengthen them) average under 1x that floor on a disk
					// that isn't slow, and about 10x or more on one that is.
					slow := tl.For(m.Name() + "/disk").Of(Slow)
					var total time.Duration
					n := 0
					for _, sy := range syncs[m.Name()] {
						if !slices.ContainsFunc(got, func(st span) bool { return sy.to >= st.from && (st.open || sy.from <= st.to) }) {
							total += sy.to - sy.from
							n++
						}
					}
					if n < 5 {
						return fmt.Errorf("%s: %d fsyncs returned outside stalls, too few to tell a slow disk", m.Name(), n)
					}
					mean, floor := total/time.Duration(n), max(h.Settings().SyncLatency, time.Millisecond)
					want := mean > 3*floor
					if want != (len(slow) == 1) || len(slow) > 1 || want && (slow[0].Fault != "disk.slow" || !slow[0].From.Equal(base) || !slow[0].To.IsZero()) {
						return fmt.Errorf("%s: slow disk entries %v, but its %d fsyncs average %v (SyncLatency %v): slow %v", m.Name(), slow, n, mean, h.Settings().SyncLatency, want)
					}
					if want {
						seen["slow disk"]++
						lo = min(lo, float64(mean)/float64(floor))
					} else {
						hi = max(hi, float64(mean)/float64(floor))
					}
				}
				var spikes Timeline
				for _, e := range tl {
					if e.Target == "" && e.Fault == "link.latency-spike" {
						spikes = append(spikes, e)
					}
				}
				spiked := h.Settings().MeanLatency == 20*time.Duration(100+runRand(seed, "run/net").IntN(2000))*time.Microsecond
				if spiked != (len(spikes) == 1) || len(spikes) > 1 || spiked && (spikes[0].What != Slow || !spikes[0].From.Equal(base) || !spikes[0].To.IsZero()) {
					return fmt.Errorf("latency spike entries %v, the network's mean latency %v (spiked %v)", spikes, h.Settings().MeanLatency, spiked)
				}
				if spiked {
					seen["spike"]++
				}
				for _, x := range append([]string{"test"}, names...) {
					for _, y := range append([]string{"test"}, names...) {
						if x == y {
							continue
						}
						l, on := h.Link(x, y), tl.For(x+">"+y)
						check := func(what, fault string, want bool, to time.Time) error {
							got := on.Of(what)
							if want != (len(got) == 1) || len(got) > 1 {
								return fmt.Errorf("%s>%s: %s entries %v, want %v", x, y, what, got, want)
							}
							if want && (got[0].Fault != fault || !got[0].To.Equal(to) || !got[0].From.Equal(base)) {
								return fmt.Errorf("%s>%s: %s entry %+v: want %s's, from the start to %v", x, y, what, got[0], fault, to)
							}
							if want {
								seen[what]++
							}
							return nil
						}
						if err := cmpOr(check(Slow, "link.slow", l.Extra > 0, time.Time{}),
							check(Lossy, "link.lossy", l.Loss > 0, phaseEnd),
							check(UDPBlocked, "link.udp-block", l.UDPBlocked, phaseEnd)); err != nil {
							return err
						}
					}
				}
				return nil
			})
		}, func(format string, args ...any) { log = append(log, fmt.Sprintf(format, args...)) })
		if res.Err != nil {
			failure = res.Err
		}
		if failure != nil {
			t.Fatalf("seed %d: %v", seed, failure)
		}
	}
	for _, k := range []string{"full", "slow disk", Slow, Lossy, UDPBlocked, Stalled, "spike", "merged stall", "stall cut by a crash"} {
		if seen[k] == 0 {
			t.Errorf("vacuous: no %s on the timeline (%v)", k, seen)
		}
	}
	t.Logf("over 30 seeds: %v; fsyncs' mean over the floor: slow disks %.1fx at least, others %.1fx at most", seen, lo, hi)
}

func cmpOr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

// Verifies: [rate-is-the-runs]
// Fails if: h.FaultSettings(name).Rate isn't a Set rate (0.3 for link.reset), the share Set
// for a property (link.slow, 0.4), and 0 for a fault off this run, a
// scheduled fault, and one not enabled; or m.Timeline isn't the
// harness's For(m.Name()).
func TestRateIsTheRuns(t *testing.T) {
	mix := alwaysOn("link.reset", "link.slow", "host.pause").Set("link.reset", fault.Chance(0.3, 0.3)).Set("link.slow", fault.Chance(0.4, 0.4)).
		Enable("disk.errors.fsync").Set("disk.errors.fsync", fault.OffShare(1))
	res := runSeed(1, Options{Faults: mix, FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond}, func(h *Harness) {
		m := h.Host("a", func(w *dst.World) { w.Sleep(time.Hour) })
		h.Final("rates", func(*dst.World) error {
			for name, want := range map[string]float64{"link.reset": 0.3, "link.slow": 0.4, "disk.errors.fsync": 0, "host.pause": 0, "disk.torn": 0} {
				if got := h.FaultSettings(name).Rate; got != want {
					return fmt.Errorf("FaultSettings(%s).Rate = %v, want %v", name, got, want)
				}
			}
			if got, want := m.Timeline(), h.Timeline().For("a"); !reflect.DeepEqual(got, want) || len(got) == 0 {
				return fmt.Errorf("m.Timeline() %v, h's %v (want equal, not empty)", got, want)
			}
			return nil
		})
	}, nil)
	if res.Err != nil {
		t.Fatal(res.Err)
	}
}

// Verifies: [fault-settings-are-the-runs]
// Fails if: over runs with host.slow on (and nothing else pausing a
// host), its stalls on a slow host don't average FaultSettings' Lasting,
// and the waits from a stall's end to the next stall its Every (turns
// that come mid-stall are refused; within 20%, over a 60s fault phase);
// over runs with host.pause alone (600s), its gaps don't average its
// Every; a
// Set rate isn't the Rate, or a fault off this run doesn't read zero; or
// (against vacuity) fewer than 3 slow hosts are measured, or no run has
// enough pauses.
func TestFaultSettingsAreTheRuns(t *testing.T) {
	const phase = 60 * time.Second
	slowMix := alwaysOn("disk.errors.fsync").Enable("host.slow", "disk.errors.read").
		Set("disk.errors.fsync", fault.Chance(0.02, 0.02)).Set("disk.errors.read", fault.OffShare(1))
	pauseMix := alwaysOn("host.pause", "disk.errors.fsync").Set("disk.errors.fsync", fault.Chance(0.02, 0.02))
	slowSeeds, pauseSeeds := 0, 0
	for seed := uint64(1); seed <= 26; seed++ {
		mix, ph := slowMix, phase
		if seed > 20 {
			mix, ph = pauseMix, 10*phase // pauses are rarer: enough of them for a mean
		}
		var failure error
		res := runSeed(seed, Options{Faults: mix, FaultPhase: ph, RecoveryPhase: 100 * time.Millisecond}, func(h *Harness) {
			for _, n := range []string{"a", "b"} {
				h.Host(n, func(w *dst.World) { w.Sleep(time.Hour) })
			}
			h.Final("settings", func(*dst.World) error {
				near := func(what string, got, want time.Duration) error {
					if want <= 0 || float64(got) < 0.8*float64(want) || float64(got) > 1.2*float64(want) {
						return fmt.Errorf("%s: measured %v, FaultSettings %v", what, got, want)
					}
					return nil
				}
				tl := h.Timeline()
				if s := h.FaultSettings("host.slow"); h.FaultOn("host.slow") {
					for _, m := range h.Hosts() {
						st := tl.For(m.Name()).By("host.slow")
						if len(st) < 100 {
							continue // not one of the slow hosts (or few stalls)
						}
						slowSeeds++
						var sum time.Duration
						for _, e := range st {
							sum += e.To.Sub(e.From)
						}
						var wait time.Duration
						for i := 1; i < len(st); i++ {
							wait += st[i].From.Sub(st[i-1].To)
						}
						if err := cmpOr(near("host.slow's stall", sum/time.Duration(len(st)), s.Lasting),
							near("host.slow's wait after a stall", wait/time.Duration(len(st)-1), s.Every)); err != nil {
							return err
						}
					}
				} else if s != (fault.RunSettings{}) {
					return fmt.Errorf("host.slow is off, but its settings read %+v", s)
				}
				if ps := tl.By("host.pause"); len(ps) > 100 {
					pauseSeeds++
					if err := near("host.pause's gap", ps[len(ps)-1].From.Sub(ps[0].From)/time.Duration(len(ps)-1), h.FaultSettings("host.pause").Every); err != nil {
						return err
					}
				}
				if r := h.FaultSettings("disk.errors.fsync").Rate; r != 0.02 {
					return fmt.Errorf("disk.errors.fsync's Rate %v, want the Set 0.02", r)
				}
				if s := h.FaultSettings("disk.errors.read"); s != (fault.RunSettings{}) {
					return fmt.Errorf("disk.errors.read is off, but its settings read %+v", s)
				}
				return nil
			})
		}, nil)
		if res.Err != nil {
			failure = res.Err
		}
		if failure != nil {
			t.Fatalf("seed %d: %v", seed, failure)
		}
	}
	if slowSeeds < 3 || pauseSeeds == 0 {
		t.Fatalf("vacuous: %d seeds with a slow host, %d with enough pauses", slowSeeds, pauseSeeds)
	}
}

// stallsFromLog is disk's stalls as the event log shows them: each
// "disk D stalls for d" from then for d, joining the last one when it
// hasn't ended (a merge); a "disk D crashed" or the fault phase's end
// (phaseEnd) ends the one under way; one still going at now is open.
// Times are true time since the run's start. It counts merges and stalls
// cut by a crash in seen.
func stallsFromLog(log []string, disk string, phaseEnd, now time.Duration, seen map[string]int) []span {
	var out []span
	cut := func(at time.Duration) bool {
		if n := len(out); n > 0 && out[n-1].to > at {
			out[n-1].to = at
			return true
		}
		return false
	}
	ended := false
	for _, l := range log {
		ts, ev, _ := strings.Cut(strings.TrimSpace(l), " ")
		at, err := time.ParseDuration(ts)
		if err != nil {
			continue
		}
		if !ended && at > phaseEnd {
			cut(phaseEnd)
			ended = true
		}
		if d, ok := strings.CutPrefix(ev, "disk "+disk+" stalls for "); ok {
			dur, err := time.ParseDuration(d)
			if err != nil {
				continue
			}
			if n := len(out); n > 0 && out[n-1].to >= at {
				out[n-1].to = max(out[n-1].to, at+dur)
				seen["merged stall"]++
			} else {
				out = append(out, span{from: at, to: at + dur})
			}
		}
		if strings.HasPrefix(ev, "disk "+disk+" crashed") && cut(at) {
			seen["stall cut by a crash"]++
		}
	}
	if !ended && now >= phaseEnd {
		cut(phaseEnd)
	}
	for i := range out {
		if out[i].to > now {
			out[i].to, out[i].open = 0, true
		}
	}
	return out
}

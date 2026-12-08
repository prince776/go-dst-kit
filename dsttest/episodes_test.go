package dsttest_test

import (
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
)

// The episodes (faults.Episodes()): degradation with windows. Each test
// enables one fault over a light workload and checks the fault's side of
// its laws — on the run's timeline, in a Final (the whole run), and with
// notes from the workload. The laws themselves are declared at the
// episodes' implementation (faults.go's Verified block).

const episodePhase = 5 * time.Second

// episodeEnd is when the fault phase's end falls, with a margin: an
// episode's Undo runs by the phase's end (the loop's drain, then the
// devices' StopFaults), so nothing an episode began is on the timeline
// past it.
func episodeEnd(startWall time.Time) time.Time {
	return startWall.Add(episodePhase + 500*time.Millisecond)
}

// attributed reports whether an episode's timeline entry is the episode
// fault's own numbered injection, closed, and ended by the phase's end.
func attributed(h *dsttest.Harness, e dsttest.Entry, faultName string, startWall time.Time) bool {
	if e.Fault != faultName || e.N <= 0 {
		h.Failf("a %q entry %+v is not %s's numbered injection", e.What, e, faultName)
		return false
	}
	if e.To.IsZero() {
		h.Failf("%s's span %+v is still open at the end: the episode did not heal", faultName, e)
		return false
	}
	if e.To.After(episodeEnd(startWall)) {
		h.Failf("%s's span %+v outlasts the fault phase", faultName, e)
		return false
	}
	return true
}

// Verifies: [episode-window] (disk.slow-episode), [episode-heals] (disk.slow-episode)
// Fails if: over 30 seeds with disk.slow-episode alone, a Sync is slow
// outside an episode (over 25ms; the baseline Syncs cap at 10x the run's
// SyncLatency, at most 2ms), a Sync is slow well after the fault phase
// (the episode did not heal), a "slow" entry on a disk is not the fault's
// own numbered injection, attributed to it, closed, and ended by the
// phase's end; or no seed shows the fault firing (marker, span, slow
// Sync all zero).
func TestDiskSlowEpisode(t *testing.T) {
	rep := dsttest.Sweep(t, dsttest.Options{Seeds: 30, Faults: fault.Enable("disk.slow-episode"), FaultPhase: episodePhase, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
		var startWall time.Time
		h.Final("episodes healed and attributed", func(w *dst.World) error {
			for _, e := range h.Timeline().Of(dsttest.Slow) {
				h.Note("spans", 1)
				attributed(h, e, "disk.slow-episode", startWall)
			}
			return nil
		})
		h.Host("a", func(w *dst.World) {
			startWall = h.Now()
			start := w.Now()
			f, err := w.FS().OpenFile("f", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
			if err != nil {
				h.Fail(err)
				return
			}
			for {
				t0 := w.Now()
				f.Sync()
				if d := w.Now().Sub(t0); d > 25*time.Millisecond {
					h.Note("slowsync", 1)
					if w.Now().Sub(start) > episodePhase+500*time.Millisecond {
						h.Note("latesync", 1) // slow well after the phase: not healed
					}
				}
				w.Sleep(2 * time.Millisecond)
			}
		})
	})
	if len(rep.Failed) > 0 {
		t.Fatalf("seed %d failed: %v", rep.Failed[0].Seed, rep.Failed[0].Err)
	}
	slowsync, spans := dsttest.SumNotes[int](rep, "slowsync"), dsttest.SumNotes[int](rep, "spans")
	if slowsync == 0 || spans == 0 || rep.Coverage["fault: disk.slow-episode"] == 0 {
		t.Fatalf("vacuous: no episode fired (slow Syncs %d, spans %d, marker %d)", slowsync, spans, rep.Coverage["fault: disk.slow-episode"])
	}
	if n := dsttest.SumNotes[int](rep, "latesync"); n > 0 {
		t.Fatalf("%d Syncs stayed slow past the fault phase: an episode did not heal", n)
	}
	t.Logf("%d Syncs slowed by episodes; %d spans; marker %d", slowsync, spans, rep.Coverage["fault: disk.slow-episode"])
}

// udpTo is a net.Addr naming a simulated host and port.
type udpTo string

func (a udpTo) Network() string { return "udp" }
func (a udpTo) String() string  { return string(a) }

// Verifies: [episode-window] (link.slow-episode), [episode-heals] (link.slow-episode)
// Fails if: over 30 seeds with link.slow-episode alone, a round trip is
// 100ms or more outside an episode (the baseline is a few ms; the
// episodes add 2.5 to 450ms), a round trip stays slow well after the
// fault phase (the episode did not heal), a "slow" entry on a link is
// not the fault's own numbered injection, attributed to it, closed, and
// ended by the phase's end; or no seed shows the fault firing.
func TestLinkSlowEpisode(t *testing.T) {
	rep := dsttest.Sweep(t, dsttest.Options{Seeds: 30, Faults: fault.Enable("link.slow-episode"), FaultPhase: episodePhase, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
		var startWall time.Time
		h.Final("episodes healed and attributed", func(w *dst.World) error {
			for _, e := range h.Timeline().Of(dsttest.Slow) {
				if !strings.Contains(e.Target, ">") {
					continue
				}
				h.Note("spans", 1)
				attributed(h, e, "link.slow-episode", startWall)
			}
			return nil
		})
		// a serves an echo on "a:9"; b measures the round trip.
		h.Host("a", func(w *dst.World) {
			startWall = h.Now()
			ln, err := w.Net().Listen("tcp", "a:9")
			if err != nil {
				h.Fail(err)
				return
			}
			w.Go(func() {
				for {
					c, err := ln.Accept()
					if err != nil {
						return
					}
					w.Go(func() {
						defer c.Close()
						io.Copy(c, c)
					})
				}
			})
		})
		h.Host("b", func(w *dst.World) {
			start := w.Now()
			c, err := w.Net().Dial("tcp", "a:9")
			if err != nil {
				h.Fail(err)
				return
			}
			buf := make([]byte, 4)
			for {
				t0 := w.Now()
				c.Write([]byte("ping"))
				if _, err := io.ReadFull(c, buf); err != nil {
					h.Fail(err)
					return
				}
				if d := w.Now().Sub(t0); d > 100*time.Millisecond {
					h.Note("slowrtt", 1)
					if w.Now().Sub(start) > episodePhase+500*time.Millisecond {
						h.Note("latertt", 1) // slow well after the phase: not healed
					}
				}
				w.Sleep(2 * time.Millisecond)
			}
		})
	})
	if len(rep.Failed) > 0 {
		t.Fatalf("seed %d failed: %v", rep.Failed[0].Seed, rep.Failed[0].Err)
	}
	slowrtt, spans := dsttest.SumNotes[int](rep, "slowrtt"), dsttest.SumNotes[int](rep, "spans")
	if slowrtt == 0 || spans == 0 || rep.Coverage["fault: link.slow-episode"] == 0 {
		t.Fatalf("vacuous: no episode fired (slow round trips %d, spans %d, marker %d)", slowrtt, spans, rep.Coverage["fault: link.slow-episode"])
	}
	if n := dsttest.SumNotes[int](rep, "latertt"); n > 0 {
		t.Fatalf("%d round trips stayed slow past the fault phase: an episode did not heal", n)
	}
	t.Logf("%d round trips slowed by episodes; %d spans; marker %d", slowrtt, spans, rep.Coverage["fault: link.slow-episode"])
}

// Verifies: [episode-window] (link.lossy-episode), [episode-heals] (link.lossy-episode)
// Fails if: over 30 seeds with link.lossy-episode alone, a batch of 20
// datagrams a>b loses any after the fault phase (loss is decided at the
// write: nothing written after the phase is lost — the episode healed),
// a "lossy" entry on a link is not the fault's own numbered injection,
// attributed to it, closed, and ended by the phase's end; or no seed
// shows the fault firing (lost datagrams, span or marker all zero).
func TestLinkLossyEpisode(t *testing.T) {
	rep := dsttest.Sweep(t, dsttest.Options{Seeds: 30, Faults: fault.Enable("link.lossy-episode"), FaultPhase: episodePhase, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
		var startWall time.Time
		h.Final("episodes healed and attributed", func(w *dst.World) error {
			for _, e := range h.Timeline().Of(dsttest.Lossy) {
				if !strings.Contains(e.Target, ">") {
					continue
				}
				h.Note("spans", 1)
				attributed(h, e, "link.lossy-episode", startWall)
			}
			return nil
		})
		var got int // datagrams b has received (one scheduler at a time)
		h.Host("b", func(w *dst.World) {
			pk, err := w.Net().ListenPacket("udp", "b:7")
			if err != nil {
				h.Fail(err)
				return
			}
			buf := make([]byte, 16)
			for {
				if _, _, err := pk.ReadFrom(buf); err != nil {
					h.Fail(err)
					return
				}
				got++
			}
		})
		h.Host("a", func(w *dst.World) {
			startWall = h.Now()
			start := w.Now()
			upc, err := w.Net().ListenPacket("udp", "a:0")
			if err != nil {
				h.Fail(err)
				return
			}
			lastGot := 0
			for {
				phase := w.Now().Sub(start) < episodePhase
				for range 20 {
					upc.WriteTo([]byte("x"), udpTo("b:7"))
				}
				w.Sleep(200 * time.Millisecond) // every datagram's fate is known
				missed := 20 - (got - lastGot)
				lastGot = got
				if phase {
					h.Note("lost", missed)
				} else {
					h.Note("lostlate", missed)
				}
			}
		})
	})
	if len(rep.Failed) > 0 {
		t.Fatalf("seed %d failed: %v", rep.Failed[0].Seed, rep.Failed[0].Err)
	}
	lost, spans := dsttest.SumNotes[int](rep, "lost"), dsttest.SumNotes[int](rep, "spans")
	if lost == 0 || spans == 0 || rep.Coverage["fault: link.lossy-episode"] == 0 {
		t.Fatalf("vacuous: no episode fired (lost %d, spans %d, marker %d)", lost, spans, rep.Coverage["fault: link.lossy-episode"])
	}
	if n := dsttest.SumNotes[int](rep, "lostlate"); n != 0 {
		t.Fatalf("%d datagrams were lost after the fault phase: an episode did not heal", n)
	}
	t.Logf("%d datagrams lost to episodes; %d spans; marker %d", lost, spans, rep.Coverage["fault: link.lossy-episode"])
}

// Verifies: [episode-window] (host.slow-episode), [episode-heals] (host.slow-episode)
// Fails if: over 30 seeds with host.slow-episode alone, a host's sleep
// after the fault phase takes over a second (a beat's Pause never
// resumed: the episode did not heal — beats end with the phase's drain),
// a "paused" entry is not the fault's own numbered injection, attributed
// to it, closed, and ended by the phase's end; or no seed shows the
// fault firing (beats, marker all zero).
func TestHostSlowEpisode(t *testing.T) {
	rep := dsttest.Sweep(t, dsttest.Options{Seeds: 30, Faults: fault.Enable("host.slow-episode"), FaultPhase: episodePhase, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
		var startWall time.Time
		h.Final("episodes healed and attributed", func(w *dst.World) error {
			for _, e := range h.Timeline().Of(dsttest.Paused) {
				h.Note("beats", 1)
				attributed(h, e, "host.slow-episode", startWall)
			}
			return nil
		})
		h.Host("a", func(w *dst.World) {
			startWall = h.Now()
			start := w.Now()
			for {
				t0 := w.Now()
				w.Sleep(2 * time.Millisecond)
				// A beat freezes the host whole: when it runs again, its
				// sleep shows the freeze. After the phase, none may.
				if d := w.Now().Sub(t0); d > time.Second && w.Now().Sub(start) > episodePhase+500*time.Millisecond {
					h.Note("stuck", 1)
				}
			}
		})
	})
	if len(rep.Failed) > 0 {
		t.Fatalf("seed %d failed: %v", rep.Failed[0].Seed, rep.Failed[0].Err)
	}
	beats := dsttest.SumNotes[int](rep, "beats")
	if beats == 0 || rep.Coverage["fault: host.slow-episode"] == 0 {
		t.Fatalf("vacuous: no episode fired (beats %d, marker %d)", beats, rep.Coverage["fault: host.slow-episode"])
	}
	if n := dsttest.SumNotes[int](rep, "stuck"); n > 0 {
		t.Fatalf("%d host-sleeps took over a second after the fault phase: a beat never resumed", n)
	}
	t.Logf("%d beats on the timelines; marker %d", beats, rep.Coverage["fault: host.slow-episode"])
}

// Verifies: [episode-strike]
// Fails if: over 120 seeds with disk.slow-episode alone, a fork that
// strikes at step 50 (no episode running yet): a seed whose log says
// "a strike: disk.slow-episode" has no numbered strike fault event, or
// no "slow" span of that event's number on the disk, or no marker; a
// seed without the log line has a strike fault event; or no seed's
// strike ever lands (the fault never taking one — its per-run share of
// targets is uniform in [0, 0.4], so most strikes decline, legitimately:
// the disk was not drawn into the run's subset).
func TestEpisodesStrike(t *testing.T) {
	o := dsttest.Options{Faults: fault.Enable("disk.slow-episode"), FaultPhase: episodePhase, RecoveryPhase: time.Second, DeterminismChecks: -1}
	landed := 0
	for seed := uint64(1); seed <= 120; seed++ {
		p := dsttest.Path{Seed: seed, Forks: []dsttest.Fork{{Step: 50, Seed: 999, Strike: true}}}
		var log []string
		var spans dsttest.Timeline
		r := dsttest.RunPath(p, o, func(h *dsttest.Harness) {
			h.Final("capture", func(w *dst.World) error {
				spans = h.Timeline().Of(dsttest.Slow)
				return nil
			})
			h.Host("a", func(w *dst.World) {
				f, err := w.FS().OpenFile("f", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
				if err != nil {
					h.Fail(err)
					return
				}
				for {
					f.Sync()
					w.Sleep(2 * time.Millisecond)
				}
			})
		}, func(f string, a ...any) { log = append(log, fmt.Sprintf(f, a...)) })
		if r.Err != nil {
			t.Fatalf("seed %d: %v", seed, r.Err)
		}
		logged := false
		for _, l := range log {
			if strings.Contains(l, "inject: a strike: disk.slow-episode") {
				logged = true
			}
		}
		var strike *dsttest.FaultEvent
		for i := range r.FaultLog {
			if r.FaultLog[i].Class == "strike" {
				strike = &r.FaultLog[i]
			}
		}
		if logged != (strike != nil) {
			t.Fatalf("seed %d: the log says a strike landed (%v), the fault event says %v", seed, logged, strike)
		}
		if strike == nil {
			continue
		}
		landed++
		var found bool
		for _, e := range spans {
			if e.N == strike.N && e.Fault == "disk.slow-episode" {
				found = true
			}
		}
		if !found {
			t.Fatalf("seed %d: the strike's event %d left no slow span on the disk (spans %v)", seed, strike.N, spans)
		}
		if r.Coverage["fault: disk.slow-episode"] == 0 {
			t.Fatalf("seed %d: the strike's episode left no marker", seed)
		}
	}
	if landed == 0 {
		t.Fatal("vacuous: no strike of 120 landed an episode")
	}
	t.Logf("%d of 120 strikes landed an episode", landed)
}

// Verifies: [episode-skip]
// Fails if: with disk.slow forced on (every disk, every seed) and
// disk.slow-episode enabled, in any seed: the timeline shows anything on
// a disk but the property's own open "slow" span, the episode's marker
// is counted, or it enters the FaultLog (the property-slow disk refuses
// every episode: nothing compounds, whatever the turn) — and a seed where
// the fault is off shows no turns at all. (Against vacuity: some seed's
// turns are skipped — logged "already slow" — and every seed shows the
// property's span.)
func TestEpisodesSkip(t *testing.T) {
	o := dsttest.Options{Faults: fault.Enable("disk.slow", "disk.slow-episode").Set("disk.slow", fault.Chance(1, 1), fault.OffShare(0)),
		FaultPhase: episodePhase, RecoveryPhase: time.Second, DeterminismChecks: -1}
	skippedSeeds, offSeeds := 0, 0
	for seed := uint64(1); seed <= 60; seed++ {
		var log []string
		var slow dsttest.Timeline
		r := dsttest.RunSeed(seed, o, func(h *dsttest.Harness) {
			h.Final("capture", func(w *dst.World) error {
				slow = h.Timeline().Of(dsttest.Slow)
				return nil
			})
			h.Host("a", func(w *dst.World) {
				f, err := w.FS().OpenFile("f", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
				if err != nil {
					h.Fail(err)
					return
				}
				for {
					f.Sync()
					w.Sleep(2 * time.Millisecond)
				}
			})
		}, func(f string, a ...any) { log = append(log, fmt.Sprintf(f, a...)) })
		if r.Err != nil {
			t.Fatalf("seed %d: %v", seed, r.Err)
		}
		skips := 0
		for _, l := range log {
			if strings.Contains(l, "inject: disk.slow-episode: skipped (already slow)") {
				skips++
			}
		}
		if skips > 0 {
			skippedSeeds++
		}
		// Every seed: the disks' only "slow" is the property's, all run —
		// no episode compounded, and none is even counted or logged.
		for _, e := range slow {
			if e.Fault != "disk.slow" || !e.To.IsZero() {
				t.Fatalf("seed %d: the timeline shows %+v, want only the disk.slow property's own open span", seed, e)
			}
		}
		if len(slow) == 0 {
			t.Fatalf("seed %d: no disk.slow span with the property forced on", seed)
		}
		if r.Coverage["fault: disk.slow-episode"] != 0 {
			t.Fatalf("seed %d: %d skipped turns, yet the marker fired", seed, skips)
		}
		for _, fe := range r.FaultLog {
			if fe.Class == "disk.slow-episode" {
				t.Fatalf("seed %d: the episode fault entered the FaultLog although the disk refuses every episode", seed)
			}
		}
		on := false
		for _, fs := range r.Faults {
			if fs.Name == "disk.slow-episode" {
				on = fs.On
			}
		}
		if !on {
			offSeeds++
			if skips != 0 {
				t.Fatalf("seed %d: the fault is off, yet %d turns were logged", seed, skips)
			}
		}
	}
	if skippedSeeds == 0 || offSeeds == 0 {
		t.Fatalf("vacuous: %d seeds with a skipped turn, %d with the fault off", skippedSeeds, offSeeds)
	}
	t.Logf("%d of 60 seeds skipped turns; %d ran with the fault off, silent", skippedSeeds, offSeeds)
}

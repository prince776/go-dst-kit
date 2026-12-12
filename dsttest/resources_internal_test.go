package dsttest

import (
	"context"
	"io"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/resourcetrack"
)

// resourceWork is the schedule workload: two goroutines that ping-pong
// five times through channels under a mutex, the first also opening,
// writing, reading, listening, listening packet, dialing, accepting,
// exchanging bytes and closing files and sockets, the second reading the
// file back once the ping-pong is done -- so handle work sits in the
// middle of a schedule that has to come out the same either way.
func resourceWork(h *Harness) {
	var mu dst.Mutex
	rounds := 0 // what the mutex guards: a critical section with a body
	ping := dst.MakeChan[bool](h.World(), 0)
	pong := dst.MakeChan[bool](h.World(), 0)
	h.Go(func(w *dst.World) {
		f, err := w.FS().OpenFile("work.txt", os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			h.Failf("open: %v", err)
			return
		}
		if _, err := f.Write([]byte("payload")); err != nil {
			h.Failf("write: %v", err)
			return
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			h.Failf("seek: %v", err)
			return
		}
		buf := make([]byte, 7)
		if _, err := io.ReadFull(f, buf); err != nil {
			h.Failf("read: %v", err)
			return
		}
		if string(buf) != "payload" {
			h.Failf("read back %q, want payload", buf)
		}
		ln, err := w.Net().Listen("tcp", "localhost:7777")
		if err != nil {
			h.Failf("listen: %v", err)
			return
		}
		pc, err := w.Net().ListenPacket("udp", "localhost:5353")
		if err != nil {
			h.Failf("listen packet: %v", err)
			return
		}
		conn, err := w.Net().Dial("tcp", "localhost:7777")
		if err != nil {
			h.Failf("dial: %v", err)
			return
		}
		acc, err := ln.Accept()
		if err != nil {
			h.Failf("accept: %v", err)
			return
		}
		if _, err := conn.Write([]byte("ping")); err != nil {
			h.Failf("conn write: %v", err)
			return
		}
		got := make([]byte, 4)
		if _, err := io.ReadFull(acc, got); err != nil {
			h.Failf("accepted read: %v", err)
			return
		}
		if string(got) != "ping" {
			h.Failf("accepted read %q, want ping", got)
		}
		for range 5 {
			pong.Send(true)
			ping.Recv()
			mu.Lock()
			rounds++
			mu.Unlock()
		}
		for _, c := range []io.Closer{f, conn, acc, pc, ln} {
			if err := c.Close(); err != nil {
				h.Failf("close: %v", err)
			}
		}
	})
	h.Go(func(w *dst.World) {
		for range 5 {
			pong.Recv()
			mu.Lock()
			rounds++
			mu.Unlock()
			ping.Send(true)
		}
		f, err := w.FS().OpenFile("work.txt", os.O_RDWR, 0o644)
		if err != nil {
			h.Failf("open: %v", err)
			return
		}
		buf := make([]byte, 7)
		if _, err := io.ReadFull(f, buf); err != nil {
			h.Failf("read: %v", err)
			return
		}
		if string(buf) != "payload" {
			h.Failf("read back %q, want payload", buf)
		}
		if err := f.Close(); err != nil {
			h.Failf("close: %v", err)
		}
	})
}

// resourceOpts is the schedule workload's base run: a second of fault
// phase gives the goroutines time to finish, with no faults in it.
func resourceOpts() Options {
	return Options{Faults: fault.Mix{}, FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond}
}

// Verifies: [leak-no-schedule-change]
// Tracking doesn't schedule: with the Leaks, LeaksAtExit and
// UseAfterClose options on (or their -dst flags), the same seed's run
// gives the same fingerprint, steps and simulated time as with them off,
// and the runs' outcomes agree.
// Fails if: tracking on changes a seed's fingerprint, step count or
// simulated time, or fails a run that succeeds with tracking off; or the
// registry is not made when tracking is on or is made when it is off; or
// the on run's registry records none of the workload's closes.
func TestResourceNoScheduleChange(t *testing.T) {
	var hOff, hOn *Harness
	off := runSeed(1, resourceOpts(), func(h *Harness) { hOff = h; resourceWork(h) }, nil)
	onOpts := resourceOpts()
	onOpts.Leaks, onOpts.LeaksAtExit, onOpts.UseAfterClose = true, true, true
	on := runSeed(1, onOpts, func(h *Harness) { hOn = h; resourceWork(h) }, nil)
	if off.Err != nil || on.Err != nil {
		t.Fatalf("the workload failed: off %v, on %v", off.Err, on.Err)
	}
	if on.Fingerprint != off.Fingerprint || on.Steps != off.Steps || on.SimTime != off.SimTime {
		t.Errorf("the schedule changed: off (%016x, %d steps, %v), on (%016x, %d steps, %v)",
			off.Fingerprint, off.Steps, off.SimTime, on.Fingerprint, on.Steps, on.SimTime)
	}
	if hOff.sim.Resources() != nil {
		t.Error("tracking off: a registry was made")
	}
	if hOn.sim.Resources() == nil {
		t.Fatal("tracking on: no registry")
	}
	if st := hOn.sim.Resources().Stats(); st.Closed < 1 {
		t.Errorf("the registry recorded %+v: the workload's closes went untracked", st)
	}

	// The flags reach the run the same way the options do.
	var hFlag *Harness
	oldLeaks, oldAtExit, oldUAC := *flagLeaks, *flagLeaksAtExit, *flagUseAfterClose
	*flagLeaks, *flagLeaksAtExit, *flagUseAfterClose = true, true, true
	defer func() { *flagLeaks, *flagLeaksAtExit, *flagUseAfterClose = oldLeaks, oldAtExit, oldUAC }()
	fl := runSeed(1, resourceOpts(), func(h *Harness) { hFlag = h; resourceWork(h) }, nil)
	if fl.Err != nil {
		t.Fatalf("the workload with the flags failed: %v", fl.Err)
	}
	if fl.Fingerprint != off.Fingerprint || fl.Steps != off.Steps || fl.SimTime != off.SimTime {
		t.Errorf("the flags changed the schedule: (%016x, %d steps, %v), want (%016x, %d steps, %v)",
			fl.Fingerprint, fl.Steps, fl.SimTime, off.Fingerprint, off.Steps, off.SimTime)
	}
	if hFlag.sim.Resources() == nil {
		t.Error("the flags on: no registry")
	}
}

// Verifies: [leak-at-exit]
// A termination that exits (every goroutine drained) snapshots its
// incarnation's open handles with its code before the kill below, and
// the kill's crash hook changes nothing; a termination that kills its
// incarnation's handles are dropped, never reported as exits; each
// restarted incarnation begins with a clean set, its new handle
// registering at its own incarnation.
// Fails if: a cleanly ended incarnation's handles are missing from the
// exited set or carry another host's or a nonzero code; a killed
// incarnation's handles show up as exits or stay open; a host's latest
// incarnation's handle is not open exactly once at the run's end; an
// incarnation begins with its predecessor's end unhandled (the
// predecessor's handles still open, or, for the draining host, its
// clean end's snapshot missing or not carrying the predecessor's
// incarnation); or (against vacuity) no clean end or no
// termination-and-restart happened across the seeds.
func TestResourceTerminateSnapshot(t *testing.T) {
	const grace, downtime, drain = 300 * time.Millisecond, 200 * time.Millisecond, 100 * time.Millisecond
	mix := fault.Enable("process.terminate").Set("process.terminate", fault.OffShare(0),
		fault.Every(700*time.Millisecond, 700*time.Millisecond),
		fault.Size(grace, grace).PerEvent(fault.Fixed()), fault.Lasting(downtime, downtime).PerEvent(fault.Fixed()))
	cleanEnds, restarted := 0, 0
	for seed := uint64(1); seed <= 5; seed++ {
		var h0 *Harness
		// runs counts each host's incarnations, per run: the k'th run of
		// the host function is incarnation k. Only the run's tasks touch
		// it, and the scheduler runs one task at a time (the baton's
		// channel handoffs order them), so no lock is needed.
		runs := map[string]int{}
		opts := Options{Faults: mix, FaultPhase: 4 * time.Second, RecoveryPhase: time.Second, Clock: ClockOptions{Synchronized: true}, UseAfterClose: true} // tracking only: the drained incarnation's handle is open and unreachable at its end, which Leaks would report
		res := runSeed(seed, opts, func(h *Harness) {
			h0 = h
			for _, kind := range []string{"drains", "ignores"} {
				h.Host(kind, func(w *dst.World) {
					k := runs[kind]
					runs[kind] = k + 1
					if k >= 1 {
						// This incarnation's predecessor ended before the
						// restart bumped the incarnation (process.go's
						// crash hook), so its end is fully handled by now:
						// nothing of it may still be open, and the draining
						// host's clean end's snapshot must be in the exited
						// set at its own incarnation -- never a later
						// end's verdict.
						r := h.sim.Resources()
						for _, e := range r.OpenEntries() {
							if e.Host == kind && e.Inc < k {
								h.Failf("%s: incarnation %d began with incarnation %d's %s %q still open: the earlier end went unhandled", kind, k, e.Inc, e.Kind, e.Name)
							}
						}
						if kind == "drains" {
							// A termination's grace outlasts the drain's
							// sleep, so every earlier incarnation exited
							// cleanly, with code 0.
							found := false
							for _, e := range r.ExitedEntries() {
								if e.Host == "drains" && e.Inc == k-1 {
									found = true
									if e.Code != 0 {
										h.Failf("drains: incarnation %d's exited handle carries code %d, want its own clean end's 0", k-1, e.Code)
									}
								}
							}
							if !found {
								h.Failf("drains: incarnation %d began with no exited entry for incarnation %d: the clean end's snapshot is missing", k, k-1)
							}
						}
					}
					f, err := w.FS().OpenFile("held.txt", os.O_CREATE|os.O_RDWR, 0o644)
					if err != nil {
						h.Failf("open: %v", err)
						return
					}
					if _, err := f.Write([]byte("held")); err != nil {
						h.Failf("write: %v", err)
						return
					}
					ctx, stop := dst.NotifyContext(w, context.Background(), syscall.SIGTERM)
					w.Go(func() {
						// The user holds the handle until its end: the use after
						// the waits keeps it live (a bare "_ = f" is no use, and
						// the compiler then lets the closure drop it, which the
						// leak detector rightly reports as a leak).
						dst.Done(ctx).Recv()
						if kind == "drains" {
							w.Sleep(drain)
							stop()
							_ = f.Name()
							return // every goroutine returns: the process exits cleanly
						}
						w.Sleep(time.Hour) // ignores it: killed at the grace period's end
						_ = f.Name()
					})
				})
			}
		}, nil)
		if res.Err != nil {
			t.Fatalf("seed %d: %v", seed, res.Err)
		}
		r := h0.sim.Resources()
		if r == nil {
			t.Fatalf("seed %d: no registry", seed)
		}
		// The exited set: every entry a clean end left is the draining
		// host's held.txt, with the code a termination's exit reports.
		for _, e := range r.ExitedEntries() {
			if e.Kind != resourcetrack.KindFile || e.Name != "held.txt" {
				t.Errorf("seed %d: an exited entry is %s %q, want file held.txt", seed, e.Kind, e.Name)
				continue
			}
			if e.Host != "drains" || e.Code != 0 {
				t.Errorf("seed %d: the exited entry is host %q code %d, want drains with code 0", seed, e.Host, e.Code)
			}
			cleanEnds++
		}
		// The end state: recovery brought both hosts back, each holding
		// exactly its latest incarnation's handle.
		for _, host := range []string{"drains", "ignores"} {
			var open, inc int
			for _, e := range r.OpenEntries() {
				if e.Kind == resourcetrack.KindFile && e.Name == "held.txt" && e.Host == host {
					open++
					inc = e.Inc
				}
			}
			if open != 1 {
				t.Errorf("seed %d: %s has %d open held.txt entries, want 1 (the latest incarnation's)", seed, host, open)
				continue
			}
			if inc >= 1 {
				restarted++ // an earlier incarnation of this host was terminated
			}
		}
	}
	if cleanEnds == 0 {
		t.Fatal("vacuous: no clean end in 5 seeds")
	}
	if restarted == 0 {
		t.Fatal("vacuous: no termination-and-restart in 5 seeds")
	}
}

package sched

// Race POC "AW": the device boundary is a frame, not a goroutine (the
// frames are internal/devmark's).
//
// A device runs on the goroutine that calls it, as it does without the
// race switch. What the race filter needs to know is whether an access
// was made by device code; it reads that from the access's stack: the
// first marker frame below the access, scanning from the top, says whose
// code it is.
//
//   - devmark.Call (with the scheduler as its Depth): a call into a device (the World layer's wrappers around
//     the program's FS, files and network; the kit's own calls into a
//     device: fault injection, lifecycle hooks, the harness's network
//     calls; a device's timer on the loop). Device code.
//   - devmark.Go: the body of a device's own goroutine (one started on a
//     device's World, or from inside a device call). Device code.
//   - devmark.Prog: the program's code called back from inside a device call
//     (a WalkDir callback). The program's again.
//
// The callers call devmark.Call themselves, not a method here: a frame of
// this package below a device's code (inlined or not: stacks expand
// inlined calls) would make the stall sampler take the goroutine for one
// parked in the scheduler, and dst explain cut the stack there.

// DevInside reports whether the running task is inside a device call:
// a goroutine it starts now (World.Go, a context's AfterDone, a timer's
// AfterFunc) is device code (dst wraps its body in devmark.Go).
//
//go:norace
func (s *Scheduler) DevInside() bool { return s.cur != nil && s.cur.devDepth > 0 }

// DevEnter and DevLeave (internal/devmark's Depth) keep the running task's device-call depth (the
// scheduler's state: go:norace, as the rest of it under the switch).
//
//go:norace
func (s *Scheduler) DevEnter() any {
	t := s.cur
	if t != nil {
		t.devDepth++
		if t.devDepth == 1 {
			s.raceDevTokAcquire() // AW-2 only (DST_AW_TOKEN=1)
			s.raceDevHide(t)      // AW2-c (DST_AW_DEVHIDE=1)
		}
	}
	return t
}

//go:norace
func (s *Scheduler) DevLeave(v any) {
	if t, _ := v.(*Task); t != nil {
		t.devDepth--
		if t.devDepth == 0 {
			s.raceDevUnhide(t)
			s.raceDevTokRelease()
			s.raceTimerTokRelease() // AW2-a (DST_AW_TIMERTOK=1)
		}
	}
}

// ProgEnter and ProgLeave bracket the program's code called back from
// inside a device call (devmark.Prog): its synchronisation is seen again
// (AW2-c), and hidden again after.
//
//go:norace
func (s *Scheduler) ProgEnter() { s.raceProgEnter(s.cur) }

//go:norace
func (s *Scheduler) ProgLeave() { s.raceProgLeave(s.cur) }

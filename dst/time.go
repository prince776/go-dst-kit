package dst

import (
	"math"
	"time"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// Timer is time.Timer for a World.
//
// Verified:
//   - [timers-match-go] A small program of Sleeps, AfterFuncs with their
//     Stops, selects on two timers and a Mutex has in a simulation, over
//     the seeds, the outcomes Go's rules allow it and no other; with exact
//     time, those in which time passes only while all goroutines wait, and
//     then goroutines that hold and ask for locks at different times get
//     them in the order Go gives them (internal/outcomes).
//   - [timer-chans-receive-only] A Timer's and a Ticker's C, and Done's
//     channel, are receive-only in both Worlds, as time.Timer.C and
//     ctx.Done() are: Send, TrySend, OnSend and Close panic on them.
//   - [timer-chans-unbuffered] In a simulation a timer's or ticker's C
//     reports Len and Cap 0, as Go 1.23's synchronous timer channels do;
//     a fired value waits for its receiver and Stop or Reset discards it.
//   - [ticker-reset-positive] Ticker.Reset panics for a non-positive
//     period in both Worlds, as time.Ticker's does.
//   - [huge-durations-saturate] A timer, ticker, Sleep or context or net
//     deadline of a duration std's runtime would saturate (runtime/time.go's
//     when pins a too-far fire time to maxWhen, so it never fires) doesn't
//     fire within a run: the duration or deadline can't overflow into the
//     past. One short of the bound fires at its true time, and every
//     duration in range behaves exactly as before.
type Timer struct {
	C    Chan[time.Time]
	real *time.Timer
	w    *World
	ev   sched.Timer
	r    timerRace // race detection's (nothing without -race)
	fn   func()    // AfterFunc
}

// NewTimer is time.NewTimer.
func (w *World) NewTimer(d time.Duration) *Timer {
	if w.s == nil {
		t := time.NewTimer(d)
		return &Timer{C: RecvOnly(t.C), real: t}
	}
	w.deadUse("start a timer")
	t := &Timer{C: Chan[time.Time]{sim: newTimerChan(w.s)}, w: w}
	if w.s.Owns() { // else another run's World ([misuse-reported])
		t.arm(d)
	}
	return t
}

// AfterFunc is time.AfterFunc: fn runs in its own goroutine after d.
func (w *World) AfterFunc(d time.Duration, fn func()) *Timer {
	if w.s == nil {
		return &Timer{real: time.AfterFunc(d, fn)}
	}
	nilFunc(fn == nil, "World.AfterFunc")
	w.deadUse("start a timer")
	t := &Timer{w: w, fn: fn}
	if sched.RaceSim() {
		// Race detection: the goroutine's name is fn's, and its body is
		// device code when a device's World or a device call starts it.
		t.r.setName(funcName(fn))
		t.fn = devGoBody(w, fn)
	}
	if w.s.Owns() {
		t.arm(d)
	}
	return t
}

// Tick is time.Tick: a ticker's channel, nil (the zero Chan) for d <= 0.
func (w *World) Tick(d time.Duration) Chan[time.Time] {
	if w.s == nil {
		if c := time.Tick(d); c != nil {
			return RecvOnly(c)
		}
		return Chan[time.Time]{}
	}
	if d <= 0 {
		return Chan[time.Time]{}
	}
	return w.NewTicker(d).C
}

// After is time.After.
func (w *World) After(d time.Duration) Chan[time.Time] { return w.NewTimer(d).C }

func (t *Timer) arm(d time.Duration) {
	s, m := t.w.s, t.w.m
	// d by this host's clock; a timer whose incarnation died never
	// fires ([dead-runs-nothing]).
	if sched.RaceSim() {
		// Race detection: arming happens before the callback (Fire's
		// SpawnAfter acquires it), or before the receive of the value
		// Fire sends ([race-timer-chan-edge]), as resetTimer's release
		// in Go. The token is this arming's own: a later Reset arms a
		// fresh one, so a fired value or callback not yet taken keeps
		// its arming's clock ([race-timer-token-per-arm]). The
		// callback's name was read on the task that made the timer
		// (AfterFunc), so the loop never reads the program's closure.
		t.r.setTok(raceArmToken())
	}
	t.ev = s.AtFire(m.Inc(), m.TrueAfter(d), (*timerFire)(t))
}

// timerFire is a Timer's expiry, as a sched.Firer (no closure per arm).
type timerFire Timer

// Fire runs on the scheduler's loop and reads what the arming task wrote:
// go:norace, as the scheduler's own state is (race detection).
//
//go:norace
func (f *timerFire) Fire() {
	t := (*Timer)(f)
	if t.fn != nil {
		if sched.RaceSim() {
			// The callback acquires what arm released, as its task's
			// first act: no closure of ours runs below it.
			t.w.s.SpawnAfter(t.w.m, "AfterFunc "+t.r.nameOf(), t.fn, t.r.token())
			return
		}
		t.w.s.Spawn(t.w.m, "AfterFunc "+funcName(t.fn), t.fn)
		return
	}
	t.C.sim.TrySendTimer(t.w.Now(), t.r.token()) // the value carries the arming ([race-timer-chan-edge])
}

// Stop is (*time.Timer).Stop. In a simulated World, as in Go 1.23+, no
// stale value is received after Stop returns. In the real World it is
// the time package's Stop, with the timer semantics of the main module's
// go.mod: before go 1.23 (or with GODEBUG asynctimerchan=1) a value sent
// before Stop may still be received after it.
func (t *Timer) Stop() bool {
	if t.real != nil {
		return t.real.Stop()
	}
	if !t.w.s.Owns() {
		return false // a timer of another run ([misuse-reported])
	}
	stopped := t.ev.Stop()
	if t.C.sim != nil && t.C.sim.DrainTimer() {
		stopped = true // fired but not yet received: as if stopped in time
	}
	return stopped
}

// Reset is (*time.Timer).Reset.
func (t *Timer) Reset(d time.Duration) bool {
	if t.real != nil {
		return t.real.Reset(d)
	}
	if !t.w.s.Owns() {
		return false
	}
	active := t.Stop()
	t.arm(d)
	return active
}

// Ticker is time.Ticker for a World.
type Ticker struct {
	C    Chan[time.Time]
	real *time.Ticker
	w    *World
	d    time.Duration
	r    tickerRace // race detection's (nothing without -race)
	ev   sched.Timer
}

// NewTicker is time.NewTicker. Like Go's, it drops ticks for a slow
// receiver.
func (w *World) NewTicker(d time.Duration) *Ticker {
	if d <= 0 {
		panic("non-positive interval for NewTicker")
	}
	if w.s == nil {
		t := time.NewTicker(d)
		return &Ticker{C: RecvOnly(t.C), real: t}
	}
	w.deadUse("start a ticker")
	t := &Ticker{C: Chan[time.Time]{sim: newTimerChan(w.s)}, w: w, d: d}
	if w.s.Owns() {
		t.armed()
		t.arm()
	}
	return t
}

// armed is a ticker's arming, from the task that made or reset it: under
// race detection it happens before the receive of every tick it sends
// ([race-timer-chan-edge]), as newTimer's and resetTimer's release in Go
// (a tick's own re-arm, on the loop, releases nothing). Each arming has a
// token of its own ([race-timer-token-per-arm]).
func (t *Ticker) armed() {
	if sched.RaceSim() {
		t.r.setTok(raceArmToken())
	}
}

func (t *Ticker) arm() {
	s, m := t.w.s, t.w.m
	at := m.TrueAfter(t.d)
	if at == math.MaxInt64 {
		// The clock can no longer say "later" (TrueAfter saturates at the
		// Duration bound): a tick at it would re-arm at the same instant
		// forever. The last tick stands, as std's ticker stops once its
		// next fire passes maxWhen ([huge-durations-saturate]).
		return
	}
	t.ev = s.AtFire(m.Inc(), at, (*tickFire)(t))
}

// tickFire is a Ticker's tick, as a sched.Firer (no closure per tick).
type tickFire Ticker

func (f *tickFire) Fire() {
	t := (*Ticker)(f)
	t.C.sim.TrySendTimer(t.w.Now(), t.r.token()) // the tick carries the arming ([race-timer-chan-edge])
	t.arm()
}

// Stop is (*time.Ticker).Stop.
func (t *Ticker) Stop() {
	if t.real != nil {
		t.real.Stop()
		return
	}
	if !t.w.s.Owns() {
		return
	}
	t.ev.Stop()
	t.C.sim.DrainTimer()
}

// Reset is (*time.Ticker).Reset.
func (t *Ticker) Reset(d time.Duration) {
	if d <= 0 {
		panic("non-positive interval for Ticker.Reset") // as time's ([ticker-reset-positive])
	}
	if t.real != nil {
		t.real.Reset(d)
		return
	}
	if !t.w.s.Owns() {
		return
	}
	t.Stop()
	t.d = d
	t.armed()
	t.arm()
}

// newTimerChan is a timer's or ticker's C: simulated, receive-only.
func newTimerChan(s *sched.Scheduler) *sched.Chan[time.Time] {
	c := sched.NewChan[time.Time](s, 1)
	c.Kind = recvOnly | timerChan
	return c
}

package dsttest_test

import (
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

// atomicCounter is what the limiter needs of an atomic int64: dst.Int64 and
// sync/atomic's Int64 both have it.
type atomicCounter interface {
	Load() int64
	Store(int64)
	Add(int64) int64
	CompareAndSwap(old, new int64) bool
}

// limiter admits at most max requests at once, lock-free, and records
// the most it ever had in flight. Its two plants are lock-free races
// that only an interleaving between two atomic operations shows:
//   - checkThenAct: it checks the count with a Load and takes a slot with
//     an Add, so two requests that both see max-1 both get in;
//   - lostPeak: it raises the peak with a Load and a Store, so a smaller
//     peak can overwrite a larger one stored in between.
type limiter[T any, P interface {
	*T
	atomicCounter
}] struct {
	inflight, peak T
	max            int64
	checkThenAct   bool
	lostPeak       bool
}

func (l *limiter[T, P]) acquire() bool {
	in := P(&l.inflight)
	if l.checkThenAct {
		if in.Load() >= l.max {
			return false
		}
		l.notePeak(in.Add(1))
		return true
	}
	for {
		n := in.Load()
		if n >= l.max {
			return false
		}
		if in.CompareAndSwap(n, n+1) {
			l.notePeak(n + 1)
			return true
		}
	}
}

func (l *limiter[T, P]) release() { P(&l.inflight).Add(-1) }

func (l *limiter[T, P]) notePeak(n int64) {
	peak := P(&l.peak)
	if l.lostPeak {
		if n > peak.Load() {
			peak.Store(n)
		}
		return
	}
	for {
		p := peak.Load()
		if n <= p || peak.CompareAndSwap(p, n) {
			return
		}
	}
}

// limiterRun runs 4 clients of a limiter of 2 slots, each making 20
// requests that hold a slot for a few milliseconds, and checks that no
// more than 2 are ever in flight and that the limiter's peak never falls
// (Always), and is the most that were (Final). It returns the seed's
// failure.
func limiterRun[T any, P interface {
	*T
	atomicCounter
}](seed uint64, checkThenAct, lostPeak bool) error {
	r := dsttest.RunSeed(seed, dsttest.Options{FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond}, func(h *dsttest.Harness) {
		l := &limiter[T, P]{max: 2, checkThenAct: checkThenAct, lostPeak: lostPeak}
		var active, most int64 // what the clients hold, kept by them
		for range 4 {
			h.Go(func(w *dst.World) {
				for range 20 {
					if !l.acquire() {
						w.Sleep(time.Millisecond)
						continue
					}
					active++
					most = max(most, active)
					w.Sleep(time.Duration(1+w.Rand().IntN(3)) * time.Millisecond)
					active--
					l.release()
				}
			})
		}
		h.Always("at most 2 in flight", func() error {
			if active > l.max {
				return fmt.Errorf("%d requests in flight, the limit is %d", active, l.max)
			}
			return nil
		})
		var seen int64 // the peak at the last step
		h.Always("the peak never falls", func() error {
			p := P(&l.peak).Load()
			if p < seen {
				return fmt.Errorf("the limiter's peak fell from %d to %d", seen, p)
			}
			seen = p
			return nil
		})
		h.Final("the peak is the most in flight", func(*dst.World) error {
			if p := P(&l.peak).Load(); p != most {
				return fmt.Errorf("the limiter's peak is %d, but %d were in flight", p, most)
			}
			return nil
		})
	}, nil)
	return r.Err
}

// Verifies: [atomic-is-a-scheduling-point]
// The plant: a lock-free limiter's check-then-act on one atomic and its
// lost update on another are races only an interleaving between two
// atomic operations shows. Fails if, over 40 seeds, either plant with
// dst atomics fails no seed; or the correct limiter fails any; or (the
// negative case) either plant fails any seed with sync/atomic's Int64,
// whose operations the simulation can't interleave.
func TestAtomicPlantFoundByInterleaving(t *testing.T) {
	const seeds = 40
	count := func(run func(seed uint64) error) (n int, first error) {
		for seed := uint64(1); seed <= seeds; seed++ {
			if err := run(seed); err != nil {
				if n++; first == nil {
					first = err
				}
			}
		}
		return n, first
	}
	for _, c := range []struct {
		name                   string
		checkThenAct, lostPeak bool
	}{{"correct", false, false}, {"check-then-act", true, false}, {"lost peak", false, true}} {
		dn, derr := count(func(s uint64) error { return limiterRun[dst.Int64](s, c.checkThenAct, c.lostPeak) })
		rn, rerr := count(func(s uint64) error { return limiterRun[atomic.Int64](s, c.checkThenAct, c.lostPeak) })
		t.Logf("%s: %d of %d seeds fail with dst atomics, %d with sync/atomic", c.name, dn, seeds, rn)
		switch {
		case c.name == "correct" && dn+rn > 0:
			t.Errorf("the correct limiter failed: %v %v", derr, rerr)
		case c.name != "correct" && dn == 0:
			t.Errorf("%s: no seed caught it with dst atomics", c.name)
		case rn > 0:
			t.Errorf("negative case: %s failed with sync/atomic (%v): the plant isn't an interleaving between atomics", c.name, rerr)
		}
	}
}

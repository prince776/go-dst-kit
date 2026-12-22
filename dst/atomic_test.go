package dst_test

import (
	"errors"
	"math/rand/v2"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Verifies: [atomic-is-sync-atomic]
// Fails if: a typed atomic's size or alignment differs from sync/atomic's,
// or, in the real World, any of 2000 random operations (every method of
// every type) returns something else than sync/atomic's on a twin
// variable, or leaves another value.
func TestAtomicIsSyncAtomic(t *testing.T) {
	sizes := []struct {
		name               string
		std, dst           uintptr
		stdAlign, dstAlign uintptr
	}{
		{"Int32", unsafe.Sizeof(atomic.Int32{}), unsafe.Sizeof(dst.Int32{}), unsafe.Alignof(atomic.Int32{}), unsafe.Alignof(dst.Int32{})},
		{"Int64", unsafe.Sizeof(atomic.Int64{}), unsafe.Sizeof(dst.Int64{}), unsafe.Alignof(atomic.Int64{}), unsafe.Alignof(dst.Int64{})},
		{"Uint32", unsafe.Sizeof(atomic.Uint32{}), unsafe.Sizeof(dst.Uint32{}), unsafe.Alignof(atomic.Uint32{}), unsafe.Alignof(dst.Uint32{})},
		{"Uint64", unsafe.Sizeof(atomic.Uint64{}), unsafe.Sizeof(dst.Uint64{}), unsafe.Alignof(atomic.Uint64{}), unsafe.Alignof(dst.Uint64{})},
		{"Uintptr", unsafe.Sizeof(atomic.Uintptr{}), unsafe.Sizeof(dst.Uintptr{}), unsafe.Alignof(atomic.Uintptr{}), unsafe.Alignof(dst.Uintptr{})},
		{"Bool", unsafe.Sizeof(atomic.Bool{}), unsafe.Sizeof(dst.Bool{}), unsafe.Alignof(atomic.Bool{}), unsafe.Alignof(dst.Bool{})},
		{"Pointer", unsafe.Sizeof(atomic.Pointer[int]{}), unsafe.Sizeof(dst.Pointer[int]{}), unsafe.Alignof(atomic.Pointer[int]{}), unsafe.Alignof(dst.Pointer[int]{})},
		{"Value", unsafe.Sizeof(atomic.Value{}), unsafe.Sizeof(dst.Value{}), unsafe.Alignof(atomic.Value{}), unsafe.Alignof(dst.Value{})},
	}
	for _, s := range sizes {
		if s.std != s.dst || s.stdAlign != s.dstAlign {
			t.Errorf("%s: size %d align %d, sync/atomic's %d and %d", s.name, s.dst, s.dstAlign, s.std, s.stdAlign)
		}
	}
	var (
		si32 atomic.Int32
		di32 dst.Int32
		si64 atomic.Int64
		di64 dst.Int64
		su32 atomic.Uint32
		du32 dst.Uint32
		su64 atomic.Uint64
		du64 dst.Uint64
		sup  atomic.Uintptr
		dup  dst.Uintptr
		sb   atomic.Bool
		db   dst.Bool
		sp   atomic.Pointer[int]
		dp   dst.Pointer[int]
		sv   atomic.Value
		dv   dst.Value
	)
	ptrs := []*int{nil, new(int), new(int)}
	vals := []any{1, 2, 3}
	r := rand.New(rand.NewPCG(1, 2))
	for i := range 2000 {
		a, b := r.Int64N(4)-1, r.Int64N(4)-1
		p, q := ptrs[r.IntN(3)], ptrs[r.IntN(3)]
		u, v := vals[r.IntN(3)], vals[r.IntN(3)]
		op := r.IntN(7)
		var got, want []any
		ints := func(sOp, dOp func() any) { want, got = append(want, sOp()), append(got, dOp()) }
		switch op {
		case 0:
			ints(func() any { return si32.Load() }, func() any { return di32.Load() })
			ints(func() any { return si64.Load() }, func() any { return di64.Load() })
			ints(func() any { return su32.Load() }, func() any { return du32.Load() })
			ints(func() any { return su64.Load() }, func() any { return du64.Load() })
			ints(func() any { return sup.Load() }, func() any { return dup.Load() })
			ints(func() any { return sb.Load() }, func() any { return db.Load() })
			ints(func() any { return sp.Load() }, func() any { return dp.Load() })
			ints(func() any { return sv.Load() }, func() any { return dv.Load() })
		case 1:
			ints(func() any { si32.Store(int32(a)); return nil }, func() any { di32.Store(int32(a)); return nil })
			ints(func() any { si64.Store(a); return nil }, func() any { di64.Store(a); return nil })
			ints(func() any { su32.Store(uint32(a)); return nil }, func() any { du32.Store(uint32(a)); return nil })
			ints(func() any { su64.Store(uint64(a)); return nil }, func() any { du64.Store(uint64(a)); return nil })
			ints(func() any { sup.Store(uintptr(a)); return nil }, func() any { dup.Store(uintptr(a)); return nil })
			ints(func() any { sb.Store(a > 0); return nil }, func() any { db.Store(a > 0); return nil })
			ints(func() any { sp.Store(p); return nil }, func() any { dp.Store(p); return nil })
			ints(func() any { sv.Store(u); return nil }, func() any { dv.Store(u); return nil })
		case 2:
			ints(func() any { return si32.Swap(int32(a)) }, func() any { return di32.Swap(int32(a)) })
			ints(func() any { return si64.Swap(a) }, func() any { return di64.Swap(a) })
			ints(func() any { return su32.Swap(uint32(a)) }, func() any { return du32.Swap(uint32(a)) })
			ints(func() any { return su64.Swap(uint64(a)) }, func() any { return du64.Swap(uint64(a)) })
			ints(func() any { return sup.Swap(uintptr(a)) }, func() any { return dup.Swap(uintptr(a)) })
			ints(func() any { return sb.Swap(a > 0) }, func() any { return db.Swap(a > 0) })
			ints(func() any { return sp.Swap(p) }, func() any { return dp.Swap(p) })
			ints(func() any { return sv.Swap(u) }, func() any { return dv.Swap(u) })
		case 3:
			ints(func() any { return si32.CompareAndSwap(int32(a), int32(b)) }, func() any { return di32.CompareAndSwap(int32(a), int32(b)) })
			ints(func() any { return si64.CompareAndSwap(a, b) }, func() any { return di64.CompareAndSwap(a, b) })
			ints(func() any { return su32.CompareAndSwap(uint32(a), uint32(b)) }, func() any { return du32.CompareAndSwap(uint32(a), uint32(b)) })
			ints(func() any { return su64.CompareAndSwap(uint64(a), uint64(b)) }, func() any { return du64.CompareAndSwap(uint64(a), uint64(b)) })
			ints(func() any { return sup.CompareAndSwap(uintptr(a), uintptr(b)) }, func() any { return dup.CompareAndSwap(uintptr(a), uintptr(b)) })
			ints(func() any { return sb.CompareAndSwap(a > 0, b > 0) }, func() any { return db.CompareAndSwap(a > 0, b > 0) })
			ints(func() any { return sp.CompareAndSwap(p, q) }, func() any { return dp.CompareAndSwap(p, q) })
			if sv.Load() != nil { // CompareAndSwap of an empty Value with a non-nil old does nothing; both agree
				ints(func() any { return sv.CompareAndSwap(u, v) }, func() any { return dv.CompareAndSwap(u, v) })
			}
		case 4:
			ints(func() any { return si32.Add(int32(a)) }, func() any { return di32.Add(int32(a)) })
			ints(func() any { return si64.Add(a) }, func() any { return di64.Add(a) })
			ints(func() any { return su32.Add(uint32(a)) }, func() any { return du32.Add(uint32(a)) })
			ints(func() any { return su64.Add(uint64(a)) }, func() any { return du64.Add(uint64(a)) })
			ints(func() any { return sup.Add(uintptr(a)) }, func() any { return dup.Add(uintptr(a)) })
		case 5:
			ints(func() any { return si32.And(int32(a)) }, func() any { return di32.And(int32(a)) })
			ints(func() any { return si64.And(a) }, func() any { return di64.And(a) })
			ints(func() any { return su32.And(uint32(a)) }, func() any { return du32.And(uint32(a)) })
			ints(func() any { return su64.And(uint64(a)) }, func() any { return du64.And(uint64(a)) })
			ints(func() any { return sup.And(uintptr(a)) }, func() any { return dup.And(uintptr(a)) })
		case 6:
			ints(func() any { return si32.Or(int32(a)) }, func() any { return di32.Or(int32(a)) })
			ints(func() any { return si64.Or(a) }, func() any { return di64.Or(a) })
			ints(func() any { return su32.Or(uint32(a)) }, func() any { return du32.Or(uint32(a)) })
			ints(func() any { return su64.Or(uint64(a)) }, func() any { return du64.Or(uint64(a)) })
			ints(func() any { return sup.Or(uintptr(a)) }, func() any { return dup.Or(uintptr(a)) })
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("op %d (case %d): dst %v, sync/atomic %v", i, op, got, want)
		}
		state := func(vs ...any) []any { return vs }
		if s, d := state(si32.Load(), si64.Load(), su32.Load(), su64.Load(), sup.Load(), sb.Load(), sp.Load(), sv.Load()),
			state(di32.Load(), di64.Load(), du32.Load(), du64.Load(), dup.Load(), db.Load(), dp.Load(), dv.Load()); !reflect.DeepEqual(s, d) {
			t.Fatalf("after op %d (case %d): dst holds %v, sync/atomic %v", i, op, d, s)
		}
	}
}

// lostAtomicUpdate runs two goroutines that each Load a counter and Store
// one more, and returns the counter (2, or 1 if an update was lost). With
// raw, the counter is a sync/atomic one.
func lostAtomicUpdate(seed uint64, raw bool) int64 {
	var x dst.Int64
	var r atomic.Int64
	simworld.Run(simworld.Options{Seed: seed}, func(w *dst.World) {
		var wg dst.WaitGroup
		for range 2 {
			wg.Go(w, func() {
				if raw {
					r.Store(r.Load() + 1)
					return
				}
				x.Store(x.Load() + 1)
			})
		}
		wg.Wait()
	})
	if raw {
		return r.Load()
	}
	return x.Load()
}

// Verifies: [atomic-is-a-scheduling-point]
// Fails if: over 200 seeds, a Load and a Store by each of two goroutines
// never lose an update (no seed runs the other goroutine between them), or
// always do. The negative case: with sync/atomic the same program never
// loses one (nothing runs between its Load and Store).
func TestAtomicIsASchedulingPoint(t *testing.T) {
	seen, raw := map[int64]int{}, map[int64]int{}
	for seed := uint64(1); seed <= 200; seed++ {
		seen[lostAtomicUpdate(seed, false)]++
		raw[lostAtomicUpdate(seed, true)]++
	}
	if seen[1] == 0 || seen[2] == 0 {
		t.Fatalf("dst atomics: outcomes %v, want both 1 (a lost update) and 2", seen)
	}
	if raw[1] != 0 {
		t.Fatalf("negative case: sync/atomic lost an update (%v): the program isn't the one meant", raw)
	}
}

// Verifies: [atomic-skip-when-alone]
// Fails if: a goroutine's 1000 atomic operations, with no other goroutine
// runnable, add any step to its run; or (the negative case) the same
// operations while another goroutine is runnable add none.
func TestAtomicSkipWhenAlone(t *testing.T) {
	steps := func(ops int, other bool) uint64 {
		var x dst.Int64
		r := simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
			if other {
				w.Go(func() {
					for range 1000 {
						runtimeGosched(w)
					}
				})
			}
			for i := range ops {
				x.Add(int64(x.Load()) + int64(i))
			}
			w.Sleep(time.Second)
		})
		if r.Err != nil {
			t.Fatal(r.Err)
		}
		return r.Steps
	}
	if with, without := steps(1000, false), steps(0, false); with != without {
		t.Fatalf("alone: %d steps with 1000 atomic operations, %d without", with, without)
	}
	if with, without := steps(1000, true), steps(0, true); with <= without {
		t.Fatalf("negative case: beside a runnable goroutine, %d steps with the operations, %d without", with, without)
	}
}

// runtimeGosched is a scheduling point that keeps the goroutine runnable.
func runtimeGosched(w *dst.World) { w.Sleep(0) }

// Verifies: [atomic-spin-progresses]
// Fails if: a goroutine spinning on a flag that a sleeping goroutine sets
// at 1s doesn't see it set (time doesn't advance under the spin); 60
// reads of an atomic, with a timer pending, move time (they aren't a
// spin), or 70 don't; or a spin that nothing will ever end is reported
// as a deadlock, or not as a livelock naming the atomics.
func TestAtomicSpinProgresses(t *testing.T) {
	var at time.Duration
	r := simworld.Run(simworld.Options{Seed: 1, MaxSteps: 1 << 20}, func(w *dst.World) {
		var flag dst.Bool
		start := w.Now()
		w.Go(func() {
			w.Sleep(time.Second)
			flag.Store(true)
		})
		for !flag.Load() {
		}
		at = w.Since(start)
	})
	if r.Err != nil || at != time.Second {
		t.Fatalf("spin on a sleeper's flag: %v, saw it at %v (want 1s)", r.Err, at)
	}
	moved := func(reads int) time.Duration {
		var d time.Duration
		r := simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
			var x dst.Int64
			w.Go(func() { w.Sleep(time.Hour) })
			w.Sleep(time.Millisecond) // the sleeper is asleep
			start := w.Now()
			for range reads {
				x.Load()
			}
			d = w.Since(start)
		})
		if r.Err != nil {
			t.Fatal(r.Err)
		}
		return d
	}
	if d := moved(60); d != 0 {
		t.Fatalf("60 reads moved time by %v: they aren't a spin", d)
	}
	if d := moved(70); d == 0 {
		t.Fatalf("70 reads with nothing else happening didn't let time pass (a spin)")
	}
	r = simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
		var flag dst.Bool
		for !flag.Load() {
		}
	})
	var le *sched.LimitError
	var de *sched.DeadlockError
	if !errors.As(r.Err, &le) || errors.As(r.Err, &de) || !strings.Contains(r.Err.Error(), "spun on atomics") {
		t.Fatalf("a spin nothing ends: %v, want a LimitError about spinning on atomics", r.Err)
	}
}

// Verifies: [atomic-plain-off-task]
// Fails if: an atomic operation from a timer's callback (between steps),
// from a raw goroutine (no run's), or from a crash hook fails the run or
// isn't made; or (the negative case) the raw goroutine's World operation
// of another kind (w.Sleep) doesn't fail it.
func TestAtomicPlainOffTask(t *testing.T) {
	var x dst.Int64
	s := simworld.New(simworld.Options{Seed: 1})
	a := s.Machine("a")
	a.M.OnCrash(func() { x.Add(100) })
	r := s.Run(func(w *dst.World) {
		w.AfterFunc(time.Millisecond, func() { x.Add(1) })
		done := make(chan struct{})
		go func() { x.Add(10); close(done) }() //dst:ok the foreign goroutine under test
		<-done                                 //dst:ok it never waits on the World
		w.Sleep(time.Second)
		a.Crash()
	})
	if r.Err != nil || x.Load() != 111 {
		t.Fatalf("run: %v, counter %d (want 111: the timer's, the raw goroutine's and the hook's)", r.Err, x.Load())
	}
	r = simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
		done := make(chan struct{})
		go func() { w.Sleep(0); close(done) }() //dst:ok the foreign goroutine under test
		<-done                                  //dst:ok
		w.Sleep(time.Second)
	})
	var me *sched.MisuseError
	if !errors.As(r.Err, &me) {
		t.Fatalf("negative case: a raw goroutine's Sleep: %v, want a misuse", r.Err)
	}
}

// unchangedProgram uses channels, a mutex, timers and randomness, and no
// dst atomics.
func unchangedProgram(w *dst.World) {
	var mu dst.Mutex
	ch := dst.MakeChan[int](w, 2)
	n := 0
	var wg dst.WaitGroup
	for i := range 4 {
		wg.Go(w, func() {
			for j := range 5 {
				w.Sleep(time.Duration(w.Rand().IntN(10)) * time.Millisecond)
				mu.Lock()
				n += i * j
				mu.Unlock()
				ch.TrySend(n)
				ch.TryRecv()
			}
		})
	}
	wg.Wait()
}

// unchangedFingerprints are unchangedProgram's fingerprints for seeds 1 to
// 8, recorded before the typed atomics (main at 8416a3d) and again when
// events due together began to fire in a seeded order, and when
// WaitGroup.Wait became a scheduling point.
var unchangedFingerprints = []uint64{0xcf4ebb29877f71ed, 0x5920eaa661f2a713, 0x4f2ef4705461813b, 0x5109f76d3cfefb69, 0x6e1aab73ba4ebf8f, 0x406706b996a4eb7d, 0xd14c847cabdb4bc9, 0x7653c44f7687a201}

// Verifies: [atomic-unchanged-elsewhere]
// Fails if: a program with no dst atomics gets another fingerprint, for
// any of 8 seeds, than it got before the typed atomics.
func TestAtomicUnchangedElsewhere(t *testing.T) {
	var got []uint64
	for seed := uint64(1); seed <= 8; seed++ {
		r := simworld.Run(simworld.Options{Seed: seed}, unchangedProgram)
		if r.Err != nil {
			t.Fatal(r.Err)
		}
		got = append(got, r.Fingerprint)
	}
	if !reflect.DeepEqual(got, unchangedFingerprints) {
		t.Fatalf("fingerprints %#v, before the typed atomics %#v", got, unchangedFingerprints)
	}
}

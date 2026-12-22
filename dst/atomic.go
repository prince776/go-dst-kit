package dst

import (
	"sync/atomic"
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// The typed atomics: sync/atomic's Int32, Int64, Uint32, Uint64, Uintptr,
// Bool, Pointer and Value, for code that runs in a World. Each has
// sync/atomic's methods, its zero value (usable as is) and its size, and
// mustn't be copied after first use (go vet's copylocks checks it).
//
// In the real World each method is sync/atomic's, inlined, behind the
// one check every dst primitive makes (no simulation in the process).
// In a simulation each operation of a simulated goroutine is a
// scheduling point, so a race between two atomic operations (a check on
// one variable and an act on another, a read-modify-write made of a Load
// and a Store) is interleaved and explored, and a spin-wait on an atomic
// lets the goroutine it waits for run, and time pass.
//
// Verified:
//   - [atomic-is-sync-atomic] In the real World each operation is
//     sync/atomic's: the same results, the same size, no allocation
//     (both Worlds: the contract tests; dst's allocation tests; perf.sh's
//     Raw and Real pairs).
//   - [atomic-is-a-scheduling-point] In a simulation, another goroutine
//     may run before any operation of a simulated goroutine takes
//     effect: a lost update across a Load and a Store is found.
//   - [atomic-skip-when-alone] In a simulation, an operation when no
//     other goroutine is runnable and no timer is due takes no step:
//     nothing could have run in between.
//   - [atomic-spin-progresses] In a simulation, a goroutine that reads
//     one atomic spinReads (4) times with nothing else happening waits
//     until another goroutine takes a step or a timer fires: a spin-wait
//     on a goroutine that is sleeping lets time advance to its wake-up.
//     Time creeps there, a microsecond a round at first, so a loop that
//     reads an atomic once an item, and isn't waiting, takes little.
//     When nothing else can ever happen it goes on spinning rather than
//     a deadlock being reported, until spinning is all that has happened
//     for 30,000 rounds: then the run fails as a livelock.
//   - [atomic-plain-off-task] An operation that isn't a simulated
//     goroutine's (a callback between steps: an invariant reading a
//     counter, a timer; a crash hook; a goroutine of no run: a finalizer)
//     is sync/atomic's alone, with no scheduling point and no report: an
//     atomic never waits, so it can't hang a run, and it holds no state
//     that would name one.
//   - [atomic-unchanged-elsewhere] Code that uses no dst atomics schedules
//     exactly as before: its fingerprints are unchanged.

// noCopy makes go vet's copylocks report a copy of the struct holding it,
// as sync/atomic's types do.
type noCopy struct{}

func (*noCopy) Lock()   {}
func (*noCopy) Unlock() {}

// atomicPoint is the scheduling point before an atomic operation on the
// variable at p, for a simulated goroutine; it returns that goroutine's
// scheduler (nil for any other caller: [atomic-plain-off-task]).
func atomicPoint(p unsafe.Pointer, write bool) *sched.Scheduler {
	t := sched.CurrentTask()
	if t == nil {
		return nil
	}
	s := t.Sched()
	s.AtomicPoint(uintptr(p), write)
	return s
}

// atomicRead and atomicWrite are atomicPoint for an operation that
// reads, and one that writes (one argument each: the methods stay
// within the inliner's budget).
//
//go:noinline
func atomicRead(p unsafe.Pointer) { atomicPoint(p, false) }

//go:noinline
func atomicWrite(p unsafe.Pointer) { atomicPoint(p, true) }

// atomicCAS is a compare-and-swap's ending: a swap is a write.
func atomicCAS(s *sched.Scheduler, swapped bool) bool {
	if swapped && s != nil {
		s.AtomicWrote()
	}
	return swapped
}

// Int32 is sync/atomic's Int32 for code that runs in a World (see the
// typed atomics above). The zero value is zero.
type Int32 struct{ v atomic.Int32 }

// Load is (*atomic.Int32).Load.
func (x *Int32) Load() int32 {
	if sched.Active() {
		atomicRead(unsafe.Pointer(x))
	}
	return x.v.Load()
}

// Store is (*atomic.Int32).Store.
func (x *Int32) Store(val int32) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	x.v.Store(val)
}

// Swap is (*atomic.Int32).Swap.
func (x *Int32) Swap(new int32) (old int32) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	return x.v.Swap(new)
}

// CompareAndSwap is (*atomic.Int32).CompareAndSwap.
func (x *Int32) CompareAndSwap(old, new int32) (swapped bool) {
	if sched.Active() {
		return x.casSim(old, new)
	}
	return x.v.CompareAndSwap(old, new)
}

//go:noinline
func (x *Int32) casSim(old, new int32) bool {
	s := atomicPoint(unsafe.Pointer(x), false)
	return atomicCAS(s, x.v.CompareAndSwap(old, new))
}

// Add is (*atomic.Int32).Add.
func (x *Int32) Add(delta int32) (new int32) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	return x.v.Add(delta)
}

// And is (*atomic.Int32).And.
func (x *Int32) And(mask int32) (old int32) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	return x.v.And(mask)
}

// Or is (*atomic.Int32).Or.
func (x *Int32) Or(mask int32) (old int32) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	return x.v.Or(mask)
}

// Int64 is sync/atomic's Int64 for code that runs in a World (see the
// typed atomics above). The zero value is zero.
type Int64 struct{ v atomic.Int64 }

// Load is (*atomic.Int64).Load.
func (x *Int64) Load() int64 {
	if sched.Active() {
		atomicRead(unsafe.Pointer(x))
	}
	return x.v.Load()
}

// Store is (*atomic.Int64).Store.
func (x *Int64) Store(val int64) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	x.v.Store(val)
}

// Swap is (*atomic.Int64).Swap.
func (x *Int64) Swap(new int64) (old int64) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	return x.v.Swap(new)
}

// CompareAndSwap is (*atomic.Int64).CompareAndSwap.
func (x *Int64) CompareAndSwap(old, new int64) (swapped bool) {
	if sched.Active() {
		return x.casSim(old, new)
	}
	return x.v.CompareAndSwap(old, new)
}

//go:noinline
func (x *Int64) casSim(old, new int64) bool {
	s := atomicPoint(unsafe.Pointer(x), false)
	return atomicCAS(s, x.v.CompareAndSwap(old, new))
}

// Add is (*atomic.Int64).Add.
func (x *Int64) Add(delta int64) (new int64) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	return x.v.Add(delta)
}

// And is (*atomic.Int64).And.
func (x *Int64) And(mask int64) (old int64) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	return x.v.And(mask)
}

// Or is (*atomic.Int64).Or.
func (x *Int64) Or(mask int64) (old int64) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	return x.v.Or(mask)
}

// Uint32 is sync/atomic's Uint32 for code that runs in a World (see the
// typed atomics above). The zero value is zero.
type Uint32 struct{ v atomic.Uint32 }

// Load is (*atomic.Uint32).Load.
func (x *Uint32) Load() uint32 {
	if sched.Active() {
		atomicRead(unsafe.Pointer(x))
	}
	return x.v.Load()
}

// Store is (*atomic.Uint32).Store.
func (x *Uint32) Store(val uint32) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	x.v.Store(val)
}

// Swap is (*atomic.Uint32).Swap.
func (x *Uint32) Swap(new uint32) (old uint32) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	return x.v.Swap(new)
}

// CompareAndSwap is (*atomic.Uint32).CompareAndSwap.
func (x *Uint32) CompareAndSwap(old, new uint32) (swapped bool) {
	if sched.Active() {
		return x.casSim(old, new)
	}
	return x.v.CompareAndSwap(old, new)
}

//go:noinline
func (x *Uint32) casSim(old, new uint32) bool {
	s := atomicPoint(unsafe.Pointer(x), false)
	return atomicCAS(s, x.v.CompareAndSwap(old, new))
}

// Add is (*atomic.Uint32).Add.
func (x *Uint32) Add(delta uint32) (new uint32) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	return x.v.Add(delta)
}

// And is (*atomic.Uint32).And.
func (x *Uint32) And(mask uint32) (old uint32) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	return x.v.And(mask)
}

// Or is (*atomic.Uint32).Or.
func (x *Uint32) Or(mask uint32) (old uint32) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	return x.v.Or(mask)
}

// Uint64 is sync/atomic's Uint64 for code that runs in a World (see the
// typed atomics above). The zero value is zero.
type Uint64 struct{ v atomic.Uint64 }

// Load is (*atomic.Uint64).Load.
func (x *Uint64) Load() uint64 {
	if sched.Active() {
		atomicRead(unsafe.Pointer(x))
	}
	return x.v.Load()
}

// Store is (*atomic.Uint64).Store.
func (x *Uint64) Store(val uint64) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	x.v.Store(val)
}

// Swap is (*atomic.Uint64).Swap.
func (x *Uint64) Swap(new uint64) (old uint64) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	return x.v.Swap(new)
}

// CompareAndSwap is (*atomic.Uint64).CompareAndSwap.
func (x *Uint64) CompareAndSwap(old, new uint64) (swapped bool) {
	if sched.Active() {
		return x.casSim(old, new)
	}
	return x.v.CompareAndSwap(old, new)
}

//go:noinline
func (x *Uint64) casSim(old, new uint64) bool {
	s := atomicPoint(unsafe.Pointer(x), false)
	return atomicCAS(s, x.v.CompareAndSwap(old, new))
}

// Add is (*atomic.Uint64).Add.
func (x *Uint64) Add(delta uint64) (new uint64) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	return x.v.Add(delta)
}

// And is (*atomic.Uint64).And.
func (x *Uint64) And(mask uint64) (old uint64) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	return x.v.And(mask)
}

// Or is (*atomic.Uint64).Or.
func (x *Uint64) Or(mask uint64) (old uint64) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	return x.v.Or(mask)
}

// Uintptr is sync/atomic's Uintptr for code that runs in a World (see the
// typed atomics above). The zero value is zero.
type Uintptr struct{ v atomic.Uintptr }

// Load is (*atomic.Uintptr).Load.
func (x *Uintptr) Load() uintptr {
	if sched.Active() {
		atomicRead(unsafe.Pointer(x))
	}
	return x.v.Load()
}

// Store is (*atomic.Uintptr).Store.
func (x *Uintptr) Store(val uintptr) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	x.v.Store(val)
}

// Swap is (*atomic.Uintptr).Swap.
func (x *Uintptr) Swap(new uintptr) (old uintptr) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	return x.v.Swap(new)
}

// CompareAndSwap is (*atomic.Uintptr).CompareAndSwap.
func (x *Uintptr) CompareAndSwap(old, new uintptr) (swapped bool) {
	if sched.Active() {
		return x.casSim(old, new)
	}
	return x.v.CompareAndSwap(old, new)
}

//go:noinline
func (x *Uintptr) casSim(old, new uintptr) bool {
	s := atomicPoint(unsafe.Pointer(x), false)
	return atomicCAS(s, x.v.CompareAndSwap(old, new))
}

// Add is (*atomic.Uintptr).Add.
func (x *Uintptr) Add(delta uintptr) (new uintptr) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	return x.v.Add(delta)
}

// And is (*atomic.Uintptr).And.
func (x *Uintptr) And(mask uintptr) (old uintptr) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	return x.v.And(mask)
}

// Or is (*atomic.Uintptr).Or.
func (x *Uintptr) Or(mask uintptr) (old uintptr) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	return x.v.Or(mask)
}

// Bool is sync/atomic's Bool for code that runs in a World (see the
// typed atomics above). The zero value is false. It is sync/atomic's
// Bool, field for field, on sync/atomic's functions (its methods'
// wrappers would push these past the inliner's budget).
type Bool struct {
	_ noCopy
	v uint32
}

// b32 is val as Bool holds it (a bool's byte is 0 or 1; a branch would
// push Store and Swap past the inliner's budget).
func b32(val bool) uint32 { return uint32(*(*uint8)(unsafe.Pointer(&val))) }

// Load is (*atomic.Bool).Load.
func (x *Bool) Load() bool {
	if sched.Active() {
		atomicRead(unsafe.Pointer(x))
	}
	return atomic.LoadUint32(&x.v) != 0
}

// Store is (*atomic.Bool).Store.
func (x *Bool) Store(val bool) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	atomic.StoreUint32(&x.v, b32(val))
}

// Swap is (*atomic.Bool).Swap.
func (x *Bool) Swap(new bool) (old bool) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	return atomic.SwapUint32(&x.v, b32(new)) != 0
}

// CompareAndSwap is (*atomic.Bool).CompareAndSwap.
func (x *Bool) CompareAndSwap(old, new bool) (swapped bool) {
	if sched.Active() {
		return x.casSim(old, new)
	}
	return atomic.CompareAndSwapUint32(&x.v, b32(old), b32(new))
}

//go:noinline
func (x *Bool) casSim(old, new bool) bool {
	s := atomicPoint(unsafe.Pointer(x), false)
	return atomicCAS(s, atomic.CompareAndSwapUint32(&x.v, b32(old), b32(new)))
}

// Pointer is sync/atomic's Pointer[T] for code that runs in a World (see
// the typed atomics above). The zero value is a nil *T. It is
// sync/atomic's Pointer, field for field, on sync/atomic's functions.
type Pointer[T any] struct {
	_ [0]*T // no conversion between Pointer types (go.dev/issue/56603)
	_ noCopy
	v unsafe.Pointer
}

// Load is (*atomic.Pointer[T]).Load.
func (x *Pointer[T]) Load() *T {
	if sched.Active() {
		atomicRead(unsafe.Pointer(x))
	}
	return (*T)(atomic.LoadPointer(&x.v))
}

// Store is (*atomic.Pointer[T]).Store.
func (x *Pointer[T]) Store(val *T) { storePointer(&x.v, unsafe.Pointer(val)) }

// storePointer is Pointer's Store, on no type parameter: a store of a
// pointer is a call (its write barrier), and a generic method making it
// besides the check doesn't inline (it cost twice sync/atomic's Store);
// this, called from the inlined Store, is the one call more.
func storePointer(p *unsafe.Pointer, val unsafe.Pointer) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(p))
	}
	atomic.StorePointer(p, val)
}

// Swap is (*atomic.Pointer[T]).Swap.
func (x *Pointer[T]) Swap(new *T) (old *T) { return (*T)(swapPointer(&x.v, unsafe.Pointer(new))) }

// swapPointer is Pointer's Swap, on no type parameter (as storePointer).
func swapPointer(p *unsafe.Pointer, new unsafe.Pointer) unsafe.Pointer {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(p))
	}
	return atomic.SwapPointer(p, new)
}

// CompareAndSwap is (*atomic.Pointer[T]).CompareAndSwap.
func (x *Pointer[T]) CompareAndSwap(old, new *T) (swapped bool) {
	if sched.Active() {
		return x.casSim(old, new)
	}
	return atomic.CompareAndSwapPointer(&x.v, unsafe.Pointer(old), unsafe.Pointer(new))
}

//go:noinline
func (x *Pointer[T]) casSim(old, new *T) bool {
	s := atomicPoint(unsafe.Pointer(x), false)
	return atomicCAS(s, atomic.CompareAndSwapPointer(&x.v, unsafe.Pointer(old), unsafe.Pointer(new)))
}

// Value is sync/atomic's Value for code that runs in a World (see the
// typed atomics above): a value of one consistent type, Stored and
// Loaded atomically, panicking as sync/atomic's does on nil or a change
// of type. The zero value Loads nil.
type Value struct{ v atomic.Value }

// Load is (*atomic.Value).Load.
func (x *Value) Load() any {
	if sched.Active() {
		atomicRead(unsafe.Pointer(x))
	}
	return x.v.Load()
}

// Store is (*atomic.Value).Store.
func (x *Value) Store(val any) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	x.v.Store(val)
}

// Swap is (*atomic.Value).Swap.
func (x *Value) Swap(new any) (old any) {
	if sched.Active() {
		atomicWrite(unsafe.Pointer(x))
	}
	return x.v.Swap(new)
}

// CompareAndSwap is (*atomic.Value).CompareAndSwap.
func (x *Value) CompareAndSwap(old, new any) (swapped bool) {
	if sched.Active() {
		return x.casSim(old, new)
	}
	return x.v.CompareAndSwap(old, new)
}

//go:noinline
func (x *Value) casSim(old, new any) bool {
	s := atomicPoint(unsafe.Pointer(x), false)
	return atomicCAS(s, x.v.CompareAndSwap(old, new))
}

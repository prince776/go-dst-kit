package dst

import (
	"fmt"
	"math/rand/v2"
	"sync"
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// Pool is sync.Pool for code that runs in a World. In the real World it
// is a sync.Pool (a goroutine outside every simulation pays one atomic
// load more). Inside a simulation each process has a pool of
// its own for every Pool, emptied when the process crashes, so an object
// never crosses into another simulation (a pool is usually a
// package-level variable, shared by every simulation in the process) or
// another process. Within it, Get and Put behave as sync.Pool's may, each
// choice drawn from the run's randomness: Get returns one of the objects
// Put, chosen at random, three times in four when there are any, and
// otherwise New's result (nil for a nil New); Put keeps up to 32 objects,
// dropping one at random beyond that. So code that uses an object after
// Put, or relies on Get returning a fresh one, meets the bug a real pool
// would show it, on a seed that replays.
//
// Verified:
//   - [pools-dont-cross-seeds] An object Put in one simulation is never
//     returned by Get in another, nor in another process, nor in the same
//     process after it crashed; from a goroutine or from a callback the
//     scheduler runs between steps (a timer), which uses its process's
//     pool (the simulation's own for its own callbacks), never the
//     process-wide one. In the real World, Put then Get can
//     return the same object.
//   - [pools-reuse] Inside a simulation, Get returns an object Put
//     earlier in the same process on some seeds and New's on others, and
//     which one is a function of the seed: a seed replays its choices.
//   - [race-pool-edge] With race detection on (Options.Race in a -race
//     build), a Put happens before the Get that returns the object, as
//     sync.Pool's race annotations make it in Go (a release-merge on Put,
//     an acquire on Get, on the same hashed address, sync/pool.go's
//     poolRaceAddr): code that writes an object, puts it and gets it on
//     another goroutine isn't reported, and a write after Put is.
//
// Under -race, sync.Pool also drops one Put in four; the simulation's
// pool doesn't (it would draw from the run's randomness only with race
// detection on, and move the seed): its Get already returns New's object
// one time in four.
type Pool struct {
	// New, if set, makes a value when Get would return nil, as
	// sync.Pool's New does.
	New func() any

	p sync.Pool
}

// simPlace is where a simulated caller's pool lives: its scheduler and
// process (a goroutine's, or for a callback the loop runs between steps,
// the process that set it, nil for the simulation's own); ok false
// outside every simulation, where the process-wide sync.Pool serves.
func simPlace() (s *sched.Scheduler, m *sched.Machine, ok bool) {
	if !sched.Active() {
		return nil, nil, false
	}
	if t := sched.CurrentTask(); t != nil {
		return t.Sched(), t.Machine, true
	}
	if s := sched.CurrentLoop(); s != nil {
		return s, s.CallbackMachine(), true
	}
	return nil, nil, false
}

// simPool is one Pool's objects on one process incarnation.
type simPool struct{ items []any }

type poolKey struct {
	p   *Pool
	m   *sched.Machine
	inc int
}

type poolRandKey struct {
	m   *sched.Machine
	inc int
}

// local is the calling task's process's pool for p, and the stream its
// choices draw from: one per process incarnation, shared by its Pools.
func (p *Pool) local(s *sched.Scheduler, m *sched.Machine) (*simPool, *rand.Rand) {
	name, inc := "", 0
	if m != nil {
		name, inc = m.Name, m.Incarnation
	}
	sp := s.Local(poolKey{p, m, inc}, func() any { return new(simPool) }).(*simPool)
	r := s.Local(poolRandKey{m, inc}, func() any { return s.Rand(fmt.Sprintf("dst.Pool %s/%d", name, inc)) }).(*rand.Rand)
	return sp, r
}

// Get is (*sync.Pool).Get.
func (p *Pool) Get() any {
	if s, m, ok := simPlace(); ok {
		sp, r := p.local(s, m)
		if n := len(sp.items); n > 0 && r.IntN(4) != 0 {
			i := r.IntN(n)
			x := sp.items[i]
			sp.items[i] = sp.items[n-1]
			sp.items[n-1] = nil
			sp.items = sp.items[:n-1]
			if sched.RaceSim() {
				sched.RaceAcquire(poolRaceAddr(x)) // [race-pool-edge]: sync.Pool's Get
			}
			return x
		}
		if p.New == nil {
			return nil
		}
		return p.New()
	}
	if x := p.p.Get(); x != nil {
		return x
	}
	if p.New != nil {
		return p.New()
	}
	return nil
}

// Put is (*sync.Pool).Put.
func (p *Pool) Put(x any) {
	if x == nil {
		return // as sync.Pool
	}
	if s, m, ok := simPlace(); ok {
		sp, r := p.local(s, m)
		if sched.RaceSim() {
			sched.RaceReleaseMerge(poolRaceAddr(x)) // [race-pool-edge]: sync.Pool's Put
		}
		sp.items = append(sp.items, x)
		if n := len(sp.items); n > 32 {
			i := r.IntN(n)
			sp.items[i] = sp.items[n-1]
			sp.items[n-1] = nil
			sp.items = sp.items[:n-1]
		}
		return
	}
	p.p.Put(x)
}

// poolRaceHash and poolRaceAddr are sync.Pool's (sync/pool.go): the
// address a Put releases and a Get acquires under race detection, the
// object's pointer hashed into 128 slots so the edges' granularity is
// Go's ([race-pool-edge]).
var poolRaceHash [128]uint64

func poolRaceAddr(x any) unsafe.Pointer {
	ptr := uintptr((*[2]unsafe.Pointer)(unsafe.Pointer(&x))[1])
	h := uint32((uint64(uint32(ptr)) * 0x85ebca6b) >> 16)
	return unsafe.Pointer(&poolRaceHash[h%uint32(len(poolRaceHash))])
}

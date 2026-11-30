package dst

import (
	"fmt"
	"math/rand/v2"
	"sync"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// Pool is sync.Pool for code that runs in a World. In the real World it
// is a sync.Pool (a goroutine outside every simulation pays one atomic
// load more). Inside a simulation each machine (a process) has a pool of
// its own for every Pool, emptied when the machine crashes, so an object
// never crosses into another simulation (a pool is usually a
// package-level variable, shared by every simulation in the process) or
// another machine. Within it, Get and Put behave as sync.Pool's may, each
// choice drawn from the run's randomness: Get returns one of the objects
// Put, chosen at random, three times in four when there are any, and
// otherwise New's result (nil for a nil New); Put keeps up to 32 objects,
// dropping one at random beyond that. So code that uses an object after
// Put, or relies on Get returning a fresh one, meets the bug a real pool
// would show it, on a seed that replays.
//
// Verified:
//   - [pools-dont-cross-seeds] An object Put in one simulation is never
//     returned by Get in another, nor on another machine, nor on the same
//     machine after it crashed. In the real World, Put then Get can
//     return the same object.
//   - [pools-reuse] Inside a simulation, Get returns an object Put
//     earlier on the same machine on some seeds and New's on others, and
//     which one is a function of the seed: a seed replays its choices.
type Pool struct {
	// New, if set, makes a value when Get would return nil, as
	// sync.Pool's New does.
	New func() any

	p sync.Pool
}

// simulated reports whether the calling goroutine is a simulated one.
func simulated() bool { return sched.Active() && sched.CurrentTask() != nil }

// simPool is one Pool's objects on one machine incarnation.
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

// local is the calling task's machine's pool for p, and the stream its
// choices draw from: one per machine incarnation, shared by its Pools.
func (p *Pool) local(t *sched.Task) (*simPool, *rand.Rand) {
	s, m := t.Sched(), t.Machine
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
	if simulated() {
		sp, r := p.local(sched.CurrentTask())
		if n := len(sp.items); n > 0 && r.IntN(4) != 0 {
			i := r.IntN(n)
			x := sp.items[i]
			sp.items[i] = sp.items[n-1]
			sp.items[n-1] = nil
			sp.items = sp.items[:n-1]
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
	if simulated() {
		sp, r := p.local(sched.CurrentTask())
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

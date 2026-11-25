package sim

import (
	"math"
	"math/rand/v2"
	"time"

	"github.com/prince776/go-dst-kit/platform"
)

// Rand is a seeded pseudo-random generator, the only source of randomness
// in a simulation. It implements platform.Rand.
//
// Give each subsystem its own Fork (network, each disk, each node, the
// workload). Then changing how much randomness one of them consumes doesn't
// reshuffle what all the others see, and a seed keeps roughly the same
// meaning across small code changes.
//
// Rand is not safe for concurrent use. A simulation is single-threaded.
//
// Verified:
//   - [same-seed-same-stream] Two Rands made from the same seed return the
//     same sequence of values from the same sequence of calls.
//   - [seeds-differ] Different seeds give different streams, so a sweep
//     never re-runs the same scenario under two seed numbers.
//   - [fork-isolates] What a fork returns depends only on the parent's state
//     at the Fork call. Drawing from the fork never changes what the parent
//     returns next.
//   - [chance-zero-is-free] Chance(p) with p <= 0 returns false without
//     consuming randomness. So a new fault knob that defaults to 0 leaves
//     existing seeds unchanged.
//   - [bounds] Every draw stays within its documented range. Intn(n) is in [0,
//     n), Range(lo, hi) and Duration(lo, hi) in [lo, hi], and Exp(min, mean) in
//     [min, min+100*(mean-min)].
type Rand struct {
	r *rand.Rand
}

var _ platform.Rand = (*Rand)(nil)

// NewRand returns a generator seeded with seed.
func NewRand(seed uint64) *Rand {
	return &Rand{r: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))}
}

// Fork returns an independent generator derived from r. It consumes one
// value from r.
func (r *Rand) Fork() *Rand { return NewRand(r.r.Uint64()) }

// Uint64 returns a uniformly distributed uint64.
func (r *Rand) Uint64() uint64 { return r.r.Uint64() }

// Intn returns a value in [0, n). It panics if n <= 0.
func (r *Rand) Intn(n int) int { return r.r.IntN(n) }

// Range returns a value in [lo, hi]. It panics if hi < lo.
func (r *Rand) Range(lo, hi int) int { return lo + r.r.IntN(hi-lo+1) }

// Float64 returns a value in [0, 1).
func (r *Rand) Float64() float64 { return r.r.Float64() }

// Bool returns true or false with equal probability.
func (r *Rand) Bool() bool { return r.r.Uint64()&1 == 1 }

// Chance returns true with probability p. For p <= 0 it returns false and
// consumes nothing.
func (r *Rand) Chance(p float64) bool { return p > 0 && r.r.Float64() < p }

// Duration returns a duration in [lo, hi]. If hi <= lo it returns lo.
func (r *Rand) Duration(lo, hi time.Duration) time.Duration {
	if hi <= lo {
		return lo
	}
	return lo + time.Duration(r.r.Int64N(int64(hi-lo)+1))
}

// Exp returns min plus an exponentially distributed duration whose mean is
// mean-min, capped at 100*(mean-min). It is a simple long-tailed latency
// model. If mean <= min it returns min.
func (r *Rand) Exp(min, mean time.Duration) time.Duration {
	if mean <= min {
		return min
	}
	span := float64(mean - min)
	d := math.Min(r.r.ExpFloat64()*span, 100*span)
	return min + time.Duration(math.Round(d))
}

// Perm returns a random permutation of [0, n).
func (r *Rand) Perm(n int) []int { return r.r.Perm(n) }

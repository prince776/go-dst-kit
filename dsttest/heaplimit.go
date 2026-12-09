package dsttest

import (
	"fmt"
	"math"
	"runtime"

	"github.com/prince776/go-dst-kit/internal/execution"
)

// heapCheck fails a run whose memory in use grows past a limit while it
// runs ([heap-limit]): sampled at steps 1, 2, 4, ... up to heapEvery,
// then every heapEvery steps, and once at the end (a read of three
// runtime metrics, about a microsecond), and confirmed after a garbage
// collection, so garbage the collector hasn't reached yet isn't counted.
// The baseline is the memory in use at the run's start, collected first
// when it already holds over half the limit, so garbage the process held
// before the run can hide no more than a limit and a half of growth.
// The failure is the machine's: what the runtime holds depends on its
// version, its settings and the other seeds running in this process, so
// it is never part of a run's fingerprint (it ends the run; it adds
// nothing to its history), and a rerun may not fail.
type heapCheck struct {
	limit uint64
	base  uint64 // memory in use at the run's start
	steps uint64
	next  uint64 // the step of the next sample
	every uint64
	// inUse is a test's hook for the reading (nil: the runtime's).
	inUse func() uint64
}

const heapEvery = 256

func newHeapCheck(limit uint64) *heapCheck {
	h := &heapCheck{limit: limit, every: heapEvery, inUse: execution.HeapInUse}
	h.base = h.inUse()
	// Garbage in the baseline hides the run's growth: a sample over the
	// limit collects, and the growth measured against the stale baseline
	// can look under it (a seed holding 200 MiB under a 64 MiB limit
	// passed over a 261 MiB baseline). When the
	// baseline already holds a large share of the limit, that is likely
	// enough to hide growth up to a limit and a half: collect it, so the
	// baseline is what was live and the run's own growth is measured
	// exactly. A worker a few MiB into a budget of hundreds never pays
	// (none of a 2000-seed sweep's baselines reached half its limit).
	if h.base > h.limit/2 {
		runtime.GC()
		h.base = h.inUse()
	}
	h.next = 1
	return h
}

// step counts a step and, every heapEvery steps, samples.
func (h *heapCheck) step() error {
	h.steps++
	if h.steps < h.next {
		return nil
	}
	h.next = h.steps + min(h.steps, h.every) // doubling at first: a short run's one big step shows
	return h.sample()
}

// sample fails the run if its memory in use is past the limit.
func (h *heapCheck) sample() error {
	ceil := h.base + h.limit
	if ceil < h.base { // a limit past what memory can hold: saturate, never wrap
		ceil = math.MaxUint64
	}
	if h.inUse() < ceil {
		return nil
	}
	runtime.GC() // what is over the limit may be garbage
	now := h.inUse()
	if now < ceil {
		h.next = h.steps + 16*h.every // hovering near the limit: a collection each time costs more than it tells
		return nil
	}
	grown := now - h.base
	return &LimitError{heap: true, Message: fmt.Sprintf("heap: the run's memory in use grew by %s, to %s, past the %s a worker's heap budget allows (-dst.budget heap:); the machine's memory and the Go runtime decide this, so a replay may not reproduce it", mib(grown), mib(now), mib(h.limit))}
}

func mib(n uint64) string {
	if n < 10<<20 {
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%d MiB", n>>20)
}

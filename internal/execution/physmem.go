package execution

import (
	"strconv"
	"strings"
)

// memTotal is MemTotal of a /proc/meminfo, in bytes (0 if it has none).
func memTotal(meminfo string) uint64 {
	for _, line := range strings.Split(meminfo, "\n") {
		rest, ok := strings.CutPrefix(line, "MemTotal:")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) != 2 || f[1] != "kB" {
			return 0
		}
		kb, err := strconv.ParseUint(f[0], 10, 64)
		if err != nil {
			return 0
		}
		return kb << 10
	}
	return 0
}

// DefaultHeap is a worker's heap budget when the test sets none: a
// quarter of physical memory mem shared by n workers, at least 128 MiB
// and at most 1 GiB; 1 GiB if mem is unknown (0) ([worker-heap-default]).
func DefaultHeap(mem uint64, n int) uint64 {
	if mem == 0 {
		return 1 << 30
	}
	return min(max(mem/4/uint64(max(n, 1)), 128<<20), 1<<30)
}

// WorkerHeapRef is the heap a worker is counted as needing when the
// default number of workers is worked out ([default-workers]): 512 MiB.
const WorkerHeapRef = 512 << 20

// DefaultWorkers is how many workers a run starts when the test sets no
// count ([default-workers]): procs (GOMAXPROCS), but no more than fit
// in a quarter of physical memory mem at WorkerHeapRef each (rounded to
// the nearest), and at least 1. With mem unknown (0) it is procs. capped
// says that memory, not procs, set it.
func DefaultWorkers(mem uint64, procs int) (n int, capped bool) {
	procs = max(procs, 1)
	if mem == 0 {
		return procs, false
	}
	fit := int(min((mem/4+WorkerHeapRef/2)/WorkerHeapRef, 1<<20))
	if fit < procs {
		return max(fit, 1), true
	}
	return procs, false
}

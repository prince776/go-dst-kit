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

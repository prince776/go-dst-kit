package execution

import (
	"path"
	"slices"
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

// cgroupLimit is the memory limit in bytes of the cgroup a process is in,
// or 0 for none (or none that can be read). self is the process's
// /proc/self/cgroup, root the cgroup file system's mount (/sys/fs/cgroup)
// and read how a file is read. A v2 cgroup's memory.max is read for the
// process's own cgroup and each ancestor up to the root (the least
// counts); failing that, a v1 memory controller's memory.limit_in_bytes.
// "max", and any value past 1 PiB (what v1 says for no limit), are no
// limit.
func cgroupLimit(self, root string, read func(path string) (string, error)) uint64 {
	var v2, v1 string
	for _, line := range strings.Split(self, "\n") {
		f := strings.SplitN(strings.TrimSpace(line), ":", 3)
		if len(f) != 3 {
			continue
		}
		switch {
		case f[0] == "0" && f[1] == "":
			v2 = f[2]
		case slices.Contains(strings.Split(f[1], ","), "memory"):
			v1 = f[2]
		}
	}
	var limit uint64
	take := func(s string, err error) {
		if err != nil {
			return
		}
		n, err := strconv.ParseUint(strings.TrimSpace(s), 10, 64)
		if err != nil || n == 0 || n > 1<<50 {
			return
		}
		if limit == 0 || n < limit {
			limit = n
		}
	}
	if v2 != "" {
		for dir := path.Clean("/" + v2); ; dir = path.Dir(dir) {
			take(read(path.Join(root, dir, "memory.max")))
			if dir == "/" {
				break
			}
		}
		if limit != 0 {
			return limit
		}
	}
	if v1 != "" {
		for dir := path.Clean("/" + v1); ; dir = path.Dir(dir) {
			take(read(path.Join(root, "memory", dir, "memory.limit_in_bytes")))
			if dir == "/" {
				break
			}
		}
	}
	return limit
}

// limitedBy is memory mem (0: unknown) cut to a cgroup's limit (0: none).
func limitedBy(mem, limit uint64) uint64 {
	if limit == 0 || mem != 0 && mem <= limit {
		return mem
	}
	return limit
}

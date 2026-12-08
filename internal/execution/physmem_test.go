package execution

import (
	"runtime"
	"testing"
)

// Verifies: [worker-heap-default]
// Fails if: the default heap budget isn't a quarter of memory over the
// workers clamped to [128 MiB, 1 GiB], or 1 GiB with memory unknown;
// MemTotal isn't read from a /proc/meminfo (in kB) or a malformed one
// gives other than 0; or, on macOS and Linux, this machine's memory
// reads as less than 256 MiB or more than 64 TiB.
func TestWorkerHeapDefault(t *testing.T) {
	const mib, gib = 1 << 20, 1 << 30
	for _, c := range []struct {
		mem  uint64
		n    int
		want uint64
	}{
		{0, 4, gib},        // unknown
		{16 * gib, 4, gib}, // 1 GiB each: the ceiling
		{16 * gib, 8, 512 * mib},
		{8 * gib, 16, 128 * mib},
		{2 * gib, 8, 128 * mib}, // 64 MiB each: the floor
		{64 * gib, 0, gib},      // n 0 is one worker
	} {
		if got := DefaultHeap(c.mem, c.n); got != c.want {
			t.Errorf("DefaultHeap(%d MiB, %d workers) = %d MiB, want %d MiB", c.mem/mib, c.n, got/mib, c.want/mib)
		}
	}
	info := "MemFree:  1000 kB\nMemTotal:       16314880 kB\nSwapTotal: 0 kB\n"
	if got := memTotal(info); got != 16314880<<10 {
		t.Errorf("memTotal = %d, want %d", got, uint64(16314880)<<10)
	}
	for _, bad := range []string{"", "MemTotal: 12 MB\n", "MemTotal: x kB\n"} {
		if got := memTotal(bad); got != 0 {
			t.Errorf("memTotal(%q) = %d, want 0", bad, got)
		}
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		if m := PhysicalMemory(); m < 256*mib || m > 64<<40 {
			t.Errorf("PhysicalMemory() = %d bytes on %s: not this machine's memory", m, runtime.GOOS)
		}
	}
}

// Verifies: [default-workers]
// Fails if: the default worker count isn't min(procs, a quarter of
// memory over 512 MiB, rounded to the nearest), at least 1 and procs
// with memory unknown; or capped is set when procs set the count.
func TestDefaultWorkers(t *testing.T) {
	const gib = 1 << 30
	for _, c := range []struct {
		mem    uint64
		procs  int
		want   int
		capped bool
	}{
		// 4 / 8 / 16 / 64 GB, with 2 / 4 / 8 / 16 cores.
		{4 * gib, 2, 2, false}, {4 * gib, 4, 2, true}, {4 * gib, 8, 2, true}, {4 * gib, 16, 2, true},
		{8 * gib, 2, 2, false}, {8 * gib, 4, 4, false}, {8 * gib, 8, 4, true}, {8 * gib, 16, 4, true},
		{16 * gib, 2, 2, false}, {16 * gib, 4, 4, false}, {16 * gib, 8, 8, false}, {16 * gib, 16, 8, true},
		{64 * gib, 2, 2, false}, {64 * gib, 4, 4, false}, {64 * gib, 8, 8, false}, {64 * gib, 16, 16, false},
		// What Linux reports for "16 GB" is a little less: still 8.
		{16314880 << 10, 8, 8, false},
		{3800 << 20, 8, 2, true},
		{1 * gib, 8, 1, true},   // little memory: one worker
		{256 << 20, 8, 1, true}, // the floor
		{0, 8, 8, false},        // memory unknown
		{16 * gib, 0, 1, false}, // procs below 1
	} {
		n, capped := DefaultWorkers(c.mem, c.procs)
		if n != c.want || capped != c.capped {
			t.Errorf("DefaultWorkers(%d MiB, %d procs) = %d, %v; want %d, %v", c.mem>>20, c.procs, n, capped, c.want, c.capped)
		}
	}
	// The workers' heap share at those counts is never under the
	// reference: 512 MiB, once memory limits the count.
	for _, mem := range []uint64{4 * gib, 8 * gib, 16 * gib, 64 * gib} {
		n, _ := DefaultWorkers(mem, 64)
		if h := DefaultHeap(mem, n); h < WorkerHeapRef-WorkerHeapRef/16 {
			t.Errorf("%d GiB: %d workers get %d MiB each, under the reference", mem/gib, n, h>>20)
		}
	}
}

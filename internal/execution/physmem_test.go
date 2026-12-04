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

package execution

import (
	"os"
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

// Verifies: [worker-heap-default]
// Fails if: a cgroup's memory limit is ignored (v2 memory.max of the
// process's cgroup or an ancestor's, else v1 memory.limit_in_bytes), or
// "max", a v1 "no limit" value, a missing or unreadable file or a
// non-memory v1 line is taken as a limit, or the memory in use isn't the
// least of the machine's and the cgroup's.
func TestCgroupLimit(t *testing.T) {
	const gib = 1 << 30
	files := func(m map[string]string) func(string) (string, error) {
		return func(p string) (string, error) {
			if s, ok := m[p]; ok {
				return s, nil
			}
			return "", os.ErrNotExist
		}
	}
	v2 := "0::/kubepods/pod1/ctr\n"
	v1 := "12:cpu,cpuacct:/a\n4:memory:/docker/abc\n1:name=systemd:/x\n"
	for _, c := range []struct {
		name  string
		self  string
		files map[string]string
		want  uint64
	}{
		{"v2 own", v2, map[string]string{"/r/kubepods/pod1/ctr/memory.max": "4294967296\n"}, 4 * gib},
		{"v2 ancestor is tighter", v2, map[string]string{"/r/kubepods/pod1/ctr/memory.max": "max\n", "/r/kubepods/pod1/memory.max": "2147483648\n"}, 2 * gib},
		{"v2 least of own and ancestor", v2, map[string]string{"/r/kubepods/pod1/ctr/memory.max": "1073741824", "/r/kubepods/memory.max": "8589934592"}, gib},
		{"v2 root of a cgroup namespace", "0::/\n", map[string]string{"/r/memory.max": "4294967296"}, 4 * gib},
		{"v2 max", v2, map[string]string{"/r/kubepods/pod1/ctr/memory.max": "max\n"}, 0},
		{"v1", v1, map[string]string{"/r/memory/docker/abc/memory.limit_in_bytes": "2147483648\n"}, 2 * gib},
		{"v1 no limit", v1, map[string]string{"/r/memory/docker/abc/memory.limit_in_bytes": "9223372036854771712\n"}, 0},
		{"v1 without a memory line", "12:cpu:/a\n", map[string]string{"/r/memory/a/memory.limit_in_bytes": "1073741824"}, 0},
		{"v2 wins over v1", v2 + v1, map[string]string{"/r/kubepods/pod1/ctr/memory.max": "1073741824", "/r/memory/docker/abc/memory.limit_in_bytes": "4294967296"}, gib},
		{"none", v2, nil, 0},
		{"garbage", "x\n\n0::/c\n", map[string]string{"/r/c/memory.max": "lots"}, 0},
	} {
		if got := cgroupLimit(c.self, "/r", files(c.files)); got != c.want {
			t.Errorf("%s: limit %d, want %d", c.name, got, c.want)
		}
	}
	for _, c := range []struct{ mem, limit, want uint64 }{
		{64 * gib, 4 * gib, 4 * gib}, // a container on a big host
		{4 * gib, 64 * gib, 4 * gib},
		{64 * gib, 0, 64 * gib},
		{0, 4 * gib, 4 * gib}, // meminfo unreadable
		{0, 0, 0},
	} {
		if got := limitedBy(c.mem, c.limit); got != c.want {
			t.Errorf("limitedBy(%d, %d) = %d, want %d", c.mem, c.limit, got, c.want)
		}
	}
	// What the workers then do with a 4 GB container on a 64 GB host.
	if n, capped := DefaultWorkers(limitedBy(64*gib, 4*gib), 16); n != 2 || !capped {
		t.Errorf("4 GB container on a 64 GB host, 16 cores: %d workers (capped %v), want 2", n, capped)
	}
}

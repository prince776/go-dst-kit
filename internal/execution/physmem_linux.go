package execution

import (
	"os"
)

// PhysicalMemory is the memory this process may use in bytes: the
// machine's (/proc/meminfo's MemTotal), cut to its cgroup's limit when
// it has one (a container's), or 0 if neither can be read
// ([worker-heap-default]).
func PhysicalMemory() uint64 {
	var mem uint64
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		mem = memTotal(string(b))
	}
	self, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return mem
	}
	return limitedBy(mem, cgroupLimit(string(self), "/sys/fs/cgroup", func(p string) (string, error) {
		b, err := os.ReadFile(p)
		return string(b), err
	}))
}

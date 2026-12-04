package execution

import (
	"os"
)

// PhysicalMemory is the machine's memory in bytes (/proc/meminfo's
// MemTotal), or 0 if it can't be read. A container's memory limit
// (cgroups) isn't read.
func PhysicalMemory() uint64 {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	return memTotal(string(b))
}

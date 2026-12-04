package execution

import (
	"encoding/binary"
	"syscall"
)

// PhysicalMemory is the machine's memory in bytes (sysctl hw.memsize),
// or 0 if it can't be read.
func PhysicalMemory() uint64 {
	s, err := syscall.Sysctl("hw.memsize")
	if err != nil {
		return 0
	}
	b := []byte(s) // Sysctl drops the value's trailing zero bytes
	for len(b) < 8 {
		b = append(b, 0)
	}
	return binary.LittleEndian.Uint64(b[:8])
}

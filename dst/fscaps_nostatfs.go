//go:build !linux && !darwin && !freebsd && !dragonfly

package dst

// The syscall package has no Statfs here, or one of another shape:
// FreeSpace reports that it doesn't know.
func freeSpace(string) (uint64, bool) { return 0, false }

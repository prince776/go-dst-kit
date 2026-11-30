//go:build !unix && !windows

package simdisk

const (
	oDSYNC       = 0
	ignoredFlags = 0
)

var flagNames []flagName

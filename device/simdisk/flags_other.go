//go:build !linux && !darwin && (unix || windows)

package simdisk

import "syscall"

const (
	oDSYNC       = 0                 // no O_DSYNC in this platform's syscall package
	ignoredFlags = syscall.O_CLOEXEC // os sets it itself
)

var flagNames []flagName

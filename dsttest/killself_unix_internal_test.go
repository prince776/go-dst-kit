//go:build unix

package dsttest

import (
	"os"
	"syscall"
)

// killSelf sends the test process sig, as a crash or the OOM killer would.
func killSelf(sig syscall.Signal) { _ = syscall.Kill(os.Getpid(), sig) }

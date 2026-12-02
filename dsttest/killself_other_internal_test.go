//go:build !unix

package dsttest

import (
	"os"
	"syscall"
)

// killSelf ends the test process: off unix there is no signal to send, so
// every way of dying is a kill.
func killSelf(syscall.Signal) {
	if p, err := os.FindProcess(os.Getpid()); err == nil {
		_ = p.Kill()
	}
}

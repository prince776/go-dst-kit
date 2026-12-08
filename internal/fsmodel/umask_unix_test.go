//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package fsmodel_test

import (
	"os"
	"syscall"
	"testing"
)

// TestMain runs the package's tests under umask 022, the mode bits the
// model is written against: the real directory it is compared with
// applies the process's umask (a 002 one, as on some Linux logins, makes
// group-writable files the model doesn't predict). The umask is restored
// afterwards.
func TestMain(m *testing.M) {
	old := syscall.Umask(0o022)
	code := m.Run()
	syscall.Umask(old)
	os.Exit(code)
}

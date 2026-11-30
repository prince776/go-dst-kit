//go:build linux || darwin

package simdisk_test

import "syscall"

var unmodelledFlags = []struct {
	bit  int
	name string
}{
	{syscall.O_NOFOLLOW, "O_NOFOLLOW"},
	{syscall.O_DIRECTORY, "O_DIRECTORY"},
	{syscall.O_NONBLOCK, "O_NONBLOCK"},
	{syscall.O_NOFOLLOW | syscall.O_NONBLOCK, "O_NOFOLLOW|O_NONBLOCK"},
	{1 << 30, "0x40000000"},
}

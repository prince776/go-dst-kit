package simdisk

import "syscall"

const (
	oDSYNC       = syscall.O_DSYNC
	ignoredFlags = syscall.O_CLOEXEC | syscall.O_LARGEFILE // os sets them itself
)

var flagNames = []flagName{
	{syscall.O_DIRECT, "O_DIRECT"}, {syscall.O_NOATIME, "O_NOATIME"},
	{syscall.O_NOFOLLOW, "O_NOFOLLOW"}, {syscall.O_DIRECTORY, "O_DIRECTORY"},
	{syscall.O_NONBLOCK, "O_NONBLOCK"}, {syscall.O_NOCTTY, "O_NOCTTY"},
	{syscall.O_ASYNC, "O_ASYNC"},
}

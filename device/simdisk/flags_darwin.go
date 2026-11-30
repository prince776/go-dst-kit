package simdisk

import "syscall"

const (
	oDSYNC       = syscall.O_DSYNC
	ignoredFlags = syscall.O_CLOEXEC // os sets it itself
)

var flagNames = []flagName{
	{syscall.O_NOFOLLOW, "O_NOFOLLOW"}, {syscall.O_DIRECTORY, "O_DIRECTORY"},
	{syscall.O_NONBLOCK, "O_NONBLOCK"}, {syscall.O_NOCTTY, "O_NOCTTY"},
	{syscall.O_ASYNC, "O_ASYNC"}, {syscall.O_SHLOCK, "O_SHLOCK"},
	{syscall.O_EXLOCK, "O_EXLOCK"}, {syscall.O_SYMLINK, "O_SYMLINK"},
}

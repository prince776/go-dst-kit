//go:build !wasip1 && !plan9

package dst

import "syscall"

const errWouldBlock = syscall.EWOULDBLOCK

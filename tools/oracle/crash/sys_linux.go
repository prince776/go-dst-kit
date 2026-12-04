package main

import (
	"os"
	"syscall"
)

const syncFileRangeWrite = 2 // SYNC_FILE_RANGE_WRITE

// startWriteback asks for writeback of pages of f (sync_file_range with
// SYNC_FILE_RANGE_WRITE): it starts writing them and makes nothing durable.
func startWriteback(f *os.File, pg, pages int64) error {
	_, _, e := syscall.Syscall6(syscall.SYS_SYNC_FILE_RANGE, f.Fd(), uintptr(pg*page), uintptr(pages*page), syncFileRangeWrite, 0, 0)
	if e != 0 {
		return os.NewSyscallError("sync_file_range", e)
	}
	return nil
}

func syncAll() { syscall.Sync() }

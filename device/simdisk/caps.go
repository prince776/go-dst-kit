package simdisk

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// The storage capabilities (dst.Fdatasync, Preallocate, FreeSpace,
// MmapRead), modelled.

// Fdatasync is Sync, with its faults: on Linux fdatasync makes a size
// change durable too, and the model keeps no other metadata it could
// skip.
func (h *file) Fdatasync() error {
	err := h.Sync()
	if errors.Is(err, fs.ErrClosed) {
		// The system call on the closed descriptor, as dst.Fdatasync on
		// Linux: not the os package's own "file already closed".
		return pathErr("fdatasync", h.name, syscall.EBADF)
	}
	return err
}

// Preallocate reserves [off, off+n) without changing the file's size
// (fallocate(2) with FALLOC_FL_KEEP_SIZE): the disk holds the space from
// now on, so writes there can't fail for want of it
// ([preallocate-reserves]); on a full disk, reserving past what the file
// holds fails with ENOSPC. The reservation is durable at once, as modes
// and times are.
func (h *file) Preallocate(off, n int64) error {
	h.fs.enter()
	if h.closed || h.flag&(os.O_WRONLY|os.O_RDWR) == 0 {
		// fallocate(2): EBADF for a descriptor that is closed (the system
		// call sees it, not the os package) or not open for writing.
		return pathErr("fallocate", h.name, syscall.EBADF)
	}
	if err := h.check("fallocate"); err != nil {
		return err
	}
	if off < 0 || n <= 0 {
		return pathErr("fallocate", h.name, syscall.EINVAL)
	}
	if tooBig(off, n) {
		return pathErr("fallocate", h.name, syscall.EFBIG)
	}
	if grow := off + n - h.ino.space(); grow > 0 {
		if r := h.fs.room(); r >= 0 && grow > r {
			h.fs.noSpace()
			return pathErr("fallocate", h.name, syscall.ENOSPC)
		}
	}
	h.ino.reserved = max(h.ino.reserved, off+n)
	return nil
}

// FreeSpace is what the disk still takes: on a full disk (disk.full)
// nothing more than it holds, else a terabyte less what it holds.
func (f *Disk) FreeSpace() (uint64, bool) {
	f.enter()
	if r := f.room(); r >= 0 {
		return uint64(r), true
	}
	return uint64(max(0, 1<<40-f.used())), true
}

// MmapRead gives the file's contents as they are now: later writes don't
// show through (a real mapping's would).
func (h *file) MmapRead() ([]byte, func() error, error) {
	h.fs.enter()
	if err := h.check("mmap"); err != nil {
		return nil, nil, err
	}
	if h.flag&(os.O_WRONLY|os.O_RDWR) == os.O_WRONLY && len(h.ino.live) > 0 {
		// mmap(2) with PROT_READ needs a descriptor open for reading; an
		// empty file is never mapped.
		return nil, nil, pathErr("mmap", h.name, syscall.EACCES)
	}
	return bytes.Clone(h.ino.live), func() error { return nil }, nil
}

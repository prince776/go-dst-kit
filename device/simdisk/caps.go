package simdisk

import (
	"bytes"
	"syscall"

	"github.com/prince776/go-dst-kit/dst"
)

// The storage capabilities (dst.Fdatasync, Preallocate, FreeSpace,
// MmapRead), modelled.

// Fdatasync is Sync, with its faults: on Linux fdatasync makes a size
// change durable too, and the model keeps no other metadata it could
// skip.
func (h *file) Fdatasync() error { return h.Sync() }

// Preallocate reserves [off, off+n) without changing the file's size: on
// a full disk, reserving past what the file holds fails with ENOSPC. The
// model keeps no reservation: a later write is judged as any write is.
func (h *file) Preallocate(off, n int64) error {
	h.fs.enter()
	if err := h.check("fallocate"); err != nil {
		return err
	}
	if off < 0 || n <= 0 {
		return pathErr("fallocate", h.name, syscall.EINVAL)
	}
	if grow := off + n - int64(len(h.ino.live)); grow > 0 {
		if r := h.fs.room(); r >= 0 && grow > r {
			h.fs.noSpace()
			return pathErr("fallocate", h.name, syscall.ENOSPC)
		}
	}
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
	return bytes.Clone(h.ino.live), func() error { return nil }, nil
}

// FreeSpace is the root disk's.
func (m *mux) FreeSpace() (uint64, bool) { return dst.FreeSpace(m.root) }

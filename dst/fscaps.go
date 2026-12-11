package dst

import (
	"io"
	"os"
)

// The storage capabilities a filesystem or file may have, beyond FS and
// File, with helpers that fall back sensibly on one without them. In the
// real World each is the system call on an os.File (or the fallback
// where the platform has none); a simulated disk models it; a wrapper
// keeps what it wraps has (As).
//
// The methods each helper looks for (through As), for a filesystem or
// file of a test's own that wants the capability:
//
//	helper        on    method
//	Fdatasync     File  Fdatasync() error
//	Preallocate   File  Preallocate(off, n int64) error
//	MmapRead      File  MmapRead() ([]byte, func() error, error)
//	FreeSpace     FS    FreeSpace() (uint64, bool)
//	LockFile      FS    LockFile(name string) (unlock func() error, err error) (FileLocker)
//	Link          FS    Link(oldname, newname string) error (Linker)
//	Chmod         FS    Chmod(name string, mode fs.FileMode) error (Chmoder)
//	Chtimes       FS    Chtimeser; Truncate: Truncater; MkdirTemp, CreateTemp: TempMaker
//	FileChmod     File  Chmod(fs.FileMode) error
//	Readdirnames  File  Readdirnames(n int) ([]string, error)
//	Readdir       File  Readdir(n int) ([]fs.FileInfo, error)
//	WalkDir       FS    WalkDir(root string, fn fs.WalkDirFunc) error
//	Walk          FS    Walk(root string, fn filepath.WalkFunc) error
//	Glob          FS    Glob(pattern string) ([]string, error)
//	DirFS         FS    DirFS(dir string) fs.FS
//
// Verified:
//   - [capabilities-fall-back] Each helper uses the capability when the
//     filesystem or file (or what it wraps) has it, and otherwise its
//     fallback: Fdatasync syncs, Preallocate does nothing, FreeSpace
//     reports it doesn't know, MmapRead reads the whole file.

// Fdatasync makes f's data durable, and its metadata as far as reading
// the data needs (fdatasync(2)): with the file's Fdatasync, else
// fdatasync on an os.File where the platform has it, else Sync, which
// does more.
func Fdatasync(f File) error {
	if d, ok := f.(devRouted); ok {
		var err error
		d.devRoute(func(in any) { err = Fdatasync(in.(File)) })
		return err
	} // BD: on the device side, through the wrapper
	if d, ok := As[interface{ Fdatasync() error }](f); ok {
		return d.Fdatasync()
	}
	if of, ok := As[*os.File](f); ok {
		return fdatasync(of)
	}
	return f.Sync()
}

// Preallocate reserves space for f's bytes [off, off+n) without changing
// its size (fallocate(2) with FALLOC_FL_KEEP_SIZE), so writes there
// can't fail for want of space: with the file's Preallocate, else
// fallocate on an os.File on Linux, else nothing (nil).
func Preallocate(f File, off, n int64) error {
	if d, ok := f.(devRouted); ok {
		var err error
		d.devRoute(func(in any) { err = Preallocate(in.(File), off, n) })
		return err
	} // BD: on the device side, through the wrapper
	if p, ok := As[interface{ Preallocate(off, n int64) error }](f); ok {
		return p.Preallocate(off, n)
	}
	if of, ok := As[*os.File](f); ok {
		return preallocate(of, off, n)
	}
	return nil
}

// FreeSpace reports the bytes free for writing on fsys (statfs(2)'s
// available blocks), ok false if fsys can't tell.
func FreeSpace(fsys FS) (free uint64, ok bool) {
	if s, ok := As[interface{ FreeSpace() (uint64, bool) }](fsys); ok {
		return s.FreeSpace()
	}
	return 0, false
}

// MmapRead maps f's contents read-only (mmap(2)): data is valid until
// unmap. With the file's MmapRead, else mmap on an os.File where the
// platform has it, else f's contents read into memory (unmap does
// nothing). A simulated disk gives the contents when mapped; later
// writes don't show through.
func MmapRead(f File) (data []byte, unmap func() error, err error) {
	if d, ok := f.(devRouted); ok {
		var inner func() error
		d.devRoute(func(in any) { data, inner, err = MmapRead(in.(File)) })
		if err != nil || inner == nil {
			return data, inner, err
		}
		return data, func() (err error) {
			d.devRoute(func(any) { err = inner() })
			return
		}, nil
	} // BD: on the device side, through the wrapper
	if m, ok := As[interface {
		MmapRead() ([]byte, func() error, error)
	}](f); ok {
		return m.MmapRead()
	}
	if of, ok := As[*os.File](f); ok {
		return mmapRead(of)
	}
	return readAll(f)
}

func readAll(f File) ([]byte, func() error, error) {
	fi, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	data := make([]byte, fi.Size())
	if _, err := f.ReadAt(data, 0); err != nil && err != io.EOF {
		return nil, nil, err
	}
	return data, func() error { return nil }, nil
}

// FreeSpace is statfs on the filesystem's root (or the working
// directory, unrooted).
func (f *osFS) FreeSpace() (uint64, bool) {
	dir := f.dir
	if dir == "" {
		dir = "."
	}
	return freeSpace(dir)
}

// Unwrap gives the os.File, for the capabilities (As).
func (f *rootedFile) Unwrap() any { return f.File }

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
	if d, s, ok := asDev[interface{ Fdatasync() error }](f); ok {
		if s == nil {
			return d.Fdatasync() // main's path
		}
		return devErr(s, d.Fdatasync)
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
	if p, s, ok := asDev[interface{ Preallocate(off, n int64) error }](f); ok {
		if s == nil {
			return p.Preallocate(off, n) // main's path: no closure, no marker
		}
		return devErr(s, func() error { return p.Preallocate(off, n) })
	}
	if of, ok := As[*os.File](f); ok {
		return preallocate(of, off, n)
	}
	return nil
}

// FreeSpace reports the bytes free for writing on fsys (statfs(2)'s
// available blocks), ok false if fsys can't tell.
func FreeSpace(fsys FS) (free uint64, ok bool) {
	if fr, s, ok := asDev[interface{ FreeSpace() (uint64, bool) }](fsys); ok {
		if s == nil {
			return fr.FreeSpace() // main's path
		}
		devCall(s, func() { free, ok = fr.FreeSpace() })
		return free, ok
	}
	return 0, false
}

// MmapRead maps f's contents read-only (mmap(2)): data is valid until
// unmap. With the file's MmapRead, else mmap on an os.File where the
// platform has it, else f's contents read into memory (unmap does
// nothing). A simulated disk gives the contents when mapped; later
// writes don't show through.
func MmapRead(f File) (data []byte, unmap func() error, err error) {
	if m, s, ok := asDev[interface {
		MmapRead() ([]byte, func() error, error)
	}](f); ok {
		if s == nil {
			return m.MmapRead() // main's path
		}
		err = devErr(s, func() (err error) { data, unmap, err = m.MmapRead(); return })
		return data, devFunc(s, unmap), err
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

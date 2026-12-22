package dst

import (
	"errors"
	"io/fs"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// cwdFS is a filesystem with a working directory of its own, wrapping the
// filesystem the names resolve on: one per simulated process (a host's
// tree is shared by its processes; the working directory isn't), and one
// per rooted real World (realworld.Options.Dir). Every relative name a
// call takes is joined against the working directory — lexically, then
// the inner filesystem resolves it, as os resolves the kernel's join —
// and the optional interfaces the dst helpers look for are implemented by
// joining, so the working directory applies to them as it does to the
// FS's own methods ([chdir]).
type cwdFS struct {
	inner FS
	mu    sync.Mutex
	dir   string // the working directory, cleaned, "." for the root
	start string // the directory every incarnation starts in
	sim   bool   // a simulated process's (worldhook.CwdFS)
}

// lock and unlock are mu's. In a simulated process with race detection
// on, its sync is hidden from the detector (sched.RaceOff, as tracking's
// bookkeeping, track.go's trackSync): every name the process's FS takes
// locks it, and seen, it would order any two goroutines' FS calls, an
// edge real I/O doesn't have (the kernel's working directory adds none),
// hiding the program's races between them. Its memory is the
// filesystem's, reached inside the World layer's device call: device
// code. A rooted real World's stays seen: its goroutines are real.
func (f *cwdFS) lock() {
	if f.sim {
		sched.RaceOff()
	}
	f.mu.Lock()
}

func (f *cwdFS) unlock() {
	f.mu.Unlock()
	if f.sim {
		sched.RaceOn()
	}
}

// newCwdFS wraps fsys with a working directory that starts at start (""
// or "." for the filesystem's root).
func newCwdFS(fsys FS, start string) *cwdFS {
	if start == "" {
		start = "."
	}
	return &cwdFS{inner: fsys, dir: start, start: start}
}

// ResetCwd returns the working directory to the start directory: a
// process restarts there, as a real one is relaunched in the directory
// its launcher chose ([start-dir]).
func (f *cwdFS) ResetCwd() {
	f.lock()
	f.dir = f.start
	f.unlock()
}

// join is name resolved against the working directory: name itself when
// absolute (the inner filesystem rejects it, as it always has), else the
// lexical join of the working directory and name, cleaned. A ".." that
// climbs out of the working directory but stays in the tree resolves, as
// os's does; one that climbs out of the tree fails on the inner
// filesystem, as a name given there directly does.
//
// On Windows the program builds names with filepath, so with backslashes:
// they are turned into the slashes every disk takes, here, so that a disk
// of the test's own needs no code for it.
func (f *cwdFS) join(name string) string {
	name = filepath.ToSlash(name) // name itself but on Windows
	if path.IsAbs(name) {
		return name
	}
	f.lock()
	dir := f.dir
	f.unlock()
	if dir == "." {
		// path.Join(".", name) is path.Clean(name), and Clean allocates
		// nothing for a name already clean: the common case (the root
		// as working directory, a plain name) costs no allocation.
		return path.Clean(name)
	}
	return path.Join(dir, name)
}

// Chdir is dst.Chdir: the directory is resolved as any other name, then
// Stat'd on the inner filesystem (an ordinary operation: it waits out a
// stalled disk and can draw a fault, as chdir(2) touches the
// filesystem), and the working directory moves only if it is a
// directory. The errors are os's: a missing directory ENOENT, a file
// ENOTDIR, wrapped in a *PathError with Op "chdir".
func (f *cwdFS) Chdir(dir string) error {
	resolved := f.join(dir)
	info, err := f.inner.Stat(resolved)
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return &fs.PathError{Op: "chdir", Path: dir, Err: err}
	}
	if !info.IsDir() {
		return &fs.PathError{Op: "chdir", Path: dir, Err: syscall.ENOTDIR}
	}
	clean := path.Clean(resolved)
	if path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") {
		// Unreachable on a filesystem that rejects escapes: its Stat of
		// such a name failed above. A filesystem a simulation runs that
		// accepts one would put Getwd outside the tree.
		return &fs.PathError{Op: "chdir", Path: dir, Err: errEscapes}
	}
	f.lock()
	f.dir = clean
	f.unlock()
	return nil
}

// Getwd is dst.Getwd: the working directory ("." for the root), never an
// error.
func (f *cwdFS) Getwd() (string, error) {
	f.lock()
	dir := f.dir
	f.unlock()
	return dir, nil
}

// Abs is dst.Abs: name joined against the working directory, cleaned and
// still relative (an absolute name stays absolute, for the inner
// filesystem to reject).
func (f *cwdFS) Abs(name string) (string, error) {
	return path.Clean(f.join(name)), nil
}

func (f *cwdFS) OpenFile(name string, flag int, perm fs.FileMode) (File, error) {
	return f.inner.OpenFile(f.join(name), flag, perm)
}

func (f *cwdFS) Mkdir(name string, perm fs.FileMode) error {
	return f.inner.Mkdir(f.join(name), perm)
}

func (f *cwdFS) MkdirAll(name string, perm fs.FileMode) error {
	return f.inner.MkdirAll(f.join(name), perm)
}

func (f *cwdFS) Remove(name string) error { return f.inner.Remove(f.join(name)) }

func (f *cwdFS) RemoveAll(name string) error { return f.inner.RemoveAll(f.join(name)) }

func (f *cwdFS) Rename(oldpath, newpath string) error {
	return f.inner.Rename(f.join(oldpath), f.join(newpath))
}

func (f *cwdFS) Stat(name string) (fs.FileInfo, error) { return f.inner.Stat(f.join(name)) }

func (f *cwdFS) ReadDir(name string) ([]fs.DirEntry, error) {
	return f.inner.ReadDir(f.join(name))
}

// The optional interfaces, joined: the helpers' As finds them on cwdFS
// itself, and the working directory applies to them as to the FS's own
// methods.

func (f *cwdFS) Chmod(name string, mode fs.FileMode) error {
	return Chmod(f.inner, f.join(name), mode)
}

func (f *cwdFS) Chtimes(name string, atime, mtime time.Time) error {
	return Chtimes(f.inner, f.join(name), atime, mtime)
}

func (f *cwdFS) Truncate(name string, size int64) error {
	return Truncate(f.inner, f.join(name), size)
}

func (f *cwdFS) MkdirTemp(dir, pattern string) (string, error) {
	return MkdirTemp(f.inner, f.join(dir), pattern)
}

func (f *cwdFS) CreateTemp(dir, pattern string) (File, error) {
	return CreateTemp(f.inner, f.join(dir), pattern)
}

func (f *cwdFS) Link(oldname, newname string) error {
	return Link(f.inner, f.join(oldname), f.join(newname))
}

func (f *cwdFS) LockFile(name string) (func() error, error) {
	return LockFile(f.inner, f.join(name))
}

func (f *cwdFS) Glob(pattern string) ([]string, error) {
	pattern = filepath.ToSlash(pattern)
	if path.IsAbs(pattern) {
		return nil, nil
	}
	return Glob(f.inner, f.join(pattern))
}

// Walk and WalkDir join the root against the working directory; fn sees
// the resolved names (the inner filesystem's), as it sees the names it
// was given when there is no working directory.
func (f *cwdFS) WalkDir(root string, fn fs.WalkDirFunc) error {
	return WalkDir(f.inner, f.join(root), fn)
}

func (f *cwdFS) Walk(root string, fn filepath.WalkFunc) error {
	return Walk(f.inner, f.join(root), fn)
}

// DirFS is the tree at dir, resolved against the working directory, as an
// fs.FS of the inner filesystem's.
func (f *cwdFS) DirFS(dir string) fs.FS {
	return DirFS(f.inner, f.join(dir))
}

// Unwrap gives what the working directory wraps, so As finds the inner
// filesystem's other capabilities (a disk's Staller, Filler, ...).
func (f *cwdFS) Unwrap() any { return f.inner }

var (
	_ FS         = (*cwdFS)(nil)
	_ Unwrapper  = (*cwdFS)(nil)
	_ Chmoder    = (*cwdFS)(nil)
	_ Chtimeser  = (*cwdFS)(nil)
	_ Truncater  = (*cwdFS)(nil)
	_ TempMaker  = (*cwdFS)(nil)
	_ Linker     = (*cwdFS)(nil)
	_ FileLocker = (*cwdFS)(nil)
)

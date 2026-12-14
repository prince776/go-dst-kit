package racedev

// Devices of the race corpus (internal/racecorpus/corpus): user-style
// devices written to attack race detection (REVIEW-AW2's and POC AW3's),
// over the public API only.

import (
	"io"
	"io/fs"
	"path"
	"sync"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/sim"
)

// WalkDisk is a disk with a native WalkDir (an optional capability the
// dst.WalkDir helper looks for, as the real World's FS has): it calls fn
// on root and each entry directly under it.
type WalkDisk struct{ device.Disk }

func (d *WalkDisk) WalkDir(root string, fn fs.WalkDirFunc) error {
	info, err := d.Disk.Stat(root)
	if err != nil {
		return fn(root, nil, err)
	}
	if err := fn(root, fs.FileInfoToDirEntry(info), nil); err != nil {
		if err == fs.SkipDir || err == fs.SkipAll {
			return nil
		}
		return err
	}
	ents, err := d.Disk.ReadDir(root)
	if err != nil {
		return fn(root, nil, err)
	}
	for _, e := range ents {
		if err := fn(path.Join(root, e.Name()), e, nil); err != nil {
			if err == fs.SkipDir || err == fs.SkipAll {
				return nil
			}
			return err
		}
	}
	return nil
}

// CopyDisk's files implement io.WriterTo and io.ReaderFrom the way
// *os.File's generic fallback does: the caller's writer (reader) is
// called from inside the file's own method.
type CopyDisk struct{ device.Disk }

func (d *CopyDisk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	f, err := d.Disk.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	return &copyFile{File: f}, nil
}

type copyFile struct{ dst.File }

func (f *copyFile) Unwrap() any { return f.File }

func (f *copyFile) WriteTo(w io.Writer) (int64, error) {
	buf := make([]byte, 4)
	var n int64
	for {
		k, err := f.File.Read(buf)
		if k > 0 {
			m, werr := w.Write(buf[:k])
			n += int64(m)
			if werr != nil {
				return n, werr
			}
		}
		if err == io.EOF {
			return n, nil
		}
		if err != nil {
			return n, err
		}
	}
}

func (f *copyFile) ReadFrom(r io.Reader) (int64, error) {
	buf := make([]byte, 4)
	var n int64
	for {
		k, err := r.Read(buf)
		if k > 0 {
			m, werr := f.File.Write(buf[:k])
			n += int64(m)
			if werr != nil {
				return n, werr
			}
		}
		if err == io.EOF {
			return n, nil
		}
		if err != nil {
			return n, err
		}
	}
}

// WriteBehindDisk's files keep a Write's buffer and stage it from a
// device timer 1ms later (a write-behind cache): with Copy unset, the
// program's buffer itself (the aliasing bug of RetainDisk, from a timer).
type WriteBehindDisk struct {
	device.Disk
	Env  sim.Env
	Copy bool
}

func (d *WriteBehindDisk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	f, err := d.Disk.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	return NewWriteBehindFile(f, d.Env.After, d.Copy), nil
}

type wbFile struct {
	dst.File
	after  func(time.Duration, func()) func() bool
	copy   bool
	staged []byte
}

func NewWriteBehindFile(f dst.File, after func(time.Duration, func()) func() bool, copyBuf bool) dst.File {
	return &wbFile{File: f, after: after, copy: copyBuf}
}

func (f *wbFile) Unwrap() any { return f.File }

func (f *wbFile) Write(p []byte) (int, error) {
	q := p
	if f.copy {
		q = append([]byte(nil), p...)
	}
	f.after(time.Millisecond, func() { f.staged = append(f.staged[:0], q...) })
	return len(p), nil
}

// WBGoDisk is WriteBehindDisk with the staging done by a goroutine of
// the device's own (started on its World inside Write, sleeping 1ms)
// instead of a timer: with Copy unset, it reads the program's buffer.
type WBGoDisk struct {
	device.Disk
	Env  sim.Env
	Copy bool
}

func (d *WBGoDisk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	f, err := d.Disk.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	w := d.Env.World()
	return NewWBGoFile(f, func(fn func()) { w.Go(func() { w.Sleep(time.Millisecond); fn() }) }, d.Copy), nil
}

type wbGoFile struct {
	dst.File
	later  func(func())
	copy   bool
	mu     sync.Mutex
	staged []byte
}

// NewWBGoFile is WBGoDisk's file; later runs fn a little later on a
// goroutine of the device's (the plain analog: a go statement).
func NewWBGoFile(f dst.File, later func(func()), copyBuf bool) dst.File {
	return &wbGoFile{File: f, later: later, copy: copyBuf}
}

func (f *wbGoFile) Unwrap() any { return f.File }

func (f *wbGoFile) Write(p []byte) (int, error) {
	q := p
	if f.copy {
		q = append([]byte(nil), p...)
	}
	f.later(func() {
		f.mu.Lock()
		f.staged = append(f.staged[:0], q...)
		f.mu.Unlock()
	})
	return len(p), nil
}

// LazyDisk's ReadDir returns entries whose Info is lazy (as os's are on
// Linux: Info does the lstat when called): it calls the disk's Stat at
// the program's Info call, past the World's wrapper.
type LazyDisk struct{ device.Disk }

func (d *LazyDisk) ReadDir(name string) ([]fs.DirEntry, error) {
	es, err := d.Disk.ReadDir(name)
	out := make([]fs.DirEntry, len(es))
	for i, e := range es {
		out[i] = lazyEntry{DirEntry: e, stat: d.Disk.Stat, path: path.Join(name, e.Name())}
	}
	return out, err
}

type lazyEntry struct {
	fs.DirEntry
	stat func(string) (fs.FileInfo, error)
	path string
}

func (e lazyEntry) Info() (fs.FileInfo, error) { return e.stat(e.path) }

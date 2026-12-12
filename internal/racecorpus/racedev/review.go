package racedev

// Review cases (REVIEW-AW2.md): user-style devices a reviewer wrote to
// attack the AW2-L design. Plain Go over the public API.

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

// ScrubDisk is LeakDisk (Leak set) whose files, once mapped, refresh
// their cache from a device timer 1ms later (a background scrub or
// read-ahead): the device writes the memory it leaked, from its timer.
type ScrubDisk struct {
	device.Disk
	Env  sim.Env
	Leak bool
}

func (d *ScrubDisk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	f, err := d.Disk.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	return &scrubFile{LeakFile: NewLeakFile(f, d.Leak), after: d.Env.After}, nil
}

type scrubFile struct {
	*LeakFile
	after func(time.Duration, func()) func() bool
}

func (f *scrubFile) Unwrap() any { return f.LeakFile }

func (f *scrubFile) MmapRead() ([]byte, func() error, error) {
	b, unmap, err := f.LeakFile.MmapRead()
	if err == nil {
		f.after(time.Millisecond, func() {
			if len(f.cache) > 0 {
				f.cache[0] = 'z'
			}
		})
	}
	return b, unmap, err
}

// NewScrubFile is ScrubDisk's file over f with a plain-Go timer (the
// corpus's plain analog).
func NewScrubFile(f dst.File, leak bool) dst.File {
	return &scrubFile{LeakFile: NewLeakFile(f, leak), after: func(d time.Duration, fn func()) func() bool {
		return time.AfterFunc(d, fn).Stop
	}}
}

// LoopScrubDisk is ScrubDisk whose cache is built by a device timer at
// open (so no task's device call ever wrote it): only the device's
// timers (the loop) and the program touch the leaked memory. The cache
// field itself is under the device's own mutex (race POC AW3: so the
// plain analog's only race is the planted one, on the cache's bytes).
// With Copy set, MmapRead returns a copy (the safe twin).
type LoopScrubDisk struct {
	device.Disk
	Env  sim.Env
	Copy bool
}

func (d *LoopScrubDisk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	f, err := d.Disk.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	return NewLoopScrubFile(f, d.Env.After, d.Copy), nil
}

type loopScrubFile struct {
	dst.File
	after func(time.Duration, func()) func() bool
	copy  bool
	mu    sync.Mutex
	cache []byte
}

// NewLoopScrubFile is LoopScrubDisk's file (also the plain analog's, with
// time.AfterFunc).
func NewLoopScrubFile(f dst.File, after func(time.Duration, func()) func() bool, copyOut bool) dst.File {
	lf := &loopScrubFile{File: f, after: after, copy: copyOut}
	after(0, func() {
		lf.mu.Lock()
		lf.cache = []byte("hello")
		lf.mu.Unlock()
	})
	return lf
}

func PlainAfter(d time.Duration, fn func()) func() bool { return time.AfterFunc(d, fn).Stop }

func (f *loopScrubFile) Unwrap() any { return f.File }

func (f *loopScrubFile) MmapRead() ([]byte, func() error, error) {
	f.mu.Lock()
	c := f.cache
	var out []byte
	if f.copy {
		out = append([]byte(nil), c...)
	} else {
		out = c
	}
	f.mu.Unlock()
	f.after(time.Millisecond, func() {
		f.mu.Lock()
		c[0] = 'z'
		f.mu.Unlock()
	})
	return out, func() error { return nil }, nil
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

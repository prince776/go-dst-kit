package racedev

// Race POC AW3's own cases: more of what a real user's device does that
// the marker rule might get wrong. Plain Go over the public API.

import (
	"io/fs"
	"path"
	"sync"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/sim"
)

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

// Notifier calls the program's watchers from a timer a little after a
// file is written (a change-notification device, fsnotify-shaped but
// delivered by callback). The program reaches Watch through dst.As.
type Notifier struct {
	After func(time.Duration, func()) func() bool
	fns   []func(string)
}

func (n *Notifier) Watch(fn func(name string)) { n.fns = append(n.fns, fn) }

// Touch schedules the watchers' calls for name.
func (n *Notifier) Touch(name string) {
	fns := n.fns
	n.After(time.Millisecond, func() {
		for _, fn := range fns {
			fn(name)
		}
	})
}

// NotifyDisk is a disk whose writes notify the program's watchers.
type NotifyDisk struct {
	device.Disk
	*Notifier
}

func NewNotifyDisk(env sim.Env, d device.Disk) *NotifyDisk {
	return &NotifyDisk{Disk: d, Notifier: &Notifier{After: env.After}}
}

func (d *NotifyDisk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	f, err := d.Disk.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	return &notifyFile{File: f, n: d.Notifier, name: name}, nil
}

type notifyFile struct {
	dst.File
	n    *Notifier
	name string
}

func (f *notifyFile) Unwrap() any { return f.File }

func (f *notifyFile) Write(p []byte) (int, error) {
	n, err := f.File.Write(p)
	f.n.Touch(f.name)
	return n, err
}

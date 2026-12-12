package racedev

// Devices whose own timers (sim.Env.After) touch memory the program can
// reach: race detection's timer edge (DESIGN-RACE §4.7). Ported from the
// race POC's review and AW3 corpus.

import (
	"io/fs"
	"sync"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/sim"
)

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
	return &scrubFile{LeakFile: NewLeakFile(f, leak), after: PlainAfter}
}

// LoopScrubDisk is ScrubDisk whose cache is built by a device timer at
// open (so no task's device call ever wrote it): only the device's
// timers and the program touch the leaked memory. The cache field itself
// is under the device's own mutex (so the plain analog's only race is
// the planted one, on the cache's bytes). With Copy set, MmapRead
// returns a copy (the safe twin).
type LoopScrubDisk struct {
	device.Disk
	Env  sim.Env
	Copy bool
	// FillOnly: no rewrite timer after MmapRead (the timer at open fills
	// the cache, and nothing writes it after).
	FillOnly bool
}

func (d *LoopScrubDisk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	f, err := d.Disk.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	lf := NewLoopScrubFile(f, d.Env.After, d.Copy)
	lf.(*loopScrubFile).fillOnly = d.FillOnly
	return lf, nil
}

type loopScrubFile struct {
	dst.File
	after    func(time.Duration, func()) func() bool
	copy     bool
	fillOnly bool
	mu       sync.Mutex
	cache    []byte
}

// NewLoopScrubFile is LoopScrubDisk's file (also the plain analog's, with
// PlainAfter).
func NewLoopScrubFile(f dst.File, after func(time.Duration, func()) func() bool, copyOut bool) dst.File {
	lf := &loopScrubFile{File: f, after: after, copy: copyOut}
	after(0, func() {
		lf.mu.Lock()
		lf.cache = []byte("hello")
		lf.mu.Unlock()
	})
	return lf
}

// PlainAfter is time.AfterFunc as an After (the plain analogs').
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
	if f.fillOnly {
		return out, func() error { return nil }, nil
	}
	f.after(time.Millisecond, func() {
		f.mu.Lock()
		c[0] = 'z'
		f.mu.Unlock()
	})
	return out, func() error { return nil }, nil
}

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

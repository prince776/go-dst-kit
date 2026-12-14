// Package racedev holds user-style devices for race detection's corpus
// (kind 2b: a device's own memory leaked to the program). They are
// written as a user would write a device: plain Go over the public API,
// registered with the simulation as devices.
package racedev

import (
	"encoding/binary"
	"io"
	"io/fs"
	"net"
	"sync"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/sim"
)

// KV is a named device (dst.Device) whose Get returns its own storage
// when Alias is set (the bug: a device leaking its memory to the
// program); else a copy. Put overwrites a value in place when it fits
// (the device writing what it handed out); Sum reads a value (the device
// reading what the program may have changed).
type KV struct {
	Alias bool
	vals  map[string][]byte
}

func NewKV(alias bool) *KV { return &KV{Alias: alias, vals: map[string][]byte{}} }

func (k *KV) Get(key string) []byte {
	v := k.vals[key]
	if k.Alias {
		return v
	}
	return append([]byte(nil), v...)
}

func (k *KV) Put(key string, v []byte) {
	if old, ok := k.vals[key]; ok && len(old) == len(v) {
		copy(old, v) // in place
		return
	}
	k.vals[key] = append([]byte(nil), v...)
}

func (k *KV) Sum(key string) int {
	n := 0
	for _, b := range k.vals[key] {
		n += int(b)
	}
	return n
}

// RetainDisk wraps a disk; a file it opens keeps the slice its last Write
// was given (when Retain is set: the bug, a device holding the program's
// memory instead of copying it) and writes it again at Sync, at the same
// offset (a write-behind flush): a program that reuses its buffer after
// Write changes what the file holds. Without Retain it keeps a copy.
type RetainDisk struct {
	device.Disk
	Retain bool
}

func (d *RetainDisk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	f, err := d.Disk.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	return &RetainFile{File: f, retain: d.Retain}, nil
}

// RetainFile is RetainDisk's file.
type RetainFile struct {
	dst.File
	retain  bool
	last    []byte
	lastOff int64
}

// NewRetainFile wraps f as RetainDisk does (for the corpus's plain-Go
// analog, outside a simulation).
func NewRetainFile(f dst.File, retain bool) *RetainFile { return &RetainFile{File: f, retain: retain} }

func (f *RetainFile) Write(p []byte) (int, error) {
	off, err := f.File.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	if f.retain {
		f.last = p
	} else {
		f.last = append(f.last[:0], p...)
	}
	f.lastOff = off
	return f.File.Write(p)
}

func (f *RetainFile) Sync() error {
	if len(f.last) > 0 {
		if _, err := f.File.WriteAt(f.last, f.lastOff); err != nil {
			return err
		}
	}
	return f.File.Sync()
}

// FlushDisk wraps a disk the way a user might write one: a file's Write
// copies the program's bytes and hands them to a flusher goroutine
// (started on the device's own World) through a dst.Chan, then waits for
// its reply; the flusher sleeps (the device's latency) and writes them to
// the inner disk's file. A timer (env.After) ticks while the device
// lives. It calls back into the World every way a device can: a
// goroutine, channels, a sleep, a timer, another device.
type FlushDisk struct {
	device.Disk
	env     sim.Env
	reqs    dst.Chan[flushReq]
	started bool
	Ticks   int
}

type flushReq struct {
	f    dst.File
	b    []byte
	done dst.Chan[flushRes]
}

type flushRes struct {
	n   int
	err error
}

func NewFlushDisk(env sim.Env, inner device.Disk) *FlushDisk {
	d := &FlushDisk{Disk: inner, env: env}
	d.reqs = dst.MakeChan[flushReq](env.World(), 0)
	return d
}

// start starts the flusher and the timer at the first open (a device's
// goroutine starts from a goroutine of the run, not at its making).
func (d *FlushDisk) start() {
	if d.started {
		return
	}
	d.started = true
	d.env.World().Go(d.flusher)
	d.env.After(5*time.Millisecond, d.tick)
}

func (d *FlushDisk) tick() {
	if d.Ticks++; d.Ticks < 100 {
		d.env.After(5*time.Millisecond, d.tick)
	}
}

func (d *FlushDisk) flusher() {
	w := d.env.World()
	for {
		r, ok := d.reqs.Recv()
		if !ok {
			return
		}
		w.Sleep(time.Millisecond)
		n, err := r.f.Write(r.b)
		r.done.Send(flushRes{n, err})
	}
}

func (d *FlushDisk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	d.start()
	f, err := d.Disk.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	return &FlushFile{File: f, d: d}, nil
}

// FlushFile is FlushDisk's file.
type FlushFile struct {
	dst.File
	d *FlushDisk
}

func (f *FlushFile) Unwrap() any { return f.File }

func (f *FlushFile) Write(p []byte) (int, error) {
	b := append([]byte(nil), p...) // the device's own copy
	done := dst.MakeChan[flushRes](f.d.env.World(), 1)
	f.d.reqs.Send(flushReq{f.File, b, done})
	r, _ := done.Recv()
	return r.n, r.err
}

// LeakDisk wraps a disk the way a user might add a read cache: a file it
// opens keeps its contents in a cache, filled at MmapRead and kept up to
// date by WriteAt, from which ReadAt serves. With Leak set, MmapRead
// returns the cache itself (the bug: the device's own memory handed to
// the program, which the device goes on reading and writing); without, a
// copy.
type LeakDisk struct {
	device.Disk
	Leak bool
}

func (d *LeakDisk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	f, err := d.Disk.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	return NewLeakFile(f, d.Leak), nil
}

// LeakFile is LeakDisk's file.
type LeakFile struct {
	dst.File
	leak  bool
	cache []byte
}

// NewLeakFile wraps f as LeakDisk does (also for the corpus's plain-Go
// analog).
func NewLeakFile(f dst.File, leak bool) *LeakFile { return &LeakFile{File: f, leak: leak} }

func (f *LeakFile) Unwrap() any { return f.File }

func (f *LeakFile) MmapRead() ([]byte, func() error, error) {
	if f.cache == nil {
		fi, err := f.File.Stat()
		if err != nil {
			return nil, nil, err
		}
		buf := make([]byte, fi.Size())
		if _, err := f.File.ReadAt(buf, 0); err != nil && err != io.EOF {
			return nil, nil, err
		}
		f.cache = buf
	}
	if f.leak {
		return f.cache, func() error { return nil }, nil
	}
	return append([]byte(nil), f.cache...), func() error { return nil }, nil
}

func (f *LeakFile) ReadAt(p []byte, off int64) (int, error) {
	if f.cache != nil && off < int64(len(f.cache)) {
		n := copy(p, f.cache[off:])
		if n < len(p) {
			return n, io.EOF
		}
		return n, nil
	}
	return f.File.ReadAt(p, off)
}

func (f *LeakFile) WriteAt(p []byte, off int64) (int, error) {
	if f.cache != nil && off+int64(len(p)) <= int64(len(f.cache)) {
		copy(f.cache[off:], p)
	}
	return f.File.WriteAt(p, off)
}

// MemFile is a file in memory, for the corpus's plain-Go analogs.
type MemFile struct {
	dst.File
	B []byte
}

type memInfo struct {
	fs.FileInfo
	n int64
}

func (i memInfo) Size() int64 { return i.n }

func (m *MemFile) Stat() (fs.FileInfo, error) { return memInfo{n: int64(len(m.B))}, nil }
func (m *MemFile) ReadAt(p []byte, off int64) (int, error) {
	n := copy(p, m.B[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}
func (m *MemFile) WriteAt(p []byte, off int64) (int, error) { return copy(m.B[off:], p), nil }

// LockDisk (race POC AW2) wraps a disk and holds one sync.Mutex around
// every call into it and its files: a user device written defensively,
// as if calls could come concurrently (under the baton they never do).
// Its Unlock and Lock are real synchronisation on the calling task's
// goroutine.
type LockDisk struct {
	device.Disk
	mu locker
}

// locker is the lock a LockDisk holds: a sync.Mutex, or (NewWorldLockDisk)
// a dst.Mutex, the World's.
type locker interface {
	Lock()
	Unlock()
}

// NewLockDisk holds a sync.Mutex; NewWorldLockDisk a dst.Mutex.
func NewLockDisk(d device.Disk) *LockDisk      { return &LockDisk{Disk: d, mu: &sync.Mutex{}} }
func NewWorldLockDisk(d device.Disk) *LockDisk { return &LockDisk{Disk: d, mu: &dst.Mutex{}} }

func (d *LockDisk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f, err := d.Disk.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	return &lockFile{File: f, d: d}, nil
}

func (d *LockDisk) Stat(name string) (fs.FileInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.Disk.Stat(name)
}

type lockFile struct {
	dst.File
	d *LockDisk
}

func (f *lockFile) Unwrap() any { return f.File }

func (f *lockFile) WriteAt(p []byte, off int64) (int, error) {
	f.d.mu.Lock()
	defer f.d.mu.Unlock()
	return f.File.WriteAt(p, off)
}

func (f *lockFile) ReadAt(p []byte, off int64) (int, error) {
	f.d.mu.Lock()
	defer f.d.mu.Unlock()
	return f.File.ReadAt(p, off)
}

func (f *lockFile) Close() error {
	f.d.mu.Lock()
	defer f.d.mu.Unlock()
	return f.File.Close()
}

// StdLeakDisk (race POC AW2) is LeakDisk with Leak set whose file keeps
// its cache with encoding/binary (a 4-byte little-endian word at offset
// 0): the device's write to the leaked memory is made by std code, as a
// program's read of it with encoding/binary is. It measures the
// std-shared-state rule's blind spot.
type StdLeakDisk struct{ device.Disk }

func (d *StdLeakDisk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	f, err := d.Disk.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	return &stdLeakFile{LeakFile: NewLeakFile(f, true)}, nil
}

type stdLeakFile struct{ *LeakFile }

func (f *stdLeakFile) WriteAt(p []byte, off int64) (int, error) {
	if f.cache != nil && off == 0 && len(p) >= 4 && len(f.cache) >= 4 {
		binary.LittleEndian.PutUint32(f.cache, binary.LittleEndian.Uint32(p))
	}
	return f.LeakFile.File.WriteAt(p, off)
}

// LockNet is a network that holds a lock of its own across every Dial and
// every connection's Write: a network that orders its callers, hiding the
// program's races between them (the device contract's rule 4), for
// devicetest.Net's race check's negative case.
type LockNet struct {
	device.Network
	mu sync.Locker
}

func NewLockNet(n device.Network) *LockNet { return &LockNet{Network: n, mu: &sync.Mutex{}} }

func (n *LockNet) Unwrap() any { return n.Network }

func (n *LockNet) Attach(h sim.Host) device.HostNet {
	return &lockHostNet{HostNet: n.Network.Attach(h), mu: n.mu}
}

type lockHostNet struct {
	device.HostNet
	mu sync.Locker
}

func (h *lockHostNet) Dial(network, address string) (net.Conn, error) {
	h.mu.Lock()
	c, err := h.HostNet.Dial(network, address)
	h.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return &lockConn{Conn: c, mu: h.mu}, nil
}

type lockConn struct {
	net.Conn
	mu sync.Locker
}

func (c *lockConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Conn.Write(p)
}

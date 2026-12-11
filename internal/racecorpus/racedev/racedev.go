// Package racedev holds user-style devices for the race POC's corpus
// (kind 2b: a device's own memory leaked to the program). They are
// written as a user would write a device: plain Go over the public API,
// registered with the simulation as devices.
package racedev

import (
	"io"
	"io/fs"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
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

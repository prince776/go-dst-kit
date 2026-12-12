package racedev

import (
	"io/fs"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
)

// CapDisk is a disk with capabilities of its own, methods a program
// reaches through dst.As rather than through dst.FS: Writes reads a
// counter its files' writes keep (the device's own state), and Peek
// writes into the caller's buffer. No marker wraps a call through dst.As,
// so race detection knows them as the device's by their type (a method
// of a run's device type: [race-device-package]). Its files have the
// same two capabilities (capFile), reached through dst.As on the
// World's file: the handle's type is the run's too.
type CapDisk struct {
	device.Disk
	writes int
}

// Unwrap is the disk it wraps (dst.As finds a capability through it).
func (d *CapDisk) Unwrap() any { return d.Disk }

func (d *CapDisk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	f, err := d.Disk.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	return &capFile{File: f, d: d}, nil
}

// Writes is how many writes the disk's files took.
//
//go:noinline
func (d *CapDisk) Writes() int { return d.writes }

// Peek writes the disk's tag into p.
//
//go:noinline
func (d *CapDisk) Peek(p []byte) { copy(p, "peek") }

type capFile struct {
	dst.File
	d *CapDisk
}

func (f *capFile) Unwrap() any { return f.File }

func (f *capFile) Write(p []byte) (int, error) {
	f.d.writes++
	return f.File.Write(p)
}

// Writes is the disk's write count, a capability of the file handle the
// disk handed out (reached through dst.As on the World's file).
//
//go:noinline
func (f *capFile) Writes() int { return f.d.writes }

// PeekFile writes the file's tag into p.
//
//go:noinline
func (f *capFile) PeekFile(p []byte) { copy(p, "file") }

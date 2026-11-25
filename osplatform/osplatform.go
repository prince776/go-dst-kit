// Package osplatform implements package platform's interfaces on the real
// operating system: files in a directory with real fsync and directory
// fsync, the wall clock, and the runtime's random generator.
//
// A component tested under simulation runs in production with these. The
// same contract tests (package platform/platformtest) run against OSFS and
// against simfs.FS, so the fake can't silently be kinder than the real
// thing in the ways the tests can observe.
//
// Children: OSFS, Clock, Rand
// Depends on: platform
package osplatform

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/platform"
)

// OSFS is a platform.FS over one directory of the real filesystem.
//
// Verified:
//   - [fs-contract] OSFS passes platformtest.TestFS, the same live-view
//     contract simfs.FS passes.
//
// Assumes:
//   - The OS makes fsync'd file data and fsync'd directory entries durable
//     (true of ext4, xfs and APFS; F_FULLFSYNC is not used on macOS).
type OSFS struct {
	// Dir is the directory holding the files. It must exist.
	Dir string
}

var _ platform.FS = OSFS{}

func (f OSFS) path(name string) (string, error) {
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return "", &os.PathError{Op: "open", Path: name, Err: os.ErrInvalid}
	}
	return filepath.Join(f.Dir, name), nil
}

// Create creates or truncates name and opens it for appending.
func (f OSFS) Create(name string) (platform.File, error) {
	p, err := f.path(name)
	if err != nil {
		return nil, err
	}
	return os.OpenFile(p, os.O_CREATE|os.O_TRUNC|os.O_WRONLY|os.O_APPEND, 0o640)
}

// OpenAppend opens an existing file for appending.
func (f OSFS) OpenAppend(name string) (platform.File, error) {
	p, err := f.path(name)
	if err != nil {
		return nil, err
	}
	return os.OpenFile(p, os.O_WRONLY|os.O_APPEND, 0)
}

// ReadFile returns name's contents.
func (f OSFS) ReadFile(name string) ([]byte, error) {
	p, err := f.path(name)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(p)
}

// Exists reports whether name exists.
func (f OSFS) Exists(name string) bool {
	p, err := f.path(name)
	if err != nil {
		return false
	}
	_, err = os.Lstat(p)
	return err == nil
}

// Rename atomically replaces newname with oldname.
func (f OSFS) Rename(oldname, newname string) error {
	a, err := f.path(oldname)
	if err != nil {
		return err
	}
	b, err := f.path(newname)
	if err != nil {
		return err
	}
	return os.Rename(a, b)
}

// Remove deletes name.
func (f OSFS) Remove(name string) error {
	p, err := f.path(name)
	if err != nil {
		return err
	}
	return os.Remove(p)
}

// SyncDir fsyncs the directory, making creates, renames and removes
// durable.
func (f OSFS) SyncDir() error {
	d, err := os.Open(f.Dir)
	if err != nil {
		return err
	}
	serr := d.Sync()
	cerr := d.Close()
	if serr != nil {
		return serr
	}
	return cerr
}

// Clock is the wall clock.
type Clock struct{}

func (Clock) Now() time.Time { return time.Now() }

// Rand is the runtime's random generator (math/rand/v2's global source).
type Rand struct{}

func (Rand) Intn(n int) int  { return rand.IntN(n) }
func (Rand) Uint64() uint64  { return rand.Uint64() }

var (
	_ platform.Clock = Clock{}
	_ platform.Rand  = Rand{}
)

package dst

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/prince776/go-dst-kit/internal/devmark"
	"github.com/prince776/go-dst-kit/internal/resourcetrack"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// trackFS wraps a simulated World's filesystem, registering every file
// handle it opens and every advisory lock it takes ([leak-registered]);
// everything else forwards verbatim (with race detection on, as device
// code: trackRaceFS, trackrace.go). Unwrap keeps what it wraps
// reachable through As ([as-unwraps]), so the dst helpers that take an
// optional interface (Chmod, Truncate, Link, ...) find the wrapped
// filesystem's.
type trackFS struct {
	FS
	th trackHandle
}

// newTrackFS wraps f: reg nil with tracking off, s nil with race
// detection off (not both: then nothing is wrapped).
func newTrackFS(f FS, reg *resourcetrack.Registry, m *sched.Machine, s *sched.Scheduler) *trackFS {
	return &trackFS{FS: f, th: trackHandle{reg: reg, m: m, s: s}}
}

// Unwrap is the wrapped filesystem.
func (t *trackFS) Unwrap() any { return t.FS }

// OpenFile opens as the wrapped filesystem does, and registers the
// handle.
func (t *trackFS) OpenFile(name string, flag int, perm fs.FileMode) (File, error) {
	var f File
	var err error
	if rs := t.th.race(); rs != nil {
		f, err = devmark.Ret3x2(rs, t.FS.OpenFile, name, flag, perm)
	} else {
		f, err = t.FS.OpenFile(name, flag, perm)
	}
	if err != nil {
		return nil, err
	}
	return newTrackedFile(t.th, name, f), nil
}

// trackRaceFS is trackFS with race detection on (newWorld makes it only
// then): the rest of FS, as device code. Without race detection trackFS
// has these by promotion from the FS it embeds, so with tracking alone
// the stacks are main's (a promoted method's wrapper frame is never
// shown); everything else, Unwrap included, is trackFS's.
type trackRaceFS struct{ *trackFS }

func (t *trackRaceFS) Mkdir(name string, perm fs.FileMode) error {
	if rs := t.th.race(); rs != nil {
		return devmark.Ret2(rs, t.FS.Mkdir, name, perm)
	}
	return t.FS.Mkdir(name, perm)
}

func (t *trackRaceFS) MkdirAll(name string, perm fs.FileMode) error {
	if rs := t.th.race(); rs != nil {
		return devmark.Ret2(rs, t.FS.MkdirAll, name, perm)
	}
	return t.FS.MkdirAll(name, perm)
}

func (t *trackRaceFS) Remove(name string) error {
	if rs := t.th.race(); rs != nil {
		return devmark.Ret1(rs, t.FS.Remove, name)
	}
	return t.FS.Remove(name)
}

func (t *trackRaceFS) RemoveAll(name string) error {
	if rs := t.th.race(); rs != nil {
		return devmark.Ret1(rs, t.FS.RemoveAll, name)
	}
	return t.FS.RemoveAll(name)
}

func (t *trackRaceFS) Rename(oldpath, newpath string) error {
	if rs := t.th.race(); rs != nil {
		return devmark.Ret2(rs, t.FS.Rename, oldpath, newpath)
	}
	return t.FS.Rename(oldpath, newpath)
}

func (t *trackRaceFS) Stat(name string) (fs.FileInfo, error) {
	if rs := t.th.race(); rs != nil {
		return devmark.Ret1x2(rs, t.FS.Stat, name)
	}
	return t.FS.Stat(name)
}

func (t *trackRaceFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if rs := t.th.race(); rs != nil {
		return devmark.Ret1x2(rs, t.FS.ReadDir, name)
	}
	return t.FS.ReadDir(name)
}

// MkdirTemp and CreateTemp mirror TempMaker: As finds this wrapper
// first (the outermost T wins, [as-unwraps]), so a temp file comes back
// tracked like any other open, and a filesystem that isn't a TempMaker
// still reports through the dst helpers the errors they would.
func (t *trackFS) MkdirTemp(dir, pattern string) (string, error) {
	mk, ok := As[TempMaker](t.FS)
	if !ok {
		return "", &fs.PathError{Op: "mkdirtemp", Path: pattern, Err: errors.ErrUnsupported}
	}
	if rs := t.th.race(); rs != nil {
		return devmark.Ret2x2(rs, mk.MkdirTemp, dir, pattern)
	}
	return mk.MkdirTemp(dir, pattern)
}

func (t *trackFS) CreateTemp(dir, pattern string) (File, error) {
	mk, ok := As[TempMaker](t.FS)
	if !ok {
		return nil, &fs.PathError{Op: "createtemp", Path: pattern, Err: errors.ErrUnsupported}
	}
	var f File
	var err error
	if rs := t.th.race(); rs != nil {
		f, err = devmark.Ret2x2(rs, mk.CreateTemp, dir, pattern)
	} else {
		f, err = mk.CreateTemp(dir, pattern)
	}
	if err != nil {
		return nil, err
	}
	// The entry's name is the user's arguments -- dir and pattern
	// ([leak-registered]): asking the handle's Name would be a device
	// call the user never made, just to learn a name they already had.
	name := pattern
	if dir != "" {
		name = dir + "/" + pattern
	}
	return newTrackedFile(t.th, name, f), nil
}

// DirFS is the tree at dir exactly as the untracked World gives it: the
// wrapped filesystem's own answer (in a simulation the cwdFS's, which
// resolves dir against the working directory once, now, and then defers
// to the device's own DirFS method if it has one). Only the handles that
// answer opens are wrapped, so they register ([leak-registered]) -- the
// same device calls, the same semantics (DirFS(fsys, "") included), a
// tracked handle on the way out. An open that yields a file which isn't
// a File (a user device's own fs.FS may hand out any fs.File) stays
// untracked: a gap in coverage, never a change in behaviour. With race
// detection on, the same rule: every call on the fs.FS below runs as
// device code, and only the handles that are Files take the race path.
func (t *trackFS) DirFS(dir string) fs.FS {
	if rs := t.th.race(); rs != nil {
		inner := devmark.Ret2(rs, DirFS, t.FS, dir)
		t.th.noteDevice(inner)
		return trackedDirFS{inner: inner, dir: dir, th: t.th}
	}
	return trackedDirFS{inner: DirFS(t.FS, dir), dir: dir, th: t.th}
}

// trackedDirFS is an fs.FS whose Open registers the handle it gets from
// the fs.FS below; every other method forwards to what the fs.FS below
// does for it, through the fs package's own fallbacks, so the device
// sees the calls it would see without the wrapper.
type trackedDirFS struct {
	inner fs.FS
	dir   string // the user's argument: the entry's name is built from it
	th    trackHandle
}

func (d trackedDirFS) Open(name string) (fs.File, error) {
	var f fs.File
	var err error
	if rs := d.th.race(); rs != nil {
		f, err = devmark.Ret1x2(rs, d.inner.Open, name)
	} else {
		f, err = d.inner.Open(name)
	}
	if err != nil {
		return nil, err
	}
	if ff, ok := f.(File); ok {
		// The entry's name is the user's arguments, dir and name
		// ([leak-registered]), joined as os.DirFS joins them.
		full := d.dir + "/" + name
		if strings.HasSuffix(d.dir, "/") {
			full = d.dir + name
		}
		return newTrackedFile(d.th, full, ff), nil
	}
	return f, nil
}

func (d trackedDirFS) ReadFile(name string) ([]byte, error) {
	if rs := d.th.race(); rs != nil {
		return devmark.Ret2x2(rs, fs.ReadFile, d.inner, name)
	}
	return fs.ReadFile(d.inner, name)
}

func (d trackedDirFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if rs := d.th.race(); rs != nil {
		return devmark.Ret2x2(rs, fs.ReadDir, d.inner, name)
	}
	return fs.ReadDir(d.inner, name)
}

func (d trackedDirFS) Stat(name string) (fs.FileInfo, error) {
	if rs := d.th.race(); rs != nil {
		return devmark.Ret2x2(rs, fs.Stat, d.inner, name)
	}
	return fs.Stat(d.inner, name)
}

func (d trackedDirFS) ReadLink(name string) (string, error) {
	if rs := d.th.race(); rs != nil {
		return devmark.Ret2x2(rs, fs.ReadLink, d.inner, name)
	}
	return fs.ReadLink(d.inner, name)
}

func (d trackedDirFS) Lstat(name string) (fs.FileInfo, error) {
	if rs := d.th.race(); rs != nil {
		return devmark.Ret2x2(rs, fs.Lstat, d.inner, name)
	}
	return fs.Lstat(d.inner, name)
}

// lockHandle is a held advisory lock. The entry's liveness is the unlock
// func the user holds -- LockFile returns a method value over the
// holder, so the registry's weak pointer sees the func itself, and a
// lock whose unlock func is dropped without being called (rosedb's
// directory-lock shape: the lock outlives every reference to it) reads
// unreachable while open ([leak-unreachable-while-open]).
type lockHandle struct {
	th     trackHandle
	e      *resourcetrack.Entry
	unlock func() error
}

// close unregisters the lock, then releases it, forwarding whatever the
// wrapped unlock reports. A second call changes nothing in the registry
// (Closed removes an entry that is no longer open not at all) and
// forwards like a second Close does.
// With race detection on, the unlock runs as device code.
func (l *lockHandle) close() error {
	if l.th.reg != nil {
		sched.RaceOff() // trackSync
		l.th.reg.Closed(l.e)
		sched.RaceOn()
	}
	if rs := l.th.race(); rs != nil {
		return devmark.Ret0(rs, l.unlock)
	}
	return l.unlock()
}

// LockFile is dst.LockFile's, the wrapped filesystem's lock, registered
// while it is held ([leak-registered]). As finds this wrapper first (the
// outermost FileLocker wins, [as-unwraps]), so the helper's call comes
// through here; a filesystem that isn't a FileLocker below reports
// ErrUnsupported in the helper's own words, exactly as the helper would
// without the wrapper.
func (t *trackFS) LockFile(name string) (func() error, error) {
	fl, ok := As[FileLocker](t.FS)
	if !ok {
		return nil, fmt.Errorf("lock %s: %w", name, errors.ErrUnsupported) // lock.go's exact error
	}
	var unlock func() error
	var err error
	if rs := t.th.race(); rs != nil {
		unlock, err = devmark.Ret1x2(rs, fl.LockFile, name)
	} else {
		unlock, err = fl.LockFile(name)
	}
	if err != nil {
		return nil, err
	}
	lh := &lockHandle{th: t.th, unlock: unlock}
	lh.e = newTracked(t.th, resourcetrack.KindLock, name, lh)
	return lh.close, nil
}

var (
	_ FS         = (*trackRaceFS)(nil)
	_ TempMaker  = (*trackRaceFS)(nil)
	_ FileLocker = (*trackRaceFS)(nil)
	_ Unwrapper  = (*trackRaceFS)(nil)
	_ FS         = (*trackFS)(nil)
	_ TempMaker  = (*trackFS)(nil)
	_ FileLocker = (*trackFS)(nil)
	_ Unwrapper  = (*trackFS)(nil)
	_ interface {
		DirFS(string) fs.FS
	} = (*trackFS)(nil)
)

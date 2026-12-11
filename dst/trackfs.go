package dst

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/prince776/go-dst-kit/internal/resourcetrack"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// trackFS wraps a simulated World's filesystem, registering every file
// handle it opens and every advisory lock it takes ([leak-registered]);
// everything else forwards verbatim. Unwrap keeps what it wraps
// reachable through As ([as-unwraps]), so the dst helpers that take an
// optional interface (Chmod, Truncate, Link, ...) find the wrapped
// filesystem's.
type trackFS struct {
	FS
	th trackHandle
}

func newTrackFS(f FS, reg *resourcetrack.Registry, m *sched.Machine) *trackFS {
	return &trackFS{FS: f, th: trackHandle{reg: reg, m: m}}
}

// Unwrap is the wrapped filesystem.
func (t *trackFS) Unwrap() any { return t.FS }

// OpenFile opens as the wrapped filesystem does, and registers the
// handle.
func (t *trackFS) OpenFile(name string, flag int, perm fs.FileMode) (File, error) {
	f, err := t.FS.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	return newTrackedFile(t.th, name, f), nil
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
	return mk.MkdirTemp(dir, pattern)
}

func (t *trackFS) CreateTemp(dir, pattern string) (File, error) {
	mk, ok := As[TempMaker](t.FS)
	if !ok {
		return nil, &fs.PathError{Op: "createtemp", Path: pattern, Err: errors.ErrUnsupported}
	}
	f, err := mk.CreateTemp(dir, pattern)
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

// DirFS is the tree at dir, as an fs.FS whose opens come back through
// the wrapper and so register ([leak-registered]). Without this method
// DirFS's As-walk would find the DirFS of the filesystem below (in a
// simulation the cwdFS's, cwdfs.go) and hand out bare, untracked
// handles -- fs.ReadFile, fs.WalkDir and http.FS over the World's
// filesystem would all miss the registry. cwd resolution still happens
// in the wrapped filesystem below, at each open, as for every other
// open.
func (t *trackFS) DirFS(dir string) fs.FS {
	return dirFS{t, dir}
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
func (l *lockHandle) close() error {
	l.th.reg.Closed(l.e)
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
	unlock, err := fl.LockFile(name)
	if err != nil {
		return nil, err
	}
	lh := &lockHandle{th: t.th, unlock: unlock}
	lh.e = newTracked(t.th, resourcetrack.KindLock, name, lh)
	return lh.close, nil
}

var (
	_ FS         = (*trackFS)(nil)
	_ TempMaker  = (*trackFS)(nil)
	_ FileLocker = (*trackFS)(nil)
	_ Unwrapper  = (*trackFS)(nil)
	_ interface {
		DirFS(string) fs.FS
	} = (*trackFS)(nil)
)

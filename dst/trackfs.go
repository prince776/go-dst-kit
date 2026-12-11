package dst

import (
	"errors"
	"io/fs"

	"github.com/prince776/go-dst-kit/internal/resourcetrack"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// trackFS wraps a simulated World's filesystem, registering every file
// handle it opens ([leak-registered]); everything else forwards
// verbatim. Unwrap keeps what it wraps reachable through As
// ([as-unwraps]), so the dst helpers that take an optional interface
// (Chmod, Truncate, LockFile, ...) find the wrapped filesystem's.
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
	return newTrackedFile(t.th, f.Name(), f), nil
}

var (
	_ FS        = (*trackFS)(nil)
	_ TempMaker = (*trackFS)(nil)
	_ Unwrapper = (*trackFS)(nil)
)

// trackFile is an opened file handle: Close unregisters it, everything
// else forwards verbatim.
type trackFile struct {
	File
	trackClose
}

func newTrackedFile(th trackHandle, name string, f File) *trackFile {
	tf := &trackFile{File: f}
	tf.trackClose.th = th
	tf.trackClose.entry = newTracked(th, resourcetrack.KindFile, name, tf)
	return tf
}

// Unwrap is the wrapped file.
func (t *trackFile) Unwrap() any { return t.File }

// Close closes the file and unregisters it; a second Close forwards
// like the wrapped file's (an os file's returns an error there, and so
// does a device's).
func (t *trackFile) Close() error {
	t.trackClose.close()
	return t.File.Close()
}

var (
	_ File      = (*trackFile)(nil)
	_ Unwrapper = (*trackFile)(nil)
)

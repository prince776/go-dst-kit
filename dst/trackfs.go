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
	// The entry's name is the user's arguments -- dir and pattern
	// ([leak-registered]): asking the handle's Name would be a device
	// call the user never made, just to learn a name they already had.
	name := pattern
	if dir != "" {
		name = dir + "/" + pattern
	}
	return newTrackedFile(t.th, name, f), nil
}

var (
	_ FS        = (*trackFS)(nil)
	_ TempMaker = (*trackFS)(nil)
	_ Unwrapper = (*trackFS)(nil)
)

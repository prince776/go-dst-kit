package simworld

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/devmark"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// mux is one host's tree over several disks: a root disk, and disks
// mounted at directories of it, like a server with its WAL on a disk of
// its own. Every operation on a name at or under a mount's directory goes
// to that disk, the rest to the root ([mounts]). A rename or link between
// disks fails with EXDEV, and removing or renaming a mount point (or
// renaming a directory holding one) fails with EBUSY. The disks may be
// any device.Disk; the root must be a device.Mounter. Before it refuses
// an operation itself, the mux resolves the names involved as the
// kernel does, by ordinary Stat calls on the disks holding them, and
// answers from what they say, in Linux's order: so a refusal is a
// scheduling point, waits out a stalled disk, and reports a missing name
// as ENOENT, on any disk ([mounts]).
type mux struct {
	root   device.Disk
	mounts []mount // deepest directory first
}

type mount struct {
	dir string // path.Clean'd
	d   device.Disk
}

// newMux mounts each disk at its directory (dirs[i] for mounts[i]) in
// root's tree, creating the mount point there (durably: it exists before
// the run starts, PrepareMount: device code under race detection, s the
// run's scheduler).
func newMux(s *sched.Scheduler, root device.Disk, dirs []string, mounts []device.Disk) *mux {
	pm, ok := root.(device.Mounter)
	if !ok {
		panic("simworld: a host's root disk must be a device.Mounter to have mounts")
	}
	m := &mux{root: root}
	for i, d := range mounts {
		checkMountDir(dirs[i])
		m.mounts = append(m.mounts, mount{path.Clean(dirs[i]), d})
	}
	slices.SortFunc(m.mounts, func(a, b mount) int { return len(b.dir) - len(a.dir) })
	for _, mt := range m.mounts {
		if sched.RaceSim() {
			devmark.Call1(s, pm.PrepareMount, mt.dir)
		} else {
			pm.PrepareMount(mt.dir)
		}
	}
	return m
}

// checkMountDir panics unless dir names a directory inside the host's
// tree as its processes name files: relative, not the tree itself, not
// escaping it ([mount-dir-checked]). A name like "/wal" could never match
// a name the processes use ("wal/x"), so the disk mounted there would
// silently hold nothing.
func checkMountDir(dir string) {
	c := path.Clean(dir)
	if dir == "" || path.IsAbs(c) || c == "." || c == ".." || strings.HasPrefix(c, "../") {
		panic(fmt.Sprintf("simworld: mount directory %q: want a directory of the host's tree as its processes name it, relative and inside it (\"wal\", not \"/wal\")", dir))
	}
}

// disk is the disk holding name.
func (m *mux) disk(name string) device.Disk {
	c := path.Clean(name)
	for _, mt := range m.mounts {
		if c == mt.dir || strings.HasPrefix(c, mt.dir+"/") {
			return mt.d
		}
	}
	return m.root
}

// isMount reports whether name is a mount point.
func (m *mux) isMount(name string) bool {
	c := path.Clean(name)
	return slices.ContainsFunc(m.mounts, func(mt mount) bool { return mt.dir == c })
}

// mountsUnder lists the disks mounted at or under dir.
func (m *mux) mountsUnder(dir string) []mount {
	c := path.Clean(dir)
	var out []mount
	for _, mt := range m.mounts {
		if c == "." || mt.dir == c || strings.HasPrefix(mt.dir, c+"/") {
			out = append(out, mt)
		}
	}
	return out
}

func (m *mux) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	return m.disk(name).OpenFile(name, flag, perm)
}
func (m *mux) Mkdir(name string, perm fs.FileMode) error { return m.disk(name).Mkdir(name, perm) }
func (m *mux) MkdirAll(name string, perm fs.FileMode) error {
	if d := m.disk(name); d != m.root {
		// The mount point exists; the rest is the mounted disk's.
		return d.MkdirAll(name, perm)
	}
	return m.root.MkdirAll(name, perm)
}

func (m *mux) Remove(name string) error {
	if m.isMount(name) {
		if _, err := m.lookup(name); err != nil {
			return pathErr("remove", name, errnoOf(err))
		}
		return pathErr("remove", name, syscall.EBUSY)
	}
	return m.disk(name).Remove(name)
}

// RemoveAll is os.RemoveAll: a mount under name is emptied, and then,
// since its mount point can't be removed, the call fails with EBUSY,
// having removed everything else it could.
func (m *mux) RemoveAll(name string) error {
	under := m.mountsUnder(name)
	if d := m.disk(name); d != m.root && !m.isMount(name) {
		return d.RemoveAll(name)
	}
	if len(under) == 0 {
		return m.root.RemoveAll(name)
	}
	for _, mt := range under {
		ents, err := mt.d.ReadDir(mt.dir)
		if err != nil {
			return err
		}
		for _, e := range ents {
			if err := mt.d.RemoveAll(path.Join(mt.dir, e.Name())); err != nil {
				return err
			}
		}
	}
	// Everything of the root's under name but the paths to mount points.
	var walk func(dir string) error
	walk = func(dir string) error {
		ents, err := m.root.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, e := range ents {
			p := path.Join(dir, e.Name())
			switch {
			case m.isMount(p):
			case len(m.mountsUnder(p)) > 0:
				if err := walk(p); err != nil {
					return err
				}
			default:
				if err := m.root.RemoveAll(p); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if !m.isMount(name) {
		if err := walk(name); err != nil {
			return err
		}
	}
	return pathErr("unlinkat", path.Clean(name), syscall.EBUSY)
}

func (m *mux) Rename(oldpath, newpath string) error {
	linkErr := func(err error) error { return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: err} }
	busy := len(m.mountsUnder(oldpath)) > 0 || len(m.mountsUnder(newpath)) > 0
	d1, d2 := m.disk(oldpath), m.disk(newpath)
	if !busy && d1 == d2 {
		return d1.Rename(oldpath, newpath)
	}
	// Refused; first resolved as Linux's rename does: both parents, then
	// EXDEV if they are on different disks, then the old name, then EBUSY
	// for a mount point, or (the mux's own rule, where Linux would move
	// the mount) a directory holding one.
	for _, p := range []string{oldpath, newpath} {
		if err := m.lookupDir(path.Dir(path.Clean(p))); err != nil {
			return linkErr(err)
		}
	}
	if m.disk(path.Dir(path.Clean(oldpath))) != m.disk(path.Dir(path.Clean(newpath))) {
		return linkErr(syscall.EXDEV)
	}
	if _, err := m.lookup(oldpath); err != nil {
		return linkErr(errnoOf(err))
	}
	return linkErr(syscall.EBUSY)
}

// Link is os.Link (dst.Link): EXDEV between disks.
func (m *mux) Link(oldname, newname string) error {
	d1, d2 := m.disk(oldname), m.disk(newname)
	if d1 == d2 {
		return dst.Link(d1, oldname, newname)
	}
	// Refused; first resolved as Linux's link does: the old name, the new
	// one's parent, EEXIST if the new name exists, then EXDEV.
	linkErr := func(err error) error { return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: err} }
	if _, err := d1.Stat(oldname); err != nil {
		return linkErr(errnoOf(err))
	}
	if err := m.lookupDir(path.Dir(path.Clean(newname))); err != nil {
		return linkErr(err)
	}
	if _, err := d2.Stat(newname); err == nil {
		return linkErr(syscall.EEXIST)
	}
	return linkErr(syscall.EXDEV)
}

// lookup resolves name as the kernel does before acting on it: a Stat on
// the disk holding its parent (for a mount point, the root's directory
// under the mount), an ordinary operation of that disk.
func (m *mux) lookup(name string) (fs.FileInfo, error) {
	return m.disk(path.Dir(path.Clean(name))).Stat(name)
}

// lookupDir resolves dir as a parent: its error (ENOENT, ...), or
// ENOTDIR if it isn't a directory.
func (m *mux) lookupDir(dir string) error {
	fi, err := m.disk(dir).Stat(dir)
	switch {
	case err != nil:
		return errnoOf(err)
	case !fi.IsDir():
		return syscall.ENOTDIR
	}
	return nil
}

// errnoOf is err without its *fs.PathError (the Stat's op and name), for
// the refused operation's own error to carry.
func errnoOf(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

func pathErr(op, name string, err error) error { return &fs.PathError{Op: op, Path: name, Err: err} }

func (m *mux) Stat(name string) (fs.FileInfo, error) { return m.disk(name).Stat(name) }
func (m *mux) ReadDir(name string) ([]fs.DirEntry, error) {
	return m.disk(name).ReadDir(name)
}
func (m *mux) Chmod(name string, mode fs.FileMode) error { return dst.Chmod(m.disk(name), name, mode) }
func (m *mux) Chtimes(name string, atime, mtime time.Time) error {
	return dst.Chtimes(m.disk(name), name, atime, mtime)
}
func (m *mux) Truncate(name string, size int64) error { return dst.Truncate(m.disk(name), name, size) }

// MkdirTemp is os.MkdirTemp: dir "" is the root disk's tmp.
func (m *mux) MkdirTemp(dir, pattern string) (string, error) {
	return dst.MkdirTemp(m.disk(dir), dir, pattern)
}

// CreateTemp is os.CreateTemp: dir "" is the root disk's tmp.
func (m *mux) CreateTemp(dir, pattern string) (dst.File, error) {
	return dst.CreateTemp(m.disk(dir), dir, pattern)
}

// LockFile is dst.LockFile on the disk holding name.
func (m *mux) LockFile(name string) (func() error, error) { return dst.LockFile(m.disk(name), name) }

// FreeSpace is the root disk's.
func (m *mux) FreeSpace() (uint64, bool) { return dst.FreeSpace(m.root) }

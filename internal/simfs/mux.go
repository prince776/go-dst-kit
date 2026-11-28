package simfs

import (
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// Mux is one machine's tree over several disks: a root disk, and disks
// mounted at directories of it (each New'd with Options.Dir), like a
// server with its WAL on a disk of its own. Every operation on a name at
// or under a mount's directory goes to that disk, the rest to the root
// ([mounts]). A rename or link between disks fails with EXDEV, and
// removing or renaming a mount point fails with EBUSY, as on Linux.
type Mux struct {
	root   *FS
	mounts []*FS // deepest directory first
}

// NewMux mounts each disk at its Options.Dir in root's tree, creating the
// mount point there (durably: it exists before the run starts).
func NewMux(root *FS, mounts ...*FS) *Mux {
	m := &Mux{root: root, mounts: slices.Clone(mounts)}
	slices.SortFunc(m.mounts, func(a, b *FS) int { return len(b.mountDir()) - len(a.mountDir()) })
	for _, d := range m.mounts {
		if d.opts.Dir == "" {
			panic("simfs: a mounted disk needs Options.Dir")
		}
		root.mkdirDurable(d.mountDir())
	}
	return m
}

func (f *FS) mountDir() string { return path.Clean(f.opts.Dir) }

// Dir is the directory the disk is mounted at ("" for a root disk).
func (f *FS) Dir() string {
	if f.opts.Dir == "" {
		return ""
	}
	return f.mountDir()
}

// mkdirDurable creates dir and its parents in the live and durable trees
// at once, outside the crash model (a mount point made before the run).
func (f *FS) mkdirDurable(dir string) {
	ino := f.root
	for _, part := range strings.Split(dir, "/") {
		next, ok := ino.liveDents[part]
		if !ok {
			next = f.newInode(true, fs.ModeDir|0o755)
			ino.liveDents[part], ino.durableDents[part] = next, next
		}
		ino = next
	}
}

// disk is the disk holding name.
func (m *Mux) disk(name string) *FS {
	c := path.Clean(name)
	for _, d := range m.mounts {
		if dir := d.mountDir(); c == dir || strings.HasPrefix(c, dir+"/") {
			return d
		}
	}
	return m.root
}

// isMount reports whether name is a mount point.
func (m *Mux) isMount(name string) bool {
	c := path.Clean(name)
	return slices.ContainsFunc(m.mounts, func(d *FS) bool { return d.mountDir() == c })
}

// mountsUnder lists the disks mounted at or under dir.
func (m *Mux) mountsUnder(dir string) []*FS {
	c := path.Clean(dir)
	var out []*FS
	for _, d := range m.mounts {
		if md := d.mountDir(); c == "." || md == c || strings.HasPrefix(md, c+"/") {
			out = append(out, d)
		}
	}
	return out
}

// OpenFiles lists the files and directories open on every disk, sorted.
func (m *Mux) OpenFiles() []string {
	var names []string
	for _, d := range m.Disks() {
		names = append(names, d.OpenFiles()...)
	}
	slices.Sort(names)
	return names
}

// Disks lists the disks, the root first.
func (m *Mux) Disks() []*FS { return append([]*FS{m.root}, m.mounts...) }

func (m *Mux) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	return m.disk(name).OpenFile(name, flag, perm)
}
func (m *Mux) Mkdir(name string, perm fs.FileMode) error { return m.disk(name).Mkdir(name, perm) }
func (m *Mux) MkdirAll(name string, perm fs.FileMode) error {
	if d := m.disk(name); d != m.root {
		// The mount point exists; the rest is the mounted disk's.
		return d.MkdirAll(name, perm)
	}
	return m.root.MkdirAll(name, perm)
}

func (m *Mux) Remove(name string) error {
	if m.isMount(name) {
		m.root.enter()
		return pathErr("remove", name, syscall.EBUSY)
	}
	return m.disk(name).Remove(name)
}

// RemoveAll is os.RemoveAll: a mount under name is emptied, and then,
// since its mount point can't be removed, the call fails with EBUSY,
// having removed everything else it could.
func (m *Mux) RemoveAll(name string) error {
	under := m.mountsUnder(name)
	if d := m.disk(name); d != m.root && !m.isMount(name) {
		return d.RemoveAll(name)
	}
	if len(under) == 0 {
		return m.root.RemoveAll(name)
	}
	for _, d := range under {
		ents, err := d.ReadDir(d.mountDir())
		if err != nil {
			return err
		}
		for _, e := range ents {
			if err := d.RemoveAll(path.Join(d.mountDir(), e.Name())); err != nil {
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

func (m *Mux) Rename(oldpath, newpath string) error {
	linkErr := func(err error) error { return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: err} }
	if m.isMount(oldpath) || m.isMount(newpath) {
		m.root.enter()
		return linkErr(syscall.EBUSY)
	}
	d1, d2 := m.disk(oldpath), m.disk(newpath)
	if d1 != d2 {
		d1.enter()
		return linkErr(syscall.EXDEV)
	}
	return d1.Rename(oldpath, newpath)
}

// Link is os.Link (dst.Link): EXDEV between disks.
func (m *Mux) Link(oldname, newname string) error {
	d1, d2 := m.disk(oldname), m.disk(newname)
	if d1 != d2 {
		d1.enter()
		return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: syscall.EXDEV}
	}
	return d1.Link(oldname, newname)
}

func (m *Mux) Stat(name string) (fs.FileInfo, error) { return m.disk(name).Stat(name) }
func (m *Mux) ReadDir(name string) ([]fs.DirEntry, error) {
	return m.disk(name).ReadDir(name)
}
func (m *Mux) Chmod(name string, mode fs.FileMode) error { return m.disk(name).Chmod(name, mode) }
func (m *Mux) Chtimes(name string, atime, mtime time.Time) error {
	return m.disk(name).Chtimes(name, atime, mtime)
}
func (m *Mux) Truncate(name string, size int64) error { return m.disk(name).Truncate(name, size) }

// MkdirTemp is os.MkdirTemp: dir "" is the root disk's tmp.
func (m *Mux) MkdirTemp(dir, pattern string) (string, error) {
	return m.disk(dir).MkdirTemp(dir, pattern)
}

// CreateTemp is os.CreateTemp: dir "" is the root disk's tmp.
func (m *Mux) CreateTemp(dir, pattern string) (dst.File, error) {
	return m.disk(dir).CreateTemp(dir, pattern)
}

// LockFile is dst.LockFile on the disk holding name.
func (m *Mux) LockFile(name string) (func() error, error) { return m.disk(name).LockFile(name) }

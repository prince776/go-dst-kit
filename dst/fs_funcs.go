// WriteFile is adapted from Go's os/file.go, and WalkDir, Walk and Glob
// from Go's path/filepath/path.go and path/filepath/match.go: Copyright
// 2009 and 2010 The Go Authors, under the BSD-style license in NOTICE.

package dst

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// Create is os.Create on fsys.
func Create(fsys FS, name string) (File, error) {
	return fsys.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o666)
}

// Open is os.Open on fsys.
func Open(fsys FS, name string) (File, error) { return fsys.OpenFile(name, os.O_RDONLY, 0) }

// ReadFile is os.ReadFile on fsys.
func ReadFile(fsys FS, name string) ([]byte, error) {
	f, err := Open(fsys, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// WriteFile is os.WriteFile on fsys. Like os.WriteFile it doesn't Sync.
func WriteFile(fsys FS, name string, data []byte, perm fs.FileMode) error {
	f, err := fsys.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err1 := f.Close(); err == nil {
		err = err1
	}
	return err
}

// SyncDir makes the entries of directory dir durable (the fsync of a
// directory that a create, rename or remove needs to survive a crash).
func SyncDir(fsys FS, dir string) error {
	f, err := Open(fsys, path.Clean(dir))
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// The rest of package os's (and path/filepath's) filesystem API, over a
// World's FS. Each is os's (or filepath's) own function when fsys is the
// real World's production filesystem, so names, errors and symbolic
// links behave exactly as there; on a simulated disk it is that disk's
// operation or os's algorithm over the FS.

// Chmoder is a filesystem whose files' modes can change. The real
// World's filesystem and the simulated disk are Chmoders.
type Chmoder interface {
	Chmod(name string, mode fs.FileMode) error
}

// Chtimeser is a filesystem whose files' times can be set. The real
// World's filesystem and the simulated disk are Chtimesers.
type Chtimeser interface {
	Chtimes(name string, atime, mtime time.Time) error
}

// Truncater is a filesystem that truncates a file by name. The real
// World's filesystem and the simulated disk are Truncaters.
type Truncater interface {
	Truncate(name string, size int64) error
}

// TempMaker is a filesystem that makes uniquely named temporary files and
// directories. The real World's filesystem and the simulated disk are
// TempMakers. A simulated disk names them from a counter of its own
// (unique, and the same for the same seed) and, for dir "", puts them in
// the directory "tmp", made if missing.
type TempMaker interface {
	MkdirTemp(dir, pattern string) (string, error)
	CreateTemp(dir, pattern string) (File, error)
}

// Chmod is os.Chmod on fsys. A filesystem that isn't a Chmoder returns
// errors.ErrUnsupported.
func Chmod(fsys FS, name string, mode fs.FileMode) error {
	if c, s, ok := asDev[Chmoder](fsys); ok {
		if s == nil {
			return c.Chmod(name, mode) // main's path: no closure, no marker
		}
		return devErr(s, func() error { return c.Chmod(name, mode) })
	}
	return &fs.PathError{Op: "chmod", Path: name, Err: errors.ErrUnsupported}
}

// Chtimes is os.Chtimes on fsys. A filesystem that isn't a Chtimeser
// returns errors.ErrUnsupported.
func Chtimes(fsys FS, name string, atime, mtime time.Time) error {
	if c, s, ok := asDev[Chtimeser](fsys); ok {
		if s == nil {
			return c.Chtimes(name, atime, mtime) // main's path: no closure, no marker
		}
		return devErr(s, func() error { return c.Chtimes(name, atime, mtime) })
	}
	return &fs.PathError{Op: "chtimes", Path: name, Err: errors.ErrUnsupported}
}

// Truncate is os.Truncate on fsys. A filesystem that isn't a Truncater
// returns errors.ErrUnsupported.
func Truncate(fsys FS, name string, size int64) error {
	if t, s, ok := asDev[Truncater](fsys); ok {
		if s == nil {
			return t.Truncate(name, size) // main's path: no closure, no marker
		}
		return devErr(s, func() error { return t.Truncate(name, size) })
	}
	return &fs.PathError{Op: "truncate", Path: name, Err: errors.ErrUnsupported}
}

// MkdirTemp is os.MkdirTemp on fsys. A filesystem that isn't a TempMaker
// returns errors.ErrUnsupported.
func MkdirTemp(fsys FS, dir, pattern string) (string, error) {
	if t, s, ok := asDev[TempMaker](fsys); ok {
		var n string
		if s == nil {
			return t.MkdirTemp(dir, pattern) // main's path
		}
		err := devErr(s, func() (err error) { n, err = t.MkdirTemp(dir, pattern); return })
		return n, err
	}
	return "", &fs.PathError{Op: "mkdirtemp", Path: pattern, Err: errors.ErrUnsupported}
}

// CreateTemp is os.CreateTemp on fsys. A filesystem that isn't a
// TempMaker returns errors.ErrUnsupported.
func CreateTemp(fsys FS, dir, pattern string) (File, error) {
	if t, s, ok := asDev[TempMaker](fsys); ok {
		var f File
		if s == nil {
			return t.CreateTemp(dir, pattern) // main's path
		}
		err := devErr(s, func() (err error) { f, err = t.CreateTemp(dir, pattern); return })
		if s != nil && f != nil {
			f = newAWFile(s, f) // race POC AW: the file is reached through the World layer
		}
		return f, err
	}
	return nil, &fs.PathError{Op: "createtemp", Path: pattern, Err: errors.ErrUnsupported}
}

// FileChmod is (*os.File).Chmod on f. A File without a Chmod method
// returns errors.ErrUnsupported.
func FileChmod(f File, mode fs.FileMode) error {
	if c, s, ok := asDev[interface{ Chmod(fs.FileMode) error }](f); ok {
		if s == nil {
			return c.Chmod(mode) // main's path: no closure, no marker
		}
		return devErr(s, func() error { return c.Chmod(mode) })
	}
	return &fs.PathError{Op: "chmod", Path: f.Name(), Err: errors.ErrUnsupported}
}

// Readdirnames is (*os.File).Readdirnames on f: f's own when it has one,
// else the names of f.ReadDir(n).
func Readdirnames(f File, n int) ([]string, error) {
	if r, s, ok := asDev[interface{ Readdirnames(int) ([]string, error) }](f); ok {
		var names []string
		if s == nil {
			return r.Readdirnames(n) // main's path
		}
		err := devErr(s, func() (err error) { names, err = r.Readdirnames(n); return })
		return names, err
	}
	ents, err := f.ReadDir(n)
	names := make([]string, len(ents))
	for i, e := range ents {
		names[i] = e.Name()
	}
	return names, err
}

// Readdir is (*os.File).Readdir on f: f's own when it has one, else the
// FileInfos of f.ReadDir(n) (an entry removed in between is skipped, as
// os does).
func Readdir(f File, n int) ([]fs.FileInfo, error) {
	if r, s, ok := asDev[interface {
		Readdir(int) ([]fs.FileInfo, error)
	}](f); ok {
		var infos []fs.FileInfo
		if s == nil {
			return r.Readdir(n) // main's path
		}
		err := devErr(s, func() (err error) { infos, err = r.Readdir(n); return })
		return infos, err
	}
	ents, err := f.ReadDir(n)
	infos := make([]fs.FileInfo, 0, len(ents))
	for _, e := range ents {
		info, ierr := e.Info()
		if errors.Is(ierr, fs.ErrNotExist) {
			continue
		}
		if ierr != nil && err == nil {
			err = ierr
		}
		if info != nil {
			infos = append(infos, info)
		}
	}
	return infos, err
}

// WalkDir is filepath.WalkDir on fsys: filepath's own on a filesystem
// with a WalkDir method (the real World's), else its algorithm over
// fsys's Stat and ReadDir.
func WalkDir(fsys FS, root string, fn fs.WalkDirFunc) error {
	if w, s, ok := asDev[interface {
		WalkDir(string, fs.WalkDirFunc) error
	}](fsys); ok {
		if s == nil {
			return w.WalkDir(root, progWalkDir(s, fn)) // main's path: no closure, no marker
		}
		return devErr(s, func() error { return w.WalkDir(root, progWalkDir(s, fn)) })
	}
	info, err := fsys.Stat(root)
	if err != nil {
		err = fn(root, nil, err)
	} else {
		err = walkDir(fsys, root, fs.FileInfoToDirEntry(info), fn)
	}
	if err == filepath.SkipDir || err == filepath.SkipAll {
		return nil
	}
	return err
}

func walkDir(fsys FS, path string, d fs.DirEntry, fn fs.WalkDirFunc) error {
	if err := fn(path, d, nil); err != nil || !d.IsDir() {
		if err == filepath.SkipDir && d.IsDir() {
			err = nil // skipped the directory
		}
		return err
	}
	dirs, err := fsys.ReadDir(path)
	if err != nil {
		// A second call, reporting the ReadDir error.
		if err = fn(path, d, err); err != nil {
			if err == filepath.SkipDir && d.IsDir() {
				err = nil
			}
			return err
		}
	}
	for _, d1 := range dirs {
		if err := walkDir(fsys, filepath.Join(path, d1.Name()), d1, fn); err != nil {
			if err == filepath.SkipDir {
				break
			}
			return err
		}
	}
	return nil
}

// Walk is filepath.Walk on fsys: filepath's own on a filesystem with a
// Walk method (the real World's), else its algorithm over fsys's Stat
// and ReadDir.
func Walk(fsys FS, root string, fn filepath.WalkFunc) error {
	if w, s, ok := asDev[interface {
		Walk(string, filepath.WalkFunc) error
	}](fsys); ok {
		if s == nil {
			return w.Walk(root, progWalk(s, fn)) // main's path: no closure, no marker
		}
		return devErr(s, func() error { return w.Walk(root, progWalk(s, fn)) })
	}
	info, err := fsys.Stat(root)
	if err != nil {
		err = fn(root, nil, err)
	} else {
		err = walk(fsys, root, info, fn)
	}
	if err == filepath.SkipDir || err == filepath.SkipAll {
		return nil
	}
	return err
}

func walk(fsys FS, path string, info fs.FileInfo, fn filepath.WalkFunc) error {
	if !info.IsDir() {
		return fn(path, info, nil)
	}
	ents, err := fsys.ReadDir(path)
	err1 := fn(path, info, err)
	// A ReadDir error goes to fn; if fn doesn't stop the walk, the
	// directory is skipped (as filepath does).
	if err != nil || err1 != nil {
		return err1
	}
	for _, e := range ents {
		name := filepath.Join(path, e.Name())
		fileInfo, err := fsys.Stat(name)
		if err != nil {
			if err := fn(name, fileInfo, err); err != nil && err != filepath.SkipDir {
				return err
			}
			continue
		}
		if err = walk(fsys, name, fileInfo, fn); err != nil {
			if !fileInfo.IsDir() || err != filepath.SkipDir {
				return err
			}
		}
	}
	return nil
}

// Getwd is os.Getwd on fsys: os's own on the real World's production
// filesystem (realworld with no Options.Dir or FS). Every other
// filesystem (a simulated disk, one rooted at a Dir) names files relative
// to its root, and the working directory is a directory of that tree:
// Getwd is its name ("." for the root, as such a filesystem accepts it).
// Each simulated process has a working directory of its own, moved by
// Chdir and started (and restarted) where its launcher put it; a
// filesystem a program supplies (realworld.Options.FS) has its own
// behaviour.
//
// Verified:
//   - [getwd-abs] On the real World's production filesystem Getwd and
//     Abs are os.Getwd and filepath.Abs, results and errors alike, also
//     after a Chdir. On any other, Getwd is the process's working
//     directory ("." at the root) and Abs(name) is the name joined
//     against it, cleaned and still relative, so the filesystem reaches
//     the file the original name does from that directory (an absolute
//     path from filepath.Abs escapes its root), and an absolute or
//     climbing name is still rejected.
func Getwd(fsys FS) (string, error) {
	if g, s, ok := asDev[interface{ Getwd() (string, error) }](fsys); ok {
		var d string
		if s == nil {
			return g.Getwd() // main's path
		}
		err := devErr(s, func() (err error) { d, err = g.Getwd(); return })
		return d, err
	}
	return ".", nil
}

// Abs is filepath.Abs on fsys: filepath's own on the real World's
// production filesystem. On any other, names are relative to the process's
// working directory (Getwd), so the name made absolute is the name joined
// against it, cleaned: Abs("data/../wal") from the root is "wal", and a
// program that makes its paths absolute before joining and opening them
// names the same files on a simulated disk. filepath.IsAbs of the result
// is false there: code that branches on it behaves differently in a
// simulation.
func Abs(fsys FS, name string) (string, error) {
	if a, s, ok := asDev[interface{ Abs(string) (string, error) }](fsys); ok {
		var r string
		if s == nil {
			return a.Abs(name) // main's path
		}
		err := devErr(s, func() (err error) { r, err = a.Abs(name); return })
		return r, err
	}
	return path.Clean(name), nil
}

// Chdir is os.Chdir on fsys: os's own, process-wide, on the real World's
// production filesystem. On a simulated process's filesystem (or a rooted
// real one) it moves the process's working directory: every relative name
// the process's later FS calls take resolves against it, as os's calls
// resolve against the kernel's. The directory is resolved against the
// current one (".." works) and must exist: a missing path is ENOENT, a
// file ENOTDIR, wrapped in a *PathError with Op "chdir". Other processes
// are untouched. A filesystem a program supplies (realworld.Options.FS)
// may have a Chdir of its own, found as Getwd's is; one without returns
// errors.ErrUnsupported.
//
// Verified:
//   - [chdir] On the real World's production filesystem Chdir is
//     os.Chdir: process-wide, with os's results and errors, and Getwd and
//     Abs follow it. On any other filesystem with a working directory,
//     Chdir moves the calling process's alone: every relative name a
//     later call of that process's FS takes (Open, OpenFile, Stat,
//     Mkdir, MkdirAll, Rename, ReadDir, Remove, RemoveAll, and the dst
//     helpers) resolves against it; a Chdir to a missing path is ENOENT,
//     to a file ENOTDIR, each a *PathError with Op "chdir", and changes
//     nothing; a Chdir by one goroutine is seen by the process's other
//     goroutines. A filesystem without one returns errors.ErrUnsupported.
func Chdir(fsys FS, dir string) error {
	if c, s, ok := asDev[interface{ Chdir(string) error }](fsys); ok {
		if s == nil {
			return c.Chdir(dir) // main's path: no closure, no marker
		}
		return devErr(s, func() error { return c.Chdir(dir) })
	}
	return &fs.PathError{Op: "chdir", Path: dir, Err: errors.ErrUnsupported}
}

// Glob is filepath.Glob on fsys: filepath's own on a filesystem with a
// Glob method (the real World's), else its algorithm over fsys's Stat
// and ReadDir.
func Glob(fsys FS, pattern string) ([]string, error) {
	if g, s, ok := asDev[interface {
		Glob(string) ([]string, error)
	}](fsys); ok {
		var m []string
		if s == nil {
			return g.Glob(pattern) // main's path
		}
		err := devErr(s, func() (err error) { m, err = g.Glob(pattern); return })
		return m, err
	}
	return globWithLimit(fsys, pattern, 0)
}

func globWithLimit(fsys FS, pattern string, depth int) (matches []string, err error) {
	const pathSeparatorsLimit = 10000
	if depth == pathSeparatorsLimit {
		return nil, filepath.ErrBadPattern
	}
	if _, err := filepath.Match(pattern, ""); err != nil {
		return nil, err
	}
	if !hasMeta(pattern) {
		if _, err = fsys.Stat(pattern); err != nil {
			return nil, nil
		}
		return []string{pattern}, nil
	}
	dir, file := filepath.Split(pattern)
	switch dir {
	case "":
		dir = "."
	case string(filepath.Separator):
	default:
		dir = dir[:len(dir)-1] // the trailing separator
	}
	if !hasMeta(dir) {
		return glob(fsys, dir, file, nil)
	}
	if dir == pattern {
		return nil, filepath.ErrBadPattern
	}
	m, err := globWithLimit(fsys, dir, depth+1)
	if err != nil {
		return nil, err
	}
	for _, d := range m {
		if matches, err = glob(fsys, d, file, matches); err != nil {
			return matches, err
		}
	}
	return matches, nil
}

func glob(fsys FS, dir, pattern string, matches []string) ([]string, error) {
	if fi, err := fsys.Stat(dir); err != nil || !fi.IsDir() {
		return matches, nil // I/O errors are ignored
	}
	ents, _ := fsys.ReadDir(dir)
	names := make([]string, len(ents))
	for i, e := range ents {
		names[i] = e.Name()
	}
	slices.Sort(names)
	for _, n := range names {
		matched, err := filepath.Match(pattern, n)
		if err != nil {
			return matches, err
		}
		if matched {
			matches = append(matches, filepath.Join(dir, n))
		}
	}
	return matches, nil
}

func hasMeta(path string) bool {
	magic := `*?[`
	if runtime.GOOS != "windows" {
		magic = `*?[\`
	}
	return strings.ContainsAny(path, magic)
}

// DirFS is os.DirFS on fsys: an fs.FS of the tree at dir. On a
// filesystem with a DirFS method (the real World's) it is that, os.DirFS
// itself in production; otherwise names are checked as os.DirFS checks
// them (fs.ValidPath) and opened under dir.
func DirFS(fsys FS, dir string) fs.FS {
	if d, s, ok := asDev[interface{ DirFS(string) fs.FS }](fsys); ok {
		var r fs.FS
		if s == nil {
			return d.DirFS(dir) // main's path
		}
		devCall(s, func() { r = d.DirFS(dir) }) // race POC AW: a device's own fs.FS isn't wrapped (POC-AW.md)
		return r
	}
	return dirFS{fsys, dir}
}

type dirFS struct {
	fsys FS
	dir  string
}

// join is os's dirFS.join.
func (d dirFS) join(name string) (string, error) {
	if d.dir == "" {
		return "", errors.New("os: DirFS with empty root")
	}
	if !fs.ValidPath(name) {
		return "", os.ErrInvalid
	}
	if strings.HasSuffix(d.dir, "/") {
		return d.dir + name, nil
	}
	return d.dir + "/" + name, nil
}

func (d dirFS) Open(name string) (fs.File, error) {
	full, err := d.join(name)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	f, err := Open(d.fsys, full)
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			pe.Path = name // os.DirFS reports the name it was given
		}
		return nil, err
	}
	return f, nil
}

func (d dirFS) ReadFile(name string) ([]byte, error) {
	full, err := d.join(name)
	if err != nil {
		return nil, &fs.PathError{Op: "readfile", Path: name, Err: err}
	}
	b, err := ReadFile(d.fsys, full)
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			pe.Path = name
		}
		return nil, err
	}
	return b, nil
}

func (d dirFS) ReadDir(name string) ([]fs.DirEntry, error) {
	full, err := d.join(name)
	if err != nil {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: err}
	}
	ents, err := d.fsys.ReadDir(full)
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			pe.Path = name
		}
		return nil, err
	}
	return ents, nil
}

func (d dirFS) Stat(name string) (fs.FileInfo, error) {
	full, err := d.join(name)
	if err != nil {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: err}
	}
	info, err := d.fsys.Stat(full)
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			pe.Path = name
		}
		return nil, err
	}
	return info, nil
}

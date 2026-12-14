// Package blobfs is a simulated filesystem kept in an object store, the
// kind a FUSE mount of a bucket gives (each file one object, each
// directory a marker object, a page cache in front): a device of a test's
// own, built on packages device and fault alone, to show a third-party
// device gets everything the built-in disk gets: the seed's randomness,
// faults of its own declared as the built-in ones are (Faults: the swarm
// turns each off on some seeds, draws its rate per seed, keeps it to the
// fault phase and reports it), crashes and kills, markers that steer
// guided exploration, and a line in the failure report.
//
// Its rules differ from simdisk's, as an object store's do from a disk's:
//
//   - Names are durable at once: a create, mkdir, rename, link or remove
//     is a request to the store that completes before the call returns
//     (a rename is one atomic server-side move here), so a directory Sync
//     has nothing to do.
//   - A file's data is durable at its Sync, which uploads the whole file.
//     Until then a power loss loses it: the file holds what its last
//     upload did. A kill keeps it (the page cache is the host's).
//   - An upload can fail (UploadErrors) with EIO, and then the data
//     stays as it was, dirty: the next Sync uploads it again. (Linux
//     forgets unsynced pages after a writeback error; a bucket keeps the
//     old object and the client keeps its buffer.)
//   - Power can fail during an upload (UploadPowerLoss), losing it.
//   - Uploads can be slow (SlowUploads), a property of the seed that
//     outlasts the fault phase.
//
// With none of its faults enabled it injects nothing and draws nothing.
//
// Bugs plants classic mistakes of such a filesystem; the tests catch each
// with the check made for it (see blobfs_test.go).
//
// Verified in examples/systems/blobfs, whose copy this is:
//   - [blobfs-behaves-like-os] Live operations match the os package's semantics
//     (devicetest's FS suite passes).
//   - [synced-survives] Data a Sync reported durable survives every crash.
//   - [honours-faults] With none of its faults enabled nothing is
//     injected: no failed or lost upload, no power loss, no slow upload.
//   - [marks-steer] An upload's failure is marked, and guided exploration
//     forks from it to the crash that exposes SwallowUploadError.
//
// Depends on: device, dst, fault
package blobfs

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/sim"
)

// #region faults
// blobfs's faults, declared as package faults declares the built-in ones.
var (
	// UploadErrors fails an upload with EIO: 0.1% to 0.5% of them.
	UploadErrors = fault.PerCall("blobfs.upload-error", fault.Chance(0.001, 0.005))
	// UploadPowerLoss fails the power during an upload: 0.2% of them.
	UploadPowerLoss = fault.PerCall("blobfs.upload-power-loss", fault.Chance(0.002, 0.002))
	// SlowUploads makes a bucket slow, for the whole run (in 30% of the
	// runs it is on): each upload takes 2.5ms to 7.5ms.
	SlowUploads = fault.Property("blobfs.slow-uploads", fault.Chance(1, 1), fault.OffShare(0.7), fault.Size(2500*time.Microsecond, 7500*time.Microsecond))
)

// Faults are blobfs's faults, for a test's Mix: Options.Faults.With(blobfs.Faults...).
var Faults = []fault.Fault{UploadErrors, UploadPowerLoss, SlowUploads}

// #endregion faults

// Bugs are planted mistakes, off by default.
type Bugs struct {
	// SwallowUploadError reports a failed upload's Sync as a success: the
	// caller believes data durable that a power loss will lose.
	SwallowUploadError bool
	// NoDelimiter lists a directory as a bucket LIST without a delimiter
	// does: every name under it, not just its own entries.
	NoDelimiter bool
	// IgnoreFaults fails uploads whatever fault classes the test enabled.
	IgnoreFaults bool
}

// Marks are the markers blobfs reports.
const (
	MarkUploadFailed = "blobfs: an upload failed"
	MarkLostOnCrash  = "blobfs: a power loss lost unsynced data"
	MarkLostUpload   = "blobfs: power failed during an upload"
	MarkSlow         = "blobfs: uploads are slow"
)

// inode is a file or directory: what the live tree and the bucket share.
type inode struct {
	dir     bool
	mode    fs.FileMode // permission bits
	mtime   time.Time
	data    []byte // live: the page cache
	durable []byte // the object in the bucket
}

// FS is one machine's bucket and page cache. It is a device.Disk and a
// sim.Describer.
type FS struct {
	env  sim.Env
	bugs Bugs

	live   map[string]*inode // clean name ("." the root) to inode
	bucket map[string]*inode // the names in the bucket
	gen    int               // bumped at each crash: older handles are stale
	locks  map[string]bool
	temps  int

	// The run's slowness, decided on first use (SlowUploads); with
	// IgnoreFaults, its own error rate and stream.
	drawn   bool
	slow    bool
	latency time.Duration // per upload
	errProb float64       // IgnoreFaults' rate
	calm    bool          // StopFaults
	r       *rand.Rand    // IgnoreFaults' draws

	// Injected counts the faults blobfs injected (for tests).
	Injected int
}

// New returns an empty bucket for env's machine.
func New(env sim.Env, bugs Bugs) *FS {
	root := &inode{dir: true, mode: 0o755}
	return &FS{env: env, bugs: bugs, live: map[string]*inode{".": root}, bucket: map[string]*inode{".": root}, locks: map[string]bool{}}
}

// faults decides the run's slowness, once (and IgnoreFaults' rate).
func (f *FS) faults() {
	if f.drawn {
		return
	}
	f.drawn = true
	f.latency = 200 * time.Microsecond
	if inj, ok := f.env.Has(SlowUploads, ""); ok {
		f.slow, f.latency = true, inj.Size()
		f.env.Mark(MarkSlow)
		f.Injected++
	}
	if f.bugs.IgnoreFaults {
		f.errProb = 0.001 + 0.004*f.env.ConfigRand("rates").Float64()
		f.r = f.env.Rand("uploads")
	}
}

// Describe is the run's draws, for the failure report.
func (f *FS) Describe() string {
	f.faults()
	switch {
	case f.bugs.IgnoreFaults:
		return fmt.Sprintf("upload errors %.2f%% whatever the test enabled, upload latency %v", 100*f.errProb, f.latency)
	case f.slow:
		return fmt.Sprintf("slow uploads, %v each", f.latency)
	}
	return "no faults"
}

// #region lifecycle
// ProcessGone is a process of the machine dying (a kill): its handles go
// stale and its locks go; the page cache is the host's, so nothing is
// lost. (blobfs's tests run one process per machine, so it releases
// every handle and lock rather than tracking whose each is.)
func (f *FS) ProcessGone(string) {
	f.gen++
	f.locks = map[string]bool{}
}

// Crash is a power loss: handles go stale, locks go, and each file is
// what its last upload left.
func (f *FS) Crash() {
	f.gen++
	f.locks = map[string]bool{}
	lost := false
	f.live = map[string]*inode{}
	for name, ino := range f.bucket {
		if !ino.dir && !slices.Equal(ino.data, ino.durable) {
			lost = true
		}
		ino.data = slices.Clone(ino.durable)
		f.live[name] = ino
	}
	if lost {
		f.env.Mark(MarkLostOnCrash)
	}
}

// StopFaults ends the injected faults; slow uploads stay slow.
func (f *FS) StopFaults() { f.calm = true }

// Release empties the bucket once the run is over (device.Releaser): a
// goroutine the run left parked may still hold the FS, or a handle and
// through it an inode, so the inodes lose their bytes, not only the
// tables their names. Nothing calls the FS again.
func (f *FS) Release() {
	for _, m := range []map[string]*inode{f.live, f.bucket} {
		for _, ino := range m {
			ino.data, ino.durable = nil, nil
		}
	}
	f.live, f.bucket, f.locks = nil, nil, nil
}

// #endregion lifecycle

// upload makes ino's data its object, or fails.
func (f *FS) upload(ino *inode, name string) error {
	f.faults()
	f.env.World().Sleep(f.latency)
	// #region inject
	if f.env.Happens(UploadPowerLoss) {
		f.Injected++
		f.env.Logf("blobfs on %s: power failed during the upload of %s", f.env.Name(), name)
		f.env.Mark(MarkLostUpload)
		f.env.CrashSelf()
	}
	if f.env.Happens(UploadErrors) || f.r != nil && !f.calm && f.r.Float64() < f.errProb {
		f.Injected++
		f.env.Logf("blobfs on %s: the upload of %s failed", f.env.Name(), name)
		f.env.Mark(MarkUploadFailed)
		if f.bugs.SwallowUploadError {
			return nil
		}
		return &fs.PathError{Op: "sync", Path: name, Err: syscall.EIO}
	}
	// #endregion inject
	ino.durable = slices.Clone(ino.data)
	return nil
}

// ---- names ----

// clean is name inside the root, or an error for a name outside it.
func clean(name string) (string, error) {
	if name == "" {
		return "", fs.ErrNotExist
	}
	if path.IsAbs(name) {
		return "", errors.New("path escapes from parent")
	}
	c := path.Clean(name)
	if c == ".." || strings.HasPrefix(c, "../") {
		return "", errors.New("path escapes from parent")
	}
	return c, nil
}

func pathErr(op, name string, err error) error { return &fs.PathError{Op: op, Path: name, Err: err} }

// enter is the start of every call: a scheduling point.
func (f *FS) enter() { f.env.World().Gosched() }

// parentDir checks that c's parent is a directory.
func (f *FS) parentDir(c string) error {
	p, ok := f.live[path.Dir(c)]
	if !ok {
		return fs.ErrNotExist
	}
	if !p.dir {
		return syscall.ENOTDIR
	}
	return nil
}

// put adds a name, live and in the bucket.
func (f *FS) put(c string, ino *inode) { f.live[c], f.bucket[c] = ino, ino }

// del removes a name, live and in the bucket.
func (f *FS) del(c string) { delete(f.live, c); delete(f.bucket, c) }

// under lists the names strictly under dir c, sorted.
func (f *FS) under(c string) []string {
	var out []string
	for _, n := range slices.Sorted(maps.Keys(f.live)) {
		if n != "." && (c == "." || strings.HasPrefix(n, c+"/")) {
			out = append(out, n)
		}
	}
	return out
}

func (f *FS) now() time.Time { return f.env.World().Now() }

// ---- dst.FS ----

func (f *FS) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	f.enter()
	c, err := clean(name)
	if err != nil {
		return nil, pathErr("open", name, err)
	}
	ino, ok := f.live[c]
	switch {
	case !ok && flag&os.O_CREATE == 0:
		return nil, pathErr("open", name, fs.ErrNotExist)
	case !ok:
		if err := f.parentDir(c); err != nil {
			return nil, pathErr("open", name, err)
		}
		ino = &inode{mode: perm.Perm(), mtime: f.now()}
		f.put(c, ino) // an empty object, at once
	case flag&(os.O_CREATE|os.O_EXCL) == os.O_CREATE|os.O_EXCL:
		return nil, pathErr("open", name, fs.ErrExist)
	}
	acc := flag & (os.O_RDONLY | os.O_WRONLY | os.O_RDWR)
	h := &file{fs: f, ino: ino, name: name, gen: f.gen, read: acc != os.O_WRONLY, write: acc != os.O_RDONLY, append: flag&os.O_APPEND != 0}
	if ino.dir && h.write {
		return nil, pathErr("open", name, syscall.EISDIR)
	}
	if flag&os.O_TRUNC != 0 && h.write {
		ino.data, ino.mtime = nil, f.now()
	}
	return h, nil
}

func (f *FS) Mkdir(name string, perm fs.FileMode) error {
	f.enter()
	c, err := clean(name)
	if err != nil {
		return pathErr("mkdir", name, err)
	}
	if _, ok := f.live[c]; ok {
		return pathErr("mkdir", name, fs.ErrExist)
	}
	if err := f.parentDir(c); err != nil {
		return pathErr("mkdir", name, err)
	}
	f.put(c, &inode{dir: true, mode: perm.Perm(), mtime: f.now()})
	return nil
}

func (f *FS) MkdirAll(name string, perm fs.FileMode) error {
	c, err := clean(name)
	if err != nil {
		return pathErr("mkdir", name, err)
	}
	if c == "." {
		return nil
	}
	p := ""
	for _, part := range strings.Split(c, "/") {
		p = path.Join(p, part)
		ino, ok := f.live[p]
		if ok && !ino.dir {
			return pathErr("mkdir", p, syscall.ENOTDIR)
		}
		if !ok {
			if err := f.Mkdir(p, perm); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
		}
	}
	return nil
}

func (f *FS) Remove(name string) error {
	f.enter()
	c, err := clean(name)
	if err != nil {
		return pathErr("remove", name, err)
	}
	ino, ok := f.live[c]
	if !ok {
		return pathErr("remove", name, fs.ErrNotExist)
	}
	if c == "." {
		return pathErr("remove", name, syscall.EBUSY)
	}
	if ino.dir && len(f.under(c)) > 0 {
		return pathErr("remove", name, syscall.ENOTEMPTY)
	}
	f.del(c)
	return nil
}

func (f *FS) RemoveAll(name string) error {
	f.enter()
	c, err := clean(name)
	if err != nil {
		return pathErr("unlinkat", name, err)
	}
	if c == "." {
		return pathErr("unlinkat", name, syscall.EINVAL)
	}
	if _, ok := f.live[c]; !ok {
		return nil
	}
	for _, n := range f.under(c) {
		f.del(n)
	}
	f.del(c)
	return nil
}

func (f *FS) Rename(oldpath, newpath string) error {
	f.enter()
	lerr := func(err error) error { return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: err} }
	o, err := clean(oldpath)
	if err != nil {
		return lerr(err)
	}
	n, err := clean(newpath)
	if err != nil {
		return lerr(err)
	}
	ino, ok := f.live[o]
	if !ok {
		return lerr(fs.ErrNotExist)
	}
	if t, ok := f.live[n]; ok && t.dir {
		// os.Rename's rule, not rename(2)'s: an existing directory as the
		// new name is refused, even the old name itself.
		return lerr(syscall.EEXIST)
	}
	if o == n {
		return nil
	}
	if o == "." || n == "." || strings.HasPrefix(n, o+"/") {
		return lerr(syscall.EINVAL)
	}
	if err := f.parentDir(n); err != nil {
		return lerr(err)
	}
	if _, ok := f.live[n]; ok {
		if ino.dir {
			return lerr(syscall.ENOTDIR)
		}
		f.del(n)
	}
	// One server-side move of every name under it: atomic here.
	for _, k := range f.under(o) {
		x := f.live[k]
		f.del(k)
		f.put(n+strings.TrimPrefix(k, o), x)
	}
	f.del(o)
	f.put(n, ino)
	return nil
}

func (f *FS) Stat(name string) (fs.FileInfo, error) {
	f.enter()
	c, err := clean(name)
	if err != nil {
		return nil, pathErr("stat", name, err)
	}
	ino, ok := f.live[c]
	if !ok {
		return nil, pathErr("stat", name, fs.ErrNotExist)
	}
	return newInfo(path.Base(c), ino), nil
}

func (f *FS) ReadDir(name string) ([]fs.DirEntry, error) {
	f.enter()
	c, err := clean(name)
	if err != nil {
		return nil, pathErr("open", name, err)
	}
	ino, ok := f.live[c]
	if !ok {
		return nil, pathErr("open", name, fs.ErrNotExist)
	}
	if !ino.dir {
		return nil, pathErr("readdirent", name, syscall.ENOTDIR)
	}
	return f.list(c), nil
}

// list is dir c's entries, sorted by name.
func (f *FS) list(c string) []fs.DirEntry {
	var out []fs.DirEntry
	for _, n := range f.under(c) {
		rel := n
		if c != "." {
			rel = strings.TrimPrefix(n, c+"/")
		}
		if strings.Contains(rel, "/") && !f.bugs.NoDelimiter {
			continue // deeper: not this directory's entry
		}
		out = append(out, fs.FileInfoToDirEntry(newInfo(rel, f.live[n])))
	}
	return out
}

// ---- the optional interfaces ----

// Link is os.Link (dst.Linker): a second name, durable at once.
func (f *FS) Link(oldname, newname string) error {
	f.enter()
	lerr := func(err error) error { return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: err} }
	o, err := clean(oldname)
	if err != nil {
		return lerr(err)
	}
	n, err := clean(newname)
	if err != nil {
		return lerr(err)
	}
	ino, ok := f.live[o]
	if !ok {
		return lerr(fs.ErrNotExist)
	}
	if ino.dir {
		return lerr(syscall.EPERM)
	}
	if _, ok := f.live[n]; ok {
		return lerr(fs.ErrExist)
	}
	if err := f.parentDir(n); err != nil {
		return lerr(err)
	}
	f.put(n, ino)
	return nil
}

// LockFile is dst.LockFile (dst.FileLocker): a lock the machine's crash
// releases.
func (f *FS) LockFile(name string) (func() error, error) {
	h, err := f.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	h.Close()
	c, _ := clean(name)
	if f.locks[c] {
		return nil, dst.ErrLocked
	}
	f.locks[c] = true
	gen := f.gen
	return func() error {
		if f.gen == gen {
			delete(f.locks, c)
		}
		return nil
	}, nil
}

// Chmod is os.Chmod (dst.Chmoder).
func (f *FS) Chmod(name string, mode fs.FileMode) error {
	ino, err := f.lookup("chmod", name)
	if err != nil {
		return err
	}
	ino.mode = mode.Perm()
	return nil
}

// Chtimes is os.Chtimes (dst.Chtimeser): a zero mtime keeps it.
func (f *FS) Chtimes(name string, atime, mtime time.Time) error {
	ino, err := f.lookup("chtimes", name)
	if err != nil {
		return err
	}
	if !mtime.IsZero() {
		ino.mtime = mtime
	}
	return nil
}

// Truncate is os.Truncate (dst.Truncater).
func (f *FS) Truncate(name string, size int64) error {
	ino, err := f.lookup("truncate", name)
	if err != nil {
		return err
	}
	if ino.dir {
		return pathErr("truncate", name, syscall.EISDIR)
	}
	ino.resize(size)
	ino.mtime = f.now()
	return nil
}

func (f *FS) lookup(op, name string) (*inode, error) {
	f.enter()
	c, err := clean(name)
	if err != nil {
		return nil, pathErr(op, name, err)
	}
	ino, ok := f.live[c]
	if !ok {
		return nil, pathErr(op, name, fs.ErrNotExist)
	}
	return ino, nil
}

// MkdirTemp is os.MkdirTemp (dst.TempMaker); dir "" is "tmp".
func (f *FS) MkdirTemp(dir, pattern string) (string, error) {
	prefix, suffix, err := f.tempName("mkdirtemp", dir, pattern)
	if err != nil {
		return "", err
	}
	for {
		f.temps++
		name := prefix + strconv.Itoa(f.temps) + suffix
		if err := f.Mkdir(name, 0o700); !errors.Is(err, fs.ErrExist) {
			return name, err
		}
	}
}

// CreateTemp is os.CreateTemp (dst.TempMaker); dir "" is "tmp".
func (f *FS) CreateTemp(dir, pattern string) (dst.File, error) {
	prefix, suffix, err := f.tempName("createtemp", dir, pattern)
	if err != nil {
		return nil, err
	}
	for {
		f.temps++
		h, err := f.OpenFile(prefix+strconv.Itoa(f.temps)+suffix, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if !errors.Is(err, fs.ErrExist) {
			return h, err
		}
	}
}

func (f *FS) tempName(op, dir, pattern string) (prefix, suffix string, err error) {
	if strings.ContainsRune(pattern, '/') {
		return "", "", pathErr(op, pattern, errors.New("pattern contains path separator"))
	}
	if dir == "" {
		dir = "tmp"
		if err := f.MkdirAll(dir, 0o777); err != nil {
			return "", "", err
		}
	}
	prefix = pattern
	if i := strings.LastIndexByte(pattern, '*'); i >= 0 {
		prefix, suffix = pattern[:i], pattern[i+1:]
	}
	return strings.TrimSuffix(dir, "/") + "/" + prefix, suffix, nil
}

func (ino *inode) resize(size int64) {
	if size <= int64(len(ino.data)) {
		ino.data = ino.data[:size:size]
		return
	}
	ino.data = append(ino.data, make([]byte, size-int64(len(ino.data)))...)
}

// ---- files ----

// info is what Stat saw when it was made, as os.Stat's FileInfo is: later
// writes, Chmod and Chtimes don't move it (the device suite's
// fs/stat-snapshot check).
type info struct {
	name    string
	dir     bool
	size    int64
	mode    fs.FileMode
	modTime time.Time
}

// newInfo snapshots ino under name.
func newInfo(name string, ino *inode) info {
	i := info{name: name, dir: ino.dir, mode: ino.mode, modTime: ino.mtime}
	if ino.dir {
		i.mode |= fs.ModeDir
	} else {
		i.size = int64(len(ino.data))
	}
	return i
}

func (i info) Name() string       { return i.name }
func (i info) Size() int64        { return i.size }
func (i info) Mode() fs.FileMode  { return i.mode }
func (i info) ModTime() time.Time { return i.modTime }
func (i info) IsDir() bool        { return i.dir }
func (i info) Sys() any           { return nil }

// file is an open handle.
type file struct {
	fs                  *FS
	ino                 *inode
	name                string
	gen                 int
	off                 int64
	read, write, append bool
	closed              bool
	dirents             []fs.DirEntry // ReadDir's remaining entries
	listed              bool
}

func (h *file) Name() string { return h.name }

// check reports a closed or stale handle.
func (h *file) check(op string) error {
	h.fs.enter()
	if h.closed {
		return pathErr(op, h.name, fs.ErrClosed)
	}
	if h.gen != h.fs.gen {
		return pathErr(op, h.name, syscall.EBADF) // from before a crash
	}
	return nil
}

// atHandle, as readAt's or writeAt's offset, is a Read's or a Write's:
// the handle's offset (with O_APPEND, a Write's is the file's end), taken
// after check yields and moved by what the call did, so goroutines sharing
// a handle, or appending through handles of their own, never use one
// offset twice (as os does: the fs/concurrent-writes contract check).
const atHandle = -1

func (h *file) Read(p []byte) (int, error) {
	n, err := h.readAt(p, atHandle)
	if err == io.EOF && n > 0 {
		err = nil
	}
	return n, err
}

func (h *file) ReadAt(p []byte, off int64) (int, error) {
	if off == atHandle {
		off = -2 // still negative: EINVAL, not the handle's offset
	}
	return h.readAt(p, off)
}

func (h *file) readAt(p []byte, off int64) (n int, err error) {
	if err := h.check("read"); err != nil {
		return 0, err
	}
	if off == atHandle {
		off = h.off
		defer func() { h.off += int64(n) }()
	}
	switch {
	case h.ino.dir:
		return 0, pathErr("read", h.name, syscall.EISDIR)
	case !h.read:
		return 0, pathErr("read", h.name, syscall.EBADF)
	case off < 0:
		return 0, pathErr("readat", h.name, syscall.EINVAL)
	}
	if off >= int64(len(h.ino.data)) {
		return 0, io.EOF
	}
	n = copy(p, h.ino.data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (h *file) Write(p []byte) (int, error) {
	return h.writeAt(p, atHandle)
}

func (h *file) WriteAt(p []byte, off int64) (int, error) {
	if h.append {
		return 0, errors.New("os: invalid use of WriteAt on file opened with O_APPEND")
	}
	if off == atHandle {
		off = -2 // still negative: EINVAL, not the handle's offset
	}
	return h.writeAt(p, off)
}

func (h *file) writeAt(p []byte, off int64) (int, error) {
	if err := h.check("write"); err != nil {
		return 0, err
	}
	if !h.write {
		return 0, pathErr("write", h.name, syscall.EBADF)
	}
	if off == atHandle {
		off = h.off
		if h.append {
			off = int64(len(h.ino.data))
		}
		h.off = off + int64(len(p))
	}
	if off < 0 {
		return 0, pathErr("writeat", h.name, syscall.EINVAL)
	}
	if end := off + int64(len(p)); end > int64(len(h.ino.data)) {
		h.ino.resize(end)
	}
	copy(h.ino.data[off:], p)
	h.ino.mtime = h.fs.now()
	return len(p), nil
}

func (h *file) Seek(offset int64, whence int) (int64, error) {
	if err := h.check("seek"); err != nil {
		return 0, err
	}
	base := int64(0)
	switch whence {
	case io.SeekCurrent:
		base = h.off
	case io.SeekEnd:
		base = int64(len(h.ino.data))
	}
	if base+offset < 0 {
		return 0, pathErr("seek", h.name, syscall.EINVAL)
	}
	h.off = base + offset
	return h.off, nil
}

func (h *file) Truncate(size int64) error {
	if err := h.check("truncate"); err != nil {
		return err
	}
	if !h.write || h.ino.dir {
		return pathErr("truncate", h.name, syscall.EINVAL)
	}
	if size < 0 {
		return pathErr("truncate", h.name, syscall.EINVAL)
	}
	h.ino.resize(size)
	h.ino.mtime = h.fs.now()
	return nil
}

// Sync uploads the file (a directory's names are durable already).
func (h *file) Sync() error {
	if err := h.check("sync"); err != nil {
		return err
	}
	if h.ino.dir {
		return nil
	}
	return h.fs.upload(h.ino, h.name)
}

func (h *file) Close() error {
	if h.closed {
		return pathErr("close", h.name, fs.ErrClosed)
	}
	h.closed = true
	return nil
}

func (h *file) Stat() (fs.FileInfo, error) {
	if err := h.check("stat"); err != nil {
		return nil, err
	}
	return newInfo(path.Base(path.Clean(h.name)), h.ino), nil
}

// Chmod is (*os.File).Chmod.
func (h *file) Chmod(mode fs.FileMode) error {
	if err := h.check("chmod"); err != nil {
		return err
	}
	h.ino.mode = mode.Perm()
	return nil
}

func (h *file) ReadDir(n int) ([]fs.DirEntry, error) {
	if err := h.check("readdirent"); err != nil {
		return nil, err
	}
	if !h.ino.dir {
		return nil, pathErr("readdirent", h.name, syscall.ENOTDIR)
	}
	if !h.listed {
		c, _ := clean(h.name)
		h.dirents, h.listed = h.fs.list(c), true
	}
	if n <= 0 {
		out := h.dirents
		h.dirents = nil
		return out, nil
	}
	if len(h.dirents) == 0 {
		return nil, io.EOF
	}
	k := min(n, len(h.dirents))
	out := h.dirents[:k]
	h.dirents = h.dirents[k:]
	return out, nil
}

var (
	_ device.Disk     = (*FS)(nil)
	_ sim.Describer   = (*FS)(nil)
	_ dst.Linker      = (*FS)(nil)
	_ dst.FileLocker  = (*FS)(nil)
	_ device.Releaser = (*FS)(nil)
	_ dst.TempMaker   = (*FS)(nil)
)

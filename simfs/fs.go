// Package simfs is a simulated, crash-prone filesystem that implements
// platform.FS.
//
// It is adversarial but legal: it never does anything a real disk and page
// cache are allowed not to do, but it does everything they are allowed to
// do. Unsynced writes vanish on a crash, the last of them may be torn,
// directory changes are lost without a directory fsync, and power can fail
// in the middle of any I/O call. A component that survives a long sweep of
// seeds against it handles the crash cases POSIX permits. A component tested
// against a kinder fake would only appear to.
//
// It keeps two views of every file and of the directory: the live view
// (what the running process reads) and the durable view (what would
// survive power loss now). Crash replaces the live view with a random legal
// outcome.
//
// It does not model bit rot, misdirected writes, latent sector errors, or
// reordering between I/O calls still in flight (all calls here are
// synchronous). See docs/fault-model.md.
//
// Children: FS
// Depends on: sim (Rand), platform
package simfs

import (
	"errors"
	"io/fs"
	"maps"
	"slices"

	"github.com/prince776/go-dst-kit/platform"
	"github.com/prince776/go-dst-kit/sim"
)

// ErrStale is returned by every operation on a file handle opened before the
// last Crash. A crashed process can't keep using its old descriptors.
var ErrStale = errors.New("simfs: stale file handle (opened before a crash)")

// ErrPowerLoss is the value a Write, Sync or SyncDir call panics with when
// IOCrashProb injects a power failure inside it. The harness should
// recover it, call Crash, and treat the component as crashed (see
// docs/writing-a-harness.md).
var ErrPowerLoss = errors.New("simfs: power loss during an I/O call")

// FS is a simulated filesystem. It is not safe for concurrent use.
//
// Verified:
//   - [read-your-writes] ReadFile returns every write and truncate made so
//     far, durable or not, and Exists follows every create, rename and
//     remove made so far.
//   - [crash-keeps-a-prefix] After Crash, each file holds its durable
//     contents followed by some prefix of the operations made on it since
//     its last Sync, in order. The first lost append may survive as a strict
//     prefix of itself (torn). Nothing else is possible: no reordering and
//     no bytes that were never written.
//   - [sync-is-durable] Crash never loses a write or truncate that a later
//     Sync on the same file covered.
//   - [syncdir-is-durable] Crash never loses a create, rename or remove that
//     a later SyncDir covered. Unsynced directory changes survive as a
//     prefix of themselves, in order.
//   - [rename-is-atomic] After Crash, a name refers to a whole file that it
//     referred to at some point, never to a mix of two.
//   - [handles-go-stale] After Crash, every file handle opened before it
//     returns ErrStale.
//   - [power-loss-changes-nothing] An injected ErrPowerLoss panic happens
//     before the interrupted call changes anything. Only the Crash that
//     follows decides what survives.
//   - [crash-is-deterministic] The outcome of Crash depends only on the
//     seed and the operations before it, never on map order or memory
//     addresses.
//   - [no-durability] With NoDurability set, every operation is durable as
//     soon as it returns, so Crash loses nothing.
type FS struct {
	rng *sim.Rand

	// TornWriteProb is the chance that, on Crash, the first lost append of a
	// file survives partially instead of being lost entirely.
	TornWriteProb float64
	// IOCrashProb is the chance that any Write, Sync or SyncDir call loses
	// power partway through: the call panics with ErrPowerLoss. Without
	// this, a simulator can crash a component only between events, which
	// hides every ordering bug inside one event handler (sending a message
	// before persisting is the classic one).
	IOCrashProb float64
	// NoDurability makes every operation durable immediately. Use it to
	// check whether a failure depends on crash semantics.
	NoDurability bool
	// OnCrashLoss, if set, is called once per file that lost data in a
	// Crash, with the number of bytes lost and whether an append was torn.
	OnCrashLoss func(lostBytes int, torn bool)

	gen        int // incremented on crash; older handles are stale
	nextIno    int
	live       map[string]*inode
	durable    map[string]*inode
	pendingDir []dirOp
}

type inode struct {
	id      int
	durable []byte
	live    []byte
	pending []dataOp
}

type dataOp struct {
	appendData []byte // non-nil: an append
	truncate   int64  // otherwise: truncate to this size
}

type dirKind int

const (
	dirCreate dirKind = iota
	dirRename
	dirRemove
)

type dirOp struct {
	kind     dirKind
	name     string
	ino      *inode
	fromName string
}

var _ platform.FS = (*FS)(nil)

// New returns an empty filesystem that draws its crash outcomes from rng.
func New(rng *sim.Rand) *FS {
	return &FS{rng: rng, live: map[string]*inode{}, durable: map[string]*inode{}}
}

func (f *FS) maybePowerLoss() {
	if f.rng.Chance(f.IOCrashProb) {
		panic(ErrPowerLoss)
	}
}

// Create creates or replaces name with a new, empty file.
func (f *FS) Create(name string) (platform.File, error) {
	f.nextIno++
	ino := &inode{id: f.nextIno, live: []byte{}}
	f.live[name] = ino
	f.pendingDir = append(f.pendingDir, dirOp{kind: dirCreate, name: name, ino: ino})
	if f.NoDurability {
		f.syncDir()
	}
	return &file{fs: f, ino: ino, gen: f.gen}, nil
}

// OpenAppend opens an existing file.
func (f *FS) OpenAppend(name string) (platform.File, error) {
	ino, ok := f.live[name]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return &file{fs: f, ino: ino, gen: f.gen}, nil
}

// ReadFile returns a copy of name's live contents.
func (f *FS) ReadFile(name string) ([]byte, error) {
	ino, ok := f.live[name]
	if !ok {
		return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrNotExist}
	}
	return slices.Clone(ino.live), nil
}

// Exists reports whether name exists in the live view.
func (f *FS) Exists(name string) bool { _, ok := f.live[name]; return ok }

// Rename atomically replaces newname with oldname.
func (f *FS) Rename(oldname, newname string) error {
	ino, ok := f.live[oldname]
	if !ok {
		return &fs.PathError{Op: "rename", Path: oldname, Err: fs.ErrNotExist}
	}
	delete(f.live, oldname)
	f.live[newname] = ino
	f.pendingDir = append(f.pendingDir, dirOp{kind: dirRename, name: newname, fromName: oldname, ino: ino})
	if f.NoDurability {
		f.syncDir()
	}
	return nil
}

// Remove deletes name.
func (f *FS) Remove(name string) error {
	if _, ok := f.live[name]; !ok {
		return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrNotExist}
	}
	delete(f.live, name)
	f.pendingDir = append(f.pendingDir, dirOp{kind: dirRemove, name: name})
	if f.NoDurability {
		f.syncDir()
	}
	return nil
}

// SyncDir makes all preceding creates, renames and removes durable.
func (f *FS) SyncDir() error {
	f.maybePowerLoss()
	f.syncDir()
	return nil
}

func (f *FS) syncDir() {
	for _, op := range f.pendingDir {
		applyDirOp(f.durable, op)
	}
	f.pendingDir = nil
}

func applyDirOp(dir map[string]*inode, op dirOp) {
	switch op.kind {
	case dirCreate:
		dir[op.name] = op.ino
	case dirRename:
		if dir[op.fromName] == op.ino {
			delete(dir, op.fromName)
		}
		dir[op.name] = op.ino
	case dirRemove:
		delete(dir, op.name)
	}
}

// Crash simulates power loss. For every file it keeps the durable contents
// plus a random prefix of the unsynced operations (possibly tearing the
// first lost append), keeps a random prefix of the unsynced directory
// changes, and makes every open handle stale. Restart the component against
// the same FS afterwards.
func (f *FS) Crash() {
	f.gen++
	// Every inode the process could have touched, in a deterministic order
	// (by id, never map order).
	inodes := map[int]*inode{}
	for _, ino := range f.live {
		inodes[ino.id] = ino
	}
	for _, ino := range f.durable {
		inodes[ino.id] = ino
	}
	for _, op := range f.pendingDir {
		if op.ino != nil {
			inodes[op.ino.id] = op.ino
		}
	}
	for _, id := range slices.Sorted(maps.Keys(inodes)) {
		f.crashInode(inodes[id])
	}
	keep := f.rng.Range(0, len(f.pendingDir))
	for _, op := range f.pendingDir[:keep] {
		applyDirOp(f.durable, op)
	}
	f.pendingDir = nil
	f.live = maps.Clone(f.durable)
}

func (f *FS) crashInode(ino *inode) {
	if len(ino.pending) == 0 {
		ino.live = slices.Clone(ino.durable)
		return
	}
	keep := f.rng.Range(0, len(ino.pending))
	data := slices.Clone(ino.durable)
	for _, op := range ino.pending[:keep] {
		data = applyDataOp(data, op)
	}
	lost, torn := 0, false
	if keep < len(ino.pending) {
		op := ino.pending[keep]
		if op.appendData != nil && len(op.appendData) > 1 && f.rng.Chance(f.TornWriteProb) {
			n := f.rng.Range(1, len(op.appendData)-1)
			data = append(data, op.appendData[:n]...)
			torn = true
		}
		for _, op := range ino.pending[keep:] {
			lost += len(op.appendData)
		}
	}
	ino.durable = data
	ino.live = slices.Clone(data)
	ino.pending = nil
	if (lost > 0 || torn) && f.OnCrashLoss != nil {
		f.OnCrashLoss(lost, torn)
	}
}

func applyDataOp(data []byte, op dataOp) []byte {
	if op.appendData != nil {
		return append(data, op.appendData...)
	}
	if op.truncate < int64(len(data)) {
		return data[:op.truncate]
	}
	return data
}

type file struct {
	fs     *FS
	ino    *inode
	gen    int
	closed bool
}

func (h *file) check() error {
	if h.gen != h.fs.gen {
		return ErrStale
	}
	if h.closed {
		return fs.ErrClosed
	}
	return nil
}

func (h *file) Write(p []byte) (int, error) {
	if err := h.check(); err != nil {
		return 0, err
	}
	h.fs.maybePowerLoss()
	c := append([]byte{}, p...)
	h.ino.live = append(h.ino.live, c...)
	h.ino.pending = append(h.ino.pending, dataOp{appendData: c})
	if h.fs.NoDurability {
		h.sync()
	}
	return len(p), nil
}

func (h *file) Truncate(size int64) error {
	if err := h.check(); err != nil {
		return err
	}
	if size < 0 {
		return &fs.PathError{Op: "truncate", Err: fs.ErrInvalid}
	}
	h.ino.live = applyDataOp(slices.Clone(h.ino.live), dataOp{truncate: size})
	h.ino.pending = append(h.ino.pending, dataOp{truncate: size})
	if h.fs.NoDurability {
		h.sync()
	}
	return nil
}

func (h *file) Sync() error {
	if err := h.check(); err != nil {
		return err
	}
	h.fs.maybePowerLoss()
	h.sync()
	return nil
}

func (h *file) sync() {
	h.ino.durable = slices.Clone(h.ino.live)
	h.ino.pending = nil
}

func (h *file) Close() error {
	if err := h.check(); err != nil {
		return err
	}
	h.closed = true
	return nil
}

// Package simdisk is a simulated disk for one host: an in-memory
// filesystem with os semantics, behind a page cache that a crash empties
// the way real kernels and disks may. It is the disk dsttest gives every
// host (dsttest.DefaultDisk), a device.Disk built on package device
// alone, so a test can wrap it or replace it with its own.
//
// It is adversarial but legal. Live operations behave exactly like os (the
// contract suite runs against both). What survives a crash is anything
// POSIX and real journaling filesystems allow, chosen by the seed:
//
//   - Data written to a file is durable only after the file's Sync. A
//     Sync, of a file or a directory, covers what was issued before it
//     started: a write or directory change made while it is in flight
//     (SyncLatency) isn't covered, as fsync(2) promises only the writes
//     made before the call.
//   - Directory changes (create, mkdir, link, rename, remove) form one ordered
//     journal: a crash keeps a prefix of the unsynced ones, and a Sync of
//     a directory makes the journal durable up to that directory's last
//     change. A rename is atomic.
//   - A Sync also keeps what is above what it covers: a file's Sync its
//     names (the create, link or rename that gave it one), and any Sync
//     the creation of every directory on the path that isn't durable
//     yet, with each earlier change to those same names (so one name's
//     changes stay in order). Every file system the crash oracle ran on
//     does this, ext2 and ext4 without a journal included
//     (tools/oracle/crash, workload nest). With disk.fsync-strict a Sync covers
//     only what it names, which is all POSIX promises: a file's Sync its
//     data, a directory's its own entries.
//   - A durable removal of a directory keeps the moves and removals that
//     emptied it: a file moved out is never lost with the directory.
//   - By default each file's unsynced writes survive independently of other
//     files' (as on ext4 data=writeback or XFS), and a file's Sync covers its
//     own data only. With Ordered, everything is one queue in issue order
//     and any Sync commits everything before it, like a journal commit on
//     ext4's default data=ordered.
//   - With disk.dirs-unordered (not in Ordered mode), directory changes are
//     not one journal: at a crash each unsynced change survives on its
//     own, but per name the surviving changes are a prefix of that name's
//     changes (once one is dropped, every later change to the name is
//     dropped too), and a rename survives on both its names or on
//     neither. A directory Sync makes durable that directory's earlier
//     changes, with every earlier change to the names they touch, but no
//     other directory's. A file whose name is dropped is gone with its
//     data, even if its data was synced. (A file system without a
//     journal: on the crash oracle ext4 without one kept a later
//     unsynced create and lost earlier ones in other directories; ext4
//     with a journal and XFS never did.)
//   - The first lost write of a file may survive in part (torn:
//     disk.torn), as a file system tears a write: of the bytes it
//     overwrites, a prefix that ends at a page boundary, or all of them
//     if it also appends; nothing of what it appends. With
//     disk.torn-bytes the prefix ends at any byte, appended ones
//     included: a device that tears a block.
//   - With disk.holes, in either mode, a file's unsynced writes may instead
//     reach the disk out of order, page by page, as ext4's data=ordered
//     and XFS allow: after a crash each page of what was durable holds
//     either its durable content or its last written one, independently
//     of the other pages (so a later overwrite may be there and an
//     earlier one not), and what the writes added past the durable size
//     is there up to a cut at a page boundary: the durable size, a
//     boundary past it, or the written size. No appended page is missing
//     before one that is there, and the size never runs past data that
//     reached the disk (those file systems write the data before the
//     size that covers it). Files with an unsynced truncate keep the
//     prefix rule. In Ordered mode the queue's cut still decides every
//     directory change and every other file.
//   - With disk.data-writeback (not one of faults.PowerLossEffects: a
//     test enables it by name), the file is instead written back as a
//     file system that doesn't order data before the size leaves it
//     (ext4 mounted data=writeback, ext2): its size is the durable one or
//     the last written one, and each page holds its last written content
//     or what was durable, independently, so a page the writes added may
//     read as zeros inside the size, before or after one that holds its
//     data.
//   - Power can fail inside a Write, Sync or directory operation
//     (disk.power-loss-in-io).
//   - Stall makes the disk stop answering for a while: every operation
//     that reaches it (an open, a read, a write, a Sync, a directory
//     operation) blocks until the stall ends, then goes on as usual. A
//     power loss ends a stall (the disk resets), and so does StopFaults;
//     a kill doesn't.
//   - Open files go stale after a crash.
//   - A host may have several disks (the simulation's mux): a root disk,
//     and disks mounted at directories of it (Options.Dir), each with its own
//     faults, random streams, fill and stalls. A crash or kill reaches
//     all of them; a rename or link between disks fails with EXDEV, and
//     removing or renaming a mount point (or a directory holding one)
//     with EBUSY. A mount's directory is relative, as the processes name
//     files ("wal").
//   - A kill (the process dies, the host stays up) keeps the page cache:
//     every completed write and directory change is still there after
//     restart, and still unsynced.
//
// Disk errors, as Linux reports them (Options' error rates, and Fill):
//
//   - A full disk (Fill) stays full: from then on, until StopFaults, the
//     disk holds no more bytes than it did. A write that doesn't fit
//     writes what does and fails with ENOSPC (as os.File does after a
//     short write); creating a file or directory fails with ENOSPC while
//     no byte is free; removing or truncating files frees space under the
//     cap. Nothing
//     already written is lost. (Space is freed at Remove, even while the
//     file is open.)
//   - A Sync of a file with unsynced writes may fail with EIO, and then
//     those writes will never be durable: they stay readable until a
//     crash, which loses them, and the next Sync succeeds (Linux marks
//     the pages clean after a writeback error and reports the error
//     once: PostgreSQL's "fsyncgate"). Retrying the Sync doesn't help;
//     only rewriting the data does.
//   - A Write or Read may fail with EIO, doing nothing.
//   - A failing operation takes time: EIOLatency for an EIO (a disk
//     retrying before it gives up), NoSpaceLatency for an ENOSPC.
//   - Directory operations may fail too, each doing nothing: a create
//     (of a file or a directory), Link, Rename, Remove, Stat or ReadDir
//     with EIO, and a create or Link also with ENOSPC while space is
//     free (an inode table full). A directory Sync with changes to make
//     durable may fail with EIO, making none of them durable (they stay
//     pending, and a later Sync may succeed). A Close may fail with EIO:
//     the handle is closed anyway, as Linux's close(2) releases the
//     descriptor whatever it returns. These draw from a stream of their
//     own.
//
// Silent corruption (Corrupt, called by the runner only with
// Faults.Corrupt): a byte of a file flips (bit rot), or one of its pages
// holds another page's content (a write that landed at the wrong
// offset), in what reads see and what survives a crash alike, with no
// error.
//
// A file holds at most 1 GiB (maxFileSize): the disk keeps a file's
// bytes in memory, so a write, truncate or Preallocate that would take a
// file past that fails with EFBIG and changes nothing, as on a file
// system whose largest file is 1 GiB (a real one allows terabytes).
//
// Modes and times (Chmod, Chtimes) are durable at once. Not modelled: a
// lost chmod, a failed fsync's pages being evicted (so reads return the
// old data).
//
// Verified:
//   - [fill-stall-report] Fill and Stall report whether they changed
//     anything: Fill is false on a full disk, Stall false when the disk is
//     stalled until at least the asked end already; a false one changes
//     nothing.
//   - [crash-lost-kinds] A crash marks exactly the kinds of unsynced
//     operation it lost, "a crash lost an unsynced truncate" and so on
//     (guidance features).
//   - [behaves-like-os] Without crashes, every operation matches the os
//     package (the FS contract suite passes against both; and on random
//     sequences of operations every result and the final tree are
//     internal/fsmodel's, which the same sequences hold to the operating
//     system). Where Linux and macOS differ (the order errors are found
//     in by Link and Rename, Preallocate and Fdatasync on a closed
//     handle) the disk is Linux.
//   - [append-is-atomic] A write is one step: Writes through O_APPEND
//     handles, or through one shared handle, never land at one offset,
//     however many goroutines write at once and whether or not the disk
//     stalls them, as on Linux (the inode lock, the file's offset): each
//     takes the file's end or the handle's offset when it writes.
//   - [linearizable] Without a crash, every operation is one step:
//     whatever goroutines use the disk at once, through whatever
//     handles, what they see is what the same operations give run one
//     at a time, in some order that keeps each before those that started
//     after it ended, on a POSIX file system as the os package shows it
//     (internal/fsmodel, checked against the operating system). On a
//     disk that stalls, is slow or injects errors too, where a failed
//     operation did nothing.
//   - [crash-is-legal] After a crash, the disk is in a state the rules
//     above allow, in either mode.
//   - [stat-is-snapshot] A FileInfo says what Stat, File.Stat or a
//     directory entry saw when it was made: later writes and Chmod and
//     Chtimes calls don't move its Size, Mode or ModTime, as os's doesn't.
//   - [crash-within-bounds] Whatever the mode and the crash faults on
//     (writes torn at pages or at any byte, holes, a data=writeback file
//     system, unordered directory changes, a strict fsync, power lost
//     inside I/O), a crash stays inside what a program can check from its
//     own operations alone, in nested directories too: a name an fsync
//     covered is there (its directory's, with the directories above
//     fsynced in theirs; or, unless fsync is strict, the file's own or
//     its directory's alone); one never created, or removed and
//     its directory fsynced, is not; no file holds a byte that no write
//     put at that offset (zero apart); and a byte the file's last fsync
//     covered, untouched since, is unchanged, the file's size one it has
//     had since that fsync.
//   - [crash-explores] Every state the rules allow happens for some seed.
//   - [sync-is-durable] Data covered by a completed Sync, and names covered
//     by a completed directory Sync, survive every crash.
//   - [removal-keeps-moves] A Sync that makes the removal of a directory
//     durable makes durable with it the moves and removals that emptied
//     the directory: a file moved out of a directory that is then
//     removed, and perhaps made again, is at its new name after a crash,
//     whatever Sync made the removal durable, in either mode, with
//     disk.dirs-unordered too. Nor does a crash without a Sync keep the
//     removal and lose the move. (With disk.fsync-strict a Sync still
//     doesn't cover the creation of a new directory the file moved into.)
//   - [sync-covers-before] A Sync covers only what was issued before
//     it started: a write to the file, or a change to the directory,
//     made while the Sync is in flight may be lost by a crash after it
//     returns; what came before it is durable.
//   - [fsync-keeps-path] Unless disk.fsync-strict is on, a completed Sync
//     of a file makes its names durable, and a completed Sync of a file
//     or a directory makes durable the creation of every directory
//     above what it covers, in either mode and with disk.dirs-unordered:
//     a file fsynced inside directories made just before and never
//     fsynced survives every crash, by its name, with its data. Each
//     name's durable changes stay a prefix of its changes. With
//     disk.fsync-strict a Sync covers only what it names, and such a
//     file's name, or a directory above it, may be gone.
//   - [torn-at-pages] With disk.torn, the first lost write of a file is
//     left, if in part, as a prefix of the bytes it overwrites that ends
//     at a page boundary, or as all of those bytes when it also appends,
//     and never with part of what it appends; each such state happens
//     for some seed. A write inside one page, and one that only appends,
//     is whole or absent. With disk.torn-bytes the cut may be at any
//     byte, appended ones included.
//   - [holes-ordered] With Ordered and disk.holes, a crash may write a
//     file's unsynced pages back out of order (a later one there, an
//     earlier one not), but what a Sync made durable and no write has
//     touched since stays, in every file, and no other file's data or
//     directory change is touched.
//   - [holes-append-prefix] With disk.holes, in either mode, what a
//     file's unsynced writes added past its durable size survives a crash
//     as a prefix cut at a page boundary (or whole, or not at all): never
//     an appended page without the ones before it, never a size past the
//     data, so never zeros the program didn't write.
//   - [data-writeback] With disk.data-writeback, in either mode, a crash
//     may leave a file with unsynced writes at its durable or its written
//     size with each page its durable content (zeros past the durable
//     end) or its written one, independently; every such state happens
//     for some seed, and none without the fault.
//   - [dirs-unordered] With disk.dirs-unordered, a crash may keep a later
//     directory change and drop an earlier one, but the surviving changes
//     are, per name, a prefix of its changes; renames are atomic; and a
//     directory Sync is a barrier for its own directory only. Without
//     it, in either mode, the survivors are a prefix of all
//     the changes.
//   - [dirs-own-stream] Unordered directory changes' decisions
//     (disk.dirs-unordered) draw only from a stream of their own: turning
//     it on leaves every file's data, after any crash, as it was.
//   - [holes-once-per-file] A crash decides holes once per file with
//     unsynced writes, whatever their number and whether the file was
//     ever synced: one disk.holes draw and one "files with holes" count
//     per file, and the crash's work grows with the writes, not their
//     square.
//   - [holes-own-stream] Hole decisions (disk.holes) draw only from
//     streams of their own: a disk whose hole draws all come out "no" crashes exactly as a
//     disk without holes, so turning holes on leaves every other draw as
//     it was.
//   - [disk-stall] During a Stall, every operation that reaches the disk
//     blocks until the stall ends and completes after it; an operation
//     after the end doesn't block; a power loss ends the stall, a kill
//     doesn't; without a Stall nothing blocks.
//   - [error-latency] An operation that fails with an injected EIO
//     returns after Options.EIOLatency, one that fails with ENOSPC after
//     NoSpaceLatency, and one that succeeds takes no longer for them.
//   - [open-files] OpenFiles lists exactly the handles opened and not
//     yet closed (a Close that fails still closes), each by the name it
//     was opened with, and none after a crash or a kill.
//   - [corrupt] Corrupt changes one file and nothing else: one byte
//     flipped, or one page replaced by another page of the same file, in
//     its live and durable content alike, keeping its size; it returns
//     what it did; it draws from a stream of its own, so a disk that is
//     never corrupted crashes as before.
//   - [mount-dir-checked] New, and the simulation's mux for a disk of
//     any device, refuse (panic, naming it) a mount
//     directory the processes couldn't name: absolute ("/wal"), empty,
//     the tree itself, or escaping it; a relative one inside the tree
//     mounts there.
//   - [stop-faults-ends-stall] After StopFaults no operation waits for a
//     stall: one blocked by it goes on then, and its "stalled" span ends
//     then.
//   - [holes-report-exact] When a crash writes a file back with holes,
//     its pages decide what it lost: no tear is reported for it, and each
//     of its unsynced writes counts as lost exactly when some of its
//     bytes, as the writes leave them, aren't on the disk.
//   - [kill-keeps-cache] After a kill, every completed write and directory
//     change is visible, and none became durable: a later power loss may
//     still lose any of it.
//   - [preallocate-reserves] After Preallocate(off, n) succeeds, no write
//     or truncate that stays below off+n fails with ENOSPC, on a full disk
//     too, after a crash too, until a truncate shrinks the file below it.
//     The disk holds the reserved bytes from then on (FreeSpace, Fill),
//     until such a truncate or the file's removal. Files have no holes
//     here, so it reserves from the file's start.
//   - [full-stays-full] After Fill, nothing grows the disk past what it
//     held: a write writes exactly the bytes that fit and fails with
//     ENOSPC, creates fail with ENOSPC while no byte is free, removing or
//     truncating frees space that can be written again, nothing written before is lost, and
//     StopFaults lifts the cap.
//   - [fsync-error-forgets] A Sync that fails with EIO makes exactly that
//     file's writes unsynced as it starts non-durable for good (still
//     readable until a crash, gone after it, though a later Sync
//     succeeds); other files' writes, and the file's writes that come
//     while it fails, are unaffected.
//   - [io-error-does-nothing] A Write or Read that fails with an injected
//     EIO transfers no bytes and moves no offset (an O_SYNC write whose
//     Sync fails is [o-sync]'s).
//   - [capabilities] dst.Fdatasync is Sync (its faults included);
//     Preallocate past what a full disk holds fails with ENOSPC and
//     changes nothing, and one that succeeds changes only the space held
//     ([preallocate-reserves]), never the size or contents; FreeSpace is
//     what a full disk still takes (else a terabyte less what it holds);
//     MmapRead gives the contents when called, later writes not showing.
//   - [o-sync] A write through a handle opened with O_SYNC or O_DSYNC
//     is durable when it returns, and not the file's other writes with
//     it: the bytes it wrote survive every crash, with what reading them
//     needs (the file's size, its earlier truncates, and its names as
//     [fsync-keeps-path] says of a Sync), and so does the rest of the
//     pages it wrote to, but for disk.fsync-strict: the page cache writes
//     whole pages. Earlier unsynced writes to other pages, through any
//     handle, may still be lost; where they overlap it, what survives is
//     its bytes. With Ordered it commits the queue, as any
//     Sync does. O_SYNC is O_DSYNC here: the metadata it adds (times) is
//     durable at once. A power loss can land inside the write, before it
//     is durable, and then may keep or drop it; if its sync fails the
//     write fails with EIO, the bytes written and the offset moved (as on
//     Linux), that write alone never durable, the others still unsynced.
//   - [flags-rejected] OpenFile with a flag bit the disk doesn't model
//     (O_DIRECT, O_NOFOLLOW, O_DIRECTORY, O_NONBLOCK, ...) fails, changing
//     nothing, with an error wrapping ErrUnsupportedFlag that names the
//     bits. It models the access mode, O_APPEND, O_CREATE, O_EXCL,
//     O_TRUNC, O_SYNC and O_DSYNC, and accepts O_CLOEXEC (and
//     O_LARGEFILE on Linux), which os sets itself.
//   - [file-size-capped] A write, truncate (through a handle or by
//     name) or Preallocate that would take a file past 1 GiB fails with
//     EFBIG, writing nothing and moving no offset, and allocates nothing
//     (a write at 1<<40 doesn't exhaust memory); one under it succeeds.
//   - [meta-error-does-nothing] A create, Link, Rename, Remove or
//     directory Sync that fails changes nothing: the live tree, and what
//     a crash may leave, are what they were before the call; a failed
//     Close closes the handle and changes nothing else. With the error
//     rates at zero no directory operation, directory Sync or Close
//     fails, and the disk draws nothing for them.
//
// Depends on: dst, device
package simdisk

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"math/rand/v2"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"
	"weak"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
	"github.com/prince776/go-dst-kit/sim"
)

// Options configure a disk's fault behaviour.
type Options struct {
	// Ordered makes the disk write back in issue order (see package doc).
	Ordered bool
	// SyncLatency is the mean time a Sync takes (exponential, capped at 10x).
	// Zero means syncs are instantaneous (but still scheduling points).
	SyncLatency time.Duration
	// NoDurability makes every operation durable at once: crashes lose
	// nothing. For tests that aren't about the disk.
	NoDurability bool
	// EIOLatency is how long an operation takes to fail with an injected
	// EIO (a disk retrying, then giving up: milliseconds to a second);
	// NoSpaceLatency how long one takes to fail with ENOSPC (a full disk
	// answers at once, in microseconds). Zero: they fail at once.
	EIOLatency, NoSpaceLatency time.Duration
	// PageSize is the page size for holes (0: 4096). Tests make it small.
	PageSize int
	// Dir, if set, is the directory of the host's tree this disk holds
	// (a mount point): its names are that directory's, and its root is
	// it. Empty: the disk holds the whole tree. It is relative, as the
	// processes name files ("wal", not "/wal"): New and the simulation's
	// mount panic on an absolute one, ".", or one escaping the tree.
	Dir string
}

// maxFileSize is the largest a file can be ([file-size-capped]): the
// disk keeps a file's bytes in memory, written or not.
const maxFileSize = 1 << 30

// tooBig reports whether a file of size bytes is past maxFileSize, for
// sizes computed as off + n without overflowing.
func tooBig(off, n int64) bool { return off > maxFileSize || n > maxFileSize-off }

// ErrStale is returned by a file handle opened before a crash.
var ErrStale = syscall.ESTALE

// Disk is one host's disk.
type Disk struct {
	// gone are the handles that left open (closed, stale after a crash,
	// their process dead), for Release: a parked goroutine may hold one,
	// and through it an inode no tree has any more.
	gone   []weak.Pointer[file]
	goneAt int // forget's compaction point
	opts   Options
	env    sim.Env
	name   string // the host's
	rng    *rand.Rand
	holes  *rand.Rand // hole page choices only ([holes-own-stream])
	// writeback is disk.data-writeback's page choices only.
	writeback *rand.Rand
	// unordered: directory changes survive a crash per name
	// (faults.DiskDirsUnordered(), on an unordered disk).
	unordered bool
	dirs      *rand.Rand // unordered directory changes' decisions only
	// strictFsync: an fsync covers only what it names
	// (faults.DiskFsyncStrict()): not a file's name, nor the creation of
	// the directories above what it covers.
	strictFsync bool
	corrupt     *rand.Rand // Corrupt's choices only
	root        *inode
	gen         int // incremented by each crash; older handles are stale
	nextIno     int
	seq         uint64
	pending     []*op              // unsynced operations in issue order
	locks       map[*inode]lockRec // advisory locks (LockFile) held
	lockN       int
	// The package's tests' view of a crash, beside its markers: how many
	// unsynced operations were lost and whether a write was torn; each
	// kind lost ("write", "truncate", "create", "remove", "rename"), once
	// per kind; holes left; a directory change kept past an earlier
	// dropped one.
	onCrashLoss     func(lost int, torn bool)
	onCrashLost     func(kind string)
	onHoles         func()
	onDirsUnordered func()
	// full: Fill capped the disk at capacity bytes (until StopFaults).
	full     bool
	capacity int64
	temps    int // names MkdirTemp and CreateTemp have tried
	// stallUntil: Stall's end, in the scheduler's true time (0: none).
	stallUntil time.Duration
	stallWake  *dst.Cond  // operations waiting out a stall (endStall wakes them)
	stalls     []sim.Span // each stall, merged with the ones it overlaps
	fulls      []sim.Span // each time it was full (Fill to StopFaults)
	slow       bool       // faults.DiskSlow(): fsync slower all run
	// open: the handles opened and not closed, since the last crash.
	open map[*file]struct{}
}

// Corruption is what Corrupt did (device.Corruption).
type Corruption = device.Corruption

// The faults the runner drives on a simdisk.
var (
	_ device.Disk             = (*Disk)(nil)
	_ device.Filler           = (*Disk)(nil)
	_ device.FullReporter     = (*Disk)(nil)
	_ device.Staller          = (*Disk)(nil)
	_ device.TimelineReporter = (*Disk)(nil)
	_ device.Corrupter        = (*Disk)(nil)
	_ device.OpenFileLister   = (*Disk)(nil)
	_ device.Mounter          = (*Disk)(nil)
	_ device.Releaser         = (*Disk)(nil)
)

// Corrupt corrupts one regular file holding data, chosen from the disk's
// corrupt stream: a byte flips, or one page takes another page's content
// (a misdirected write), in reads and across crashes alike ([corrupt]).
// ok is false if no file has two bytes of data.
func (f *Disk) Corrupt() (c Corruption, ok bool) {
	type cand struct {
		name string
		ino  *inode
	}
	var files []cand
	seen := map[*inode]bool{}
	var walk func(d *inode, prefix string)
	walk = func(d *inode, prefix string) {
		for _, name := range slices.Sorted(maps.Keys(d.liveDents)) {
			ino := d.liveDents[name]
			p := path.Join(prefix, name)
			if ino.dir {
				walk(ino, p)
			} else if !seen[ino] && len(ino.live) >= 2 {
				seen[ino] = true
				files = append(files, cand{p, ino})
			}
		}
	}
	walk(f.root, f.outer("/"))
	if len(files) == 0 {
		return Corruption{}, false
	}
	x := files[f.corrupt.IntN(len(files))]
	ps := f.opts.PageSize
	if ps <= 0 {
		ps = 4096
	}
	n := len(x.ino.live)
	pages := (n + ps - 1) / ps
	if pages >= 2 && f.corrupt.IntN(2) == 0 {
		to, from := f.corrupt.IntN(pages), f.corrupt.IntN(pages-1)
		if from >= to {
			from++
		}
		src := make([]byte, ps)
		copy(src, x.ino.live[from*ps:min((from+1)*ps, n)])
		size := min(ps, n-to*ps)
		apply := func(b []byte) {
			if to*ps < len(b) {
				copy(b[to*ps:min(to*ps+size, len(b))], src)
			}
		}
		apply(x.ino.live)
		apply(x.ino.durable)
		c = Corruption{File: x.name, Kind: "misdirected write", Off: int64(to * ps), From: int64(from * ps), Size: size}
	} else {
		off := f.corrupt.IntN(n)
		bit := byte(1) << f.corrupt.IntN(8)
		x.ino.live[off] ^= bit
		if off < len(x.ino.durable) {
			x.ino.durable[off] ^= bit
		}
		c = Corruption{File: x.name, Kind: "bit flip", Off: int64(off), Size: 1}
	}
	f.env.Logf("disk %s: silent corruption of %s: %s at %d (%d bytes)", f.name, c.File, c.Kind, c.Off, c.Size)
	return c, true
}

// OpenFiles lists the names of the files and directories open on the
// disk (once per handle, sorted): every handle opened and not yet closed
// since the last crash or kill, which ends the process holding them
// ([open-files]).
func (f *Disk) OpenFiles() []string {
	var names []string
	for h := range f.open {
		names = append(names, h.name)
	}
	slices.Sort(names)
	return names
}

type inode struct {
	id      int
	dir     bool
	mode    fs.FileMode
	modTime time.Time
	// live is what reads see; durable is what survives a crash.
	live, durable []byte
	// reserved is how far the file's space is allocated (Preallocate),
	// past its size or not; a crash keeps it.
	reserved                int64
	liveDents, durableDents map[string]*inode
}

type opKind int

const (
	opWrite opKind = iota
	opTruncate
	opCreate // name -> ino in dir (files and directories)
	opRemove
	opRename
)

// removesDir reports whether o removes a directory.
func (o *op) removesDir() bool { return o.kind == opRemove && o.ino.dir }

func (k opKind) String() string {
	return [...]string{"write", "truncate", "create", "remove", "rename"}[k]
}

type op struct {
	seq  uint64
	kind opKind
	ino  *inode // data ops: the file; create/rename/remove: the entry's inode
	// data ops
	off  int64
	data []byte
	size int64
	// directory ops
	dir, dir2   *inode
	name, name2 string
}

func (o *op) isData() bool { return o.kind == opWrite || o.kind == opTruncate }

// touches reports whether o concerns x (a file's data, or a directory's
// entries).
// dent is a name in a directory.
type dent struct {
	dir  *inode
	name string
}

// dents lists the names a directory change touches: one, or a rename's two.
func (o *op) dents() []dent {
	if o.kind == opRename {
		return []dent{{o.dir, o.name}, {o.dir2, o.name2}}
	}
	return []dent{{o.dir, o.name}}
}

func (o *op) touches(x *inode) bool {
	if o.isData() {
		return o.ino == x
	}
	return o.dir == x || o.dir2 == x
}

// New returns an empty disk, holding the directory Options.Dir of its
// host's tree ("" for the root disk). Its root directory exists and is
// durable. Its streams are env's: Rand("") for its own draws, "holes",
// "dirs" and "corrupt" for those that must not move them (injected
// errors are decided by each fault's own stream: env.Happens).
func New(env sim.Env, opts Options) *Disk {
	if opts.Dir != "" {
		checkMountDir(opts.Dir)
	}
	f := &Disk{opts: opts, env: env, name: env.Name(), rng: env.Rand(""), holes: env.Rand("holes"), writeback: env.Rand("writeback"),
		dirs: env.Rand("dirs"), corrupt: env.Rand("corrupt")}
	f.root = f.newInode(true, fs.ModeDir|0o755)
	if _, ok := env.Has(faults.DiskDirsUnordered(), ""); ok && !opts.Ordered {
		f.unordered = true
	}
	if _, ok := env.Has(faults.DiskFsyncStrict(), ""); ok {
		f.strictFsync = true
	}
	if inj, ok := env.Has(faults.DiskSlow(), ""); ok {
		f.opts.SyncLatency = time.Duration(float64(max(f.opts.SyncLatency, time.Millisecond)) * inj.Level())
		f.slow = true
		env.Mark("a host has a slow disk")
	}
	return f
}

// umask is the simulated process's file mode creation mask: 022, the
// default of every common Linux distribution and of macOS, so a file made
// with perm 0666 (os.Create) is 0644 and a directory made with 0777 is
// 0755, as they are on a real system ([behaves-like-os]).
const umask = 0o022

func (f *Disk) newInode(dir bool, mode fs.FileMode) *inode {
	f.nextIno++
	ino := &inode{id: f.nextIno, dir: dir, mode: mode, modTime: f.now()}
	if dir {
		ino.liveDents, ino.durableDents = map[string]*inode{}, map[string]*inode{}
	}
	return ino
}

// now is the host's wall clock (file times come from it).
func (f *Disk) now() time.Time { return f.env.World().Now() }

// ---- live operations ----

// issue records an operation as pending (or durable at once with
// NoDurability). Its live effect is applied by the caller.
func (f *Disk) issue(o *op) {
	f.seq++
	o.seq = f.seq
	if f.opts.NoDurability {
		f.makeDurable(o)
		return
	}
	f.pending = append(f.pending, o)
}

// powerLoss may crash the host (never returning) inside an I/O call.
func (f *Disk) powerLoss() {
	if f.env.Happens(faults.DiskPowerLossInIO()) {
		f.env.Logf("power loss at disk %s inside an I/O call", f.name)
		f.env.CrashSelf()
	}
}

// ioError decides an injected EIO, the per-call fault fa
// (env.Happens).
func (f *Disk) ioError(fa *fault.CallFault, kind string) bool {
	if !f.env.Happens(fa) {
		return false
	}
	f.env.Logf("disk %s: %s failed with EIO", f.name, kind)
	f.errLatency(f.opts.EIOLatency)
	f.onError(kind)
	return true
}

// metaError decides an injected error in a directory operation, a
// directory Sync or a Close: the per-call fault fa (env.Happens). kind is
// "meta", "dirsync", "close" or "nospace", for the log and its marker.
func (f *Disk) metaError(fa *fault.CallFault, kind, opName string) bool {
	if !f.env.Happens(fa) {
		return false
	}
	f.env.Logf("disk %s: %s failed with %s (%s)", f.name, opName, map[bool]string{true: "ENOSPC", false: "EIO"}[kind == "nospace"], kind)
	if kind == "nospace" {
		f.errLatency(f.opts.NoSpaceLatency)
	} else {
		f.errLatency(f.opts.EIOLatency)
	}
	f.onError(kind)
	return true
}

// createErr is the injected error, if any, of a create or Link.
func (f *Disk) createErr(opName string) error {
	if f.metaError(faults.DiskErrorsMeta(), "meta", opName) {
		return syscall.EIO
	}
	if f.metaError(faults.DiskErrorsNoSpace(), "nospace", opName) {
		return syscall.ENOSPC
	}
	return nil
}

// Fill makes the disk full from now on: it holds no more bytes than it
// does now, until StopFaults (see the package doc). It reports false,
// changing nothing, if the disk is full already.
func (f *Disk) Fill() bool {
	if f.full {
		return false
	}
	f.fulls = append(f.fulls, sim.Span{From: f.env.Elapsed(), Open: true})
	f.full, f.capacity = true, f.used()
	f.env.Logf("disk %s is full (%d bytes)", f.name, f.capacity)
	return true
}

// Full reports whether the disk is full (Fill, until StopFaults).
func (f *Disk) Full() bool { return f.full }

// room is how many more bytes the disk takes (-1: unlimited).
func (f *Disk) room() int64 {
	if !f.full {
		return -1
	}
	return max(0, f.capacity-f.used())
}

// noSpace reports an ENOSPC for coverage, after its latency.
func (f *Disk) noSpace() {
	f.errLatency(f.opts.NoSpaceLatency)
	f.onError("full")
}

// errorMarks are the markers of the injected errors, by kind: "full" (an
// ENOSPC from a full disk), "sync", "write" or "read" (an EIO), "meta"
// (an EIO from a directory operation), "nospace" (an ENOSPC from a
// create or Link with space free), "dirsync" or "close" (an EIO).
var errorMarks = map[string]string{"full": "a write found the disk full", "sync": "an fsync failed (EIO)",
	"write": "a write failed (EIO)", "read": "a read failed (EIO)", "meta": "a directory operation failed (EIO)",
	"nospace": "a create found no space (ENOSPC)", "dirsync": "a directory fsync failed (EIO)", "close": "a close failed (EIO)"}

// onError marks an injected error.
func (f *Disk) onError(kind string) { f.env.Mark(errorMarks[kind]) }

// errLatency is the time a failing operation takes ([error-latency]).
func (f *Disk) errLatency(d time.Duration) {
	if d > 0 {
		f.env.World().Sleep(d)
	}
}

// space is the bytes of the disk the file holds: its size, or what is
// reserved for it if that is more.
func (i *inode) space() int64 { return max(int64(len(i.live)), i.reserved) }

// resize makes the live contents size bytes. Shrinking a file frees what
// was reserved past its new end, as ftruncate(2) frees the blocks there.
func (i *inode) resize(size int64) {
	if size < int64(len(i.live)) {
		i.reserved = min(i.reserved, size)
	}
	i.live = truncate(i.live, size)
}

// used is the bytes the live tree's files hold.
func (f *Disk) used() int64 {
	var n int64
	seen := map[*inode]bool{}
	var walk func(d *inode)
	walk = func(d *inode) {
		for _, c := range d.liveDents {
			if seen[c] {
				continue
			}
			seen[c] = true
			if c.dir {
				walk(c)
			} else {
				n += c.space()
			}
		}
	}
	walk(f.root)
	return n
}

// enter is the start of every operation: a scheduling point, and where a
// stalled disk blocks ([disk-stall]).
func (f *Disk) enter() {
	f.env.World().Gosched()
	for f.env.Elapsed() < f.stallUntil {
		if f.stallWake == nil {
			f.stallWake = dst.NewCond(sim.NoLock{})
		}
		// A timed wait, not a Sleep: a stall ended early (a power loss,
		// StopFaults) lets the operation go on then.
		f.stallWake.WaitAsFor("disk "+f.name+" stalled", f.stallUntil-f.env.Elapsed())
	}
}

// Stall makes the disk stop answering for d from now (or until a later
// stall's end): every operation that reaches it blocks until then. A
// power loss ends it. It reports false, changing nothing, if the disk is
// stalled until now+d or later already.
func (f *Disk) Stall(d time.Duration) bool {
	now := f.env.Elapsed()
	end := satAdd(now, d) // a huge d saturates: stalled for the run's rest
	if end <= f.stallUntil {
		return false
	}
	if n := len(f.stalls); n > 0 && f.stalls[n-1].To >= now {
		f.stalls[n-1].To = max(f.stalls[n-1].To, end)
	} else {
		f.stalls = append(f.stalls, sim.Span{From: now, To: end})
	}
	f.stallUntil = end
	f.env.Logf("disk %s stalls for %v", f.name, d)
	return true
}

// satAdd is a + b, saturating at the Durations' bounds so a huge duration
// can't wrap into the past ([huge-durations-saturate]).
func satAdd(a, b time.Duration) time.Duration {
	if d := a + b; b > 0 && d < a {
		return time.Duration(math.MaxInt64)
	} else if b < 0 && d > a {
		return time.Duration(math.MinInt64)
	} else {
		return d
	}
}

// Timeline is when the disk misbehaved, for the runner's timeline: each
// stall ("stalled", overlapping stalls merged, Open while it lasts), each
// time it was full ("full": Fill to StopFaults), and, for a slow disk
// (faults.DiskSlow()), the whole run ("slow").
func (f *Disk) Timeline() []device.Period {
	var out []device.Period
	if f.slow {
		out = append(out, device.Period{What: "slow", Fault: faults.DiskSlow().Name(), Span: sim.Span{Open: true}})
	}
	for _, sp := range f.stalls {
		if sp.To > f.env.Elapsed() {
			sp.To, sp.Open = 0, true
		}
		out = append(out, device.Period{What: "stalled", Span: sp})
	}
	for _, sp := range f.fulls {
		out = append(out, device.Period{What: "full", Span: sp})
	}
	return out
}

// clean turns a name relative to the root into an absolute path inside
// it. Like os.Root, it rejects absolute names and names that escape.
func clean(name string) (string, error) {
	if name == "" {
		return "", fs.ErrNotExist
	}
	c := path.Clean(name)
	if path.IsAbs(c) || c == ".." || strings.HasPrefix(c, "../") {
		// As os.Root says it, with the usual cause and its remedy.
		return "", errors.New("path escapes from parent (names here are relative to the filesystem's root: make paths with dst.Abs and dst.Getwd, not filepath.Abs and os.Getwd)")
	}
	if c == "." {
		return "/", nil
	}
	return "/" + c, nil
}

// clean is clean for this disk: a name under Options.Dir becomes a path
// from the disk's root.
func (f *Disk) clean(name string) (string, error) {
	p, err := clean(name)
	if err != nil || f.opts.Dir == "" {
		return p, err
	}
	d := "/" + path.Clean(f.opts.Dir)
	switch {
	case p == d:
		return "/", nil
	case strings.HasPrefix(p, d+"/"):
		return p[len(d):], nil
	}
	return "", fmt.Errorf("simdisk: %s is outside the disk mounted at %s", name, f.opts.Dir)
}

// outer is the host-tree name of a path from the disk's root.
func (f *Disk) outer(p string) string {
	if f.opts.Dir == "" {
		if p == "/" {
			return "."
		}
		return p[1:]
	}
	if p == "/" {
		return path.Clean(f.opts.Dir)
	}
	return path.Clean(f.opts.Dir) + p
}

// lookup resolves a cleaned path to its inode in the live tree.
func (f *Disk) lookup(p string) (*inode, error) {
	ino := f.root
	if p == "/" {
		return ino, nil
	}
	for _, part := range strings.Split(p[1:], "/") {
		if !ino.dir {
			return nil, syscall.ENOTDIR
		}
		next, ok := ino.liveDents[part]
		if !ok {
			return nil, fs.ErrNotExist
		}
		ino = next
	}
	return ino, nil
}

// parent resolves the directory containing p and p's last element.
func (f *Disk) parent(p string) (*inode, string, error) {
	if p == "/" {
		return nil, "", syscall.EINVAL
	}
	dir, base := path.Split(p)
	d, err := f.lookup(path.Clean(dir))
	if err != nil {
		return nil, "", err
	}
	if !d.dir {
		return nil, "", syscall.ENOTDIR
	}
	return d, base, nil
}

func pathErr(op, name string, err error) error { return &fs.PathError{Op: op, Path: name, Err: err} }

// OpenFile is os.OpenFile.
func (f *Disk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	f.enter()
	if err := flagErr(flag); err != nil {
		return nil, pathErr("open", name, err)
	}
	p, err := f.clean(name)
	if err != nil {
		return nil, pathErr("open", name, err)
	}
	ino, err := f.lookup(p)
	switch {
	case errors.Is(err, fs.ErrNotExist) && flag&os.O_CREATE != 0:
		d, base, perr := f.parent(p)
		if perr != nil {
			return nil, pathErr("open", name, perr)
		}
		if f.room() == 0 {
			f.noSpace()
			return nil, pathErr("open", name, syscall.ENOSPC)
		}
		if err := f.createErr("create"); err != nil {
			return nil, pathErr("open", name, err)
		}
		ino = f.newInode(false, perm&fs.ModePerm&^umask)
		d.liveDents[base] = ino
		d.modTime = f.now()
		f.issue(&op{kind: opCreate, dir: d, name: base, ino: ino})
		f.powerLoss()
	case err != nil:
		return nil, pathErr("open", name, err)
	case flag&(os.O_CREATE|os.O_EXCL) == os.O_CREATE|os.O_EXCL:
		return nil, pathErr("open", name, fs.ErrExist)
	case ino.dir && flag&(os.O_WRONLY|os.O_RDWR) != 0:
		return nil, pathErr("open", name, syscall.EISDIR)
	}
	h := &file{fs: f, ino: ino, name: name, flag: flag, gen: f.gen, owner: f.env.Caller()}
	if f.open == nil {
		f.open = map[*file]struct{}{}
	}
	f.open[h] = struct{}{}
	if flag&os.O_TRUNC != 0 && !ino.dir && len(ino.live) > 0 {
		ino.resize(0)
		ino.modTime = f.now()
		f.issue(&op{kind: opTruncate, ino: ino, size: 0})
		f.powerLoss() // as a Truncate's
	}
	return h, nil
}

// Mkdir is os.Mkdir.
func (f *Disk) Mkdir(name string, perm fs.FileMode) error {
	f.enter()
	p, err := f.clean(name)
	if err != nil {
		return pathErr("mkdir", name, err)
	}
	if _, err := f.lookup(p); err == nil {
		return pathErr("mkdir", name, fs.ErrExist)
	}
	d, base, err := f.parent(p)
	if err != nil {
		return pathErr("mkdir", name, err)
	}
	if f.room() == 0 {
		f.noSpace()
		return pathErr("mkdir", name, syscall.ENOSPC)
	}
	if err := f.createErr("mkdir"); err != nil {
		return pathErr("mkdir", name, err)
	}
	ino := f.newInode(true, fs.ModeDir|perm&fs.ModePerm&^umask)
	d.liveDents[base] = ino
	f.issue(&op{kind: opCreate, dir: d, name: base, ino: ino})
	f.powerLoss()
	return nil
}

// MkdirAll is os.MkdirAll.
func (f *Disk) MkdirAll(name string, perm fs.FileMode) error {
	p, err := f.clean(name)
	if err != nil {
		return pathErr("mkdir", name, err)
	}
	cur := ""
	for _, part := range strings.Split(strings.TrimPrefix(p, "/"), "/") {
		if part == "" {
			continue
		}
		cur += "/" + part
		ino, err := f.lookup(cur)
		if err == nil {
			if !ino.dir {
				return pathErr("mkdir", f.outer(cur), syscall.ENOTDIR)
			}
			continue
		}
		if err := f.Mkdir(f.outer(cur), perm); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	return nil
}

// Remove is os.Remove.
func (f *Disk) Remove(name string) error {
	f.enter()
	p, err := f.clean(name)
	if err != nil {
		return pathErr("remove", name, err)
	}
	ino, err := f.lookup(p)
	if err != nil {
		return pathErr("remove", name, err)
	}
	if ino.dir && len(ino.liveDents) > 0 {
		return pathErr("remove", name, syscall.ENOTEMPTY)
	}
	d, base, err := f.parent(p)
	if err != nil {
		return pathErr("remove", name, err)
	}
	if f.metaError(faults.DiskErrorsMeta(), "meta", "remove") {
		return pathErr("remove", name, syscall.EIO)
	}
	delete(d.liveDents, base)
	f.issue(&op{kind: opRemove, dir: d, name: base, ino: ino})
	f.powerLoss()
	return nil
}

// RemoveAll is os.RemoveAll.
func (f *Disk) RemoveAll(name string) error {
	p, err := f.clean(name)
	if err != nil {
		return pathErr("removeall", name, err)
	}
	ino, err := f.lookup(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return pathErr("removeall", name, err)
	}
	if ino.dir {
		for _, child := range slices.Sorted(maps.Keys(ino.liveDents)) {
			if err := f.RemoveAll(f.outer(path.Join(p, child))); err != nil {
				return err
			}
		}
	}
	// Gone meanwhile (another goroutine removed it while this one waited
	// its turn): os.RemoveAll calls that done, never an error.
	if err := f.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Rename is os.Rename: atomic, replacing a file at newpath, and refusing
// a directory there (EEXIST), as os.Rename does on every platform.
func (f *Disk) Rename(oldpath, newpath string) error {
	f.enter()
	linkErr := func(err error) error { return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: err} }
	op1, err := f.clean(oldpath)
	if err != nil {
		return linkErr(err)
	}
	op2, err := f.clean(newpath)
	if err != nil {
		return linkErr(err)
	}
	// Both directories first, then the old name, as Linux (macOS looks
	// for the old name first).
	d1, b1, err := f.parent(op1)
	if err != nil {
		return linkErr(err)
	}
	d2, b2, err := f.parent(op2)
	if err != nil {
		return linkErr(err)
	}
	ino, err := f.lookup(op1)
	if err != nil {
		return linkErr(err)
	}
	if target, ok := d2.liveDents[b2]; ok {
		if target.dir {
			// os.Rename's rule, not rename(2)'s (which replaces an empty
			// directory): an existing directory as the new name is
			// refused, even the old name itself.
			return linkErr(syscall.EEXIST)
		}
		if target == ino {
			return nil
		}
		if ino.dir && strings.HasPrefix(op2+"/", op1+"/") {
			return linkErr(syscall.EINVAL) // into itself: Linux says so before it looks at what is there
		}
		if ino.dir {
			return linkErr(syscall.ENOTDIR)
		}
	}
	if ino.dir && strings.HasPrefix(op2+"/", op1+"/") {
		return linkErr(syscall.EINVAL)
	}
	if f.metaError(faults.DiskErrorsMeta(), "meta", "rename") {
		return linkErr(syscall.EIO)
	}
	delete(d1.liveDents, b1)
	d2.liveDents[b2] = ino
	f.issue(&op{kind: opRename, dir: d1, name: b1, dir2: d2, name2: b2, ino: ino})
	f.powerLoss()
	return nil
}

// Link is os.Link: newname becomes a second name for oldname's file (a
// hard link). Like a create, the new name is a directory change: durable
// once its directory is synced. The file's data is the same through
// either name, and lasts while any name does.
func (f *Disk) Link(oldname, newname string) error {
	f.enter()
	linkErr := func(err error) error { return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: err} }
	p1, err := f.clean(oldname)
	if err != nil {
		return linkErr(err)
	}
	p2, err := f.clean(newname)
	if err != nil {
		return linkErr(err)
	}
	ino, err := f.lookup(p1)
	if err != nil {
		return linkErr(err)
	}
	d, base, err := f.parent(p2)
	if err != nil {
		return linkErr(err)
	}
	if _, ok := d.liveDents[base]; ok {
		return linkErr(syscall.EEXIST)
	}
	if ino.dir {
		// Linux refuses hard links to directories, after it has looked
		// at the new name (macOS before).
		return linkErr(syscall.EPERM)
	}
	if f.room() == 0 {
		f.noSpace()
		return linkErr(syscall.ENOSPC)
	}
	if err := f.createErr("link"); err != nil {
		return linkErr(err)
	}
	d.liveDents[base] = ino
	d.modTime = f.now()
	f.issue(&op{kind: opCreate, dir: d, name: base, ino: ino})
	f.powerLoss()
	return nil
}

// Chmod is os.Chmod (dst.Chmoder): the permission bits and the setuid,
// setgid and sticky bits. Modes and times aren't crash-modelled: a change
// is durable at once.
func (f *Disk) Chmod(name string, mode fs.FileMode) error {
	f.enter()
	p, err := f.clean(name)
	if err != nil {
		return pathErr("chmod", name, err)
	}
	ino, err := f.lookup(p)
	if err != nil {
		return pathErr("chmod", name, err)
	}
	chmod(ino, mode)
	return nil
}

// chmodBits are the mode bits Chmod changes, as os's syscallMode keeps.
const chmodBits = fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky

func chmod(ino *inode, mode fs.FileMode) { ino.mode = ino.mode&^chmodBits | mode&chmodBits }

// Chtimes is os.Chtimes (dst.Chtimeser): a zero time leaves the
// modification time as it was; access times aren't kept.
func (f *Disk) Chtimes(name string, atime, mtime time.Time) error {
	f.enter()
	p, err := f.clean(name)
	if err != nil {
		return pathErr("chtimes", name, err)
	}
	ino, err := f.lookup(p)
	if err != nil {
		return pathErr("chtimes", name, err)
	}
	if !mtime.IsZero() {
		ino.modTime = mtime
	}
	return nil
}

// Truncate is os.Truncate (dst.Truncater): a truncate of the file's data,
// durable like one made through an open file.
func (f *Disk) Truncate(name string, size int64) error {
	f.enter()
	p, err := f.clean(name)
	if err != nil {
		return pathErr("truncate", name, err)
	}
	ino, err := f.lookup(p)
	if err != nil {
		return pathErr("truncate", name, err)
	}
	if ino.dir {
		return pathErr("truncate", name, syscall.EISDIR)
	}
	if size < 0 {
		return pathErr("truncate", name, syscall.EINVAL)
	}
	if tooBig(size, 0) {
		return pathErr("truncate", name, syscall.EFBIG)
	}
	if room := f.room(); room >= 0 && size-ino.space() > room {
		f.noSpace()
		return pathErr("truncate", name, syscall.ENOSPC)
	}
	ino.resize(size)
	ino.modTime = f.now()
	f.issue(&op{kind: opTruncate, ino: ino, size: size})
	f.powerLoss()
	return nil
}

// tempPrefix is os's prefixAndSuffix and joinPath: the parts of a
// temporary name around its unique part, under dir ("" is "tmp", made if
// missing).
func (f *Disk) tempPrefix(op, dir, pattern string) (prefix, suffix string, err error) {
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
	if strings.HasSuffix(dir, "/") {
		return dir + prefix, suffix, nil
	}
	return dir + "/" + prefix, suffix, nil
}

// nextTemp is the next unique part of a temporary name: a counter, so the
// same seed makes the same names.
func (f *Disk) nextTemp() string {
	f.temps++
	return fmt.Sprint(f.temps)
}

// MkdirTemp is os.MkdirTemp (dst.TempMaker).
func (f *Disk) MkdirTemp(dir, pattern string) (string, error) {
	prefix, suffix, err := f.tempPrefix("mkdirtemp", dir, pattern)
	if err != nil {
		return "", err
	}
	for try := 0; ; try++ {
		name := prefix + f.nextTemp() + suffix
		err := f.Mkdir(name, 0o700)
		if err == nil {
			return name, nil
		}
		if errors.Is(err, fs.ErrExist) && try < 10000 {
			continue
		}
		if errors.Is(err, fs.ErrNotExist) {
			if _, serr := f.Stat(dir); errors.Is(serr, fs.ErrNotExist) {
				return "", serr
			}
		}
		return "", err
	}
}

// CreateTemp is os.CreateTemp (dst.TempMaker).
func (f *Disk) CreateTemp(dir, pattern string) (dst.File, error) {
	prefix, suffix, err := f.tempPrefix("createtemp", dir, pattern)
	if err != nil {
		return nil, err
	}
	for try := 0; ; try++ {
		file, err := f.OpenFile(prefix+f.nextTemp()+suffix, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			if try < 10000 {
				continue
			}
			return nil, pathErr("createtemp", prefix+"*"+suffix, fs.ErrExist)
		}
		return file, err
	}
}

// Stat is os.Stat.
func (f *Disk) Stat(name string) (fs.FileInfo, error) {
	f.enter()
	p, err := f.clean(name)
	if err != nil {
		return nil, pathErr("stat", name, err)
	}
	ino, err := f.lookup(p)
	if err != nil {
		return nil, pathErr("stat", name, err)
	}
	if f.metaError(faults.DiskErrorsMeta(), "meta", "stat") {
		return nil, pathErr("stat", name, syscall.EIO)
	}
	return stat(path.Base(path.Clean(name)), ino), nil
}

// ReadDir is os.ReadDir: entries sorted by name.
func (f *Disk) ReadDir(name string) ([]fs.DirEntry, error) {
	f.enter()
	p, err := f.clean(name)
	if err != nil {
		return nil, pathErr("open", name, err)
	}
	ino, err := f.lookup(p)
	if err != nil {
		return nil, pathErr("open", name, err)
	}
	if !ino.dir {
		return nil, pathErr("readdirent", name, syscall.ENOTDIR)
	}
	if f.metaError(faults.DiskErrorsMeta(), "meta", "readdir") {
		return nil, pathErr("readdirent", name, syscall.EIO)
	}
	return dirEntries(ino), nil
}

func dirEntries(d *inode) []fs.DirEntry {
	var out []fs.DirEntry
	for _, n := range slices.Sorted(maps.Keys(d.liveDents)) {
		out = append(out, fs.FileInfoToDirEntry(stat(n, d.liveDents[n])))
	}
	return out
}

// info is a snapshot of an inode taken when the FileInfo is made, as
// os.Stat's is: what it says doesn't move with later writes or Chmod and
// Chtimes calls ([stat-is-snapshot]).
type info struct {
	name    string
	dir     bool
	size    int64
	mode    fs.FileMode
	modTime time.Time
}

func stat(name string, ino *inode) info {
	i := info{name: name, dir: ino.dir, mode: ino.mode, modTime: ino.modTime}
	if !ino.dir {
		i.size = int64(len(ino.live))
	}
	return i
}

func (i info) Name() string       { return i.name }
func (i info) Size() int64        { return i.size }
func (i info) Mode() fs.FileMode  { return i.mode }
func (i info) ModTime() time.Time { return i.modTime }
func (i info) IsDir() bool        { return i.dir }
func (i info) Sys() any           { return nil }

// ---- durability ----

// sync makes durable every pending operation that a Sync of x covers:
// those issued before it started ([sync-covers-before]). One issued
// while it takes its time (SyncLatency) isn't covered, as fsync(2)
// promises only the writes made before the call.
//
// With only, it is the sync inside a synchronous write ([o-sync]): of
// x's data it covers that write alone, with the rest of its pages, and
// the earlier truncates of x, whose size reading it back depends on
// (Linux: generic_write_sync calls vfs_fsync_range on the bytes written,
// and the page cache writes whole pages).
func (f *Disk) sync(x *inode, only *op) error {
	pages := only
	if only != nil && !f.strictFsync {
		ps := int64(f.pageSize())
		from, to := only.off/ps*ps, (only.off+int64(len(only.data))+ps-1)/ps*ps
		pages = &op{kind: opWrite, ino: x, off: from, data: slices.Clone(x.live[from:min(to, int64(len(x.live)))])}
	}
	f.powerLoss()
	upto := f.seq // what the Sync covers: the operations issued so far
	if f.opts.SyncLatency > 0 {
		mean := float64(f.opts.SyncLatency)
		d := time.Duration(min(f.rng.ExpFloat64()*mean, 10*mean))
		f.env.World().Sleep(d)
	}
	before := func(o *op) bool { return o.seq <= upto }
	failing := map[*op]bool{} // the file's unsynced writes as the Sync starts
	for _, o := range f.pending {
		if !x.dir && o.isData() && o.ino == x && before(o) && (only == nil || o == only) {
			failing[o] = true
		}
	}
	if len(failing) > 0 && f.ioError(faults.DiskErrorsFsync(), "sync") {
		// A writeback error: the file's unsynced writes are dropped from
		// the page cache's dirty set, never to be durable; not a write
		// that came while it failed (its EIOLatency), which the error's
		// writeback never saw ([fsync-error-forgets]).
		f.pending = slices.DeleteFunc(f.pending, func(o *op) bool { return failing[o] })
		return syscall.EIO
	}
	if x.dir && slices.ContainsFunc(f.pending, func(o *op) bool { return !o.isData() && o.touches(x) && before(o) }) &&
		f.metaError(faults.DiskErrorsDirFsync(), "dirsync", "directory sync") {
		return syscall.EIO // nothing made durable; the changes stay pending
	}
	last := -1
	for i, o := range f.pending {
		if o.touches(x) && before(o) {
			last = i
		}
	}
	unordered := x.dir && f.unordered
	var covered map[int]bool
	var movedTo []*inode
	if unordered {
		covered, movedTo = f.dirSyncCovers(x, last)
	}
	// What is above x: its name (a file's) and the creation of the
	// directories on its path that aren't durable yet ([fsync-keeps-path]).
	var path map[int]bool
	if !f.strictFsync && !f.opts.Ordered {
		path = f.pathOf(upto, append(movedTo, x)...)
	}
	var keep []*op
	for i, o := range f.pending {
		durable := false
		switch {
		case f.opts.Ordered:
			durable = true // a journal commit: everything issued so far
		case unordered:
			durable = covered[i] || path[i] // x's changes and, per name, what came before them
		case x.dir:
			durable = !o.isData() && i <= last || path[i] // the journal up to x's last change
		default:
			durable = o.isData() && o.ino == x && (only == nil || o == only || o.kind == opTruncate) || path[i]
		}
		if durable && before(o) {
			if o == only {
				o = pages
			}
			if only != nil && o.isData() && o.ino == x {
				keep = supersede(keep, o)
			}
			f.makeDurable(o)
		} else {
			keep = append(keep, o)
		}
	}
	f.pending = keep
	return nil
}

// supersede rewrites the writes of o's file still pending from before o,
// which is becoming durable without them: a crash applies them on top of
// it, and must not undo it. A write's bytes replace theirs where they
// overlap; a truncate cuts them at its size.
func supersede(pending []*op, o *op) []*op {
	for _, e := range pending {
		if e.kind != opWrite || e.ino != o.ino {
			continue
		}
		if o.kind == opTruncate {
			e.data = e.data[:max(0, min(int64(len(e.data)), o.size-e.off))]
		} else if from, to := max(e.off, o.off), min(e.off+int64(len(e.data)), o.off+int64(len(o.data))); from < to {
			copy(e.data[from-e.off:to-e.off], o.data[from-o.off:])
		}
	}
	// A write cut to nothing is gone: applying it would still grow the file.
	return slices.DeleteFunc(pending, func(e *op) bool { return e.kind == opWrite && len(e.data) == 0 })
}

// dirSyncCovers is what a Sync of directory x makes durable with
// disk.dirs-unordered, by index in f.pending: its changes up to its last one,
// every earlier change to a name any covered change touches (so each
// name's durable changes stay a prefix of its changes), and, for a
// covered removal of a directory, every earlier change in that directory:
// the moves and removals that emptied it ([removal-keeps-moves]). movedTo
// are the directories those moved names to.
func (f *Disk) dirSyncCovers(x *inode, last int) (covered map[int]bool, movedTo []*inode) {
	covered = map[int]bool{}
	names := map[dent]bool{}
	emptied := map[*inode]bool{}
	for i := last; i >= 0; i-- {
		o := f.pending[i]
		if o.isData() {
			continue
		}
		empties := emptied[o.dir] || emptied[o.dir2]
		if !empties && !o.touches(x) && !slices.ContainsFunc(o.dents(), func(d dent) bool { return names[d] }) {
			continue
		}
		covered[i] = true
		for _, d := range o.dents() {
			names[d] = true
		}
		if empties && o.kind == opRename {
			movedTo = append(movedTo, o.dir2)
		}
		if o.removesDir() {
			emptied[o.ino] = true
		}
	}
	return covered, movedTo
}

// pathOf is what a Sync makes durable above want (what it syncs, and the
// directories dirSyncCovers says names moved to), of the operations
// issued up to upto (the Sync's start), by index in f.pending: the
// changes that gave them their names (a create, a link, a rename) and
// those that made each directory on the way to them, as far up as one
// isn't durable yet; so that each name's durable changes stay a prefix of
// its changes, every earlier change to a name any of these touches, with
// what is above those; and, for a removal of a directory among them, every
// earlier change in that directory: without the move that emptied it a
// crash would take the moved file with the directory
// ([removal-keeps-moves]). Every file system the crash oracle ran on keeps
// at least the names and directories (tools/oracle/crash, workload nest):
// after fsync of a file in a directory made just before, neither the
// file's name nor the directory was ever lost.
func (f *Disk) pathOf(upto uint64, want ...*inode) map[int]bool {
	covered := map[int]bool{}
	wanted := map[*inode]bool{} // inodes whose names must be durable
	for _, x := range want {
		wanted[x] = true
	}
	names := map[dent]bool{}
	emptied := map[*inode]int{} // directory -> the index of its covered removal
	for changed := true; changed; {
		changed = false
		for i := len(f.pending) - 1; i >= 0; i-- {
			o := f.pending[i]
			if o.isData() || covered[i] || o.seq > upto {
				continue
			}
			gives := (o.kind == opCreate || o.kind == opRename) && wanted[o.ino]
			if !gives && !slices.ContainsFunc(o.dents(), func(d dent) bool { return names[d] || i < emptied[d.dir] }) {
				continue
			}
			covered[i], changed = true, true
			for _, d := range o.dents() {
				names[d] = true
				wanted[d.dir] = true
			}
			if o.removesDir() {
				emptied[o.ino] = i
			}
		}
	}
	return covered
}

func (f *Disk) makeDurable(o *op) {
	switch o.kind {
	case opWrite:
		o.ino.durable = writeAt(o.ino.durable, o.off, o.data)
	case opTruncate:
		o.ino.durable = truncate(o.ino.durable, o.size)
	case opCreate:
		o.dir.durableDents[o.name] = o.ino
	case opRemove:
		delete(o.dir.durableDents, o.name)
	case opRename:
		if o.dir.durableDents[o.name] == o.ino {
			delete(o.dir.durableDents, o.name)
		}
		o.dir2.durableDents[o.name2] = o.ino
	}
}

// describeLoss names what a power loss dropped, for the event log: per
// file, its lost writes and truncates and whether one tore; then the lost
// directory operations. Names are paths in the live tree (a file no longer
// linked anywhere shows as its inode). It draws nothing from the seed.
func (f *Disk) describeLoss(lostOps []*op, tornOp *op) string {
	paths := map[*inode]string{f.root: f.outer("/")}
	var walk func(d *inode, prefix string)
	walk = func(d *inode, prefix string) {
		for _, name := range slices.Sorted(maps.Keys(d.liveDents)) {
			c := d.liveDents[name]
			if _, ok := paths[c]; ok {
				continue
			}
			p := name
			if prefix != "" {
				p = prefix + "/" + name
			}
			paths[c] = p
			if c.dir {
				walk(c, p)
			}
		}
	}
	walk(f.root, strings.TrimPrefix(f.outer("/"), "."))
	path := func(x *inode) string {
		if p, ok := paths[x]; ok {
			return p
		}
		return fmt.Sprintf("(unlinked inode %d)", x.id)
	}
	in := func(d *inode, name string) string {
		if d == f.root {
			return name
		}
		return path(d) + "/" + name
	}
	type fileLoss struct {
		writes, truncates int
		torn              bool
	}
	byFile := map[*inode]*fileLoss{}
	var order []*inode
	var dirOps []string
	note := func(ino *inode) *fileLoss {
		if byFile[ino] == nil {
			byFile[ino] = &fileLoss{}
			order = append(order, ino)
		}
		return byFile[ino]
	}
	for _, o := range lostOps {
		switch o.kind {
		case opWrite:
			note(o.ino).writes++
		case opTruncate:
			note(o.ino).truncates++
		case opCreate:
			dirOps = append(dirOps, "create "+in(o.dir, o.name))
		case opRemove:
			dirOps = append(dirOps, "remove "+in(o.dir, o.name))
		case opRename:
			dirOps = append(dirOps, "rename "+in(o.dir, o.name)+" -> "+in(o.dir2, o.name2))
		}
	}
	if tornOp != nil {
		note(tornOp.ino).torn = true
	}
	var parts []string
	for _, ino := range order {
		l := byFile[ino]
		var what []string
		if l.writes > 0 {
			what = append(what, plural(l.writes, "write"))
		}
		if l.truncates > 0 {
			what = append(what, plural(l.truncates, "truncate"))
		}
		if l.torn {
			what = append(what, "one torn")
		}
		parts = append(parts, path(ino)+" ("+strings.Join(what, ", ")+")")
	}
	if len(dirOps) > 0 {
		parts = append(parts, "directory: "+strings.Join(dirOps, "; "))
	}
	return strings.Join(parts, "; ")
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// ProcessGone releases what process p held, as the kernel does when a
// process dies (a kill: the host stays up): its handles are stale, its
// locks free. The page cache survives: everything written stays visible
// and stays pending, unsynced writes included, so a later power loss
// (Crash) may still lose it.
func (f *Disk) ProcessGone(p string) {
	for h := range f.open {
		if h.owner == p {
			h.gone = true
			delete(f.open, h)
			f.forget(h)
		}
	}
	for ino, l := range f.locks {
		if l.owner == p {
			delete(f.locks, ino)
		}
	}
	f.env.Logf("disk %s kept its page cache (%s died): %d unsynced operations still pending", f.name, p, len(f.pending))
}

// Crash is a power loss: it empties the page cache, keeping a seeded,
// legal subset of the pending operations; every handle is stale, every
// lock free, and what wasn't durable may be lost.
func (f *Disk) Crash() {
	f.gen++
	for h := range f.open {
		f.forget(h)
	}
	f.open = nil
	f.locks = nil
	f.endStall() // a power loss resets the disk
	lost, holed, writebacks, reordered := 0, 0, 0, false
	// Whether a file with unsynced writes is written back out of order,
	// and how: both faults are asked either way, so neither moves the
	// other's draws.
	outOfOrder := func() (yes, anyOrder bool) {
		anyOrder = f.env.Happens(faults.DiskDataWriteback())
		return f.env.Happens(faults.DiskHoles()) || anyOrder, anyOrder
	}
	survive := func(o *op) { f.makeDurable(o) }
	var lostOps []*op // for the log: what was lost
	var tornOps []*op // the writes torn, one per file at most
	tear := func(o *op) {
		if o.kind != opWrite || len(o.data) < 2 {
			return
		}
		// Both faults are asked either way, so neither moves the other's
		// draws.
		pages, bytes := f.env.Happens(faults.DiskTorn()), f.env.Happens(faults.DiskTornBytes())
		var n int
		switch {
		case bytes:
			n = 1 + f.rng.IntN(len(o.data)-1) // a device that tears a block: any byte
		case pages:
			cuts := tornCuts(f.pageSize(), len(o.ino.durable), o.off, len(o.data))
			if len(cuts) == 0 {
				return // within one page, or all appended: whole or not at all
			}
			n = cuts[f.rng.IntN(len(cuts))]
		default:
			return
		}
		o.ino.durable = writeAt(o.ino.durable, o.off, o.data[:n])
		tornOps = append(tornOps, o)
	}
	// holes writes a file's unsynced writes (ops) back out of order: it
	// holds, page by page, base or what the writes would leave. That
	// replaces any tear of the file, and a write is lost exactly when
	// some byte of it, as the writes leave it, isn't on the disk
	// ([crash-lost-kinds]).
	holes := func(ino *inode, base []byte, ops []*op, anyOrder bool) (lostHere []*op) {
		full := slices.Clone(base)
		for _, o := range ops {
			full = writeAt(full, o.off, o.data)
		}
		if anyOrder {
			ino.durable = punchAny(f.writeback, f.pageSize(), base, full)
			writebacks++
		} else {
			ino.durable = f.punch(base, full)
		}
		holed++
		tornOps = slices.DeleteFunc(tornOps, func(o *op) bool { return o.ino == ino })
		for _, o := range ops {
			end := o.off + int64(len(o.data))
			if end > int64(len(ino.durable)) || !bytes.Equal(ino.durable[o.off:end], full[o.off:end]) {
				lostHere = append(lostHere, o)
			}
		}
		return lostHere
	}
	if f.opts.Ordered {
		// The content before this crash of each file with unsynced data,
		// for holes ([holes-ordered]).
		var holeFiles []*inode
		base := map[*inode][]byte{}
		{ // whether a file gets holes is decided below (faults.DiskHoles())
			for _, o := range f.pending {
				// By membership, not base[o.ino] == nil: a file never
				// synced has nil content, and was listed once per
				// write ([holes-once-per-file]).
				if _, ok := base[o.ino]; o.isData() && !ok {
					base[o.ino] = slices.Clone(o.ino.durable)
					holeFiles = append(holeFiles, o.ino)
				}
			}
		}
		k := f.rng.IntN(len(f.pending) + 1)
		for _, o := range f.pending[:k] {
			survive(o)
		}
		if k < len(f.pending) {
			tear(f.pending[k])
		}
		lostOps = slices.Clone(f.pending[k:])
		// One queue for directory changes and across files, but a file's
		// own unsynced pages may be written back in any order (ext4's
		// data=ordered orders data before the journal commit that names
		// it, not one file's pages among themselves): with holes, the file
		// holds, page by page, what it held before this crash or its
		// unsynced writes' content, whatever the queue's cut. Drawn after
		// the cut and the tear, from the holes stream, so holes change no
		// other draw ([holes-own-stream]).
		for _, ino := range holeFiles {
			var ops []*op
			for _, o := range f.pending {
				if o.isData() && o.ino == ino {
					ops = append(ops, o)
				}
			}
			if slices.ContainsFunc(ops, func(o *op) bool { return o.kind == opTruncate }) {
				continue
			}
			yes, anyOrder := outOfOrder()
			if !yes {
				continue
			}
			// The queue's cut no longer decides this file's writes: the
			// pages do.
			lostOps = slices.DeleteFunc(lostOps, func(o *op) bool { return o.isData() && o.ino == ino })
			lostHere := holes(ino, base[ino], ops, anyOrder)
			lostOps = append(lostOps, lostHere...)
		}
		lost = len(lostOps)
	} else {
		// Directory journal: a prefix.
		var meta []*op
		data := map[*inode][]*op{}
		var files []*inode
		for _, o := range f.pending {
			if o.isData() {
				if data[o.ino] == nil {
					files = append(files, o.ino)
				}
				data[o.ino] = append(data[o.ino], o)
			} else {
				meta = append(meta, o)
			}
		}
		k := f.rng.IntN(len(meta) + 1)
		if f.unordered {
			// Each change on its own, drawn from the dirs stream (the
			// prefix above is still drawn, so every other draw is what it
			// would be): per name a prefix, a rename on both names or
			// neither ([dirs-unordered]).
			// But a directory's removal isn't kept without what emptied it,
			// nor a change in a directory whose creation is lost: a file
			// moved there would be at neither name ([removal-keeps-moves]).
			dropped := map[dent]bool{}
			gone := map[*inode]bool{} // directories whose creation is dropped
			droppedAny := false
			for _, o := range meta {
				drop := o.removesDir() && len(o.ino.durableDents) > 0 || slices.ContainsFunc(o.dents(), func(d dent) bool { return dropped[d] || gone[d.dir] })
				if !drop && f.dirs.IntN(2) == 0 {
					survive(o)
					if droppedAny {
						reordered = true
					}
					continue
				}
				for _, d := range o.dents() {
					dropped[d] = true
				}
				if o.kind == opCreate && o.ino.dir {
					gone[o.ino] = true
				}
				droppedAny = true
				lost++
				lostOps = append(lostOps, o)
			}
		} else {
			for _, o := range meta[:k] {
				survive(o)
			}
			lost += len(meta) - k
			lostOps = append(lostOps, meta[k:]...)
		}
		// Each file's writes: an independent prefix, maybe torn; or, with
		// holes, page by page. The prefix and tear are drawn either way, so
		// holes change no other draw.
		for _, ino := range files {
			ops := data[ino]
			var base []byte // the durable content before this crash, for holes
			base = slices.Clone(ino.durable)
			k := f.rng.IntN(len(ops) + 1)
			for _, o := range ops[:k] {
				survive(o)
			}
			if k < len(ops) {
				tear(ops[k])
			}
			yes, anyOrder := false, false
			if !slices.ContainsFunc(ops, func(o *op) bool { return o.kind == opTruncate }) {
				yes, anyOrder = outOfOrder()
			}
			if yes {
				// The content the pending writes would leave: not the live
				// content, which also holds writes a failed fsync dropped
				// ([fsync-error-forgets]).
				lostHere := holes(ino, base, ops, anyOrder)
				lost, lostOps = lost+len(lostHere), append(lostOps, lostHere...)
				continue
			}
			lost += len(ops) - k
			lostOps = append(lostOps, ops[k:]...)
		}
	}
	torn := len(tornOps) > 0
	var tornOp *op
	if torn {
		tornOp = tornOps[len(tornOps)-1]
	}
	var lossLine string
	if f.env.Verbose() && (lost > 0 || torn) {
		lossLine = f.describeLoss(lostOps, tornOp) // names from the live tree, before it resets
	}
	f.pending = nil
	f.resetLive(f.root, map[*inode]bool{})
	var dirsNote string
	if f.unordered {
		dirsNote = fmt.Sprintf(", directory changes out of order=%v", reordered)
	}
	f.env.Logf("disk %s crashed: %d unsynced operations lost, torn=%v, files with holes=%d%s", f.name, lost, torn, holed, dirsNote)
	if lossLine != "" {
		f.env.Logf("disk %s lost: %s", f.name, lossLine)
	}
	if lost > 0 || torn {
		f.env.Mark("disk lost unsynced writes")
		if torn {
			f.env.Mark("disk tore a write")
		}
		if f.onCrashLoss != nil {
			f.onCrashLoss(lost, torn)
		}
	}
	var kinds [opRename + 1]bool
	for _, o := range lostOps {
		kinds[o.kind] = true
	}
	for k, ok := range kinds {
		if ok {
			f.env.Mark("a crash lost an unsynced " + opKind(k).String())
			if f.onCrashLost != nil {
				f.onCrashLost(opKind(k).String())
			}
		}
	}
	if holed > 0 {
		f.env.Mark("disk wrote a file back out of order (holes)")
		if writebacks > 0 {
			f.env.Mark("disk wrote a file back with its size ahead of its data (data=writeback)")
		}
		if f.onHoles != nil {
			f.onHoles()
		}
	}
	if reordered {
		f.env.Mark("disk kept a directory change without an earlier one")
		if f.onDirsUnordered != nil {
			f.onDirsUnordered()
		}
	}
}

// tornCuts lists how many bytes of a write of n bytes at off, to a file
// of size bytes, a file system may leave when a crash tears it
// (disk.torn): of the part that overwrites what the file had, a prefix
// cut at a page boundary, or all of that part when the write goes on
// past the file's end; never part of what it appends ([torn-at-pages]).
func tornCuts(page, size int, off int64, n int) []int {
	end := min(int(off)+n, size) // where the overwritten part ends
	var cuts []int
	for b := (int(off)/page + 1) * page; b < end; b += page {
		cuts = append(cuts, b-int(off))
	}
	if end > int(off) && end < int(off)+n {
		cuts = append(cuts, end-int(off))
	}
	return cuts
}

func (f *Disk) pageSize() int {
	if f.opts.PageSize > 0 {
		return f.opts.PageSize
	}
	return 4096
}

// punch is a file written back out of order by a file system that puts
// data on the disk before the size that covers it (ext4's data=ordered,
// XFS): each page of what was durable holds its durable content or its
// written one, independently, and the range the writes added past the
// durable size is there up to a cut, at the durable size, a page
// boundary past it or the written size; all drawn from the holes
// stream. So no appended page is missing before one that is there, and
// the size never runs past the data.
func (f *Disk) punch(durable, written []byte) []byte {
	ps := f.pageSize()
	cuts := []int{len(durable)}
	for b := (len(durable)/ps + 1) * ps; b < len(written); b += ps {
		cuts = append(cuts, b)
	}
	if len(written) > len(durable) {
		cuts = append(cuts, len(written))
	}
	out := slices.Clone(written[:cuts[f.holes.IntN(len(cuts))]])
	for off := 0; off < len(durable); off += ps {
		if f.holes.IntN(2) == 0 {
			copy(out[off:], durable[off:min(off+ps, len(durable))])
		}
	}
	return out
}

// punchAny is a file written back out of order by a file system that
// doesn't order data before the size (ext4's data=writeback, ext2; the
// disk.data-writeback fault): its size is the durable one or the written
// one, and each page holds the written content or the durable content
// (zeros past either's end), drawn independently from r. So a page the
// writes added may read as zeros inside the size, before or after one
// that holds its data.
func punchAny(r *rand.Rand, ps int, durable, written []byte) []byte {
	size := len(durable)
	if r.IntN(2) == 0 {
		size = len(written)
	}
	out := make([]byte, size)
	for off := 0; off < size; off += ps {
		src := durable
		if r.IntN(2) == 0 {
			src = written
		}
		if off < len(src) {
			copy(out[off:min(off+ps, size)], src[off:min(off+ps, len(src))])
		}
	}
	return out
}

// named reports whether the directory d is still in the tree (a
// directory has one name, so one walk finds it).
func (f *Disk) named(d *inode) bool {
	var in func(at *inode) bool
	in = func(at *inode) bool {
		if at == d {
			return true
		}
		for _, c := range at.liveDents {
			if c.dir && in(c) {
				return true
			}
		}
		return false
	}
	return in(f.root)
}

// resetLive makes the live tree the durable one.
func (f *Disk) resetLive(d *inode, seen map[*inode]bool) {
	if seen[d] {
		return
	}
	seen[d] = true
	if d.dir {
		d.liveDents = maps.Clone(d.durableDents)
		for _, n := range slices.Sorted(maps.Keys(d.liveDents)) {
			f.resetLive(d.liveDents[n], seen)
		}
	} else {
		d.live = slices.Clone(d.durable)
	}
}

func writeAt(b []byte, off int64, p []byte) []byte {
	if end := off + int64(len(p)); end > int64(len(b)) {
		b = append(b, make([]byte, end-int64(len(b)))...)
	}
	copy(b[off:], p)
	return b
}

func truncate(b []byte, size int64) []byte {
	if size <= int64(len(b)) {
		return b[:size:size]
	}
	return append(b, make([]byte, size-int64(len(b)))...)
}

// ---- file handles ----

type file struct {
	fs       *Disk
	ino      *inode
	name     string
	flag     int
	gen      int
	owner    string // the process that opened it
	gone     bool   // its process died (ProcessGone)
	off      int64
	closed   bool
	dirPos   int
	dirOrder []fs.DirEntry
}

func (h *file) check(opName string) error {
	if h.closed {
		return pathErr(opName, h.name, fs.ErrClosed)
	}
	if h.gen != h.fs.gen || h.gone {
		// Only a goroutine outliving its process could hold it: the
		// process's own never run again. Shared Go memory (a package
		// variable kept across a restart, a handle passed to another
		// process) is a simulation artifact: the real handle died with
		// the process ([after-kill-fails]).
		how := "power loss"
		if h.gone {
			how = "death"
		}
		h.fs.env.Misuse(fmt.Sprintf("%s on %s, a handle of %s, used after that process's %s (kept in memory across it?)", opName, h.name, h.owner, how))
		return pathErr(opName, h.name, ErrStale)
	}
	return nil
}

func (h *file) Name() string { return h.name }

func (h *file) Read(p []byte) (int, error) {
	h.fs.enter()
	if err := h.check("read"); err != nil {
		return 0, err
	}
	if h.ino.dir {
		return 0, pathErr("read", h.name, syscall.EISDIR)
	}
	if h.flag&(os.O_WRONLY) != 0 {
		return 0, pathErr("read", h.name, syscall.EBADF)
	}
	if len(p) > 0 && h.fs.ioError(faults.DiskErrorsRead(), "read") {
		return 0, pathErr("read", h.name, syscall.EIO)
	}
	if h.off >= int64(len(h.ino.live)) {
		if len(p) == 0 {
			return 0, nil
		}
		return 0, io.EOF
	}
	n := copy(p, h.ino.live[h.off:])
	h.off += int64(n)
	return n, nil
}

func (h *file) ReadAt(p []byte, off int64) (int, error) {
	h.fs.enter()
	if err := h.check("read"); err != nil {
		return 0, err
	}
	if off < 0 {
		return 0, pathErr("readat", h.name, errors.New("negative offset"))
	}
	if h.ino.dir { // as Read: what pread(2) says ([behaves-like-os])
		return 0, pathErr("read", h.name, syscall.EISDIR)
	}
	if h.flag&(os.O_WRONLY) != 0 {
		return 0, pathErr("read", h.name, syscall.EBADF)
	}
	if len(p) > 0 && h.fs.ioError(faults.DiskErrorsRead(), "read") {
		return 0, pathErr("read", h.name, syscall.EIO)
	}
	if off >= int64(len(h.ino.live)) {
		return 0, io.EOF
	}
	n := copy(p, h.ino.live[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (h *file) Write(p []byte) (int, error) {
	n, _, err := h.writeAt(p, atHandle, "write")
	return n, err
}

// atHandle, as writeAt's offset, is a Write's: the handle's offset, or
// with O_APPEND the end of the file, both taken when the write happens.
const atHandle = -1

func (h *file) WriteAt(p []byte, off int64) (int, error) {
	if h.flag&os.O_APPEND != 0 {
		return 0, errors.New("os: invalid use of WriteAt on file opened with O_APPEND")
	}
	if off < 0 { // as os, before any I/O ([behaves-like-os])
		h.fs.enter()
		if err := h.check("write"); err != nil {
			return 0, err
		}
		return 0, pathErr("writeat", h.name, errors.New("negative offset"))
	}
	n, _, err := h.writeAt(p, off, "write")
	return n, err
}

// writeAt writes p at off (atHandle: a Write's offset, moved by what it
// wrote). It returns what the call returns, and how many bytes it wrote:
// they differ only when an O_SYNC or O_DSYNC write's Sync fails, which
// fails the call (0 and EIO) though the bytes were written and the
// offset moved, as on Linux (the write, then generic_write_sync).
//
// A write is one step: nothing that can yield (the disk's stall, an
// error's latency, an O_SYNC write's fsync) comes between reading the
// file's state (its end, the handle's offset) and writing it, and the
// handle's offset moves before anything after it yields. Two Writes
// through O_APPEND handles never land at one offset, nor two Writes on
// one handle, as on Linux, where the inode lock and the file's offset
// serialise them ([append-is-atomic]).
func (h *file) writeAt(p []byte, off int64, opName string) (int, int, error) {
	h.fs.enter()
	if err := h.check(opName); err != nil {
		return 0, 0, err
	}
	if h.flag&(os.O_WRONLY|os.O_RDWR) == 0 {
		return 0, 0, pathErr(opName, h.name, syscall.EBADF)
	}
	if len(p) == 0 {
		return 0, 0, nil
	}
	if h.fs.ioError(faults.DiskErrorsWrite(), "write") {
		return 0, 0, pathErr(opName, h.name, syscall.EIO)
	}
	isWrite := off == atHandle
	if isWrite {
		off = h.off
		if h.flag&os.O_APPEND != 0 {
			off = int64(len(h.ino.live))
		}
	}
	if tooBig(off, int64(len(p))) {
		return 0, 0, pathErr(opName, h.name, syscall.EFBIG)
	}
	n := len(p)
	if room := h.fs.room(); room >= 0 {
		// Bytes past the end (and any hole before them) need space,
		// unless it is reserved.
		if grow := off + int64(len(p)) - h.ino.space(); grow > room {
			n = max(0, len(p)-int(grow-room))
		}
	}
	if n > 0 {
		data := slices.Clone(p[:n])
		h.ino.live = writeAt(h.ino.live, off, data)
		h.ino.modTime = h.fs.now()
		if isWrite {
			h.off = off + int64(n) // a short write moves the offset by what it wrote, as os does
		}
		w := &op{kind: opWrite, ino: h.ino, off: off, data: data}
		h.fs.issue(w)
		h.fs.powerLoss()
		if h.flag&syncFlags != 0 {
			// O_SYNC, O_DSYNC: the write is durable when it returns. A
			// power loss can land inside, before (sync's own point).
			if err := h.fs.sync(h.ino, w); err != nil {
				return 0, n, pathErr(opName, h.name, err)
			}
		}
	}
	if n < len(p) {
		h.fs.noSpace()
		return n, n, pathErr(opName, h.name, syscall.ENOSPC)
	}
	return n, n, nil
}

func (h *file) Seek(offset int64, whence int) (int64, error) {
	if err := h.check("seek"); err != nil {
		return 0, err
	}
	var base int64
	switch whence {
	case io.SeekCurrent:
		base = h.off
	case io.SeekEnd:
		base = int64(len(h.ino.live))
	}
	if base+offset < 0 {
		return 0, pathErr("seek", h.name, syscall.EINVAL)
	}
	h.off = base + offset
	return h.off, nil
}

func (h *file) Truncate(size int64) error {
	h.fs.enter()
	if err := h.check("truncate"); err != nil {
		return err
	}
	if h.flag&(os.O_WRONLY|os.O_RDWR) == 0 || size < 0 { // ftruncate(2): EINVAL
		return pathErr("truncate", h.name, syscall.EINVAL)
	}
	if tooBig(size, 0) {
		return pathErr("truncate", h.name, syscall.EFBIG)
	}
	if room := h.fs.room(); room >= 0 && size-h.ino.space() > room {
		h.fs.noSpace()
		return pathErr("truncate", h.name, syscall.ENOSPC)
	}
	h.ino.resize(size)
	h.ino.modTime = h.fs.now()
	h.fs.issue(&op{kind: opTruncate, ino: h.ino, size: size})
	h.fs.powerLoss()
	return nil
}

// Chmod is (*os.File).Chmod.
func (h *file) Chmod(mode fs.FileMode) error {
	h.fs.enter()
	if err := h.check("chmod"); err != nil {
		return err
	}
	chmod(h.ino, mode)
	return nil
}

func (h *file) Sync() error {
	h.fs.enter()
	if err := h.check("sync"); err != nil {
		return err
	}
	if err := h.fs.sync(h.ino, nil); err != nil {
		return pathErr("sync", h.name, err)
	}
	return nil
}

func (h *file) Stat() (fs.FileInfo, error) {
	if err := h.check("stat"); err != nil {
		return nil, err
	}
	return stat(path.Base(h.name), h.ino), nil
}

func (h *file) ReadDir(n int) ([]fs.DirEntry, error) {
	h.fs.enter()
	if err := h.check("readdirent"); err != nil {
		return nil, err
	}
	if !h.ino.dir {
		return nil, pathErr("readdirent", h.name, syscall.ENOTDIR)
	}
	if h.fs.metaError(faults.DiskErrorsMeta(), "meta", "readdir") {
		return nil, pathErr("readdirent", h.name, syscall.EIO)
	}
	if !h.fs.named(h.ino) {
		// A handle of a directory since removed: Linux's getdents fails.
		return nil, pathErr("readdirent", h.name, syscall.ENOENT)
	}
	if h.dirOrder == nil {
		// Directory order is unspecified; make it seeded-random so code
		// that relies on it fails in simulation (os.ReadDir sorts).
		h.dirOrder = dirEntries(h.ino)
		h.fs.rng.Shuffle(len(h.dirOrder), func(i, j int) {
			h.dirOrder[i], h.dirOrder[j] = h.dirOrder[j], h.dirOrder[i]
		})
	}
	all := h.dirOrder
	rest := all[min(h.dirPos, len(all)):]
	if n <= 0 {
		h.dirPos = len(all)
		return rest, nil
	}
	if len(rest) == 0 {
		return nil, io.EOF
	}
	rest = rest[:min(n, len(rest))]
	h.dirPos += len(rest)
	return rest, nil
}

func (h *file) Close() error {
	if h.closed {
		return pathErr("close", h.name, fs.ErrClosed)
	}
	h.closed = true
	delete(h.fs.open, h)
	h.fs.forget(h)
	if h.fs.metaError(faults.DiskErrorsClose(), "close", "close") {
		return pathErr("close", h.name, syscall.EIO) // closed anyway, as close(2)
	}
	return nil
}

// StopFaults lifts a full disk's cap and ends a stall at once
// ([stop-faults-ends-stall]; the runner's recovery phase; the runner
// itself stops the per-call faults, power loss inside I/O calls and
// injected errors, as the fault phase ends). Crashes the runner still
// causes keep their usual effect.
func (f *Disk) StopFaults() {
	if n := len(f.fulls); n > 0 && f.fulls[n-1].Open {
		f.fulls[n-1].To, f.fulls[n-1].Open = f.env.Elapsed(), false
	}
	f.full = false
	f.endStall()
}

// endStall ends a stall now (a power loss, StopFaults): operations
// blocked by it go on, and its span on the timeline ends here.
func (f *Disk) endStall() {
	if f.stallUntil > f.env.Elapsed() && f.stallWake != nil {
		f.stallWake.Broadcast()
	}
	f.stallUntil = 0
	if n := len(f.stalls); n > 0 && f.stalls[n-1].To > f.env.Elapsed() {
		f.stalls[n-1].To = f.env.Elapsed()
	}
}

// lockRec is a LockFile lock: which, and the process holding it.
type lockRec struct {
	id    int
	owner string
}

// LockFile is dst.LockFile on the simulated disk: an exclusive lock per
// file (inode), held until unlock, a power loss, or its process's death.
func (f *Disk) LockFile(name string) (func() error, error) {
	h, err := f.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	ino := h.(*file).ino
	h.Close()
	if f.locks == nil {
		f.locks = map[*inode]lockRec{}
	}
	if _, held := f.locks[ino]; held {
		return nil, &fs.PathError{Op: "flock", Path: name, Err: dst.ErrLocked}
	}
	f.lockN++
	id, gen := f.lockN, f.gen
	f.locks[ino] = lockRec{id, f.env.Caller()}
	return func() error {
		if gen == f.gen && f.locks[ino].id == id {
			delete(f.locks, ino)
		}
		return nil
	}, nil
}

// forget notes, weakly, a handle that left open, for Release.
func (f *Disk) forget(h *file) {
	if len(f.gone) >= f.goneAt {
		f.gone = slices.DeleteFunc(f.gone, func(w weak.Pointer[file]) bool { return w.Value() == nil })
		f.goneAt = max(64, 2*len(f.gone))
	}
	f.gone = append(f.gone, weak.Make(h))
}

// Release empties the disk once the run's Result is complete
// (device.Releaser): its trees, pending operations, locks and open
// handles' table go, and with them the file contents a parked
// goroutine's World kept alive ([released-runs-hollow]). What stays is an
// empty disk and closed handles: a goroutine the World didn't start may
// still use them, and gets fs.ErrClosed or fs.ErrNotExist
// ([late-callers-survive]).
//
// It hollows what it can reach in place, not only the roots: a parked
// goroutine's frame may hold a handle, and through it an inode and its
// bytes, so every inode (in the live and durable trees, in a pending
// operation, or open, unlinked or not) loses its contents, every pending
// operation its data, and every handle its directory listing.
func (f *Disk) Release() {
	seen := map[*inode]bool{}
	var hollow func(n *inode)
	hollow = func(n *inode) {
		if n == nil || seen[n] {
			return
		}
		seen[n] = true
		live, durable := n.liveDents, n.durableDents
		n.live, n.durable = nil, nil
		if n.dir { // never nil: an outside goroutine may be creating a file in it now
			n.liveDents, n.durableDents = map[string]*inode{}, map[string]*inode{}
		}
		for _, c := range live {
			hollow(c)
		}
		for _, c := range durable {
			hollow(c)
		}
	}
	hollow(f.root)
	for _, o := range f.pending {
		hollow(o.ino)
		hollow(o.dir)
		hollow(o.dir2)
		o.data = nil
	}
	for h := range f.open {
		hollow(h.ino)
		h.dirOrder, h.closed = nil, true
	}
	for _, w := range f.gone {
		if h := w.Value(); h != nil {
			hollow(h.ino)
			h.dirOrder = nil
		}
	}
	f.gone = nil
	f.root, f.pending, f.locks, f.open = &inode{dir: true, liveDents: map[string]*inode{}, durableDents: map[string]*inode{}}, nil, nil, map[*file]struct{}{}
	f.stalls, f.fulls, f.stallWake, f.stallUntil = nil, nil, nil, 0
	f.onCrashLoss, f.onCrashLost, f.onHoles, f.onDirsUnordered = nil, nil, nil, nil
}

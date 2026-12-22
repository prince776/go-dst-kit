package simdisk_test

import (
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// onDisk runs fn on one machine's simulated disk; powerLoss crashes the
// machine (power loss) and restarts it.
func onDisk(t *testing.T, seed uint64, opts testOpts, fn func(fsys dst.FS, disk *simworld.Machine, powerLoss func(), check func(bool, string, ...any))) {
	t.Helper()
	sim := newSim(seed, opts)
	disk := sim.AddMachine("disk", simworld.MachineOptions{Disk: opts.disk()})
	var failure error
	check := func(cond bool, format string, args ...any) {
		if !cond && failure == nil {
			failure = fmt.Errorf(format, args...)
		}
	}
	powerLoss := func() { disk.Crash(); disk.PowerOn() }
	res := sim.Run(func(*dst.World) { fn(disk.World.FS(), disk, powerLoss, check) })
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if failure != nil {
		t.Fatalf("seed %d: %v", seed, failure)
	}
}

func readAll(fsys dst.FS, name string) string {
	b, err := dst.ReadFile(fsys, name)
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return string(b)
}

// Verifies: [full-stays-full], [fill-stall-report] (Fill)
// Fails if: after Fill a write grows the disk, writes other than exactly
// the bytes that fit, or fails without ENOSPC; a create succeeds with no
// byte free, or fails once space was freed; freed space can't be written;
// data written before is lost; or StopFaults leaves the cap. The negative:
// before Fill, and after StopFaults, the same writes succeed whole.
func TestFullStaysFull(t *testing.T) {
	onDisk(t, 1, testOpts{}, func(fsys dst.FS, disk *simworld.Machine, powerLoss func(), check func(bool, string, ...any)) {
		a, err := fsys.OpenFile("a", os.O_CREATE|os.O_RDWR, 0o644)
		check(err == nil, "create a: %v", err)
		_, err = a.Write([]byte(strings.Repeat("a", 100)))
		check(err == nil, "write before Fill: %v", err)
		check(a.Sync() == nil, "sync")
		check(dst.SyncDir(fsys, ".") == nil, "sync dir")

		check(disk.SimDisk(0).Fill(), "Fill on a disk not full reported nothing done")
		check(!disk.SimDisk(0).Fill(), "Fill on a full disk reported something done ([fill-stall-report])")
		n, err := a.Write([]byte("more"))
		check(n == 0 && errors.Is(err, syscall.ENOSPC), "append to a full disk: %d, %v; want 0, ENOSPC", n, err)
		n, err = a.WriteAt([]byte(strings.Repeat("A", 50)), 0)
		check(n == 50 && err == nil, "overwrite inside the file on a full disk: %d, %v; want 50, nil", n, err)
		_, err = fsys.OpenFile("b", os.O_CREATE|os.O_RDWR, 0o644)
		check(errors.Is(err, syscall.ENOSPC), "create on a full disk: %v, want ENOSPC", err)
		check(errors.Is(fsys.Mkdir("d", 0o755), syscall.ENOSPC), "mkdir on a full disk: want ENOSPC")

		// Truncating frees 40 bytes: a 50-byte append writes exactly 40.
		check(a.Truncate(60) == nil, "truncate")
		n, err = a.WriteAt([]byte(strings.Repeat("x", 50)), 60)
		check(n == 40 && errors.Is(err, syscall.ENOSPC), "append after freeing 40 bytes: %d, %v; want 40, ENOSPC", n, err)
		check(readAll(fsys, "a") == strings.Repeat("A", 50)+strings.Repeat("a", 10)+strings.Repeat("x", 40),
			"a holds %q after the short write", readAll(fsys, "a"))

		// Removing a frees everything: a new file takes the space again.
		a.Close()
		check(fsys.Remove("a") == nil, "remove a")
		b, err := fsys.OpenFile("b", os.O_CREATE|os.O_RDWR, 0o644)
		check(err == nil, "create after freeing space: %v", err)
		n, err = b.Write([]byte(strings.Repeat("b", 100)))
		check(n == 100 && err == nil, "write into freed space: %d, %v", n, err)
		n, err = b.Write([]byte("b"))
		check(n == 0 && errors.Is(err, syscall.ENOSPC), "one byte past the cap: %d, %v", n, err)

		// Nothing already written was lost: b survives a power loss once synced.
		check(b.Sync() == nil && dst.SyncDir(fsys, ".") == nil, "sync b")
		disk.SimDisk(0).StopFaults()
		n, err = b.Write([]byte("after"))
		check(n == 5 && err == nil, "after StopFaults: %d, %v; want the cap lifted", n, err)
	})
}

// Verifies: [fsync-error-forgets]
// Fails if: after a Sync fails with EIO, the file's unsynced writes
// survive a power loss, aren't readable before it, or the next Sync fails
// too; another file's writes are lost with it; or a Sync that succeeded
// loses data. Over many seeds both outcomes must occur (non-vacuous), and
// a retried Sync must succeed while the data is still lost (the trap the
// law exists for). Half the seeds write the files back with holes, after
// a further unsynced write: the dropped data must not come back through
// a page the later write touched.
func TestFsyncErrorForgets(t *testing.T) {
	failed, kept, retriedLost := 0, 0, 0
	for seed := range uint64(200) {
		holes := seed%2 == 1
		opts := testOpts{SyncErrProb: 0.5}
		if holes {
			opts.HoleProb = 1
		}
		onDisk(t, seed, opts, func(fsys dst.FS, disk *simworld.Machine, powerLoss func(), check func(bool, string, ...any)) {
			files := []string{"a", "b"}
			synced := map[string]bool{}
			for _, name := range files {
				f, err := fsys.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o644)
				check(err == nil, "create %s: %v", name, err)
				_, err = f.Write([]byte(name + "-data"))
				check(err == nil, "write %s: %v", name, err)
				f.Close()
			}
			check(dst.SyncDir(fsys, ".") == nil, "directory syncs don't fail")
			for _, name := range files {
				f, _ := fsys.OpenFile(name, os.O_RDWR, 0)
				err := f.Sync()
				switch {
				case err == nil:
					synced[name] = true
				case errors.Is(err, syscall.EIO):
					failed++
					check(readAll(fsys, name) == name+"-data", "%s isn't readable after its failed Sync: %q", name, readAll(fsys, name))
					check(f.Sync() == nil, "the Sync after a failed one failed too")
					if holes {
						_, err := f.Write([]byte("-more")) // unsynced, on the same page
						check(err == nil, "write %s: %v", name, err)
					}
				default:
					check(false, "sync %s: %v", name, err)
				}
				f.Close()
			}
			powerLoss()
			for _, name := range files {
				got := readAll(fsys, name)
				if synced[name] {
					kept++
					check(got == name+"-data", "%s's Sync succeeded but a power loss left %q", name, got)
				} else {
					retriedLost++
					check(!strings.Contains(got, name+"-data") && strings.Trim(strings.TrimSuffix(got, "-more"), "\x00") == "",
						"%s's Sync failed (then a retry succeeded) but its writes survived a power loss: %q", name, got)
				}
			}
		})
	}
	if failed == 0 || kept == 0 || retriedLost == 0 {
		t.Fatalf("vacuous: %d failed syncs, %d files kept, %d lost after a retried sync", failed, kept, retriedLost)
	}
	t.Logf("200 seeds: %d failed syncs, %d files kept by a good sync, %d lost though a retried sync succeeded", failed, kept, retriedLost)
}

// Verifies: [io-error-does-nothing]
// Fails if: a Write or Read failing with EIO transfers bytes or moves the
// offset: retrying each until it succeeds must give exactly the bytes
// written, in order. Errors must happen (non-vacuous), and be EIO.
func TestIOErrorDoesNothing(t *testing.T) {
	werr, rerr := 0, 0
	for seed := range uint64(50) {
		onDisk(t, seed, testOpts{WriteErrProb: 0.3, ReadErrProb: 0.3}, func(fsys dst.FS, _ *simworld.Machine, _ func(), check func(bool, string, ...any)) {
			f, err := fsys.OpenFile("f", os.O_CREATE|os.O_RDWR, 0o644)
			check(err == nil, "create: %v", err)
			var want strings.Builder
			for i := range 20 {
				chunk := fmt.Sprintf("chunk%02d;", i)
				want.WriteString(chunk)
				for {
					n, err := f.Write([]byte(chunk))
					if err == nil {
						check(n == len(chunk), "write %d of %d", n, len(chunk))
						break
					}
					check(n == 0 && errors.Is(err, syscall.EIO), "a failed write: %d, %v; want 0, EIO", n, err)
					werr++
				}
			}
			_, err = f.Seek(0, io.SeekStart)
			check(err == nil, "seek: %v", err)
			var got []byte
			buf := make([]byte, 5)
			for {
				n, err := f.Read(buf)
				if errors.Is(err, syscall.EIO) {
					check(n == 0, "a failed read returned %d bytes", n)
					rerr++
					continue
				}
				got = append(got, buf[:n]...)
				if err == io.EOF {
					break
				}
				check(err == nil, "read: %v", err)
			}
			check(string(got) == want.String(), "retrying failed writes and reads gave %q, want %q", got, want.String())
		})
	}
	if werr == 0 || rerr == 0 {
		t.Fatalf("vacuous: %d write errors, %d read errors", werr, rerr)
	}
	t.Logf("50 seeds: %d write errors and %d read errors retried", werr, rerr)
}

// TestPowerLossNamesFiles: the event log line after a power loss names
// each file that lost or tore writes, and the directory operations lost,
// by path; it names nothing that was synced. Fails if the line is missing,
// names a synced file, or misses a lost one. Not a law: a debugging aid
// (finding where a crash cut is the first question after a failure).
func TestPowerLossNamesFiles(t *testing.T) {
	var lines []string
	sim := simworld.New(simworld.Options{Seed: 1, Faults: mix(testOpts{TornWriteProb: 1}), Logf: func(format string, args ...any) {
		lines = append(lines, fmt.Sprintf(format, args...))
	}})
	disk := sim.AddMachine("disk", simworld.MachineOptions{})
	res := sim.Run(func(*dst.World) {
		fsys := disk.World.FS()
		fsys.MkdirAll("d", 0o755)
		dst.SyncDir(fsys, ".")
		synced, _ := fsys.OpenFile("d/synced", os.O_CREATE|os.O_RDWR, 0o644)
		synced.Write([]byte("kept"))
		synced.Sync()
		dst.SyncDir(fsys, "d")
		// Unsynced: writes to two files, and a create.
		synced.Write([]byte(strings.Repeat("x", 10)))
		other, _ := fsys.OpenFile("d/new", os.O_CREATE|os.O_RDWR, 0o644)
		other.Write([]byte(strings.Repeat("y", 10)))
		disk.Crash()
		disk.PowerOn()
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	var lost string
	for _, l := range lines {
		if strings.Contains(l, "disk disk/root lost:") {
			lost = l
		}
	}
	if lost == "" {
		t.Fatalf("no line naming what the power loss dropped; log:\n%s", strings.Join(lines, "\n"))
	}
	for _, want := range []string{"d/synced (", "create d/new"} {
		if !strings.Contains(lost, want) {
			t.Errorf("the loss line doesn't name %q: %s", want, lost)
		}
	}
	t.Logf("%s", lost)
}

// Verifies: [meta-error-does-nothing]
// Fails if: a create, Mkdir, Link, Rename or Remove that fails (EIO, or
// ENOSPC for a create or Link with space free) changes the live tree, or
// its change shows up after a power loss; a failed directory Sync made a
// change durable, or a succeeded one didn't; a failed Close leaves the
// handle usable; a failed Stat or ReadDir returns something. Against
// vacuity, every kind of error happens over the seeds, and some failed
// directory Sync's change is lost to a power loss.
func TestMetaErrorDoesNothing(t *testing.T) {
	opts := testOpts{MetaErrProb: 0.4, MetaNoSpaceProb: 0.2, DirSyncErrProb: 0.5, CloseErrProb: 0.5}
	count := map[string]int{}
	isInjected := func(err error) bool { return errors.Is(err, syscall.EIO) || errors.Is(err, syscall.ENOSPC) }
	for seed := range uint64(200) {
		onDisk(t, seed, opts, func(fsys dst.FS, _ *simworld.Machine, powerLoss func(), check func(bool, string, ...any)) {
			retry := func(what string, op func() error) {
				for i := 0; ; i++ {
					err := op()
					if err == nil {
						return
					}
					check(isInjected(err) && i < 1000, "%s: %v", what, err)
					if !isInjected(err) || i >= 1000 {
						return
					}
				}
			}
			exists := func(name string) bool { _, err := dst.ReadFile(fsys, name); return err == nil }
			dirExists := func(name string) bool { // open has no injected errors
				f, err := fsys.OpenFile(name, os.O_RDONLY, 0)
				if err == nil {
					f.Close()
				}
				return err == nil
			}
			// A durable start: a holding "A", directory d.
			retry("create a", func() error {
				f, err := fsys.OpenFile("a", os.O_CREATE|os.O_RDWR, 0o644)
				if err == nil {
					_, err = f.Write([]byte("A"))
					check(err == nil && f.Sync() == nil, "write and sync a")
					f.Close() // may fail: the handle is closed either way
				}
				return err
			})
			retry("mkdir d", func() error { return fsys.Mkdir("d", 0o755) })
			retry("sync .", func() error { return dst.SyncDir(fsys, ".") })

			// Each change once, on its own name; a failed one must leave no
			// trace, now or after the power loss.
			failed := map[string]bool{}
			try := func(what string, err error, unchanged func() bool) {
				if err == nil {
					return
				}
				check(isInjected(err), "%s: %v", what, err)
				failed[what] = true
				if errors.Is(err, syscall.ENOSPC) {
					count["nospace"]++
				} else {
					count[what]++
				}
				check(unchanged(), "%s failed (%v) but changed the tree", what, err)
			}
			_, err := fsys.OpenFile("b", os.O_CREATE|os.O_RDWR, 0o644)
			try("create", err, func() bool { return !exists("b") })
			try("mkdir", fsys.Mkdir("e", 0o755), func() bool { return !dirExists("e") })
			try("link", dst.Link(fsys, "a", "l"), func() bool { return !exists("l") })
			try("rename", fsys.Rename("a", "r"), func() bool { return exists("a") && !exists("r") })
			if _, err := fsys.Stat("d"); err != nil {
				check(errors.Is(err, syscall.EIO), "stat d: %v", err)
				count["stat"]++
			}
			if ents, err := fsys.ReadDir("."); err != nil {
				check(errors.Is(err, syscall.EIO) && ents == nil, "readdir: %v, %v", ents, err)
				count["readdir"]++
			}
			if f, err := fsys.OpenFile("d", os.O_RDONLY, 0); err == nil {
				if err := f.Close(); err != nil {
					check(errors.Is(err, syscall.EIO), "close: %v", err)
					count["close"]++
					_, rerr := f.ReadDir(-1)
					check(errors.Is(rerr, os.ErrClosed), "after a failed Close, the handle still reads: %v", rerr)
				}
			}
			// d/c, then a Sync of d: if it fails, the create stays pending.
			retry("create d/c", func() error {
				f, err := fsys.OpenFile("d/c", os.O_CREATE|os.O_RDWR, 0o644)
				if err == nil {
					f.Close()
				}
				return err
			})
			dirSynced := dst.SyncDir(fsys, "d") == nil
			if !dirSynced {
				count["dirsync"]++
			}
			removeErr := fsys.Remove("d/c")
			if removeErr != nil {
				try("remove", removeErr, func() bool { return exists("d/c") })
			}
			powerLoss()
			check(readAll(fsys, "a") == "A" || exists("r"), "a's synced content is gone: %q", readAll(fsys, "a"))
			for what, gone := range map[string]func() bool{
				"create": func() bool { return !exists("b") },
				"mkdir":  func() bool { return !dirExists("e") },
				"link":   func() bool { return !exists("l") },
				"rename": func() bool { return !exists("r") },
			} {
				if failed[what] {
					check(gone(), "%s failed, but its change survived a power loss", what)
				}
			}
			if dirSynced && removeErr != nil {
				check(exists("d/c"), "d's Sync succeeded and the remove failed, but d/c is gone")
			}
			if !dirSynced && removeErr != nil && !exists("d/c") {
				count["dirsync lost"]++
			}
		})
	}
	for _, k := range []string{"create", "mkdir", "link", "rename", "remove", "stat", "readdir", "close", "nospace", "dirsync", "dirsync lost"} {
		if count[k] == 0 {
			t.Errorf("vacuous: no %s error over 200 seeds (%v)", k, count)
		}
	}
	t.Logf("200 seeds: %v", count)
}

// Verifies: [meta-error-does-nothing] (draws)
// Fails if: a disk whose directory-operation, directory Sync and Close
// error rates never fire (tiny rates) ends a sequence and crash
// differently from a disk without them: their draws come from the disk's
// main stream; or, with the rates at zero, any of these operations fails
// (the crash model's sequences run with check on every call).
func TestMetaErrorsOwnStream(t *testing.T) {
	tiny := testOpts{MetaErrProb: 1e-300, MetaNoSpaceProb: 1e-300, DirSyncErrProb: 1e-300, CloseErrProb: 1e-300}
	r := rand.New(rand.NewPCG(11, 4))
	for i := range 500 {
		ops := gen(r, 1+r.IntN(10))
		for s := range uint64(3) {
			seed := uint64(i)*8 + s
			off, _ := play(t, ops, seed, false)
			never, _ := playDisk(t, ops, seed, tiny)
			if never != off {
				t.Fatalf("after %v, seed %d: %q with error rates that never fire, %q without", ops, seed, never, off)
			}
		}
	}
}

// Verifies: [crash-lost-kinds]
// A crash marks exactly the kinds of unsynced operation a crash lost:
// after an unsynced truncate and an unsynced rename, a crash, and a reboot,
// "truncate" is reported if and only if the file kept its old size, and
// "rename" if and only if the file kept its old name. Fails on a kind
// reported but not lost or lost but not reported, or if across 40 seeds
// either kind is never lost or never kept (vacuous).
func TestCrashLostKinds(t *testing.T) {
	seen := map[string]int{}
	for seed := uint64(1); seed <= 40; seed++ {
		sim := simworld.New(simworld.Options{Seed: seed})
		disk := sim.AddMachine("disk", simworld.MachineOptions{})
		got := map[string]bool{}
		simdisk.OnCrashLost(disk.SimDisk(0), func(kind string) { got[kind] = true })
		var truncKept, renameKept bool
		res := sim.Run(func(*dst.World) {
			fsys := disk.World.FS()
			f, _ := fsys.OpenFile("f", os.O_CREATE|os.O_RDWR, 0o644)
			f.Write([]byte("0123456789"))
			f.Sync()
			g, _ := fsys.OpenFile("g", os.O_CREATE|os.O_RDWR, 0o644)
			g.Sync()
			dst.SyncDir(fsys, ".")
			f.Truncate(3)
			fsys.Rename("g", "h")
			disk.Crash()
			disk.PowerOn()
			fsys = disk.World.FS()
			if fi, err := fsys.Stat("f"); err == nil {
				truncKept = fi.Size() == 3
			}
			_, err := fsys.Stat("h")
			renameKept = err == nil
		})
		if res.Err != nil {
			t.Fatal(res.Err)
		}
		for kind, kept := range map[string]bool{"truncate": truncKept, "rename": renameKept} {
			if got[kind] == kept {
				t.Errorf("seed %d: %s kept=%v but reported lost=%v", seed, kind, kept, got[kind])
			}
			if kept {
				seen[kind+" kept"]++
			} else {
				seen[kind+" lost"]++
			}
		}
	}
	for _, k := range []string{"truncate kept", "truncate lost", "rename kept", "rename lost"} {
		if seen[k] == 0 {
			t.Errorf("no seed had %s: the test is vacuous for it (%v)", k, seen)
		}
	}
	t.Logf("%v", seen)
}

// Verifies: [error-latency]
// Fails if: a write, a Sync, a create or a read failing with an injected
// EIO returns sooner or later than EIOLatency; a write or create failing
// with ENOSPC on a full disk sooner or later than NoSpaceLatency; or an
// operation that succeeds takes any time for them.
func TestErrorLatency(t *testing.T) {
	const eio, nospace = 250 * time.Millisecond, 10 * time.Microsecond
	var stopFaults func() // the runner's end of the fault phase
	onWorld := func(opts testOpts, fn func(w *dst.World, fsys dst.FS, disk *simworld.Machine, check func(bool, string, ...any))) {
		t.Helper()
		sim := newSim(1, opts)
		disk := sim.AddMachine("disk", simworld.MachineOptions{Disk: opts.disk()})
		stopFaults = func() { sim.Faults.Active = false; disk.SimDisk(0).StopFaults() }
		var failure error
		check := func(cond bool, format string, args ...any) {
			if !cond && failure == nil {
				failure = fmt.Errorf(format, args...)
			}
		}
		res := sim.Run(func(w *dst.World) { fn(w, disk.World.FS(), disk, check) })
		if res.Err != nil {
			t.Fatal(res.Err)
		}
		if failure != nil {
			t.Fatal(failure)
		}
	}
	took := func(w *dst.World, op func() error) (time.Duration, error) {
		t0 := w.Now()
		err := op()
		return w.Now().Sub(t0), err
	}
	lat := testOpts{EIOLatency: eio, NoSpaceLatency: nospace}
	// Successes take nothing.
	onWorld(lat, func(w *dst.World, fsys dst.FS, disk *simworld.Machine, check func(bool, string, ...any)) {
		f, err := fsys.OpenFile("f", os.O_CREATE|os.O_RDWR, 0o644)
		check(err == nil, "create: %v", err)
		d, err := took(w, func() error { _, err := f.Write([]byte("x")); return err })
		check(err == nil && d == 0, "a write that succeeds took %v (%v)", d, err)
		d, err = took(w, f.Sync)
		check(err == nil && d == 0, "a sync that succeeds took %v (%v)", d, err)
	})
	// Injected EIOs take EIOLatency.
	errs := lat
	errs.WriteErrProb, errs.ReadErrProb, errs.SyncErrProb, errs.MetaErrProb = 1, 1, 1, 1
	onWorld(errs, func(w *dst.World, fsys dst.FS, disk *simworld.Machine, check func(bool, string, ...any)) {
		d, err := took(w, func() error { _, err := fsys.OpenFile("f", os.O_CREATE|os.O_RDWR, 0o644); return err })
		check(errors.Is(err, syscall.EIO) && d == eio, "a create failing with EIO took %v (%v), want %v", d, err, eio)
		// An existing file, to write, sync and read.
		stopFaults()
		f, err := fsys.OpenFile("g", os.O_CREATE|os.O_RDWR, 0o644)
		check(err == nil, "create g: %v", err)
		f.Write([]byte("data"))
		f.Close()
	})
	for _, c := range []struct {
		name string
		opts testOpts
		op   func(f dst.File) error
	}{
		{"write", testOpts{WriteErrProb: 1}, func(f dst.File) error { _, err := f.Write([]byte("x")); return err }},
		{"read", testOpts{ReadErrProb: 1}, func(f dst.File) error { _, err := f.ReadAt(make([]byte, 1), 0); return err }},
		{"sync", testOpts{SyncErrProb: 1}, func(f dst.File) error { f.Write([]byte("x")); return f.Sync() }},
	} {
		o := c.opts
		o.EIOLatency, o.NoSpaceLatency = eio, nospace
		onWorld(o, func(w *dst.World, fsys dst.FS, disk *simworld.Machine, check func(bool, string, ...any)) {
			f, err := fsys.OpenFile("f", os.O_CREATE|os.O_RDWR, 0o644)
			check(err == nil, "create: %v", err)
			d, err := took(w, func() error { return c.op(f) })
			check(errors.Is(err, syscall.EIO) && d >= eio && d < 2*eio, "a %s failing with EIO took %v (%v), want %v", c.name, d, err, eio)
		})
	}
	// ENOSPC on a full disk takes NoSpaceLatency.
	onWorld(lat, func(w *dst.World, fsys dst.FS, disk *simworld.Machine, check func(bool, string, ...any)) {
		f, err := fsys.OpenFile("f", os.O_CREATE|os.O_RDWR, 0o644)
		check(err == nil, "create: %v", err)
		disk.SimDisk(0).Fill()
		d, err := took(w, func() error { _, err := f.Write([]byte("x")); return err })
		check(errors.Is(err, syscall.ENOSPC) && d == nospace, "a write on a full disk took %v (%v), want %v", d, err, nospace)
		d, err = took(w, func() error { _, err := fsys.OpenFile("g", os.O_CREATE|os.O_RDWR, 0o644); return err })
		check(errors.Is(err, syscall.ENOSPC) && d == nospace, "a create on a full disk took %v (%v), want %v", d, err, nospace)
	})
}

// Verifies: [open-files]
// Fails if: OpenFiles misses a handle opened and not closed, lists one
// closed (by a Close that succeeded or failed), names it otherwise than it
// was opened, or lists anything after a kill or a power loss.
func TestOpenFiles(t *testing.T) {
	onDisk(t, 1, testOpts{CloseErrProb: 0.5}, func(fsys dst.FS, disk *simworld.Machine, powerLoss func(), check func(bool, string, ...any)) {
		open := func(name string, flag int) dst.File {
			f, err := fsys.OpenFile(name, flag, 0o644)
			check(err == nil, "open %s: %v", name, err)
			return f
		}
		check(fsys.Mkdir("d", 0o755) == nil, "mkdir")
		a1 := open("a", os.O_CREATE|os.O_RDWR)
		a2 := open("a", os.O_RDONLY)
		c := open("d/c", os.O_CREATE|os.O_RDWR)
		dir := open("d", os.O_RDONLY)
		want := []string{"a", "a", "d", "d/c"}
		check(slices.Equal(disk.SimDisk(0).OpenFiles(), want), "open: %v, want %v", disk.SimDisk(0).OpenFiles(), want)
		failedClose := false
		for _, f := range []dst.File{a2, dir} {
			if err := f.Close(); err != nil {
				failedClose = true
			}
		}
		want = []string{"a", "d/c"}
		check(slices.Equal(disk.SimDisk(0).OpenFiles(), want), "after closing two (a failed close: %v): %v, want %v", failedClose, disk.SimDisk(0).OpenFiles(), want)
		_, _ = a1, c
		disk.Kill()
		check(len(disk.SimDisk(0).OpenFiles()) == 0, "after a kill: %v", disk.SimDisk(0).OpenFiles())
		disk.PowerOn() // the process is down: this restarts it
		open("a", os.O_RDONLY)
		check(slices.Equal(disk.SimDisk(0).OpenFiles(), []string{"a"}), "after the restart: %v", disk.SimDisk(0).OpenFiles())
		powerLoss()
		check(len(disk.SimDisk(0).OpenFiles()) == 0, "after a power loss: %v", disk.SimDisk(0).OpenFiles())
	})
}

// Verifies: [corrupt]
// Fails if: Corrupt changes anything but one byte (a bit flip) or one
// page (a misdirected write: the page then holds another page's
// content), changes a file's size, touches a second file, isn't reported
// as it happened, or doesn't last across a crash; or (its stream) a run
// that corrupts file a ends a crash of file b's unsynced writes
// differently from one that doesn't. Against vacuity, both kinds occur.
func TestCorrupt(t *testing.T) {
	const page = 4
	orig := "0123456789abcdefghij" // five pages
	kinds := map[string]int{}
	for seed := range uint64(60) {
		{
			onDisk(t, seed, testOpts{PageSize: page, TornWriteProb: 0.5}, func(fsys dst.FS, disk *simworld.Machine, powerLoss func(), check func(bool, string, ...any)) {
				for _, name := range []string{"a", "b"} {
					f, err := fsys.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o644)
					check(err == nil, "create %s: %v", name, err)
					if name == "a" {
						f.Write([]byte(orig))
					}
					f.Sync()
					f.Close()
				}
				check(dst.SyncDir(fsys, ".") == nil, "sync dir")
				// Only a is a candidate: b is empty.
				c, ok := disk.SimDisk(0).Corrupt()
				check(ok && c.File == "a", "Corrupt: %+v, %v; want file a", c, ok)
				got := readAll(fsys, "a")
				check(len(got) == len(orig), "a's size changed: %d", len(got))
				var diff []int
				for i := range orig {
					if got[i] != orig[i] {
						diff = append(diff, i)
					}
				}
				switch c.Kind {
				case "bit flip":
					x := got[c.Off] ^ orig[c.Off]
					check(len(diff) == 1 && diff[0] == int(c.Off) && x != 0 && x&(x-1) == 0, "bit flip %+v: bytes differ at %v", c, diff)
				case "misdirected write":
					want := orig[:c.Off] + orig[c.From:c.From+int64(c.Size)] + orig[c.Off+int64(c.Size):]
					check(got == want && c.Off%page == 0 && c.From%page == 0 && c.Off != c.From, "misdirected write %+v: a is %q, want %q", c, got, want)
				default:
					check(false, "unknown kind %q", c.Kind)
				}
				kinds[c.Kind]++
				powerLoss()
				check(readAll(fsys, "a") == got, "the corruption didn't survive the crash: %q, then %q", got, readAll(fsys, "a"))
				check(readAll(fsys, "b") == "", "b changed: %q", readAll(fsys, "b"))
			})
		}
	}
	if kinds["bit flip"] == 0 || kinds["misdirected write"] == 0 {
		t.Fatalf("vacuous: %v", kinds)
	}
	// The stream: corrupting a leaves b's crash as it was.
	for seed := range uint64(60) {
		var b [2]string
		for i, corrupt := range []bool{false, true} {
			onDisk(t, seed, testOpts{PageSize: page, TornWriteProb: 0.5}, func(fsys dst.FS, disk *simworld.Machine, powerLoss func(), check func(bool, string, ...any)) {
				for _, name := range []string{"a", "b"} {
					f, _ := fsys.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o644)
					f.Write([]byte(orig))
					f.Sync()
					f.Close()
				}
				dst.SyncDir(fsys, ".")
				f, _ := fsys.OpenFile("b", os.O_RDWR|os.O_APPEND, 0)
				for _, chunk := range []string{"one;", "two;", "three;"} {
					f.Write([]byte(chunk))
				}
				f.Close()
				if corrupt {
					disk.SimDisk(0).Corrupt()
				}
				powerLoss()
				b[i] = readAll(fsys, "b")
			})
		}
		if b[0] != b[1] && b[1][:len(orig)] == b[0][:len(orig)] {
			t.Fatalf("seed %d: b's unsynced tail after a crash is %q with a Corrupt, %q without: Corrupt drew from the disk's main stream", seed, b[1], b[0])
		}
	}
}

// Verifies: [capabilities]
// Fails if: Preallocate on a full disk past what it holds doesn't fail
// with ENOSPC, or one within it (or on a disk with room) fails, or either
// changes the file's size; FreeSpace on a full disk isn't 0, or on one
// with room isn't a terabyte less what it holds (reserved space counts);
// MmapRead's contents
// aren't the file's, or show a later write; Fdatasync doesn't make a
// write durable.
func TestCapabilities(t *testing.T) {
	onDisk(t, 1, testOpts{}, func(fsys dst.FS, disk *simworld.Machine, powerLoss func(), check func(bool, string, ...any)) {
		f, err := fsys.OpenFile("f", os.O_CREATE|os.O_RDWR, 0o644)
		check(err == nil, "open: %v", err)
		f.Write([]byte("0123456789"))
		check(dst.SyncDir(fsys, ".") == nil, "sync the directory") // the create survives
		check(dst.Preallocate(f, 0, 1000) == nil, "Preallocate with room failed")
		free, ok := dst.FreeSpace(fsys)
		// fallocate(2) allocates the blocks, so statfs counts them.
		check(ok && free == 1<<40-1000, "FreeSpace with room: %d, %v, want 1TiB less 1000", free, ok)
		data, unmap, err := dst.MmapRead(f)
		check(err == nil && string(data) == "0123456789", "MmapRead: %q, %v", data, err)
		f.WriteAt([]byte("X"), 0)
		check(string(data) == "0123456789", "a write after MmapRead showed: %q", data)
		unmap()
		check(dst.Fdatasync(f) == nil, "Fdatasync failed")
		powerLoss()
		got, _ := dst.ReadFile(fsys, "f")
		check(string(got) == "X123456789", "after Fdatasync and a power loss: %q", got)

		if f, err = fsys.OpenFile("f", os.O_RDWR, 0o644); err != nil {
			check(false, "reopen: %v", err)
			return
		}
		disk.SimDisk(0).Fill()
		free, ok = dst.FreeSpace(fsys)
		check(ok && free == 0, "FreeSpace on a full disk: %d, %v", free, ok)
		check(dst.Preallocate(f, 0, 1000) == nil, "Preallocate within what a full disk holds failed")
		err = dst.Preallocate(f, 0, 1001)
		check(errors.Is(err, syscall.ENOSPC), "Preallocate past a full disk: %v, want ENOSPC", err)
		if fi, err := f.Stat(); err != nil {
			check(false, "Stat after Preallocate: %v", err)
		} else {
			check(fi.Size() == 10, "Preallocate changed the size: %d", fi.Size())
		}
	})
}

// Verifies: [preallocate-reserves]
// Fails if: on a full disk a write or truncate below the end of a
// successful Preallocate fails or is short (after a crash too), or the
// reserved space is given to another file; or, the negative cases, a
// write past that end isn't cut there, or a shrunk (truncated, or opened
// with O_TRUNC) or removed file keeps its reservation.
func TestPreallocateReserves(t *testing.T) {
	onDisk(t, 1, testOpts{}, func(fsys dst.FS, disk *simworld.Machine, powerLoss func(), check func(bool, string, ...any)) {
		open := func(name string) dst.File {
			f, err := fsys.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o644)
			check(err == nil, "open %s: %v", name, err)
			return f
		}
		wal, other := open("wal"), open("other")
		check(dst.Preallocate(wal, 0, 100) == nil, "Preallocate")
		check(dst.Preallocate(wal, 10, 10) == nil, "Preallocate inside it")
		check(wal.Sync() == nil && dst.SyncDir(fsys, ".") == nil, "sync")
		disk.SimDisk(0).Fill()
		full := func(f dst.File, off int64, size, want int, what string) {
			n, err := f.WriteAt(make([]byte, size), off)
			ok := err == nil
			if want < size {
				ok = errors.Is(err, syscall.ENOSPC)
			}
			check(ok && n == want, "%s: %d bytes at %d: %d, %v; want %d", what, size, off, n, err, want)
		}
		full(other, 0, 1, 0, "another file")
		full(wal, 40, 10, 10, "inside the range")
		check(wal.Sync() == nil, "sync")
		powerLoss()
		wal = open("wal") // 50 bytes long, 100 reserved
		check(errors.Is(wal.Truncate(101), syscall.ENOSPC), "a truncate past the range succeeded")
		check(wal.Truncate(80) == nil, "a truncate within the range failed")
		full(wal, 0, 100, 100, "after a crash")
		full(wal, 90, 20, 10, "across its end")
		// Shrinking frees the reservation with the bytes, for another file.
		check(wal.Truncate(30) == nil, "shrink")
		b := open("b")
		if b == nil {
			return // no byte was free to create it
		}
		full(b, 0, 80, 70, "after the shrink")
		full(wal, 30, 1, 0, "past the shrunk file")
		check(b.Truncate(0) == nil, "shrink b")
		check(dst.Preallocate(b, 0, 70) == nil, "Preallocate what was freed")
		full(wal, 30, 1, 0, "while b holds it")
		check(fsys.Remove("b") == nil, "remove b")
		full(wal, 30, 70, 70, "after b's removal")
		// An open with O_TRUNC shrinks too.
		check(dst.Preallocate(wal, 0, 100) == nil, "Preallocate again")
		tr, err := fsys.OpenFile("wal", os.O_WRONLY|os.O_TRUNC, 0)
		check(err == nil, "O_TRUNC: %v", err)
		free, _ := dst.FreeSpace(fsys)
		check(free == 100, "free after O_TRUNC: %d, want 100", free)
		tr.Close()
	})
}

// Verifies: [holes-report-exact] [crash-lost-kinds]
// A file written back with holes reports what its pages lost: after a
// synced "aaaaaaaa" and two unsynced writes ("bbbb" at 0, "cccc" at 4,
// pages of 4 bytes), a crash with holes and tears always on reports no
// tear, "write" lost exactly when a write's bytes aren't all on the disk,
// and that many writes lost. Fails on a tear reported, a write reported
// lost whose bytes survived or kept whose didn't, or a wrong count, in
// either mode; or (vacuous) if over the seeds holes never applied, or
// every write always survived or never did.
func TestHolesReportExact(t *testing.T) {
	seen := map[string]int{}
	for _, ordered := range []bool{false, true} {
		for seed := uint64(1); seed <= 40; seed++ {
			o := testOpts{Ordered: ordered, HoleProb: 1, TornWriteProb: 1, PageSize: 4}
			sim := newSim(seed, o)
			disk := sim.AddMachine("disk", simworld.MachineOptions{Disk: o.disk()})
			kinds := map[string]bool{}
			lost, torn, holes := 0, false, false
			simdisk.OnCrashLost(disk.SimDisk(0), func(k string) { kinds[k] = true })
			simdisk.OnCrashLoss(disk.SimDisk(0), func(n int, tr bool) { lost, torn = n, tr })
			simdisk.OnHoles(disk.SimDisk(0), func() { holes = true })
			var after string
			res := sim.Run(func(*dst.World) {
				fsys := disk.World.FS()
				f, _ := fsys.OpenFile("f", os.O_CREATE|os.O_RDWR, 0o644)
				f.Write([]byte("aaaaaaaa"))
				f.Sync()
				dst.SyncDir(fsys, ".")
				f.WriteAt([]byte("bbbb"), 0)
				f.WriteAt([]byte("cccc"), 4)
				disk.Crash()
				disk.PowerOn()
				b, _ := dst.ReadFile(disk.World.FS(), "f")
				after = string(b)
			})
			if res.Err != nil {
				t.Fatal(res.Err)
			}
			want := 0
			for _, w := range []struct {
				off  int
				data string
			}{{0, "bbbb"}, {4, "cccc"}} {
				if len(after) < w.off+4 || after[w.off:w.off+4] != w.data {
					want++
				}
			}
			if holes {
				seen["holes"]++
			}
			seen[fmt.Sprintf("lost %d", want)]++
			if torn {
				t.Errorf("ordered=%v seed %d: a tear reported on a file its holes decided (%q)", ordered, seed, after)
			}
			if kinds["write"] != (want > 0) || lost != want {
				t.Errorf("ordered=%v seed %d: %q: reported %d lost (write lost=%v), want %d", ordered, seed, after, lost, kinds["write"], want)
			}
		}
	}
	if seen["holes"] == 0 || seen["lost 0"] == 0 || seen["lost 1"] == 0 || seen["lost 2"] == 0 {
		t.Errorf("vacuous: %v", seen)
	}
	t.Logf("%v", seen)
}

// Verifies: [fsync-error-forgets] (a write while the Sync fails)
// Fails if: a write that comes while another goroutine's Sync is failing
// (inside its EIOLatency) is dropped with the writes the failure forgets:
// after the writer's own Sync succeeds, a power loss loses it. Some seeds
// must have the first Sync fail and the second succeed (non-vacuous).
func TestFsyncErrorSparesLaterWrites(t *testing.T) {
	seen := 0
	for seed := range uint64(40) {
		onDisk(t, seed, testOpts{SyncErrProb: 0.5, EIOLatency: 10 * time.Millisecond}, func(fsys dst.FS, disk *simworld.Machine, powerLoss func(), check func(bool, string, ...any)) {
			f, err := fsys.OpenFile("f", os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
			check(err == nil, "create: %v", err)
			check(dst.SyncDir(fsys, ".") == nil, "directory syncs don't fail")
			f.Write([]byte("a"))
			w := disk.World
			var later, firstFailed bool
			var wg dst.WaitGroup
			wg.Go(w, func() {
				firstFailed = errors.Is(f.Sync(), syscall.EIO)
			})
			wg.Go(w, func() {
				w.Sleep(time.Millisecond) // inside the failing Sync's latency
				g, _ := fsys.OpenFile("f", os.O_WRONLY|os.O_APPEND, 0)
				_, err := g.Write([]byte("b"))
				check(err == nil, "write b: %v", err)
				w.Sleep(20 * time.Millisecond) // after the first Sync returns
				later = g.Sync() == nil
				g.Close()
			})
			wg.Wait()
			if !firstFailed || !later {
				return
			}
			seen++
			powerLoss()
			check(strings.Contains(readAll(fsys, "f"), "b"), "b, written while a Sync failed and synced after it, lost: %q", readAll(fsys, "f"))
		})
	}
	if seen == 0 {
		t.Fatal("vacuous: no seed had the first Sync fail and the second succeed")
	}
}

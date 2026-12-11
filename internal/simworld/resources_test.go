package simworld_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/resourcetrack"
	"github.com/prince776/go-dst-kit/internal/simworld"
	"github.com/prince776/go-dst-kit/sim"
)

// openBy lists the open entries of the given kind and name, in ID order.
func openBy(r *resourcetrack.Registry, kind, name string) []*resourcetrack.Entry {
	var out []*resourcetrack.Entry
	for _, e := range r.OpenEntries() {
		if e.Kind == kind && e.Name == name {
			out = append(out, e)
		}
	}
	return out
}

// openNames lists the open entries' names and kinds, for failure output.
func openNames(r *resourcetrack.Registry) []string {
	var out []string
	for _, e := range r.OpenEntries() {
		out = append(out, e.Kind+" "+e.Name)
	}
	return out
}

// Verifies: [leak-registered]
// Every kind of handle a simulated World makes -- a file, a listener, a
// connection, an accepted connection, a packet connection -- registers
// with the kind, the name the user asked for, the host and task that
// opened it, the incarnation at open and the open site's PCs, with the
// built-in devices; a Close takes its entry out of the open set and
// counts it. With tracking off, no registry is made and the run does its
// work as before.
// Fails if: a handle goes unregistered or gets the wrong kind, name,
// host, task or incarnation, or no open site; a Close leaves its entry
// open; or, the negative case, a run with tracking off makes a registry,
// or one with tracking on fails to run.
func TestResourceRegistration(t *testing.T) {
	sim := simworld.New(simworld.Options{Seed: 1, Watchdog: time.Minute, Leaks: true})
	db := sim.AddMachine("db", simworld.MachineOptions{})
	db.Start = func(w *dst.World) {
		f, err := w.FS().OpenFile("data.txt", os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			panic(err)
		}
		if _, err := f.Write([]byte("hello")); err != nil {
			panic(err)
		}
		ln, err := w.Net().Listen("tcp", "localhost:7777")
		if err != nil {
			panic(err)
		}
		pc, err := w.Net().ListenPacket("udp", "localhost:5353")
		if err != nil {
			panic(err)
		}
		conn, err := w.Net().Dial("tcp", "localhost:7777")
		if err != nil {
			panic(err)
		}
		acc, err := ln.Accept()
		if err != nil {
			panic(err)
		}
		// Two of the five handles close; the rest stay open for the run.
		if err := pc.Close(); err != nil {
			panic(err)
		}
		if err := conn.Close(); err != nil {
			panic(err)
		}
		_ = f
		_ = ln
		_ = acc
		w.Sleep(time.Hour)
	}
	res := sim.Run(func(w *dst.World) {
		db.Boot()
		w.Sleep(100 * time.Millisecond)
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	r := sim.Resources()
	if r == nil {
		t.Fatal("tracking on: no registry")
	}
	for _, wnt := range []struct{ kind, name string }{
		{resourcetrack.KindFile, "data.txt"},
		{resourcetrack.KindListener, "localhost:7777"},
	} {
		es := openBy(r, wnt.kind, wnt.name)
		if len(es) != 1 {
			t.Errorf("%s %q: %d open entries, want 1 (open set: %v)", wnt.kind, wnt.name, len(es), openNames(r))
			continue
		}
		e := es[0]
		if e.Host != "db" || e.Task != "db.main" || e.Inc != 0 {
			t.Errorf("%s %q: host %q task %q incarnation %d, want db, db.main, 0", wnt.kind, wnt.name, e.Host, e.Task, e.Inc)
		}
		if len(e.PCs) == 0 {
			t.Errorf("%s %q: no open site recorded", wnt.kind, wnt.name)
		}
	}
	// The accepted connection: the only conn left open, named by its
	// peer's address rather than by an address the user passed.
	var conns []*resourcetrack.Entry
	for _, e := range r.OpenEntries() {
		if e.Kind == resourcetrack.KindConn {
			conns = append(conns, e)
		}
	}
	if len(conns) != 1 {
		t.Fatalf("%d open conns, want the one accepted (open set: %v)", len(conns), openNames(r))
	}
	acc := conns[0]
	if acc.Name == "" || acc.Name == "localhost:7777" {
		t.Errorf("the accepted conn is named %q, want its peer's address", acc.Name)
	}
	if acc.Host != "db" || acc.Task != "db.main" || acc.Inc != 0 || len(acc.PCs) == 0 {
		t.Errorf("the accepted conn: host %q task %q inc %d pcs %d", acc.Host, acc.Task, acc.Inc, len(acc.PCs))
	}
	// The two Closes took their entries out and counted: nothing else.
	if st := r.Stats(); st.Open != 3 || st.Closed != 2 {
		t.Errorf("stats: %+v, want 3 open and 2 closed", st)
	}
	if got := openBy(r, resourcetrack.KindPacketConn, "localhost:5353"); len(got) != 0 {
		t.Errorf("the closed packet conn is still open: %v", openNames(r))
	}

	// The negative case: with tracking off there is no registry, and the
	// run does its work -- write, read back, close, listen, dial, accept,
	// close -- as before.
	off := simworld.New(simworld.Options{Seed: 1, Watchdog: time.Minute})
	dbOff := off.AddMachine("db", simworld.MachineOptions{})
	dbOff.Start = func(w *dst.World) {
		f, err := w.FS().OpenFile("data.txt", os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			panic(err)
		}
		if _, err := f.Write([]byte("hello")); err != nil {
			panic(err)
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			panic(err)
		}
		got := make([]byte, 5)
		if _, err := io.ReadFull(f, got); err != nil {
			panic(err)
		}
		if string(got) != "hello" {
			panic("read back " + string(got))
		}
		if err := f.Close(); err != nil {
			panic(err)
		}
		ln, err := w.Net().Listen("tcp", "localhost:7777")
		if err != nil {
			panic(err)
		}
		conn, err := w.Net().Dial("tcp", "localhost:7777")
		if err != nil {
			panic(err)
		}
		acc, err := ln.Accept()
		if err != nil {
			panic(err)
		}
		for _, c := range []io.Closer{conn, acc, ln} {
			if err := c.Close(); err != nil {
				panic(err)
			}
		}
		w.Sleep(time.Millisecond)
	}
	resOff := off.Run(func(w *dst.World) {
		dbOff.Boot()
		w.Sleep(100 * time.Millisecond)
	})
	if resOff.Err != nil {
		t.Fatalf("the tracking-off run: %v", resOff.Err)
	}
	if off.Resources() != nil {
		t.Error("tracking off: a registry was made")
	}
}

// Verifies: [leak-user-device] [as-unwraps]
// A user-written device's handles register the same way the built-ins'
// do: tracking sits at the World boundary, in the FS wrapper every
// handle goes through, and the device carries nothing the kit looks for
// -- testDisk below is an ordinary in-memory device.Disk with no hooks,
// no annotations and no knowledge of tracking. The wrappers cost the
// user nothing but a conversion: the handle is no longer the device's
// concrete type, but dst.As reaches it through the wrappers, so a user
// who needs the concrete type writes dst.As[*testFile](f) ([as-unwraps],
// site/limits.md's R2 and its fix).
// Fails if: a handle opened on the user-written disk goes unregistered,
// or registers with the wrong kind, name, host, task or incarnation; a
// failed open registers an entry; the handle is the device's concrete
// type despite the wrappers; or dst.As does not reach it.
func TestResourceUserDevice(t *testing.T) {
	sim := simworld.New(simworld.Options{Seed: 1, Watchdog: time.Minute, UseAfterClose: true})
	db := sim.AddMachine("db", simworld.MachineOptions{
		NewDisk: func(env *devenv.Env, mount string) device.Disk { return &testDisk{} },
	})
	db.Start = func(w *dst.World) {
		if _, err := w.FS().OpenFile("nope", os.O_RDWR, 0); err == nil {
			panic("the failed open succeeded")
		}
		f, err := w.FS().OpenFile("user.txt", os.O_RDWR, 0o644)
		if err != nil {
			panic(err)
		}
		// The wrapper is in the way of the direct assertion -- the fix
		// for site/limits.md's R2 is dst.As, and it must work with
		// tracking on (site/reference docs, GO-B's R2 line).
		if _, ok := f.(*testFile); ok {
			panic("the handle is the device's concrete type; the tracking wrapper is not in the way")
		}
		if tf, ok := dst.As[*testFile](f); !ok || tf.name != "user.txt" {
			panic("dst.As does not reach the device's concrete file through the wrappers")
		}
		if _, err := f.Write([]byte("user data")); err != nil {
			panic(err)
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			panic(err)
		}
		got := make([]byte, 9)
		if _, err := io.ReadFull(f, got); err != nil {
			panic(err)
		}
		if string(got) != "user data" {
			panic("read back " + string(got))
		}
		_ = f // held open for the run
		w.Sleep(time.Hour)
	}
	res := sim.Run(func(w *dst.World) {
		db.Boot()
		w.Sleep(100 * time.Millisecond)
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	r := sim.Resources()
	if r == nil {
		t.Fatal("tracking on: no registry")
	}
	if got := openBy(r, resourcetrack.KindFile, "nope"); len(got) != 0 {
		t.Errorf("the failed open registered an entry: %v", openNames(r))
	}
	es := openBy(r, resourcetrack.KindFile, "user.txt")
	if len(es) != 1 {
		t.Fatalf("%d open entries for user.txt, want 1 (open set: %v)", len(es), openNames(r))
	}
	e := es[0]
	if e.Host != "db" || e.Task != "db.main" || e.Inc != 0 || len(e.PCs) == 0 {
		t.Errorf("the user device's entry: host %q task %q inc %d pcs %d, want db, db.main, 0, PCs", e.Host, e.Task, e.Inc, len(e.PCs))
	}
	if st := r.Stats(); st.Open != 1 || st.Closed != 0 {
		t.Errorf("stats: %+v, want 1 open and none closed", st)
	}
}

// Verifies: [leak-user-device]
// A user-written network's handles register the same way the built-in
// fabric's do, at the World boundary: testNet below is an ordinary
// in-memory device.Network -- a listener, a dialled conn, the conn its
// listener accepts, a packet conn -- with no hooks, no annotations and
// no knowledge of tracking.
// Fails if: a handle the user-written network makes goes unregistered,
// or registers with the wrong kind, name, host, task, incarnation or
// open site; the accepted conn registers under anything but the
// listener's address and the accept's ordinal; a Close leaves its entry
// open; or the run's workload fails.
func TestResourceUserNetwork(t *testing.T) {
	sim := simworld.New(simworld.Options{
		Seed:     1,
		Watchdog: time.Minute,
		Leaks:    true,
		NewNet:   func(env *devenv.Env) device.Network { return &testNet{} },
	})
	db := sim.AddMachine("db", simworld.MachineOptions{})
	var mid []*resourcetrack.Entry // every handle open, before the two closes
	db.Start = func(w *dst.World) {
		ln, err := w.Net().Listen("tcp", "localhost:7777")
		if err != nil {
			panic(err)
		}
		pc, err := w.Net().ListenPacket("udp", "localhost:5353")
		if err != nil {
			panic(err)
		}
		conn, err := w.Net().Dial("tcp", "localhost:7777")
		if err != nil {
			panic(err)
		}
		acc, err := ln.Accept()
		if err != nil {
			panic(err)
		}
		mid = sim.Resources().OpenEntries()
		// Two of the four handles close; the listener and the accepted
		// conn stay open for the run.
		if err := pc.Close(); err != nil {
			panic(err)
		}
		if err := conn.Close(); err != nil {
			panic(err)
		}
		_ = ln
		_ = acc
		w.Sleep(time.Hour)
	}
	res := sim.Run(func(w *dst.World) {
		db.Boot()
		w.Sleep(100 * time.Millisecond)
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	r := sim.Resources()
	if r == nil {
		t.Fatal("tracking on: no registry")
	}
	// All four registered at open, each with the name the user asked
	// for: the listener and the dialled conn by their address, the
	// accepted conn by the listener's address and the accept's ordinal
	// (never by asking the conn where its peer is), the packet conn by
	// its address.
	for i, wnt := range []struct{ kind, name string }{
		{resourcetrack.KindListener, "localhost:7777"},
		{resourcetrack.KindPacketConn, "localhost:5353"},
		{resourcetrack.KindConn, "localhost:7777"},
		{resourcetrack.KindConn, "localhost:7777#1"},
	} {
		if i >= len(mid) || mid[i].Kind != wnt.kind || mid[i].Name != wnt.name {
			t.Errorf("open entry %d is %s %q, want %s %q", i, mid[i].Kind, mid[i].Name, wnt.kind, wnt.name)
			continue
		}
		e := mid[i]
		if e.Host != "db" || e.Task != "db.main" || e.Inc != 0 || len(e.PCs) == 0 {
			t.Errorf("%s %q: host %q task %q inc %d pcs %d, want db, db.main, 0, PCs", wnt.kind, wnt.name, e.Host, e.Task, e.Inc, len(e.PCs))
		}
	}
	// The end state: the listener and the accepted conn open, the two
	// closes taken their entries out.
	if got := openBy(r, resourcetrack.KindListener, "localhost:7777"); len(got) != 1 {
		t.Errorf("the listener: %d open entries, want 1 (open set: %v)", len(got), openNames(r))
	}
	if got := openBy(r, resourcetrack.KindConn, "localhost:7777#1"); len(got) != 1 {
		t.Errorf("the accepted conn: %d open entries, want 1 (open set: %v)", len(got), openNames(r))
	}
	if got := openBy(r, resourcetrack.KindConn, "localhost:7777"); len(got) != 0 {
		t.Errorf("the closed dialled conn is still open: %v", openNames(r))
	}
	if got := openBy(r, resourcetrack.KindPacketConn, "localhost:5353"); len(got) != 0 {
		t.Errorf("the closed packet conn is still open: %v", openNames(r))
	}
	if st := r.Stats(); st.Open != 2 || st.Closed != 2 {
		t.Errorf("stats: %+v, want 2 open and 2 closed", st)
	}
}

// Verifies: [leak-unreachable-while-open]
// An entry's liveness is the wrapper the user holds, and nothing the kit
// keeps: a handle whose task is parked with it (however the scheduler
// treats the task) reads alive, and one whose last reference died with
// its function reads unreachable once the garbage collector has run --
// open in the registry either way, until something closes it or the
// incarnation ends.
// Fails if: the parked task's own handle reads unreachable, or the
// dropped one reads alive after two collections, or either entry leaves
// the open set without a Close.
func TestResourceLiveness(t *testing.T) {
	sim := simworld.New(simworld.Options{Seed: 1, Watchdog: time.Minute, Leaks: true})
	db := sim.AddMachine("db", simworld.MachineOptions{})
	db.Start = func(w *dst.World) {
		f, err := w.FS().OpenFile("kept.txt", os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			panic(err)
		}
		if _, err := f.Write([]byte("kept")); err != nil {
			panic(err)
		}
		// kept.txt stays open, held by this task, for the whole run: the
		// scheduler parks the task with it, and the entry must still read
		// alive. The use after the Sleep keeps f live across the park --
		// a stack slot the compiler knows is dead is not scanned, and a
		// hold the GC cannot see would read as a leak.
		func() {
			d, err := w.FS().OpenFile("dropped.txt", os.O_CREATE|os.O_RDWR, 0o644)
			if err != nil {
				panic(err)
			}
			if _, err := d.Write([]byte("dropped")); err != nil {
				panic(err)
			}
		}() // dropped.txt's last reference dies with this function's frame
		w.Sleep(time.Hour)
		_ = f.Name() // unreachable while the run lives: f's liveness across the park is the point
	}
	res := sim.Run(func(w *dst.World) {
		db.Boot()
		w.Sleep(50 * time.Millisecond)
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	runtime.GC()
	runtime.GC()
	r := sim.Resources()
	if st := r.Stats(); st.Open != 2 || st.Closed != 0 {
		t.Errorf("stats: %+v, want 2 open and none closed (neither handle was closed)", st)
	}
	kept := openBy(r, resourcetrack.KindFile, "kept.txt")
	if len(kept) != 1 || !kept[0].Alive() {
		t.Errorf("kept.txt: %v, want one entry reading alive", openNames(r))
	}
	dropped := openBy(r, resourcetrack.KindFile, "dropped.txt")
	if len(dropped) != 1 {
		t.Fatalf("dropped.txt: %v, want one entry still open (nothing closed it)", openNames(r))
	}
	if dropped[0].Alive() {
		t.Error("dropped.txt reads alive after two collections; its wrapper's last reference died with its function")
	}
}

// Verifies: [leak-at-exit] [leak-crash-drops]
// A process's clean end (World.Exit with its code) snapshots its open
// handles for the report instead of dropping them; its unclean end (a
// crash) drops them, leaving the exited set alone; and the restarted
// incarnation begins with a clean set, its new handles registering at
// the new incarnation.
// Fails if: an exit leaves its handles open, loses its code, or takes
// another machine's or incarnation's; a crash keeps the dead
// incarnation's entries open or moves them to the exited set; a restart's
// handles register at the old incarnation; or the run's own result goes
// wrong when a process exits or crashes.
func TestResourceExitCrash(t *testing.T) {
	// A clean end: Exit(3) with a file still open.
	simA := simworld.New(simworld.Options{Seed: 1, Watchdog: time.Minute, LeaksAtExit: true})
	dbA := simA.AddMachine("db", simworld.MachineOptions{})
	dbA.Start = func(w *dst.World) {
		f, err := w.FS().OpenFile("exited.txt", os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			panic(err)
		}
		if _, err := f.Write([]byte("bye")); err != nil {
			panic(err)
		}
		w.Exit(3) // the process ends cleanly, its handle still open
	}
	if res := simA.Run(func(w *dst.World) {
		dbA.Boot()
		w.Sleep(time.Second)
	}); res.Err != nil {
		t.Fatalf("the exit run: %v", res.Err)
	}
	rA := simA.Resources()
	if rA == nil {
		t.Fatal("tracking on: no registry")
	}
	ex := rA.ExitedEntries()
	if len(ex) != 1 {
		t.Fatalf("%d exited entries, want 1 (open set: %v)", len(ex), openNames(rA))
	}
	e := ex[0]
	if e.Name != "exited.txt" || e.Kind != resourcetrack.KindFile || e.Code != 3 || e.Host != "db" || e.Inc != 0 {
		t.Errorf("the exited entry: %q %q code %d host %q inc %d, want exited.txt file code 3 on db inc 0", e.Name, e.Kind, e.Code, e.Host, e.Inc)
	}
	if st := rA.Stats(); st.Open != 0 || st.Exited != 1 || st.Closed != 0 {
		t.Errorf("stats: %+v, want 1 exited and nothing else", st)
	}

	// An unclean end: a crash drops the dead incarnation's handles; the
	// restart's new ones register at the new incarnation.
	simB := simworld.New(simworld.Options{Seed: 1, Watchdog: time.Minute, Leaks: true})
	dbB := simB.AddMachine("db", simworld.MachineOptions{})
	dbB.Start = func(w *dst.World) {
		f, err := w.FS().OpenFile("crash.txt", os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			panic(err)
		}
		if _, err := f.Write([]byte("held")); err != nil {
			panic(err)
		}
		w.Sleep(time.Hour) // the crash kills this task: no defers run
	}
	if res := simB.Run(func(w *dst.World) {
		dbB.Boot()
		w.Sleep(20 * time.Millisecond)
		rB := simB.Resources()
		if got := len(rB.OpenEntries()); got != 1 {
			t.Errorf("before the crash: %d open entries (%v), want 1", got, openNames(rB))
		}
		dbB.Crash()
		if got := len(rB.OpenEntries()); got != 0 {
			t.Errorf("after the crash: %d open entries (%v), want 0: the crash drops them", got, openNames(rB))
		}
		if got := len(rB.ExitedEntries()); got != 0 {
			t.Errorf("after the crash: %d exited entries, want 0: a crash is not a clean end", got)
		}
		dbB.Restart()
		w.Sleep(20 * time.Millisecond)
	}); res.Err != nil {
		t.Fatalf("the crash run: %v", res.Err)
	}
	rB := simB.Resources()
	es := openBy(rB, resourcetrack.KindFile, "crash.txt")
	if len(es) != 1 {
		t.Fatalf("%d open crash.txt entries after the restart, want 1 (open set: %v)", len(es), openNames(rB))
	}
	if es[0].Inc != 1 {
		t.Errorf("the restarted handle registered at incarnation %d, want 1", es[0].Inc)
	}
	if st := rB.Stats(); st.Open != 1 || st.Exited != 0 || st.Closed != 0 {
		t.Errorf("stats: %+v, want 1 open and nothing else", st)
	}
}

// testDisk is a user-written device.Disk: one in-memory file, with
// nothing in it the kit could look for -- no hooks, no annotations, no
// knowledge of tracking ([leak-user-device]). "nope" fails to open.
type testDisk struct{}

var _ device.Disk = (*testDisk)(nil)

func (d *testDisk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	if name == "nope" {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return &testFile{name: name}, nil
}
func (d *testDisk) Mkdir(name string, perm fs.FileMode) error    { return nil }
func (d *testDisk) MkdirAll(path string, perm fs.FileMode) error { return nil }
func (d *testDisk) Remove(name string) error                     { return nil }
func (d *testDisk) RemoveAll(path string) error                  { return nil }
func (d *testDisk) Rename(oldpath, newpath string) error         { return nil }
func (d *testDisk) Stat(name string) (fs.FileInfo, error)        { return testInfo{name: name}, nil }
func (d *testDisk) ReadDir(name string) ([]fs.DirEntry, error)   { return nil, nil }
func (d *testDisk) Crash()                                       {}
func (d *testDisk) ProcessGone(p string)                         {}
func (d *testDisk) StopFaults()                                  {}

// testFile is testDisk's one file: bytes in memory, a read offset.
type testFile struct {
	name string
	buf  []byte
	off  int64
}

func (f *testFile) Read(p []byte) (int, error) {
	if f.off >= int64(len(f.buf)) {
		return 0, io.EOF
	}
	n := copy(p, f.buf[f.off:])
	f.off += int64(n)
	return n, nil
}
func (f *testFile) Write(p []byte) (int, error) {
	f.buf = append(f.buf, p...)
	return len(p), nil
}
func (f *testFile) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off >= int64(len(f.buf)) {
		return 0, io.EOF
	}
	n := copy(p, f.buf[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}
func (f *testFile) WriteAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("negative offset")
	}
	for int64(len(f.buf)) < off+int64(len(p)) {
		f.buf = append(f.buf, 0)
	}
	copy(f.buf[off:], p)
	return len(p), nil
}
func (f *testFile) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
		f.off = offset
	case io.SeekCurrent:
		f.off += offset
	case io.SeekEnd:
		f.off = int64(len(f.buf)) + offset
	default:
		return 0, errors.New("bad whence")
	}
	if f.off < 0 {
		return 0, errors.New("negative offset")
	}
	return f.off, nil
}
func (f *testFile) Close() error              { return nil }
func (f *testFile) Name() string              { return f.name }
func (f *testFile) Sync() error               { return nil }
func (f *testFile) Truncate(size int64) error { f.buf = f.buf[:size]; return nil }
func (f *testFile) ReadDir(n int) ([]fs.DirEntry, error) {
	return nil, errors.New("not a directory")
}
func (f *testFile) Stat() (fs.FileInfo, error) {
	return testInfo{name: f.name, size: int64(len(f.buf))}, nil
}

// testInfo is a file's stat: a name and a size, nothing else.
type testInfo struct {
	name string
	size int64
}

func (i testInfo) Name() string       { return i.name }
func (i testInfo) Size() int64        { return i.size }
func (i testInfo) Mode() fs.FileMode  { return 0o644 }
func (i testInfo) ModTime() time.Time { return time.Time{} }
func (i testInfo) IsDir() bool        { return false }
func (i testInfo) Sys() any           { return nil }

// testNet is a user-written device.Network: every host attaches to the
// same fabric, and one host's Dial hands the address's listener a
// connection to accept. Nothing in it the kit could look for -- no
// hooks, no annotations, no knowledge of tracking ([leak-user-device]).
type testNet struct{}

var _ device.Network = (*testNet)(nil)

func (n *testNet) Attach(h sim.Host) device.HostNet {
	return &testHostNet{listeners: map[string]*testListener{}}
}
func (n *testNet) Block(from, to string) {}
func (n *testNet) Heal()                 {}
func (n *testNet) StopFaults()           {}

// testHostNet is one host's attachment: listeners by address, and
// connections that do nothing but exist.
type testHostNet struct {
	listeners map[string]*testListener
}

var _ device.HostNet = (*testHostNet)(nil)

func (h *testHostNet) Listen(network, address string) (net.Listener, error) {
	ln := &testListener{addr: address, host: h}
	h.listeners[address] = ln
	return ln, nil
}
func (h *testHostNet) Dial(network, address string) (net.Conn, error) {
	if ln := h.listeners[address]; ln != nil {
		ln.pending = append(ln.pending, &testConn{addr: testAddr(address)})
	}
	return &testConn{addr: testAddr(address)}, nil
}
func (h *testHostNet) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return h.Dial(network, address)
}
func (h *testHostNet) ListenPacket(network, address string) (net.PacketConn, error) {
	return &testPC{addr: testAddr(address)}, nil
}
func (h *testHostNet) Crash()                  {}
func (h *testHostNet) ProcessGone(name string) {}

// testListener hands out the connections its host dialled at its
// address; an Accept with none pending fails (the built-in blocks; a
// test device need not).
type testListener struct {
	addr    string
	host    *testHostNet
	pending []*testConn
}

func (l *testListener) Accept() (net.Conn, error) {
	if len(l.pending) == 0 {
		return nil, errors.New("testNet: no pending connection")
	}
	c := l.pending[0]
	l.pending = l.pending[1:]
	return c, nil
}
func (l *testListener) Close() error   { delete(l.host.listeners, l.addr); return nil }
func (l *testListener) Addr() net.Addr { return testAddr(l.addr) }

// testConn is a connection that exists: writes succeed, reads end, and
// Close marks it.
type testConn struct {
	addr   testAddr
	closed bool
}

func (c *testConn) Read(p []byte) (int, error)         { return 0, io.EOF }
func (c *testConn) Write(p []byte) (int, error)        { return len(p), nil }
func (c *testConn) Close() error                       { c.closed = true; return nil }
func (c *testConn) LocalAddr() net.Addr                { return c.addr }
func (c *testConn) RemoteAddr() net.Addr               { return c.addr }
func (c *testConn) SetDeadline(t time.Time) error      { return nil }
func (c *testConn) SetReadDeadline(t time.Time) error  { return nil }
func (c *testConn) SetWriteDeadline(t time.Time) error { return nil }

// testPC is a packet connection that exists, like testConn.
type testPC struct {
	addr testAddr
}

func (p *testPC) ReadFrom(b []byte) (int, net.Addr, error) { return 0, p.addr, io.EOF }
func (p *testPC) WriteTo(b []byte, addr net.Addr) (int, error) {
	return len(b), nil
}
func (p *testPC) Close() error                       { return nil }
func (p *testPC) LocalAddr() net.Addr                { return p.addr }
func (p *testPC) SetDeadline(t time.Time) error      { return nil }
func (p *testPC) SetReadDeadline(t time.Time) error  { return nil }
func (p *testPC) SetWriteDeadline(t time.Time) error { return nil }

// testAddr is an address: a string with a network name.
type testAddr string

func (a testAddr) Network() string { return "test" }
func (a testAddr) String() string  { return string(a) }

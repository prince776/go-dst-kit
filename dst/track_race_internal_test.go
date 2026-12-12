// The tracking layer's tests that don't need the race build out:
// registration, naming, the As-walk of the helpers. The garbage collector
// and testing.AllocsPerRun precision tests stay in track_internal_test.go
// (//go:build !race); the fakes both builds share are in
// trackfakes_internal_test.go.

package dst

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/internal/resourcetrack"
)

// Verifies: [leak-registered]
// At the tracking layer: opening through the wrapped filesystem
// registers one entry -- kind file, the name the caller asked for, the
// machine's host, its incarnation, the task that opened it and the open
// site's PCs -- and Close unregisters it, once.
// Fails if: an open registers nothing or registers twice, or an entry's
// kind, name, host or incarnation is wrong; if a failed open registers;
// or if Close leaves the entry open, counts a double Close, or stops
// forwarding to the wrapped file.
func TestTrackFS(t *testing.T) {
	reg := resourcetrack.New()
	m := testMachine("db")
	d := &fakeFS{}
	tf := newTrackFS(d, reg, m, nil)

	f, err := tf.OpenFile("held.txt", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	es := reg.OpenEntries()
	if len(es) != 1 {
		t.Fatalf("the open registered %d entries, want 1", len(es))
	}
	e := es[0]
	if e.Kind != resourcetrack.KindFile || e.Name != "held.txt" || e.Host != "db" || e.Inc != 0 {
		t.Errorf("the entry is %+v, want kind file, name held.txt, host db, incarnation 0", e)
	}
	if e.Task != "" {
		t.Errorf("the entry's task is %q, want empty outside a task", e.Task)
	}
	if len(e.PCs) == 0 {
		t.Error("the entry carries no open-site PCs")
	}

	// The write forwards to the wrapped file.
	if _, err := f.Write([]byte("hello")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if got := string(d.open["held.txt"].data); got != "hello" {
		t.Errorf("the wrapped file holds %q, want %q", got, "hello")
	}

	// Close unregisters once and forwards.
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !d.open["held.txt"].closed {
		t.Error("Close did not reach the wrapped file")
	}
	if st := reg.Stats(); st.Open != 0 || st.Closed != 1 {
		t.Errorf("stats after Close: %+v, want 0 open and 1 closed", st)
	}
	if err := f.Close(); err != nil { // a second Close forwards, counts once
		t.Fatalf("the second Close: %v", err)
	}
	if st := reg.Stats(); st.Closed != 1 {
		t.Errorf("stats after a double Close: %+v, want 1 closed", st)
	}

	// A failed open registers nothing.
	d.failOpen = errors.New("no")
	if _, err := tf.OpenFile("missing.txt", os.O_RDWR, 0o644); err == nil {
		t.Fatal("OpenFile succeeded on a failing filesystem")
	}
	if st := reg.Stats(); st.Open != 0 || st.Closed != 1 {
		t.Errorf("stats after the failed open: %+v, want unchanged", st)
	}
}

// Verifies: [leak-registered]
// At the tracking layer's filesystem locks: locking through the wrapped
// filesystem registers one entry -- kind lock, the name the caller
// asked for, the machine's host, its incarnation, the task that took it
// and the lock site's PCs -- and the unlock func unregisters it. A lock
// that fails registers nothing, and a filesystem that isn't a FileLocker
// reports ErrUnsupported in the helper's own words.
// Fails if: a lock registers nothing or registers twice, or an entry's
// kind, name, host or incarnation is wrong; if a failed lock registers;
// or if unlock leaves the entry open or the wrapped lock held, or a
// double unlock counts twice.
func TestTrackLockFile(t *testing.T) {
	reg := resourcetrack.New()
	m := testMachine("db")
	d := &lockerFS{}
	tf := newTrackFS(d, reg, m, nil)

	// The helper's path: As must find the wrapper first, so the lock
	// goes through it and registers.
	unlock, err := LockFile(tf, "FLOCK")
	if err != nil {
		t.Fatalf("LockFile: %v", err)
	}
	es := reg.OpenEntries()
	if len(es) != 1 {
		t.Fatalf("the lock registered %d entries, want 1", len(es))
	}
	e := es[0]
	if e.Kind != resourcetrack.KindLock || e.Name != "FLOCK" || e.Host != "db" || e.Inc != 0 {
		t.Errorf("the entry is %+v, want kind lock, name FLOCK, host db, incarnation 0", e)
	}
	if e.Task != "" {
		t.Errorf("the entry's task is %q, want empty outside a task", e.Task)
	}
	if len(e.PCs) == 0 {
		t.Error("the entry carries no lock-site PCs")
	}
	if !d.locked["FLOCK"] {
		t.Error("the wrapped filesystem holds no lock")
	}

	// A second lock of the held name fails as the contract says, and
	// registers nothing.
	if _, err := LockFile(tf, "FLOCK"); !errors.Is(err, ErrLocked) {
		t.Errorf("a second LockFile while held: %v, want ErrLocked", err)
	}
	if st := reg.Stats(); st.Open != 1 || st.Closed != 0 {
		t.Errorf("stats after the failed lock: %+v, want unchanged", st)
	}

	// Unlock unregisters the entry and releases the wrapped lock.
	if err := unlock(); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	if d.locked["FLOCK"] {
		t.Error("unlock did not release the wrapped lock")
	}
	if st := reg.Stats(); st.Open != 0 || st.Closed != 1 {
		t.Errorf("stats after unlock: %+v, want 0 open and 1 closed", st)
	}

	// A double unlock changes nothing in the registry.
	if err := unlock(); err != nil {
		t.Fatalf("the second unlock: %v", err)
	}
	if st := reg.Stats(); st.Open != 0 || st.Closed != 1 {
		t.Errorf("stats after a double unlock: %+v, want unchanged", st)
	}

	// Locking again after the unlock succeeds, registering again.
	unlock2, err := LockFile(tf, "FLOCK")
	if err != nil {
		t.Fatalf("LockFile after unlock: %v", err)
	}
	if st := reg.Stats(); st.Open != 1 || st.Closed != 1 {
		t.Errorf("stats after re-lock: %+v, want 1 open and 1 closed", st)
	}
	if err := unlock2(); err != nil {
		t.Fatalf("the re-lock's unlock: %v", err)
	}

	// A filesystem that isn't a FileLocker: the helper's own error, and
	// nothing registers.
	reg2 := resourcetrack.New()
	tf2 := newTrackFS(&fakeFS{}, reg2, testMachine("web"), nil)
	if _, err := LockFile(tf2, "FLOCK"); !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("LockFile on a non-locker filesystem: %v, want ErrUnsupported", err)
	}
	if st := reg2.Stats(); st.Open != 0 || st.Closed != 0 {
		t.Errorf("stats after the failed lock on a non-locker filesystem: %+v, want empty", st)
	}
}

// Verifies: [leak-registered]
// At the tracking layer's network: Listen, Dial, DialContext,
// ListenPacket and an accepted connection each register one entry of
// their kind, named as the user asked (a listener and its dials by
// address, an accepted conn by the listener's address and the accept's
// ordinal); Close unregisters each.
// Fails if: any of the four makes nothing or one registers twice; a
// kind, name or host is wrong; a failed Listen, Dial or ListenPacket
// registers; or a Close leaves its entry open.
func TestTrackNetKinds(t *testing.T) {
	reg := resourcetrack.New()
	m := testMachine("web")
	n := &fakeNet{}
	tn := newTrackNet(n, reg, m, nil)

	ln, err := tn.Listen("tcp", "localhost:7777")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	c, err := tn.Dial("tcp", "db:5432")
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	c2, err := tn.DialContext(context.Background(), "tcp", "db:5433")
	if err != nil {
		t.Fatalf("DialContext: %v", err)
	}
	pc, err := tn.ListenPacket("udp", ":5353")
	if err != nil {
		t.Fatalf("ListenPacket: %v", err)
	}
	ac, err := ln.Accept()
	if err != nil {
		t.Fatalf("Accept: %v", err)
	}
	_ = c2

	es := reg.OpenEntries()
	if len(es) != 5 {
		t.Fatalf("the four makes and the accept registered %d entries, want 5", len(es))
	}
	want := map[string]string{ // name -> kind
		"localhost:7777": resourcetrack.KindListener,
		"db:5432":        resourcetrack.KindConn,
		"db:5433":        resourcetrack.KindConn,
		":5353":          resourcetrack.KindPacketConn,
		// The accepted conn's name is the listener's address and the
		// accept's ordinal -- the user's arguments -- not the peer's
		// address, which would be a device call the user never made.
		"localhost:7777#1": resourcetrack.KindConn,
	}
	for _, e := range es {
		kind, ok := want[e.Name]
		if !ok {
			t.Errorf("an entry named %q was not asked for", e.Name)
			continue
		}
		if e.Kind != kind {
			t.Errorf("the entry for %q is kind %q, want %q", e.Name, e.Kind, kind)
		}
		if e.Host != "web" {
			t.Errorf("the entry for %q has host %q, want web", e.Name, e.Host)
		}
		delete(want, e.Name)
	}
	if len(want) != 0 {
		t.Errorf("no entry for %v", want)
	}

	// Every Close unregisters its entry.
	for _, h := range []interface{ Close() error }{ln, c, c2, pc, ac} {
		if err := h.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}
	if st := reg.Stats(); st.Open != 0 || st.Closed != 5 {
		t.Errorf("stats after the closes: %+v, want 0 open and 5 closed", st)
	}

	// A failed Listen registers nothing.
	n.fail = errors.New("no network")
	if _, err := tn.Listen("tcp", "localhost:7778"); err == nil {
		t.Fatal("Listen succeeded on a failing network")
	}
	if st := reg.Stats(); st.Open != 0 || st.Closed != 5 {
		t.Errorf("stats after the failed Listen: %+v, want unchanged", st)
	}
}

// Verifies: [leak-registered]
// At the tracking layer's temp files: the dst helpers find the wrapper
// as the TempMaker it mirrors (As takes the outermost), so a temp file
// comes back registered like any other open; a filesystem that is not a
// TempMaker reports through the helpers with the errors the helpers
// would, and nothing registers.
// Fails if: CreateTemp through the wrapper returns an untracked file or
// the wrong error; MkdirTemp or a failing inner create registers; or the
// non-TempMaker's PathError loses its Op or Path.
func TestTrackCreateTemp(t *testing.T) {
	reg := resourcetrack.New()
	m := testMachine("db")
	d := &tmpFS{}
	tf := newTrackFS(d, reg, m, nil)

	f, err := CreateTemp(tf, "tmp", "*.log")
	if err != nil {
		t.Fatalf("CreateTemp: %v", err)
	}
	es := reg.OpenEntries()
	if len(es) != 1 || es[0].Kind != resourcetrack.KindFile || es[0].Name != "tmp/*.log" {
		t.Fatalf("CreateTemp registered %v, want one file entry named tmp/*.log (the user's dir and pattern)", reg.OpenEntries())
	}
	// The entry's name came from the arguments: tracking must not have
	// asked the handle's Name, a device call the user never made.
	if n := d.open["created*.log"].named; n != 0 {
		t.Errorf("CreateTemp asked the file's Name %d times, want 0", n)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// MkdirTemp goes through the wrapper and registers nothing (a
	// directory is not a handle).
	if dir, err := MkdirTemp(tf, "tmp", "*.dir"); err != nil || dir != "tmp/*.dir" {
		t.Fatalf("MkdirTemp: (%q, %v)", dir, err)
	}
	if st := reg.Stats(); st.Open != 0 || st.Closed != 1 {
		t.Errorf("stats after MkdirTemp: %+v, want unchanged", st)
	}

	// A failing inner create reports and registers nothing.
	d.failTemp = errors.New("no")
	if _, err := CreateTemp(tf, "tmp", "*.log"); err == nil {
		t.Fatal("CreateTemp succeeded on a failing TempMaker")
	}
	if st := reg.Stats(); st.Open != 0 || st.Closed != 1 {
		t.Errorf("stats after the failed create: %+v, want unchanged", st)
	}
	d.failTemp = nil

	// The negative case: a filesystem that is not a TempMaker. The
	// wrapper mirrors the helpers' errors exactly.
	tf2 := newTrackFS(&fakeFS{}, reg, m, nil)
	_, err = CreateTemp(tf2, "tmp", "*.x")
	var pe *fs.PathError
	if !errors.As(err, &pe) || pe.Op != "createtemp" || pe.Path != "*.x" || !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("CreateTemp on a non-TempMaker: %v, want a createtemp PathError with ErrUnsupported", err)
	}
	_, err = MkdirTemp(tf2, "d", "*.x")
	if !errors.As(err, &pe) || pe.Op != "mkdirtemp" || pe.Path != "*.x" || !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("MkdirTemp on a non-TempMaker: %v, want a mkdirtemp PathError with ErrUnsupported", err)
	}
	if st := reg.Stats(); st.Open != 0 || st.Closed != 1 {
		t.Errorf("stats after the non-TempMaker calls: %+v, want unchanged", st)
	}
}

// Verifies: [leak-registered]
// The helpers over a World's FS open through the wrapper like any
// other open: a held handle from dst.Open or dst.Create counts as open
// in the registry under the name the user asked for, and Close
// unregisters it. (ReadFile, WriteFile, SyncDir and MmapRead's
// fallback open and close within the call or read the handle they are
// given; CreateTemp and DirFS's opens have their own tests.)
// Fails if: a helper's handle comes back unregistered, or a Close
// leaves its entry open.
func TestTrackOpenPaths(t *testing.T) {
	reg := resourcetrack.New()
	m := testMachine("db")
	d := &fakeFS{open: map[string]*fakeFile{}}
	tf := newTrackFS(d, reg, m, nil)

	f, err := Open(tf, "r.txt")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	g, err := Create(tf, "w.txt")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	es := reg.OpenEntries()
	names := []string{}
	for _, e := range es {
		if e.Kind != resourcetrack.KindFile {
			t.Errorf("the entry %q is kind %q, want file", e.Name, e.Kind)
		}
		names = append(names, e.Name)
	}
	if len(es) != 2 || names[0] != "r.txt" || names[1] != "w.txt" {
		t.Fatalf("Open and Create registered %v, want r.txt and w.txt", names)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := g.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if st := reg.Stats(); st.Open != 0 || st.Closed != 2 {
		t.Errorf("stats after the closes: %+v, want 0 open, 2 closed", st)
	}
}

// Verifies: [leak-registered]
// A DirFS of a tracked filesystem opens through the wrapper: every
// handle it hands out registers under the name the user opened, its
// helpers' transient opens register and close, and a name the subtree
// rejects registers nothing. The chain is the simulation's shape -- a
// cwdFS below the wrapper, whose own DirFS method is what the As-walk
// would find without trackFS.DirFS.
// Fails if: a DirFS open comes back unregistered (the As-walk reaching
// the cwdFS below and handing out a bare handle); a Close leaves its
// entry open; fs.ReadFile's transient open skips the registry; or a
// rejected name registers.
func TestTrackDirFS(t *testing.T) {
	reg := resourcetrack.New()
	m := testMachine("db")
	d := &fakeFS{open: map[string]*fakeFile{}}
	tf := newTrackFS(newCwdFS(d, ""), reg, m, nil)

	sub := DirFS(tf, "data")
	f, err := sub.Open("a.log")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	es := reg.OpenEntries()
	if len(es) != 1 || es[0].Kind != resourcetrack.KindFile || es[0].Name != "data/a.log" {
		t.Fatalf("DirFS Open registered %v, want one file entry named data/a.log", reg.OpenEntries())
	}
	if _, ok := d.open["data/a.log"]; !ok {
		t.Error("the open did not reach the filesystem below")
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if st := reg.Stats(); st.Open != 0 || st.Closed != 1 {
		t.Errorf("stats after Close: %+v, want 0 open, 1 closed", st)
	}

	// fs.ReadFile over the subtree goes to the subtree's own ReadFile,
	// the same device calls as without tracking: its open and close
	// happen inside the device's call, so nothing registers and nothing
	// ever shows as held.
	b, err := fs.ReadFile(sub, "b.log")
	if err != nil || len(b) != 0 {
		t.Fatalf("fs.ReadFile: (%q, %v)", b, err)
	}
	if st := reg.Stats(); st.Open != 0 || st.Closed != 1 {
		t.Errorf("stats after fs.ReadFile: %+v, want unchanged (0 open, 1 closed)", st)
	}

	// A name the subtree rejects registers nothing: os.DirFS checks
	// names with fs.ValidPath.
	if _, err := sub.Open("../x"); err == nil {
		t.Fatal(`Open("../x") succeeded, want an error`)
	}
	if st := reg.Stats(); st.Open != 0 || st.Closed != 1 {
		t.Errorf("stats after the rejected open: %+v, want unchanged", st)
	}
}

// Verifies: [as-unwraps]
// For the net.go helpers on the kit's own wrappers: a tracked conn,
// listener or packet conn hides the wrapped value's optional methods
// behind its Unwrap, and the helpers find them there (As walks the
// chain); a chain without the methods reports errors.ErrUnsupported.
// Fails if: a helper misses a method the wrapped value has, or finds a
// method the chain doesn't have, or a wrapper's own Close counts as the
// wrapped value's capability.
func TestNetHelpersUnwrap(t *testing.T) {
	th := trackHandle{reg: resourcetrack.New(), m: testMachine("h")}

	cc := &countedConn{}
	tc := newTrackedConn(th, "db:5432", cc)
	if err := CloseWrite(tc); err != nil {
		t.Errorf("CloseWrite through the tracked conn: %v", err)
	}
	if cc.nCloseWrite == 0 {
		t.Error("CloseWrite through the tracked conn never reached the wrapped conn")
	}
	if err := SetNoDelay(tc, true); err != nil {
		t.Errorf("SetNoDelay through the tracked conn: %v", err)
	}
	if cc.nNoDelay == 0 {
		t.Error("SetNoDelay through the tracked conn never reached the wrapped conn")
	}

	pc := &countedPC{}
	tp := newTrackedPacketConn(th, ":5353", pc)
	if _, _, err := ReadFromUDP(tp, make([]byte, 8)); err != nil {
		t.Errorf("ReadFromUDP through the tracked packet conn: %v", err)
	}
	if pc.nReadFromUDP == 0 {
		t.Error("ReadFromUDP through the tracked packet conn never reached the wrapped one")
	}

	ln := &countedLn{}
	tl := newTrackedListener(th, "localhost:7777", ln)
	if err := SetAcceptDeadline(tl, time.Unix(0, 0)); err != nil {
		t.Errorf("SetAcceptDeadline through the tracked listener: %v", err)
	}
	if ln.nSetDeadline == 0 {
		t.Error("SetAcceptDeadline through the tracked listener never reached the wrapped one")
	}

	// The negative case: nothing in the chain has the method. (The UDP
	// helpers always fall back to ReadFrom/WriteTo, so they never report
	// ErrUnsupported; the socket setters do.)
	bare := &bareConn{}
	if err := SetLinger(bare, 3); !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("SetLinger on a conn without the method: %v, want ErrUnsupported", err)
	}
	if err := CloseWrite(newTrackedConn(th, "x", bare)); !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("CloseWrite on a tracked conn whose chain lacks it: %v, want ErrUnsupported", err)
	}
}

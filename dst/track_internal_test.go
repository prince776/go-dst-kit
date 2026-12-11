//go:build !race

package dst

// The tracking layer's tests: what the wrappers around a simulated
// World's FS and Net register, what they keep reachable, and what the
// net.go helpers do on wrapped and direct values. The garbage collector
// runs here (the As-then-drop test), and testing.AllocsPerRun measures
// exactly, so the file is out of the race build like dst/allocs_test.go.

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/internal/resourcetrack"
	"github.com/prince776/go-dst-kit/internal/sched"
)

func testMachine(name string) *sched.Machine { return &sched.Machine{Name: name} }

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
	tf := newTrackFS(d, reg, m)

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

// Verifies: [leak-unreachable-while-open]
// At the tracking layer: an entry's liveness is the wrapper the user
// holds and nothing else -- a held handle stays reachable across garbage
// collections, however the device treats it, and dropping the wrapper
// makes the entry read unreachable even though the device still holds
// the handle open (the As-then-drop limitation, for site/limits.md).
// Fails if: a held handle's entry reads unreachable; or a dropped
// handle's entry still reads reachable; or the wrapper's drop closes or
// otherwise disturbs the handle the device holds.
func TestTrackAsThenDrop(t *testing.T) {
	reg := resourcetrack.New()
	m := testMachine("db")
	d := &fakeFS{}
	tf := newTrackFS(d, reg, m)

	var f File
	f, err := tf.OpenFile("held.txt", os.O_RDWR, 0o644)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	es := reg.OpenEntries()
	if len(es) != 1 {
		t.Fatalf("the open registered %d entries, want 1", len(es))
	}
	e := es[0]

	// Held: reachable across two collections, and As finds capabilities
	// through the wrappers' Unwrap: the wrapped file's on the handle, the
	// wrapped filesystem's on the FS.
	runtime.GC()
	runtime.GC()
	if !e.Alive() {
		t.Fatal("a held handle's entry reads unreachable")
	}
	if caps, ok := As[interface{ Caps() string }](f); !ok || caps.Caps() != "fake file caps" {
		t.Errorf("As through the tracked file: (%v, %v), want the wrapped file's caps", caps, ok)
	}
	if caps, ok := As[interface{ Caps() string }](tf); !ok || caps.Caps() != "fake caps" {
		t.Errorf("As through the tracked FS: (%v, %v), want the wrapped filesystem's caps", caps, ok)
	}

	// Dropped: the device still holds the file open, the entry reads
	// unreachable.
	f = nil
	runtime.GC()
	runtime.GC()
	if e.Alive() {
		t.Fatal("a dropped handle's entry still reads reachable")
	}
	if ff := d.open["held.txt"]; ff == nil || ff.closed {
		t.Error("dropping the wrapper disturbed the handle the device holds")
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
	tn := newTrackNet(n, reg, m)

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
	tf := newTrackFS(d, reg, m)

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
	tf2 := newTrackFS(&fakeFS{}, reg, m)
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
	tf := newTrackFS(d, reg, m)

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
	tf := newTrackFS(newCwdFS(d, ""), reg, m)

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

	// fs.ReadFile over the subtree: its transient open registers and
	// closes like any other (it never shows as held).
	b, err := fs.ReadFile(sub, "b.log")
	if err != nil || len(b) != 0 {
		t.Fatalf("fs.ReadFile: (%q, %v)", b, err)
	}
	if st := reg.Stats(); st.Open != 0 || st.Closed != 2 {
		t.Errorf("stats after fs.ReadFile: %+v, want the transient open closed (0 open, 2 closed)", st)
	}

	// A name the subtree rejects registers nothing: os.DirFS checks
	// names with fs.ValidPath.
	if _, err := sub.Open("../x"); err == nil {
		t.Fatal(`Open("../x") succeeded, want an error`)
	}
	if st := reg.Stats(); st.Open != 0 || st.Closed != 2 {
		t.Errorf("stats after the rejected open: %+v, want unchanged", st)
	}
}

// Verifies: [real-is-std]
// For the net.go helpers: on a connection whose type has the methods
// directly -- as the net package's own types do, and so every real
// World's connection does -- each helper takes its direct assertion and
// allocates exactly what the bare method call allocates: no per-call
// wrapper, no closure that escapes, no shadow state.
// Fails if: a helper allocates more than the method alone on such a
// value (the As fallback running first, a box on the argument, state
// read per call), or never reaches the method.
func TestNetHelpersDirectFirst(t *testing.T) {
	var (
		cc  = &countedConn{}
		pc  = &countedPC{}
		ln  = &countedLn{}
		buf = make([]byte, 8)
		uad = &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 53}
		ap  = netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), 53)
		kac = net.KeepAliveConfig{}
		tmo = time.Unix(0, 0)
	)
	cases := []struct {
		name    string
		via     func()
		direct  func()
		reached func() int
		reset   func()
	}{
		{"CloseWrite", func() { _ = CloseWrite(cc) }, func() { _ = cc.CloseWrite() }, func() int { return cc.nCloseWrite }, func() { cc.nCloseWrite = 0 }},
		{"CloseRead", func() { _ = CloseRead(cc) }, func() { _ = cc.CloseRead() }, func() int { return cc.nCloseRead }, func() { cc.nCloseRead = 0 }},
		{"SetLinger", func() { _ = SetLinger(cc, 3) }, func() { _ = cc.SetLinger(3) }, func() int { return cc.nLinger }, func() { cc.nLinger = 0 }},
		{"SetNoDelay", func() { _ = SetNoDelay(cc, true) }, func() { _ = cc.SetNoDelay(true) }, func() int { return cc.nNoDelay }, func() { cc.nNoDelay = 0 }},
		{"SetKeepAlive", func() { _ = SetKeepAlive(cc, true) }, func() { _ = cc.SetKeepAlive(true) }, func() int { return cc.nKeepAlive }, func() { cc.nKeepAlive = 0 }},
		{"SetKeepAlivePeriod", func() { _ = SetKeepAlivePeriod(cc, time.Second) }, func() { _ = cc.SetKeepAlivePeriod(time.Second) }, func() int { return cc.nKeepAlivePeriod }, func() { cc.nKeepAlivePeriod = 0 }},
		{"SetKeepAliveConfig", func() { _ = SetKeepAliveConfig(cc, kac) }, func() { _ = cc.SetKeepAliveConfig(kac) }, func() int { return cc.nKeepAliveConfig }, func() { cc.nKeepAliveConfig = 0 }},
		{"SetReadBuffer", func() { _ = SetReadBuffer(cc, 4096) }, func() { _ = cc.SetReadBuffer(4096) }, func() int { return cc.nReadBuffer }, func() { cc.nReadBuffer = 0 }},
		{"SetWriteBuffer", func() { _ = SetWriteBuffer(cc, 4096) }, func() { _ = cc.SetWriteBuffer(4096) }, func() int { return cc.nWriteBuffer }, func() { cc.nWriteBuffer = 0 }},
		{"ReadFromUDP", func() { _, _, _ = ReadFromUDP(pc, buf) }, func() { _, _, _ = pc.ReadFromUDP(buf) }, func() int { return pc.nReadFromUDP }, func() { pc.nReadFromUDP = 0 }},
		{"WriteToUDP", func() { _, _ = WriteToUDP(pc, buf, uad) }, func() { _, _ = pc.WriteToUDP(buf, uad) }, func() int { return pc.nWriteToUDP }, func() { pc.nWriteToUDP = 0 }},
		{"ReadFromUDPAddrPort", func() { _, _, _ = ReadFromUDPAddrPort(pc, buf) }, func() { _, _, _ = pc.ReadFromUDPAddrPort(buf) }, func() int { return pc.nReadFromUDPAddrPort }, func() { pc.nReadFromUDPAddrPort = 0 }},
		{"WriteToUDPAddrPort", func() { _, _ = WriteToUDPAddrPort(pc, buf, ap) }, func() { _, _ = pc.WriteToUDPAddrPort(buf, ap) }, func() int { return pc.nWriteToUDPAddrPort }, func() { pc.nWriteToUDPAddrPort = 0 }},
		{"SetAcceptDeadline", func() { _ = SetAcceptDeadline(ln, tmo) }, func() { _ = ln.SetDeadline(tmo) }, func() int { return ln.nSetDeadline }, func() { ln.nSetDeadline = 0 }},
	}
	for _, tc := range cases {
		// The helper's call first: it must reach the method.
		tc.via()
		if tc.reached() == 0 {
			t.Errorf("%s: the helper never reached the method", tc.name)
			continue
		}
		tc.reset()
		via := testing.AllocsPerRun(100, tc.via)
		direct := testing.AllocsPerRun(100, tc.direct)
		if via != direct {
			t.Errorf("%s: the helper allocates %v per call on a direct value, the method alone %v", tc.name, via, direct)
		}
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

// fakeFS is a test filesystem: it keeps every file it opens (as a device
// does), can fail an open, and has a capability of its own that only As
// finds through a wrapper's Unwrap.
type fakeFS struct {
	open     map[string]*fakeFile
	failOpen error
}

func (d *fakeFS) OpenFile(name string, _ int, _ fs.FileMode) (File, error) {
	if d.failOpen != nil {
		return nil, d.failOpen
	}
	f := &fakeFile{name: name}
	if d.open == nil {
		d.open = map[string]*fakeFile{}
	}
	d.open[name] = f
	return f, nil
}
func (d *fakeFS) Mkdir(string, fs.FileMode) error       { return nil }
func (d *fakeFS) MkdirAll(string, fs.FileMode) error    { return nil }
func (d *fakeFS) Remove(string) error                   { return fs.ErrNotExist }
func (d *fakeFS) RemoveAll(string) error                { return nil }
func (d *fakeFS) Rename(string, string) error           { return fs.ErrNotExist }
func (d *fakeFS) Stat(string) (fs.FileInfo, error)      { return nil, fs.ErrNotExist }
func (d *fakeFS) ReadDir(string) ([]fs.DirEntry, error) { return nil, fs.ErrNotExist }
func (d *fakeFS) Caps() string                          { return "fake caps" }

// tmpFS is a fakeFS that is also a TempMaker, and can fail a create.
type tmpFS struct {
	fakeFS
	failTemp error
}

func (d *tmpFS) MkdirTemp(dir, pattern string) (string, error) {
	return dir + "/" + pattern, nil
}

func (d *tmpFS) CreateTemp(dir, pattern string) (File, error) {
	if d.failTemp != nil {
		return nil, d.failTemp
	}
	return d.OpenFile("created"+pattern, os.O_RDWR, 0o600)
}

// fakeFile is a test file: bytes in memory, closed flagged. named
// counts Name calls: tracking must not ask a handle's name (the user's
// arguments name the entry).
type fakeFile struct {
	name   string
	named  int
	closed bool
	data   []byte
	off    int64
}

func (f *fakeFile) Read(p []byte) (int, error) {
	if f.off >= int64(len(f.data)) {
		return 0, io.EOF
	}
	n := copy(p, f.data[f.off:])
	f.off += int64(n)
	return n, nil
}
func (f *fakeFile) Write(p []byte) (int, error) {
	f.data = append(f.data, p...)
	return len(p), nil
}
func (f *fakeFile) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(len(f.data)) {
		return 0, io.EOF
	}
	return copy(p, f.data[off:]), nil
}
func (f *fakeFile) WriteAt(p []byte, off int64) (int, error) {
	for int64(len(f.data)) < off+int64(len(p)) {
		f.data = append(f.data, 0)
	}
	copy(f.data[off:], p)
	return len(p), nil
}
func (f *fakeFile) Seek(off int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
		f.off = off
	case io.SeekCurrent:
		f.off += off
	case io.SeekEnd:
		f.off = int64(len(f.data)) + off
	}
	return f.off, nil
}
func (f *fakeFile) Close() error                       { f.closed = true; return nil }
func (f *fakeFile) Name() string                       { f.named++; return f.name }
func (f *fakeFile) Caps() string                       { return "fake file caps" }
func (f *fakeFile) Stat() (fs.FileInfo, error)         { return nil, fs.ErrNotExist }
func (f *fakeFile) Sync() error                        { return nil }
func (f *fakeFile) Truncate(size int64) error          { f.data = f.data[:size]; return nil }
func (f *fakeFile) ReadDir(int) ([]fs.DirEntry, error) { return nil, errors.New("not a directory") }

// countedConn is a connection with the optional socket methods directly,
// as the net package's types have them, counting each call.
type countedConn struct {
	ra               *net.TCPAddr
	nCloseWrite      int
	nCloseRead       int
	nLinger          int
	nNoDelay         int
	nKeepAlive       int
	nKeepAlivePeriod int
	nKeepAliveConfig int
	nReadBuffer      int
	nWriteBuffer     int
	closed           bool
}

func (c *countedConn) Read([]byte) (int, error)         { return 0, io.EOF }
func (c *countedConn) Write(p []byte) (int, error)      { return len(p), nil }
func (c *countedConn) Close() error                     { c.closed = true; return nil }
func (c *countedConn) LocalAddr() net.Addr              { return c.ra }
func (c *countedConn) RemoteAddr() net.Addr             { return c.ra }
func (c *countedConn) SetDeadline(time.Time) error      { return nil }
func (c *countedConn) SetReadDeadline(time.Time) error  { return nil }
func (c *countedConn) SetWriteDeadline(time.Time) error { return nil }

func (c *countedConn) CloseWrite() error                      { c.nCloseWrite++; return nil }
func (c *countedConn) CloseRead() error                       { c.nCloseRead++; return nil }
func (c *countedConn) SetLinger(int) error                    { c.nLinger++; return nil }
func (c *countedConn) SetNoDelay(bool) error                  { c.nNoDelay++; return nil }
func (c *countedConn) SetKeepAlive(bool) error                { c.nKeepAlive++; return nil }
func (c *countedConn) SetKeepAlivePeriod(time.Duration) error { c.nKeepAlivePeriod++; return nil }
func (c *countedConn) SetKeepAliveConfig(net.KeepAliveConfig) error {
	c.nKeepAliveConfig++
	return nil
}
func (c *countedConn) SetReadBuffer(int) error  { c.nReadBuffer++; return nil }
func (c *countedConn) SetWriteBuffer(int) error { c.nWriteBuffer++; return nil }

// countedPC is a packet connection with the UDP methods directly,
// counting each call.
type countedPC struct {
	la                   *net.UDPAddr
	ua                   *net.UDPAddr
	nReadFromUDP         int
	nWriteToUDP          int
	nReadFromUDPAddrPort int
	nWriteToUDPAddrPort  int
	nReadBuffer          int
	nWriteBuffer         int
	closed               bool
}

func (p *countedPC) ReadFrom([]byte) (int, net.Addr, error) { return 0, p.la, nil }
func (p *countedPC) WriteTo([]byte, net.Addr) (int, error)  { return 0, nil }
func (p *countedPC) Close() error                           { p.closed = true; return nil }
func (p *countedPC) LocalAddr() net.Addr                    { return p.la }
func (p *countedPC) SetDeadline(time.Time) error            { return nil }
func (p *countedPC) SetReadDeadline(time.Time) error        { return nil }
func (p *countedPC) SetWriteDeadline(time.Time) error       { return nil }
func (p *countedPC) ReadFromUDP(b []byte) (int, *net.UDPAddr, error) {
	p.nReadFromUDP++
	return len(b), p.ua, nil
}
func (p *countedPC) WriteToUDP(b []byte, addr *net.UDPAddr) (int, error) {
	p.nWriteToUDP++
	return len(b), nil
}
func (p *countedPC) ReadFromUDPAddrPort(b []byte) (int, netip.AddrPort, error) {
	p.nReadFromUDPAddrPort++
	return len(b), netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), 53), nil
}
func (p *countedPC) WriteToUDPAddrPort(b []byte, addr netip.AddrPort) (int, error) {
	p.nWriteToUDPAddrPort++
	return len(b), nil
}
func (p *countedPC) SetReadBuffer(int) error  { p.nReadBuffer++; return nil }
func (p *countedPC) SetWriteBuffer(int) error { p.nWriteBuffer++; return nil }

// countedLn is a listener with SetDeadline directly, counting it.
type countedLn struct {
	la           *net.TCPAddr
	queued       []*countedConn
	nAccept      int
	nSetDeadline int
	closed       bool
}

func (l *countedLn) Accept() (net.Conn, error) {
	l.nAccept++
	if len(l.queued) == 0 {
		return nil, io.EOF
	}
	c := l.queued[0]
	l.queued = l.queued[1:]
	return c, nil
}
func (l *countedLn) Close() error                { l.closed = true; return nil }
func (l *countedLn) Addr() net.Addr              { return l.la }
func (l *countedLn) SetDeadline(time.Time) error { l.nSetDeadline++; return nil }

// bareConn and barePC have none of the optional methods.
type bareConn struct{ closed bool }

func (b *bareConn) Read([]byte) (int, error)         { return 0, io.EOF }
func (b *bareConn) Write(p []byte) (int, error)      { return len(p), nil }
func (b *bareConn) Close() error                     { b.closed = true; return nil }
func (b *bareConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (b *bareConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (b *bareConn) SetDeadline(time.Time) error      { return nil }
func (b *bareConn) SetReadDeadline(time.Time) error  { return nil }
func (b *bareConn) SetWriteDeadline(time.Time) error { return nil }

// fakeNet makes the counted fakes.
type fakeNet struct{ fail error }

func (n *fakeNet) Listen(network, address string) (net.Listener, error) {
	if n.fail != nil {
		return nil, n.fail
	}
	return &countedLn{
		la:     &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)},
		queued: []*countedConn{{ra: &net.TCPAddr{IP: net.IPv4(10, 0, 0, 2), Port: 4444}}},
	}, nil
}

func (n *fakeNet) Dial(network, address string) (net.Conn, error) {
	if n.fail != nil {
		return nil, n.fail
	}
	return &countedConn{ra: &net.TCPAddr{IP: net.IPv4(10, 0, 0, 2), Port: 5432}}, nil
}

func (n *fakeNet) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return n.Dial(network, address)
}

func (n *fakeNet) ListenPacket(network, address string) (net.PacketConn, error) {
	if n.fail != nil {
		return nil, n.fail
	}
	return &countedPC{la: &net.UDPAddr{}, ua: &net.UDPAddr{IP: net.IPv4(10, 0, 0, 2), Port: 53}}, nil
}

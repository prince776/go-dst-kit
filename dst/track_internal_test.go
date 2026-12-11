//go:build !race

package dst

// The tracking layer's two precision tests: TestTrackAsThenDrop runs the
// garbage collector (weak-pointer liveness), and TestNetHelpersDirectFirst
// measures testing.AllocsPerRun exactly. Both need the race build out, like
// dst/allocs_test.go; everything else in the layer's tests runs under -race
// (track_race_internal_test.go), and the fakes both builds share are in
// trackfakes_internal_test.go.

import (
	"net"
	"net/netip"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/internal/resourcetrack"
)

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

// Verifies: [leak-unreachable-while-open]
// At the tracking layer's locks: a held advisory lock's entry liveness
// is the unlock func the user holds and nothing else -- a held lock
// stays reachable across garbage collections, and dropping the unlock
// func without calling it (rosedb's directory-lock shape: the lock
// outlives every reference to it, still held by the filesystem) makes
// the entry read unreachable while it stays open.
// Fails if: a held lock's entry reads unreachable; a dropped lock's
// entry still reads reachable; or dropping the unlock func closes or
// otherwise disturbs the lock the filesystem holds.
func TestTrackLockLiveness(t *testing.T) {
	reg := resourcetrack.New()
	m := testMachine("db")
	d := &lockerFS{}
	tf := newTrackFS(d, reg, m)

	unlock, err := LockFile(tf, "FLOCK")
	if err != nil {
		t.Fatalf("LockFile: %v", err)
	}
	es := reg.OpenEntries()
	if len(es) != 1 {
		t.Fatalf("the lock registered %d entries, want 1", len(es))
	}
	e := es[0]

	// Held: reachable across two collections -- the unlock func is the
	// only thing keeping the entry's handle alive. The nil read after
	// the collections is what keeps the reference live across them: a
	// variable the code stops reading before a GC may have its slot
	// reused, and the GC would then see nothing holding the unlock func.
	runtime.GC()
	runtime.GC()
	if unlock == nil {
		t.Fatal("LockFile returned no unlock func")
	}
	if !e.Alive() {
		t.Fatal("a held lock's entry reads unreachable")
	}

	// Dropped: the filesystem still holds the lock, the entry reads
	// unreachable, and the entry stays open -- nothing closed it.
	unlock = nil
	runtime.GC()
	runtime.GC()
	if e.Alive() {
		t.Fatal("a dropped lock's entry still reads reachable")
	}
	if !d.locked["FLOCK"] {
		t.Error("dropping the unlock func disturbed the lock the filesystem holds")
	}
	if st := reg.Stats(); st.Open != 1 || st.Closed != 0 {
		t.Errorf("stats after the drop: %+v, want the lock still open", st)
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
// read per call), never reaches the method, or reaches As on such a
// value: on it As behaves and allocates identically to the direct
// assertion, so the As observation point is what makes "direct first"
// observable at all -- without it, deleting a helper's direct assertion
// would leave this test passing.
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
	// The observation point: on a direct value As is indistinguishable
	// from the direct assertion (same behaviour, same allocations), so
	// only counting As's calls tells the helpers' direct-first order
	// from an As-first one.
	var asCalls int
	saved := asSeenForTest
	asSeenForTest = func(any) { asCalls++ }
	defer func() { asSeenForTest = saved }()

	for _, tc := range cases {
		asCalls = 0
		// The helper's call first: it must reach the method.
		tc.via()
		if tc.reached() == 0 {
			t.Errorf("%s: the helper never reached the method", tc.name)
			continue
		}
		if asCalls != 0 {
			t.Errorf("%s: the helper reached As %d times on a direct value; it must take its direct assertion", tc.name, asCalls)
		}
		tc.reset()
		via := testing.AllocsPerRun(100, tc.via)
		direct := testing.AllocsPerRun(100, tc.direct)
		if via != direct {
			t.Errorf("%s: the helper allocates %v per call on a direct value, the method alone %v", tc.name, via, direct)
		}
	}
}

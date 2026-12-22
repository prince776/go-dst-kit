// Package devicetest is the contract suite for filesystems and networks:
// its file checks hold a dst.FS to the os package's semantics, its network
// checks a dst.Net to the net package's. The same checks run against the real
// World's (the OS's), the built-in simulated devices, and any device of a
// test's own, simulated (FS, Net) or real (RealFS, RealNet), so a device
// that passes them behaves, to the code above it, like the thing it
// replaces.
//
// They check live behaviour only: what a crash may lose is the device's
// own rules (simdisk's are in its package doc), which no suite can know.
//
//	func TestMyDisk(t *testing.T) {
//		devicetest.FS(t, func(env sim.Env) device.Disk { return mydisk.New(env) })
//	}
//
// A check runs on a fresh World whose FS (or Net) is the one under test:
// an empty filesystem; a network on which the World's host listens and
// dials itself as "localhost". It fails by panicking with a Failure, in
// the goroutine that runs it, so it works the same in both Worlds.
//
// A network may have no datagrams. It says so by returning an error for
// which errors.Is(err, errors.ErrUnsupported) holds from ListenPacket
// (and from Dial("udp", ...)), as a socket without an optional method
// makes its dst helper say ErrUnsupported. Net and RealNet then skip each
// datagram check ("udp/...") and log one line for it with t.Logf, "NAME:
// skipped, why", so a test of a network that does have datagrams can
// assert that nothing was skipped. Any other error fails the check.
// Streams are not optional.
//
// Verified:
//   - [no-datagrams-skips] A network whose ListenPacket says
//     errors.ErrUnsupported fails no datagram check and has each logged
//     as skipped, once; one whose ListenPacket fails otherwise fails
//     them all; the built-in network and the OS's skip none.
//   - [suite-catches] A filesystem that breaks os semantics fails FS and
//     RealFS, naming the check it breaks, and one that keeps them passes;
//     likewise a network that breaks net semantics fails Net and RealNet.
//   - [lifecycle-catches] A simulated network that breaks what the runner
//     tells it (device.Network: a Heal that delivers nothing held, a
//     host attachment whose Crash keeps the host's sockets, or whose
//     ProcessGone keeps a dead process's) fails NetLifecycle, naming
//     the checks it breaks; simnet passes it.
//
// NetLifecycle holds a simulated network to the runner's side of its
// contract, which the net package's semantics don't cover: a partition
// holds and Heal delivers in order; a powered-off host is silent, and a
// reset answers its peer after it is back; a killed process's peer reads
// what it wrote, then EOF; a connection it hadn't accepted yet hears
// nothing of a power loss and is reset by a kill; a server bound to a
// loopback address is reached from its own host only; nothing of a boot reaches the next; what a
// partition held of a host's writes dies with its power; a host frozen
// whole answers no dial, and reads what was sent to it when it runs
// again.
//
// Depends on: device, dst, dsttest, realworld
package devicetest

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/internal/runhook"
	"github.com/prince776/go-dst-kit/realworld"
	"github.com/prince776/go-dst-kit/sim"
)

// inProcessForTest, when true, runs the simulated suites' sweeps in the
// calling process instead of worker processes. Only the kit's own tests set
// it (export_test.go), for their many chained sweeps: the suite's checks
// hold a device to the same contracts either way ([exec-same]), and a
// worker process per seed of each check would spend more starting (about a
// second under -race) than running. The shipped suite keeps its sweeps in
// worker processes.
var inProcessForTest bool

// inProcess returns opts with its runs in this process when
// inProcessForTest is set, else opts unchanged.
func inProcess(opts dsttest.Options) dsttest.Options {
	if inProcessForTest {
		opts = runhook.InProcess(opts).(dsttest.Options)
	}
	return opts
}

// Failure is a failed check.
type Failure string

// skip ends a check the network under test can't be asked: it has no
// datagrams.
type skip string

// skipNote is the key a simulated check's skip is noted under.
const skipNote = "devicetest: skipped"

// runCheck runs c on w and returns why it was skipped ("" if it ran).
func runCheck(c Check, w *dst.World) (skipped string) {
	defer func() {
		if r := recover(); r != nil {
			s, ok := r.(skip)
			if !ok {
				panic(r)
			}
			skipped = string(s)
		}
	}()
	c.Fn(w)
	return ""
}

func failf(format string, args ...any) { panic(Failure(fmt.Sprintf(format, args...))) }

// Check is one contract check: Fn runs on a fresh World.
type Check struct {
	Name string
	Fn   func(w *dst.World)
}

// Seeds the simulated suites run each check with.
const (
	fsSeeds  = 5
	netSeeds = 20
)

// FS runs the file checks against a simulated disk: each check on the root disk
// newDisk makes for a fresh host, in a dsttest run with no faults, for
// 5 seeds. Each failure is reported with t.Errorf (the suite never stops
// t), naming the check and the seed. In a -race build it also checks
// fs/race-between-calls, with race detection on (dsttest.Options.Race):
// that the disk hides no program race between two tasks' calls, as a
// lock of its own held across calls would.
//
// Verified:
//   - [fs-race-between-calls] In a -race build, FS fails a disk that
//     orders its callers with a lock of its own (a sync.Mutex or a
//     dst.Mutex around every call), naming fs/race-between-calls, and
//     passes the built-in disk and a user-written one that doesn't.
func FS(t testing.TB, newDisk func(env sim.Env) device.Disk) {
	t.Helper()
	for _, c := range fsChecks {
		simCheck(t, c, fsSeeds, dsttest.Options{}, dsttest.RootDisk(newDisk))
	}
	fsRaceSeen(t, newDisk) // a -race build only
}

// Net runs the network checks against a simulated network: each check on a
// host of a run whose network newNet makes, with no faults, for 20
// seeds. Failures are reported as FS's are. In a -race build it also
// checks net/race-between-calls, as FS checks fs/race-between-calls.
//
// Verified:
//   - [net-race-between-calls] In a -race build, Net fails a network
//     that orders its callers with a lock of its own (around every Dial
//     and connection Write), naming net/race-between-calls, and passes
//     the built-in network and a user-written one that doesn't.
func Net(t testing.TB, newNet func(env sim.Env) device.Network) {
	t.Helper()
	for _, c := range netChecks {
		simCheck(t, c, netSeeds, dsttest.Options{Network: newNet})
	}
	netRaceSeen(t, newNet) // a -race build only
}

// simCheck runs c on host "dut" for seeds 1..n.
func simCheck(t testing.TB, c Check, n int, opts dsttest.Options, mo ...dsttest.HostOption) {
	t.Helper()
	opts = inProcess(opts)
	opts.Seeds, opts.FirstSeed = n, 1
	opts.FaultPhase, opts.RecoveryPhase = time.Second, time.Minute
	opts.KeepGoing = true
	rep := dsttest.Sweep(t, opts, func(h *dsttest.Harness) {
		done := false
		h.Host("dut", func(w *dst.World) {
			if done {
				return // a restart: the check ran
			}
			if why := runCheck(c, w); why != "" {
				h.Note(skipNote, why)
			}
			done = true
		}, mo...)
		h.Final("the check finished", func(*dst.World) error {
			if !done {
				return errors.New("it never returned")
			}
			return nil
		})
	})
	for _, r := range rep.Failed {
		t.Errorf("%s (seed %d): %v", c.Name, r.Seed, r.Err)
	}
	if why := dsttest.NotesOf[string](rep, skipNote); len(why) > 0 {
		t.Logf("%s: skipped, %s", c.Name, why[0])
	}
}

// RealFS runs the file checks against a filesystem for the real World: each
// check on a World whose FS is newFS() (realworld.Options.FS), which must
// be empty. Failures are reported as FS's are.
func RealFS(t testing.TB, newFS func() dst.FS) {
	t.Helper()
	for _, c := range fsChecks {
		if _, err := realCheck(c, realworld.Options{FS: newFS()}); err != nil {
			t.Errorf("%s: %v", c.Name, err)
		}
	}
}

// RealNet runs the network checks against a network for the real World (nil: the
// OS's): each check on a World whose Net is network.
func RealNet(t testing.TB, network dst.Net) {
	t.Helper()
	for _, c := range netChecks {
		skipped, err := realCheck(c, realworld.Options{Net: network})
		if err != nil {
			t.Errorf("%s: %v", c.Name, err)
		}
		if skipped != "" {
			t.Logf("%s: skipped, %s", c.Name, skipped)
		}
	}
}

// realCheck runs c on a real World, turning its panic into an error; it
// reports why it was skipped, if it was.
func realCheck(c Check, opts realworld.Options) (skipped string, err error) {
	done := make(chan error, 1) // buffered: a check that outlives its timeout can still finish
	var skip string
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- fmt.Errorf("%v", r)
			}
		}()
		skip = runCheck(c, realworld.New(opts)) //dst:ok real-world: the suite's real-World run, never inside a simulation
		done <- nil
	}()
	// A check that hangs is a failure that names it, not a suite that
	// stalls until the test binary's timeout.
	select {
	case err = <-done:
		return skip, err
	case <-time.After(realCheckTimeout): //dst:ok real-world: the suite's real-World run, never inside a simulation
		return "", fmt.Errorf("check %s did not finish within %v", c.Name, realCheckTimeout)
	}
}

// realCheckTimeout bounds one check on the real World: generous, for a
// loaded machine.
const realCheckTimeout = 2 * time.Minute

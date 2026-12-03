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
// Verified:
//   - [suite-catches] A filesystem that breaks os semantics fails FS and
//     RealFS, naming the check it breaks, and one that keeps them passes;
//     likewise a network that breaks net semantics fails Net and RealNet.
//   - [lifecycle-catches] A simulated network that breaks what the runner
//     tells it (device.Network: a Heal that delivers nothing held, a
//     HostDown that keeps a host's sockets) fails NetLifecycle, naming
//     the checks it breaks; simnet passes it.
//
// NetLifecycle holds a simulated network to the runner's side of its
// contract, which the net package's semantics don't cover: a partition
// holds and Heal delivers in order; a powered-off host is silent, and a
// reset answers its peer after it is back; a killed process's peer reads
// what it wrote, then EOF; nothing of a boot reaches the next; what a
// partition held of a host's writes dies with its power.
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
	"github.com/prince776/go-dst-kit/realworld"
	"github.com/prince776/go-dst-kit/sim"
)

// Failure is a failed check.
type Failure string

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
// t), naming the check and the seed.
func FS(t testing.TB, newDisk func(env sim.Env) device.Disk) {
	t.Helper()
	for _, c := range fsChecks {
		simCheck(t, c, fsSeeds, dsttest.Options{}, dsttest.RootDisk(newDisk))
	}
}

// Net runs the network checks against a simulated network: each check on a
// host of a run whose network newNet makes, with no faults, for 20
// seeds. Failures are reported as FS's are.
func Net(t testing.TB, newNet func(env sim.Env) device.Network) {
	t.Helper()
	for _, c := range netChecks {
		simCheck(t, c, netSeeds, dsttest.Options{Network: newNet})
	}
}

// simCheck runs c on host "dut" for seeds 1..n.
func simCheck(t testing.TB, c Check, n int, opts dsttest.Options, mo ...dsttest.HostOption) {
	t.Helper()
	opts.Seeds, opts.FirstSeed = n, 1
	opts.FaultPhase, opts.RecoveryPhase = time.Second, time.Minute
	opts.KeepGoing = true
	rep := dsttest.Sweep(t, opts, func(h *dsttest.Harness) {
		done := false
		h.Host("dut", func(w *dst.World) {
			if done {
				return // a restart: the check ran
			}
			c.Fn(w)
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
}

// RealFS runs the file checks against a filesystem for the real World: each
// check on a World whose FS is newFS() (realworld.Options.FS), which must
// be empty. Failures are reported as FS's are.
func RealFS(t testing.TB, newFS func() dst.FS) {
	t.Helper()
	for _, c := range fsChecks {
		if err := realCheck(c, realworld.Options{FS: newFS()}); err != nil {
			t.Errorf("%s: %v", c.Name, err)
		}
	}
}

// RealNet runs the network checks against a network for the real World (nil: the
// OS's): each check on a World whose Net is network.
func RealNet(t testing.TB, network dst.Net) {
	t.Helper()
	for _, c := range netChecks {
		if err := realCheck(c, realworld.Options{Net: network}); err != nil {
			t.Errorf("%s: %v", c.Name, err)
		}
	}
}

// realCheck runs c on a real World, turning its panic into an error.
func realCheck(c Check, opts realworld.Options) error {
	done := make(chan error)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- fmt.Errorf("%v", r)
			}
		}()
		c.Fn(realworld.New(opts))
		done <- nil
	}()
	return <-done
}

package dsttest

import (
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/sim"
)

// rec records the lifecycle calls it gets.
type rec struct {
	name    string
	log     *[]string
	stopped func() bool // every process of the host is dead
}

func (r *rec) Crash() {
	note := "crash " + r.name
	if !r.stopped() {
		note += " (processes still up)"
	}
	*r.log = append(*r.log, note)
}
func (r *rec) ProcessGone(p string) { *r.log = append(*r.log, "gone "+r.name+" "+p) }
func (r *rec) Restart()             { *r.log = append(*r.log, "restart "+r.name) }
func (r *rec) Pause()               { *r.log = append(*r.log, "pause "+r.name) }
func (r *rec) Resume()              { *r.log = append(*r.log, "resume "+r.name) }

// crashWrap implements Crasher itself (and doesn't pass it on); it
// implements nothing else, so the rest reach what it wraps.
type crashWrap struct {
	in  *rec
	log *[]string
}

func (w crashWrap) Crash()      { *w.log = append(*w.log, "crash "+w.in.name+"'s wrapper") }
func (w crashWrap) Unwrap() any { return w.in }

// plainWrap implements nothing: every call reaches what it wraps.
type plainWrap struct{ in *rec }

func (w plainWrap) Unwrap() any { return w.in }

// recNet is the default network whose attachment for host "h" records
// the lifecycle calls it gets, as "net", and passes them on.
type recNet struct {
	device.Network
	mk   func(name string) *rec
	seen *sim.Host // host "h", as the network sees it
}

func (n recNet) Attach(h sim.Host) device.HostNet {
	a := n.Network.Attach(h)
	if h.Name() != "h" {
		return a
	}
	*n.seen = h
	return recAtt{a, n.mk("net")}
}

type recAtt struct {
	device.HostNet
	rec *rec
}

func (a recAtt) Crash() {
	a.rec.Crash()
	a.HostNet.Crash()
}

func (a recAtt) ProcessGone(p string) {
	a.rec.ProcessGone(p)
	a.HostNet.ProcessGone(p)
}
func (a recAtt) Restart() { a.rec.Restart() }

func (a recAtt) Pause() {
	a.rec.Pause()
	if p, ok := dst.As[sim.Pauser](a.HostNet); ok {
		p.Pause()
	}
}

func (a recAtt) Resume() {
	a.rec.Resume()
	if p, ok := dst.As[sim.Pauser](a.HostNet); ok {
		p.Resume()
	}
}

// Verifies: [lifecycle-order] [as-unwraps] [freeze-is-heard]
// Fails if: a kill doesn't send ProcessGone to each component in name
// order (whatever order they were made in), or sends Crash; a power loss
// sends ProcessGone, or Crash before every process stopped, or out of
// name order; the power-on doesn't Restart each in name order before the
// processes boot; a call is made twice; or a wrapper that implements
// Crasher doesn't take the call alone (it reaches what it wraps), or one
// that doesn't keeps it from what it wraps; or the host's network
// attachment doesn't hear each event once, after every other component of
// the host (a Restart too, when it is a sim.Restarter), or hears another
// host's; a paused process sends a component anything; a host's freeze
// doesn't send Pause to each Pauser in the same order (the attachment
// last), or its end Resume; a power loss during a freeze sends a Resume;
// or sim.Host's Paused isn't true from the Pause to the Resume or power
// loss that ends it, and false otherwise.
func TestLifecycleOrder(t *testing.T) {
	var log []string
	reached := false
	var host *Host
	var side *Process
	stopped := func() bool { return host.Processes()[0].Dead() && side.Dead() }
	mk := func(name string) *rec { return &rec{name: name, log: &log, stopped: stopped} }
	var seen sim.Host
	network := func(env sim.Env) device.Network { return recNet{DefaultNetwork(env), mk, &seen} }
	// mark ends a step of the test, noting whether the network sees the
	// host frozen.
	mark := func() {
		if seen.Paused() {
			log = append(log, "frozen")
		}
		log = append(log, "|")
	}
	res := runSeed(1, Options{Faults: fault.Mix{}, FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond, Network: network}, func(h *Harness) {
		host = h.Host("h", func(w *dst.World) {
			log = append(log, "boot h")
			w.Sleep(time.Hour)
		},
			Device("d-plain", func(sim.Env) plainWrap { return plainWrap{mk("d")} }),
			Device("c-wrapped", func(sim.Env) crashWrap { return crashWrap{mk("c"), &log} }),
			Device("b", func(sim.Env) *rec { return mk("b") }),
			Device("a", func(sim.Env) *rec { return mk("a") }))
		side = h.Process(host, "side", func(w *dst.World) {
			log = append(log, "boot h/side")
			w.Sleep(time.Hour)
		})
		h.Go(func(w *dst.World) {
			w.Sleep(10 * time.Millisecond)
			log = nil
			side.Pause()
			mark()
			side.Resume()
			side.Kill()
			mark()
			host.Pause()
			mark()
			host.Resume()
			mark()
			host.Pause()
			mark()
			host.PowerOff()
			mark()
			host.PowerOn()
			w.Sleep(10 * time.Millisecond)
			reached = true
		})
	}, nil)
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	want := []string{
		"|", // a paused process: nothing
		"gone a h/side", "gone b h/side", "gone c h/side", "gone d h/side", "gone net h/side", "|",
		"pause a", "pause b", "pause c", "pause d", "pause net", "frozen", "|",
		"resume a", "resume b", "resume c", "resume d", "resume net", "|",
		"pause a", "pause b", "pause c", "pause d", "pause net", "frozen", "|",
		"crash a", "crash b", "crash c's wrapper", "crash d", "crash net", "|",
		"restart a", "restart b", "restart c", "restart d", "restart net", "boot h", "boot h/side",
	}
	if got := strings.Join(log, ", "); !reached || got != strings.Join(want, ", ") {
		t.Fatalf("reached the end: %v\ngot  %s\nwant %s", reached, got, strings.Join(want, ", "))
	}
}

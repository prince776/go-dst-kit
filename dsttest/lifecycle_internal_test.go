package dsttest

import (
	"strings"
	"testing"
	"time"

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

// Verifies: [lifecycle-order] [as-unwraps]
// Fails if: a kill doesn't send ProcessGone to each component in name
// order (whatever order they were made in), or sends Crash; a power loss
// sends ProcessGone, or Crash before every process stopped, or out of
// name order; the power-on doesn't Restart each in name order before the
// processes boot; a call is made twice; or a wrapper that implements
// Crasher doesn't take the call alone (it reaches what it wraps), or one
// that doesn't keeps it from what it wraps.
func TestLifecycleOrder(t *testing.T) {
	var log []string
	reached := false
	res := runSeed(1, Options{Faults: fault.Mix{}, FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond}, func(h *Harness) {
		var host *Host
		var side *Process
		stopped := func() bool { return host.Processes()[0].Dead() && side.Dead() }
		mk := func(name string) *rec { return &rec{name: name, log: &log, stopped: stopped} }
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
			side.Kill()
			log = append(log, "|")
			host.PowerOff()
			log = append(log, "|")
			host.PowerOn()
			w.Sleep(10 * time.Millisecond)
			reached = true
		})
	}, nil)
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	want := []string{
		"gone a h/side", "gone b h/side", "gone c h/side", "gone d h/side", "|",
		"crash a", "crash b", "crash c's wrapper", "crash d", "|",
		"restart a", "restart b", "restart c", "restart d", "boot h", "boot h/side",
	}
	if got := strings.Join(log, ", "); !reached || got != strings.Join(want, ", ") {
		t.Fatalf("reached the end: %v\ngot  %s\nwant %s", reached, got, strings.Join(want, ", "))
	}
}

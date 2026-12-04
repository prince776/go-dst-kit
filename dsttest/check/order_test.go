package check_test

import (
	"errors"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest/check"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

type kvOp = check.Op[check.KVInput, check.KVOutput]

func put(v string) check.KVInput { return check.KVInput{Op: check.KVPut, Key: "k", Value: v} }
func get() check.KVInput         { return check.KVInput{Op: check.KVGet, Key: "k"} }

// Verifies: [same-instant-ordered]
// Fails if: a get one client invokes at the very instant its put returned
// (no simulated time between them) may be ordered before the put, so a
// stale read passes; or two operations invoked before either returned,
// all at one instant, are ordered as if one followed the other.
func TestSameInstantOrdered(t *testing.T) {
	record := func(f func(h *check.History[check.KVInput, check.KVOutput])) []kvOp {
		var ops []kvOp
		simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
			h := check.NewHistory[check.KVInput, check.KVOutput](w)
			w.Sleep(time.Second)
			f(h)
			ops = h.Ops()
		})
		return ops
	}
	// Sequential, one client: put returns, then get sees nothing (stale).
	stale := record(func(h *check.History[check.KVInput, check.KVOutput]) {
		h.Invoke(0, put("v1")).Return(check.KVOutput{})
		h.Invoke(0, get()).Return(check.KVOutput{Found: false})
	})
	if stale[0].Return != stale[1].Call {
		t.Fatalf("setup: the two operations aren't at one instant: %+v", stale)
	}
	if r := check.Linearizable(check.KVModel(), stale, check.Options{}); r.Verdict != check.Violation {
		t.Errorf("a stale read invoked after the put returned, at the same instant: %v, want violation", r.Verdict)
	}
	// The same, reading the value: linearizable.
	fresh := record(func(h *check.History[check.KVInput, check.KVOutput]) {
		h.Invoke(0, put("v1")).Return(check.KVOutput{})
		h.Invoke(0, get()).Return(check.KVOutput{Value: "v1", Found: true})
	})
	if r := check.Linearizable(check.KVModel(), fresh, check.Options{}); r.Verdict != check.Pass {
		t.Errorf("a read of the put's value: %v\n%s", r.Verdict, r.Explanation)
	}
	// Concurrent at one instant: both invoked before either returned, so
	// the get may come first and see nothing.
	conc := record(func(h *check.History[check.KVInput, check.KVOutput]) {
		p := h.Invoke(0, put("v1"))
		g := h.Invoke(1, get())
		p.Return(check.KVOutput{})
		g.Return(check.KVOutput{Found: false})
	})
	if r := check.Linearizable(check.KVModel(), conc, check.Options{}); r.Verdict != check.Pass {
		t.Errorf("overlapping operations at one instant: %v\n%s", r.Verdict, r.Explanation)
	}
}

// Verifies: [times-are-the-worlds]
// Fails if: a step of the machine's clock back moves a later operation's
// call before an earlier one's return, letting a stale read a second
// after the put returned pass.
func TestHistoryClockStep(t *testing.T) {
	s := simworld.New(simworld.Options{Seed: 1})
	m := s.Machine("main")
	m.M.TagEras()
	var ops []kvOp
	s.RunOn(m, func(w *dst.World) {
		h := check.NewHistory[check.KVInput, check.KVOutput](w)
		w.Sleep(time.Hour)
		a := h.Invoke(0, put("v1"))
		w.Sleep(time.Second)
		a.Return(check.KVOutput{})
		m.M.Step(-10 * time.Second) // an NTP step back
		w.Sleep(time.Second)
		g := h.Invoke(0, get())
		w.Sleep(time.Second)
		g.Return(check.KVOutput{Found: false})
		ops = h.Ops()
	})
	if len(ops) != 2 || ops[1].Call <= ops[0].Return || ops[1].Return < ops[1].Call {
		t.Fatalf("history times went backward across a clock step: %+v", ops)
	}
	if r := check.Linearizable(check.KVModel(), ops, check.Options{}); r.Verdict != check.Violation {
		t.Errorf("a stale read a second after the put returned: %v, want violation", r.Verdict)
	}
}

// Verifies: [malformed-is-not-a-violation]
// Fails if: an operation that returned before its call is reported as a
// violation (or passes) instead of Malformed with ErrMalformed; or a
// well-formed one (Return equal to Call, or an Unknown one whose Return
// is ignored) is Malformed.
func TestMalformedHistory(t *testing.T) {
	bad := []kvOp{{Input: put("v"), Call: 10, Return: 5}}
	r := check.Linearizable(check.KVModel(), bad, check.Options{})
	if r.Verdict != check.Malformed || !errors.Is(r.Err(), check.ErrMalformed) {
		t.Errorf("Return < Call: %v (%v), want malformed", r.Verdict, r.Err())
	}
	for _, ok := range [][]kvOp{
		{{Input: put("v"), Call: 5, Return: 5}},
		{{Input: put("v"), Call: 10, Return: 5, Unknown: true}},
	} {
		if r := check.Linearizable(check.KVModel(), ok, check.Options{}); r.Verdict != check.Pass {
			t.Errorf("%+v: %v, want linearizable", ok, r.Verdict)
		}
	}
}

// Verifies: [ids-are-stable]
// Fails if: refusing a write shifts the ids of later ones, so Ack of the
// id Invoke returned acks another write (or panics) and a durable Ack
// raises the floor past the write; or Ack and Refused of a write already
// gone (refused, truncated) change anything.
func TestPrefixIDsStable(t *testing.T) {
	p := check.NewPrefix(0, func(s, op int) int { return s + op }, func(a, b int) bool { return a == b })
	a := p.Invoke("a", 1)
	b := p.Invoke("b", 10)
	c := p.Invoke("c", 100)
	d := p.Invoke("d", 1000)
	p.Refused(b)
	p.Ack(c, true) // c is now the second write
	if p.Durable() != 2 || p.Acknowledged() != 2 || p.Name(1) != "c" {
		t.Fatalf("after Refused(b), Ack(c): durable %d, acknowledged %d, second %q", p.Durable(), p.Acknowledged(), p.Name(1))
	}
	if s, err := p.Recover(101, p.Durable()); s != 2 || err != nil {
		t.Errorf("recovering a and c: %d, %v", s, err)
	}
	p.Refused(b) // already gone
	p.Ack(a, false)
	if p.Len() != 3 || p.State(3) != 1101 {
		t.Errorf("a second Refused(b) changed the writes: len %d, state %d", p.Len(), p.State(3))
	}
	p.Truncate(2, true)
	p.Ack(d, true) // truncated away
	p.Refused(d)
	if p.Len() != 2 || p.Durable() != 2 || p.Acknowledged() != 2 {
		t.Errorf("Ack or Refused of a truncated write: len %d, durable %d, acknowledged %d", p.Len(), p.Durable(), p.Acknowledged())
	}
	e := p.Invoke("e", 5)
	p.Ack(e, false)
	if p.Acknowledged() != 3 || p.Name(2) != "e" {
		t.Errorf("a write after the truncation: acknowledged %d, third %q", p.Acknowledged(), p.Name(2))
	}
}

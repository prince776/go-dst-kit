package sim

import (
	"testing"
	"time"
)

func TestLaw_TimeOrder(t *testing.T) {
	for seed := range uint64(200) {
		r := NewRand(seed)
		l := NewLoop()
		type rec struct {
			at  time.Duration
			ord int
		}
		var ran []rec
		ord := 0
		var schedule func(depth int)
		schedule = func(depth int) {
			ord++
			o := ord
			at := time.Duration(r.Intn(5)) * time.Millisecond // many ties
			l.After(at, func() {
				ran = append(ran, rec{l.Now(), o})
				if depth < 3 && r.Chance(0.5) {
					schedule(depth + 1)
				}
			})
		}
		for range 30 {
			schedule(0)
		}
		for l.Step() {
		}
		for i := 1; i < len(ran); i++ {
			a, b := ran[i-1], ran[i]
			if b.at < a.at {
				t.Fatalf("seed %d: event at %v ran after one at %v", seed, b.at, a.at)
			}
			if b.at == a.at && b.ord < a.ord {
				t.Fatalf("seed %d: same-instant events ran out of scheduling order (%d after %d)", seed, b.ord, a.ord)
			}
		}
	}
}

func TestLaw_NoTimeTravel(t *testing.T) {
	l := NewLoop()
	var at []time.Duration
	l.At(10*time.Millisecond, func() {
		at = append(at, l.Now())
		l.At(1*time.Millisecond, func() { at = append(at, l.Now()) }) // in the past
	})
	for l.Step() {
	}
	if len(at) != 2 || at[1] != 10*time.Millisecond {
		t.Fatalf("an event scheduled in the past ran at %v, want 10ms", at)
	}
}

func TestLaw_RunUntil(t *testing.T) {
	l := NewLoop()
	var ran []int
	l.At(1*time.Second, func() {
		ran = append(ran, 1)
		l.After(500*time.Millisecond, func() { ran = append(ran, 2) }) // at 1.5s
		l.After(2*time.Second, func() { ran = append(ran, 3) })        // at 3s
	})
	l.At(2*time.Second, func() { ran = append(ran, 4) }) // exactly at t
	l.RunUntil(2*time.Second, nil)
	if want := []int{1, 2, 4}; !equalInts(ran, want) {
		t.Fatalf("ran %v, want %v", ran, want)
	}
	if l.Now() != 2*time.Second {
		t.Fatalf("Now = %v, want 2s", l.Now())
	}
	// With nothing to run, RunUntil still moves time forward.
	l.RunUntil(2500*time.Millisecond, nil)
	if l.Now() != 2500*time.Millisecond {
		t.Fatalf("Now = %v, want 2.5s", l.Now())
	}
	// stop ends it early and leaves Now at the last event.
	l2 := NewLoop()
	n := 0
	for i := range 10 {
		l2.At(time.Duration(i+1)*time.Second, func() { n++ })
	}
	l2.RunUntil(time.Hour, func() bool { return n == 3 })
	if n != 3 || l2.Now() != 3*time.Second {
		t.Fatalf("stop: ran %d events, Now %v; want 3 and 3s", n, l2.Now())
	}
}

func TestLaw_StopPrevents(t *testing.T) {
	l := NewLoop()
	ran := map[string]bool{}
	a := l.After(time.Second, func() { ran["a"] = true })
	b := l.After(2*time.Second, func() { ran["b"] = true })
	c := l.After(3*time.Second, func() { ran["c"] = true })
	if !a.Stop() {
		t.Fatal("Stop on a pending timer reported false")
	}
	if a.Stop() {
		t.Fatal("second Stop reported true")
	}
	l.RunUntil(2*time.Second, nil)
	if b.Stop() {
		t.Fatal("Stop after the event ran reported true")
	}
	c.Stop()
	for l.Step() {
	}
	if ran["a"] || ran["c"] || !ran["b"] {
		t.Fatalf("ran %v, want only b", ran)
	}
	if (Timer{}).Stop() {
		t.Fatal("zero Timer Stop reported true")
	}
	if l.Steps() != 1 {
		t.Fatalf("Steps = %d, want 1 (stopped timers are not steps)", l.Steps())
	}
}

func TestLaw_Fingerprint(t *testing.T) {
	type tr struct {
		at    time.Duration
		label string
		vals  []uint64
		bytes []byte
	}
	run := func(recs []tr) uint64 {
		l := NewLoop()
		for _, r := range recs {
			l.At(r.at, func() {
				if r.bytes != nil {
					l.TraceBytes(r.label, r.bytes)
				} else {
					l.Trace(r.label, r.vals...)
				}
			})
		}
		for l.Step() {
		}
		return l.Fingerprint()
	}
	// Without length-prefixed labels these two would hash the same bytes.
	if run([]tr{{1, "x\x01\x00\x00\x00\x00\x00\x00\x00", nil, nil}}) == run([]tr{{1, "x", []uint64{1}, nil}}) {
		t.Error("a label and a label+value with the same bytes have the same fingerprint")
	}
	base := []tr{{1, "a", []uint64{1, 2}, nil}, {2, "b", nil, []byte("xy")}, {3, "c", []uint64{3}, nil}}
	f := run(base)
	if run(base) != f {
		t.Fatal("same records, different fingerprints")
	}
	mutations := map[string]func([]tr){
		"time":         func(r []tr) { r[2].at = 4 },
		"label":        func(r []tr) { r[0].label = "z" },
		"value":        func(r []tr) { r[0].vals = []uint64{1, 3} },
		"value-count":  func(r []tr) { r[2].vals = []uint64{3, 0} },
		"bytes":        func(r []tr) { r[1].bytes = []byte("xz") },
		"label-vs-val": func(r []tr) { r[0].label = "a\x01" },
	}
	for name, m := range mutations {
		c := make([]tr, len(base))
		copy(c, base)
		for i := range c {
			c[i].vals = append([]uint64(nil), base[i].vals...)
			if base[i].bytes != nil {
				c[i].bytes = append([]byte(nil), base[i].bytes...)
			}
		}
		m(c)
		if run(c) == f {
			t.Errorf("changing the %s left the fingerprint unchanged", name)
		}
	}
}

func TestLaw_Checkpoints(t *testing.T) {
	run := func(divergeAt int) []uint64 {
		l := NewLoop()
		l.CheckpointEvery = 10
		for i := range 100 {
			l.At(time.Duration(i), func() {
				v := uint64(i)
				if i == divergeAt {
					v = 999
				}
				l.Trace("e", v)
			})
		}
		for l.Step() {
		}
		return l.Checkpoints()
	}
	a, b := run(-1), run(55)
	if len(a) != 10 || len(b) != 10 {
		t.Fatalf("got %d and %d checkpoints over 100 steps, want 10", len(a), len(b))
	}
	for i := range 10 {
		// Checkpoint i is taken after step 10*(i+1); event 55 is step 56.
		same := a[i] == b[i]
		if i < 5 && !same {
			t.Fatalf("checkpoint %d differs before the divergence", i)
		}
		if i >= 5 && same {
			t.Fatalf("checkpoint %d agrees after the divergence", i)
		}
	}
}

func TestLaw_ClockFollowsLoop(t *testing.T) {
	l := NewLoop()
	epoch := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	c := l.Clock(epoch)
	if !c.Now().Equal(epoch) {
		t.Fatalf("Now at start = %v, want epoch", c.Now())
	}
	l.At(90*time.Minute, func() {
		if got := c.Now(); !got.Equal(epoch.Add(90 * time.Minute)) {
			t.Fatalf("Now = %v, want epoch+90m", got)
		}
	})
	l.RunUntil(3*time.Hour, nil)
	if got := c.Now(); !got.Equal(epoch.Add(3 * time.Hour)) {
		t.Fatalf("Now after RunUntil = %v", got)
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

package dsttest

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
)

// Verifies: [timeline-is-faithful]
// Fails if: the timeline's Down or Paused entries for a machine, or Cut
// entries for a link, differ from the crash/kill/restart, pause/resume and
// block/heal events in the run's event log (read independently, in both
// directions: every logged span is recorded and every recorded one was
// logged); a machine runs inside one of its Down or Paused entries; Dead
// or Paused disagrees with whether its last entry is open; an entry the
// test began (its own crash and partition) names a fault, or one a fault
// began names none, or a fault and event that Result.FaultLog doesn't
// have; or (against vacuity) the sweep never records a downtime, a pause,
// a loss, a one-way cut, or an entry of each kind named by its fault.
func TestTimelineIsFaithful(t *testing.T) {
	names := []string{"a", "b", "c"}
	hosts := append([]string{"test"}, names...)
	// A fault of the test's own that acts in its Undo's Next, after its
	// injection: what it begins is still its own.
	later := fault.Scheduled("test.later-off", fault.Every(time.Second, time.Second), fault.AnyHost(),
		func(h fault.Host, inj *fault.Injection) fault.Undo {
			return fault.Undo{After: 20 * time.Millisecond, Next: func() fault.Undo {
				if !h.PowerOff() {
					return fault.Undo{}
				}
				return fault.Undo{After: 50 * time.Millisecond, Do: h.PowerOn}
			}}
		}, fault.OffShare(0))
	plain := alwaysOn("host.power-loss", "process.kill", "host.pause", "link.cut", "host.lose").With(later)
	opts := Options{Faults: plain.Enable(faults.Gray()...), FaultPhase: 3 * time.Second, RecoveryPhase: time.Second}
	var downs, pauses, oneWay, lost, own int
	named := map[string]int{}
	// 16 seeds, 10 with the gray faults and 6 without: every kind named
	// below is recorded by seed 3, and each hand-break of the law fails
	// here. -short: seeds 1 to 3, and 11 and 12 without the gray faults.
	for seed := uint64(1); seed <= 16; seed++ {
		if testing.Short() && (seed > 3 && seed < 11 || seed > 12) {
			continue
		}
		if seed == 11 { // and without the gray faults, whose frequent turns hide less
			opts.Faults = plain
		}
		type rec struct {
			down, pause map[string][]span
			cut         map[string][]span
		}
		var got rec
		ops := map[string]int{}
		var log []string
		var tl Timeline
		var base time.Time         // true time zero
		ownAt := map[tagKey]bool{} // the test's own crash and cuts: target, true time
		res := runSeed(seed, opts, func(h *Harness) {
			for _, n := range names {
				h.Host(n, func(w *dst.World) {
					for {
						ops[n]++
						w.Sleep(time.Millisecond)
					}
				})
			}
			h.OnLoss(func(*Host) bool { return true }, func(*Host) {})
			h.Go(func(w *dst.World) { // the test's own: named by no fault
				for range 8 {
					w.Sleep(time.Duration(100+w.Rand().IntN(400)) * time.Millisecond)
					if m := h.Hosts()[w.Rand().IntN(len(names))]; !m.Dead() && !m.Lost() {
						ownAt[tagKey{m.Name(), h.sim.S.Now()}] = true
						m.PowerOff()
						w.Sleep(20 * time.Millisecond)
						m.PowerOn()
					}
				}
				if !h.blocked("b", "c") && !h.blocked("c", "b") {
					ownAt[tagKey{"b>c", h.sim.S.Now()}], ownAt[tagKey{"c>b", h.sim.S.Now()}] = true, true
					h.Partition([]string{"b"}, []string{"c"})
				}
			})
			frozen := map[string]int{} // ops when the machine's last interval opened
			h.Always("no machine runs while down or paused", func() error {
				tl := h.Timeline()
				for _, m := range h.Hosts() {
					d, p := tl.For(m.Name()).Of(Down), tl.For(m.Name()).Of(Paused)
					openD := len(d) > 0 && d[len(d)-1].To.IsZero()
					openP := len(p) > 0 && p[len(p)-1].To.IsZero()
					if openD != m.Dead() || openP != m.Paused() {
						return fmt.Errorf("%s: dead %v paused %v, but the timeline has down open %v, pause open %v", m.Name(), m.Dead(), m.Paused(), openD, openP)
					}
					if !openD && !openP {
						delete(frozen, m.Name())
						continue
					}
					if v, ok := frozen[m.Name()]; !ok {
						frozen[m.Name()] = ops[m.Name()]
					} else if v != ops[m.Name()] {
						return fmt.Errorf("%s ran inside a down or pause interval", m.Name())
					}
				}
				return nil
			})
			h.Final("record the timeline", func(*dst.World) error {
				base = h.World().Now().Add(-h.sim.S.Now())
				tl = h.Timeline()
				conv := func(t Timeline) []span {
					var out []span
					for _, i := range t.Intervals() {
						s := span{from: i.From.Sub(base), open: i.To.IsZero()}
						if !s.open {
							s.to = i.To.Sub(base)
						}
						out = append(out, s)
					}
					return out
				}
				got = rec{map[string][]span{}, map[string][]span{}, map[string][]span{}}
				for _, m := range h.Hosts() {
					got.down[m.Name()] = conv(tl.For(m.Name()).Of(Down))
					got.pause[m.Name()] = conv(tl.For(m.Name()).Of(Paused))
					if m.Lost() {
						lost++
					}
				}
				for _, x := range hosts {
					for _, y := range hosts {
						if x != y {
							got.cut[x+">"+y] = conv(tl.For(x + ">" + y).Of(Cut))
						}
					}
				}
				return nil
			})
		}, func(format string, args ...any) { log = append(log, fmt.Sprintf(format, args...)) })
		if res.Err != nil {
			t.Fatalf("seed %d: %v", seed, res.Err)
		}
		want := fromLog(t, log)
		events := map[int]string{}
		for _, e := range res.FaultLog {
			events[e.N] = e.Class
		}
		for _, e := range tl {
			k := tagKey{e.Target, e.From.Sub(base)}
			switch {
			case ownAt[k]:
				if e.Fault != "" || e.N != 0 {
					t.Fatalf("seed %d: the test's own %s of %s is named %q, event %d", seed, e.What, e.Target, e.Fault, e.N)
				}
				own++
			case e.N == 0 && isProperty(e.Fault):
				named[e.What+" "+e.Fault]++ // a property's: all run, no event
			case e.Fault == "" || e.N == 0:
				t.Fatalf("seed %d: %s of %s at %v names no fault event (%q, %d)", seed, e.What, e.Target, k.at, e.Fault, e.N)
			case events[e.N] != e.Fault && events[e.N] != "strike":
				t.Fatalf("seed %d: %s of %s is named %q, event %d, but the FaultLog's event %d is %q", seed, e.What, e.Target, e.Fault, e.N, e.N, events[e.N])
			default:
				named[e.What+" "+e.Fault]++
			}
		}
		for _, n := range names {
			if !reflect.DeepEqual(got.down[n], want.down[n]) {
				t.Fatalf("seed %d: %s's downtime %v, the log says %v", seed, n, got.down[n], want.down[n])
			}
			if !reflect.DeepEqual(got.pause[n], want.pause[n]) {
				t.Fatalf("seed %d: %s's pauses %v, the log says %v", seed, n, got.pause[n], want.pause[n])
			}
			downs += len(got.down[n])
			pauses += len(got.pause[n])
		}
		for k, c := range got.cut {
			if !reflect.DeepEqual(c, want.cut[k]) {
				t.Fatalf("seed %d: cut %s %v, the log says %v", seed, k, c, want.cut[k])
			}
			x, y, _ := strings.Cut(k, ">")
			if len(c) > len(got.cut[y+">"+x]) {
				oneWay++
			}
		}
	}
	if downs == 0 || pauses == 0 || oneWay == 0 || lost == 0 || own == 0 {
		t.Fatalf("vacuous: %d downtimes, %d pauses, %d one-way cuts, %d losses, %d of the test's own recorded", downs, pauses, oneWay, lost, own)
	}
	for _, k := range []string{"down test.later-off", "down host.power-loss", "down process.kill", "down host.lose", "paused host.pause", "paused host.slow", "cut link.cut"} {
		if named[k] == 0 {
			t.Errorf("vacuous: no %s entry named by its fault (%v)", k, named)
		}
	}
}

type span struct {
	from, to time.Duration
	open     bool
}

// fromLog rebuilds the spans from the event log's lines ("%12v %s": true
// time, then the event).
func fromLog(t *testing.T, log []string) (out struct{ down, pause, cut map[string][]span }) {
	out.down, out.pause, out.cut = map[string][]span{}, map[string][]span{}, map[string][]span{}
	openAt := func(m map[string][]span, k string, at time.Duration) {
		if s := m[k]; len(s) == 0 || !s[len(s)-1].open {
			m[k] = append(m[k], span{from: at, open: true})
		}
	}
	closeAt := func(m map[string][]span, k string, at time.Duration) {
		if s := m[k]; len(s) > 0 && s[len(s)-1].open {
			s[len(s)-1].to, s[len(s)-1].open = at, false
		}
	}
	for _, l := range log {
		ts, ev, _ := strings.Cut(strings.TrimSpace(l), " ")
		at, err := time.ParseDuration(ts)
		if err != nil {
			continue
		}
		f := strings.Fields(ev)
		switch {
		case len(f) >= 2 && (f[0] == "crash" || f[0] == "kill"):
			openAt(out.down, f[1], at)
			closeAt(out.pause, f[1], at) // a crash ends a pause
		case len(f) >= 2 && f[0] == "restart":
			closeAt(out.down, f[1], at)
		case len(f) == 2 && f[0] == "pause":
			openAt(out.pause, f[1], at)
		case len(f) == 2 && f[0] == "resume":
			closeAt(out.pause, f[1], at)
		case len(f) == 5 && f[0] == "network:" && f[1] == "block":
			openAt(out.cut, f[2]+">"+f[4], at)
		case len(f) == 5 && f[0] == "network:" && f[1] == "unblock":
			closeAt(out.cut, f[2]+">"+f[4], at)
		case ev == "network: heal":
			for k := range out.cut {
				closeAt(out.cut, k, at)
			}
		}
	}
	return out
}

// isProperty reports whether the built-in named name is a property.
func isProperty(name string) bool {
	for _, f := range faults.All() {
		if _, ok := f.(*fault.PropertyFault); ok && f.Name() == name {
			return true
		}
	}
	return false
}

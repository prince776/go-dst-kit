package fault_test

import (
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/mixhook"
)

// ---- a fake system ----

type host struct {
	name           string
	labels         map[string]string
	up, lost, slow bool
	off            int
	reports        []any
}

func (h *host) Name() string               { return h.name }
func (h *host) Labels() map[string]string  { return h.labels }
func (h *host) Up() bool                   { return h.up }
func (h *host) Paused() bool               { return false }
func (h *host) Lost() bool                 { return h.lost }
func (h *host) Spared() bool               { return false }
func (h *host) Losable() bool              { return true }
func (h *host) Processes() []fault.Process { return nil }
func (h *host) Devices() []fault.Device    { return nil }
func (h *host) Clock() fault.Clock         { return nil }
func (h *host) PowerOff() bool             { h.off++; h.up = false; return true }
func (h *host) PowerOn()                   { h.up = true }
func (h *host) Pause() bool                { return true }
func (h *host) Resume()                    {}
func (h *host) Lose() bool                 { h.lost = true; return true }
func (h *host) Report(fault string, v any) { h.reports = append(h.reports, v) }

type link struct {
	from, to string
	cut      bool
}

func (l *link) Name() string { return l.from + ">" + l.to }
func (l *link) From() string { return l.from }
func (l *link) To() string   { return l.to }
func (l *link) Cut() bool    { l.cut = true; return true }
func (l *link) Heal()        { l.cut = false }

type system struct {
	hosts, services []*host
	links           []*link
}

func newSystem(names ...string) *system {
	s := &system{}
	for _, n := range names {
		s.hosts = append(s.hosts, &host{name: n, up: true, labels: map[string]string{}})
	}
	nodes := append([]string{"test"}, names...)
	for _, a := range nodes {
		for _, b := range nodes {
			if a != b {
				s.links = append(s.links, &link{from: a, to: b})
			}
		}
	}
	return s
}

func (s *system) Hosts() []fault.Host {
	out := make([]fault.Host, len(s.hosts))
	for i, h := range s.hosts {
		out[i] = h
	}
	return out
}
func (s *system) Processes() []fault.Process { return nil }
func (s *system) Links() []fault.Link {
	out := make([]fault.Link, len(s.links))
	for i, l := range s.links {
		out[i] = l
	}
	return out
}
func (s *system) Devices() []fault.Device { return nil }
func (s *system) Services() []fault.Host {
	out := make([]fault.Host, len(s.services))
	for i, h := range s.services {
		out[i] = h
	}
	return out
}
func (s *system) Elapsed() time.Duration { return 0 }

func names(ts []fault.Target) []string {
	var out []string
	for _, t := range ts {
		out = append(out, t.Name())
	}
	return out
}

func settings(seed uint64) *rand.Rand { return rand.New(rand.NewPCG(seed, 7)) }

// resolve resolves m against the catalog through the runner's hook
// (internal/mixhook): the resolution is no longer public API.
func resolve(m fault.Mix, catalog []fault.Fault) mixhook.Resolved {
	cat := make([]any, len(catalog))
	for i, f := range catalog {
		cat[i] = f
	}
	return mixhook.Resolve(m, cat)
}

func resolvedOn(res mixhook.Resolved) []fault.Fault {
	out := make([]fault.Fault, len(res.On))
	for i, f := range res.On {
		out[i] = f.(fault.Fault)
	}
	return out
}

var powerLoss = fault.Scheduled("host.power-loss", fault.Every(500*time.Millisecond, 4500*time.Millisecond), fault.AnyHost(),
	func(h fault.Host, inj *fault.Injection) fault.Undo {
		h.PowerOff()
		return inj.For(h.PowerOn)
	}, fault.Lasting(10*time.Millisecond, 2*time.Second))

// Verifies: [match-patterns]
// Fails if: a name doesn't match itself, its family or a wildcard, or
// matches anything else.
func TestMatch(t *testing.T) {
	for _, c := range []struct {
		pattern, name string
		want          bool
	}{
		{"host.power-loss", "host.power-loss", true},
		{"host.*", "host.power-loss", true},
		{"host.*", "host", false},
		{"host.*", "hostess.x", false},
		{"disk.errors", "disk.errors.fsync", true},
		{"disk.errors", "disk.errorsx", false},
		{"disk.errors.fsync", "disk.errors", false},
		{"*", "anything.at.all", true},
		{"link.cut", "link.cut-one-way", false},
		{"", "x", false},
		{fault.Points, "points.latency", false}, // the points, not a family
		{"points.*", "points.latency", true},
	} {
		if got := fault.Match(c.pattern, c.name); got != c.want {
			t.Errorf("Match(%q, %q) = %v, want %v", c.pattern, c.name, got, c.want)
		}
	}
}

// Verifies: [mix-resolves]
// Fails if: Resolve enables a fault no pattern names, misses one a
// pattern names, keeps an Off one, doesn't let With replace a catalog
// fault, doesn't apply Set or Cap, doesn't report what matched nothing,
// or a Mix's methods change the Mix they're called on.
func TestMixResolves(t *testing.T) {
	cut := fault.Scheduled("link.cut", fault.Every(time.Second, time.Second), fault.Split(), func(l fault.Link, inj *fault.Injection) fault.Undo { l.Cut(); return inj.For(l.Heal) })
	torn := fault.PerCall("disk.torn", fault.Chance(0, 1))
	errs := fault.PerCall("disk.errors.fsync", fault.Chance(0, 0.05))
	catalog := []fault.Fault{powerLoss, cut, torn, errs}
	mine := fault.Scheduled("host.power-loss", fault.Periodic(time.Second), fault.AnyHost(), func(h fault.Host, inj *fault.Injection) fault.Undo { return fault.Undo{} })
	own := fault.PerCall("app.flaky", fault.Chance(0.5, 0.5))
	base := fault.Enable("host.*", "disk")
	m := base.With(mine, own).Off("disk.torn").Set("disk.errors.fsync", fault.Chance(1, 1)).Enable("nothing.matches").Set("no.such").Off("no.such.either")
	if len(resolve(base, catalog).On) != 3 {
		t.Fatalf("chaining changed the base Mix")
	}
	res := resolve(m, catalog)
	resOn := resolvedOn(res)
	var on []string
	for _, f := range resOn {
		on = append(on, f.Name())
	}
	if want := []string{"host.power-loss", "disk.errors.fsync", "app.flaky"}; !slices.Equal(on, want) {
		t.Fatalf("on %v, want %v", on, want)
	}
	if resOn[0] != fault.Fault(mine) {
		t.Errorf("With didn't replace the catalog's host.power-loss")
	}
	// Set made fsync errors certain: on, rate 1, whenever the swarm keeps it.
	rated := 0
	for seed := range uint64(30) {
		if inj := resOn[1].ForRun(settings(seed), fault.Run{}); inj != nil {
			if inj.(fault.CallInjector).Rate() != 1 {
				t.Fatalf("Set didn't apply: rate %v", inj.(fault.CallInjector).Rate())
			}
			rated++
		}
	}
	if rated == 0 {
		t.Fatal("vacuous: the fault was never on")
	}
	if !slices.Equal(res.Unmatched, []string{"nothing.matches"}) {
		t.Errorf("unmatched %v", res.Unmatched)
	}
	if len(res.Problems) != 2 || !strings.Contains(strings.Join(res.Problems, "\n"), `Set("no.such")`) || !strings.Contains(strings.Join(res.Problems, "\n"), `Off("no.such.either")`) {
		t.Errorf("problems %q", res.Problems)
	}
	// Cap bounds a Size.
	step := fault.Scheduled("clock.step", fault.Every(time.Second, time.Second), fault.AnyHost(), func(h fault.Host, inj *fault.Injection) fault.Undo {
		if inj.Size() > 50*time.Millisecond {
			t.Fatalf("a capped size %v", inj.Size())
		}
		return fault.Undo{}
	}, fault.Size(time.Millisecond, 10*time.Second))
	capped := resolve(fault.Enable("clock.step").Limit(fault.Cap("clock.step", 50*time.Millisecond), fault.MaxDown(2), fault.MaxDown(1)), []fault.Fault{step})
	if n, ok := fault.Enable().Limit(fault.MaxDown(2), fault.MaxDown(1)).MaxDown(); !ok || n != 1 {
		t.Errorf("MaxDown = %d %v, want the tightest, 1", n, ok)
	}
	sys := newSystem("a")
	for seed := range uint64(50) {
		if inj := resolvedOn(capped)[0].ForRun(settings(seed), fault.Run{}); inj != nil {
			for range 20 {
				inj.Inject(inj.Choose(sys, settings(seed)), settings(seed+1))
			}
		}
	}
	if fault.Enable(fault.Points).Off(fault.Points).Enables("objstore.put") || len(resolve(fault.Enable("host.pause").Off(fault.Points), nil).Problems) != 0 ||
		len(resolve(fault.Enable(fault.Points).Off("objstore.put"), nil).Problems) != 0 || len(resolve(fault.Enable("objstore.*").Off("objstore.put"), nil).Problems) != 0 {
		t.Errorf("Off of a fault point: Off(Points) leaves points on, or an Off naming an enabled point is reported")
	}
	if !fault.Enable(fault.Points).Enables("objstore.put") || fault.Enable("objstore.*").Off("objstore.put").Enables("objstore.put") || fault.Enable("host.*").Enables("objstore.put") {
		t.Errorf("Enables is wrong for fault points")
	}
}

// Verifies: [swarm-off-share]
// Fails if: a declared fault's off share isn't about a third (or its
// OffShare), or its settings aren't a function of the settings stream.
func TestSwarmOffShare(t *testing.T) {
	for _, c := range []struct {
		f    fault.Fault
		want float64
	}{
		{powerLoss, 1.0 / 3},
		{powerLoss.With(fault.OffShare(0)), 0},
		{fault.PerCall("x", fault.Chance(0, 1), fault.OffShare(0.8)), 0.8},
		{fault.Property("y", fault.Chance(0, 1)), 1.0 / 3},
	} {
		off := 0
		const n = 3000
		for seed := range uint64(n) {
			inj := c.f.ForRun(settings(seed), fault.Run{})
			if inj == nil {
				off++
				continue
			}
			if again := c.f.ForRun(settings(seed), fault.Run{}); again.Summary() != inj.Summary() {
				t.Fatalf("%s: seed %d's settings differ: %q, %q", c.f.Name(), seed, inj.Summary(), again.Summary())
			}
		}
		if got := float64(off) / n; math.Abs(got-c.want) > 0.03 {
			t.Errorf("%s: off on %.3f of runs, want %.3f", c.f.Name(), got, c.want)
		}
	}
}

// Verifies: [schedules]
// Fails if: Every's gaps don't average its per-run mean, Periodic's
// aren't exact, Once fires other than once in its window, a Burst isn't n
// injections within its window, or AtBoot and After aren't Triggered.
func TestSchedules(t *testing.T) {
	act := func(h fault.Host, inj *fault.Injection) fault.Undo { return fault.Undo{} }
	on := func(s fault.Schedule) fault.Injector {
		f := fault.Scheduled("s", s, fault.AnyHost(), act, fault.OffShare(0))
		return f.ForRun(settings(1), fault.Run{})
	}
	r := rand.New(rand.NewPCG(1, 2))
	inj := on(fault.Every(time.Second, time.Second))
	var sum time.Duration
	for range 20000 {
		d, ok := inj.Wait(r)
		if !ok {
			t.Fatal("Every stopped")
		}
		sum += d
	}
	if mean := sum / 20000; mean < 950*time.Millisecond || mean > 1050*time.Millisecond {
		t.Errorf("Every(1s, 1s) gaps average %v", mean)
	}
	inj = on(fault.Periodic(3 * time.Second))
	for range 5 {
		if d, _ := inj.Wait(r); d != 3*time.Second {
			t.Errorf("Periodic gap %v", d)
		}
	}
	for seed := range uint64(50) {
		inj = on(fault.Once(2*time.Second, 4*time.Second))
		rr := rand.New(rand.NewPCG(seed, 9))
		d, ok := inj.Wait(rr)
		if !ok || d < 2*time.Second || d >= 4*time.Second {
			t.Fatalf("Once: %v %v", d, ok)
		}
		if _, ok := inj.Wait(rr); ok {
			t.Fatal("Once fired twice")
		}
	}
	inj = on(fault.Periodic(10*time.Second).Burst(4, time.Second))
	for turn := range 3 {
		d, _ := inj.Wait(r)
		if d != 10*time.Second {
			t.Fatalf("burst turn %d starts after %v", turn, d)
		}
		var in time.Duration
		for range 3 {
			g, _ := inj.Wait(r)
			in += g
		}
		if in < 0 || in > time.Second {
			t.Fatalf("a burst's 4 injections spread over %v", in)
		}
	}
	for _, s := range []fault.Schedule{fault.AtBoot(), fault.After("leader elected")} {
		tr, ok := on(s).(fault.Triggered)
		if !ok {
			t.Fatalf("%v isn't Triggered", s)
		}
		if _, more := tr.Wait(r); more {
			t.Error("a Triggered injector waits")
		}
		if ev := tr.Trigger(); ev.Boot == (ev.Marker != "") {
			t.Errorf("event %+v", ev)
		}
	}
}

// Verifies: [params-checked]
// Fails if: a schedule or parameter that can't mean anything (a zero or
// negative period, an inverted range, a share outside [0, 1], ...) is
// taken without a panic naming the call; a valid one, the edge values
// included (Every(0, hi), Once(0, 0), Chance(0, 1), Burst(1, 0)),
// panics; or Every(0, hi)'s gaps average below MinEveryMean in a run
// that draws a mean near zero.
func TestParamsChecked(t *testing.T) {
	panics := func(name string, f func()) {
		t.Helper()
		defer func() {
			r := recover()
			if r == nil {
				t.Errorf("%s didn't panic", name)
				return
			}
			call, _, _ := strings.Cut(name, "(")
			if msg, _ := r.(string); !strings.Contains(msg, "fault."+call) || !strings.Contains(msg, "want") {
				t.Errorf("%s panicked with %v, not naming the call and what it wants", name, r)
			}
		}()
		f()
	}
	accepts := func(name string, f func()) {
		t.Helper()
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("%s panicked: %v", name, r)
			}
		}()
		f()
	}
	panics("Every(0, 0)", func() { fault.Every(0, 0) })
	panics("Every(-1s, 1s)", func() { fault.Every(-time.Second, time.Second) })
	panics("Every(2s, 1s)", func() { fault.Every(2*time.Second, time.Second) })
	panics("Periodic(0)", func() { fault.Periodic(0) })
	panics("Periodic(-1s)", func() { fault.Periodic(-time.Second) })
	panics("Once(-1s, 1s)", func() { fault.Once(-time.Second, time.Second) })
	panics("Once(2s, 1s)", func() { fault.Once(2*time.Second, time.Second) })
	panics("Schedule.Burst(0, 1s)", func() { fault.Periodic(time.Second).Burst(0, time.Second) })
	panics("Schedule.Burst(2, -1s)", func() { fault.Periodic(time.Second).Burst(2, -time.Second) })
	panics("Lasting(-1s, 1s)", func() { fault.Lasting(-time.Second, time.Second) })
	panics("Lasting(2s, 1s)", func() { fault.Lasting(2*time.Second, time.Second) })
	panics("Size(-1s, 0)", func() { fault.Size(-time.Second, 0) })
	panics("Level(1, 0)", func() { fault.Level(1, 0) })
	panics("LevelRange.Ends(0.6)", func() { fault.Level(0, 1).Ends(0.6) })
	panics("Chance(-0.1, 0.5)", func() { fault.Chance(-0.1, 0.5) })
	panics("Chance(0.5, 1.5)", func() { fault.Chance(0.5, 1.5) })
	panics("Chance(0.6, 0.5)", func() { fault.Chance(0.6, 0.5) })
	panics("OffShare(-1)", func() { fault.OffShare(-1) })
	panics("Around(-1, 1)", func() { fault.Around(-1, 1) })
	panics("Around(2, 1)", func() { fault.Around(2, 1) })
	panics("Cap(x, 0)", func() { fault.Cap("x", 0) })
	accepts("Every(0, 1s)", func() { fault.Every(0, time.Second) })
	accepts("Every(1s, 1s)", func() { fault.Every(time.Second, time.Second) })
	accepts("Once(0, 0)", func() { fault.Once(0, 0) })
	accepts("Burst(1, 0)", func() { fault.Periodic(time.Second).Burst(1, 0) })
	accepts("Lasting(0, 0)", func() { fault.Lasting(0, 0) })
	accepts("Chance(0, 1)", func() { fault.Chance(0, 1) })
	accepts("OffShare(0), OffShare(1)", func() { fault.OffShare(0); fault.OffShare(1) })
	accepts("Level(0, 1).Ends(0.5)", func() { fault.Level(0, 1).Ends(0.5) })

	// Every(0, 1ns) can only draw a mean near zero: its gaps average
	// MinEveryMean, not ~0.
	act := func(h fault.Host, inj *fault.Injection) fault.Undo { return fault.Undo{} }
	f := fault.Scheduled("s", fault.Every(0, time.Nanosecond), fault.AnyHost(), act, fault.OffShare(0))
	inj := f.ForRun(settings(1), fault.Run{})
	r := rand.New(rand.NewPCG(1, 2))
	var sum time.Duration
	for range 20000 {
		d, _ := inj.Wait(r)
		sum += d
	}
	if mean := sum / 20000; mean < fault.MinEveryMean*9/10 {
		t.Errorf("Every(0, 1ns) gaps average %v, want at least about MinEveryMean (%v)", mean, fault.MinEveryMean)
	}
}

// Verifies: [choosers]
// Fails if: a chooser picks a host that is down, lost or a service;
// Hosts, Labeled, Where or All pick wrongly; Some isn't fixed for a run or
// varies across runs with nothing in or out; Split doesn't cut every link
// across one split, both ways, or SplitOneWay isn't one way.
func TestChoosers(t *testing.T) {
	sys := newSystem("a", "b", "c", "d")
	sys.hosts[1].up = false
	sys.hosts[2].lost = true
	sys.hosts[3].labels["zone"] = "z"
	sys.services = []*host{{name: "svc", up: true}}
	r := rand.New(rand.NewPCG(3, 4))
	for range 50 {
		got := names(fault.AnyHost().Choose(sys, r))
		if len(got) != 1 || got[0] != "a" && got[0] != "d" {
			t.Fatalf("AnyHost picked %v", got)
		}
	}
	if got := names(fault.AnyHost().All().Choose(sys, r)); !slices.Equal(got, []string{"a", "d"}) {
		t.Errorf("All: %v", got)
	}
	if got := names(fault.Hosts("b", "d").Choose(sys, r)); !slices.Equal(got, []string{"d"}) {
		t.Errorf("Hosts: %v", got)
	}
	if got := names(fault.Labeled("zone", "z").Choose(sys, r)); !slices.Equal(got, []string{"d"}) {
		t.Errorf("Labeled: %v", got)
	}
	if got := names(fault.AnyHost().Where(func(h fault.Host) bool { return h.Name() == "a" }).Choose(sys, r)); !slices.Equal(got, []string{"a"}) {
		t.Errorf("Where: %v", got)
	}
	if got := names(fault.AnyService().Choose(sys, r)); !slices.Equal(got, []string{"svc"}) {
		t.Errorf("AnyService: %v", got)
	}
	// Some: fixed within a run, different across runs.
	many := newSystem("h0", "h1", "h2", "h3", "h4", "h5", "h6", "h7", "h8", "h9")
	sets := map[string]bool{}
	for seed := range uint64(20) {
		c := fault.AnyHost().All().Some(fault.Chance(0.5, 0.5)).ForRun(settings(seed))
		first := strings.Join(names(c.Choose(many, r)), ",")
		for range 5 {
			if again := strings.Join(names(c.Choose(many, r)), ","); again != first {
				t.Fatalf("Some changed within a run: %q, %q", first, again)
			}
		}
		sets[first] = true
	}
	if len(sets) < 5 {
		t.Errorf("Some gave %d subsets in 20 runs", len(sets))
	}
	// Split: every link across one split, both ways; one way, one way.
	for _, oneWay := range []bool{false, true} {
		c := fault.Split()
		if oneWay {
			c = fault.SplitOneWay()
		}
		for range 50 {
			ls := c.Choose(many, r)
			if len(ls) == 0 {
				t.Fatal("an empty split")
			}
			x := ls[0].(fault.Link).From()
			b := map[string]bool{}
			for _, l := range ls {
				if l.(fault.Link).From() == x {
					b[l.(fault.Link).To()] = true
				}
			}
			for _, l := range many.links {
				_, in := find(ls, l.Name())
				want := !b[l.from] && b[l.to] || !oneWay && b[l.from] && !b[l.to]
				if in != want {
					t.Fatalf("oneWay %v: link %s cut %v, want %v", oneWay, l.Name(), in, want)
				}
			}
		}
	}
}

func find(ts []fault.Target, name string) (fault.Target, bool) {
	for _, t := range ts {
		if t.Name() == name {
			return t, true
		}
	}
	return nil, false
}

// Verifies: [injection-ranges]
// Fails if: a Size leaves its range or its run's maximum, Level or the
// Lasting mean change within a run, two targets of one injection get
// different lengths, or Report doesn't reach a Reporter target.
func TestInjectionRanges(t *testing.T) {
	sys := newSystem("a", "b", "c")
	var lengths []time.Duration
	var levels []float64
	f := fault.Scheduled("x", fault.Every(time.Second, time.Second), fault.AnyHost().All(), func(h fault.Host, inj *fault.Injection) fault.Undo {
		if s := inj.Size(); s < time.Millisecond || s > time.Second {
			t.Fatalf("size %v", s)
		}
		levels = append(levels, inj.Level())
		inj.Report("seen")
		u := inj.For(func() {})
		lengths = append(lengths, u.After)
		return u
	}, fault.Size(time.Millisecond, time.Second), fault.Level(0.1, 0.9), fault.Lasting(time.Millisecond, time.Second), fault.OffShare(0))
	r := rand.New(rand.NewPCG(5, 6))
	for seed := range uint64(30) {
		inj := f.ForRun(settings(seed), fault.Run{})
		levels = levels[:0]
		for range 4 {
			lengths = lengths[:0]
			u := inj.Inject(inj.Choose(sys, r), r)
			if len(lengths) != 3 || lengths[0] != lengths[1] || lengths[1] != lengths[2] || u.After != lengths[0] {
				t.Fatalf("one injection's lengths %v, its Undo after %v", lengths, u.After)
			}
		}
		for _, l := range levels {
			if l != levels[0] || l < 0.1 || l > 0.9 {
				t.Fatalf("levels %v", levels)
			}
		}
	}
	if len(sys.hosts[0].reports) == 0 {
		t.Error("Report never reached the target")
	}
}

// Verifies: [range-shapes]
// Fails if: over 2000 runs, a Range's run value leaves [lo, hi], its
// median isn't near the geometric mean (LogUniform, the default) or the
// arithmetic one (Uniform); or an injection's value isn't, by PerEvent,
// exponential around the run's (its mean within 10%), the run's own
// (Fixed), within Around's factors, or within [lo, the run's] (UpTo,
// Size's default). The negative: Uniform's and LogUniform's medians
// differ.
func TestRangeShapes(t *testing.T) {
	const lo, hi = 10 * time.Millisecond, 2 * time.Second
	median := func(r fault.Range) time.Duration {
		var vs []time.Duration
		for seed := range uint64(2000) {
			var v time.Duration
			sys := newSystem("a")
			fn := fault.Scheduled("y", fault.Every(time.Second, time.Second), fault.AnyHost(), func(h fault.Host, i *fault.Injection) fault.Undo {
				v = i.For(nil).After
				return fault.Undo{}
			}, r.PerEvent(fault.Fixed()), fault.OffShare(0)).ForRun(settings(seed), fault.Run{})
			fn.Inject(fn.Choose(sys, settings(seed)), settings(seed))
			if v < lo || v > hi {
				t.Fatalf("run value %v outside [%v, %v]", v, lo, hi)
			}
			vs = append(vs, v)
		}
		slices.Sort(vs)
		return vs[len(vs)/2]
	}
	geo, arith := median(fault.Lasting(lo, hi)), median(fault.Lasting(lo, hi).Uniform())
	if geo < 100*time.Millisecond || geo > 180*time.Millisecond || arith < 900*time.Millisecond || arith > 1100*time.Millisecond {
		t.Fatalf("medians: log-uniform %v (want ~141ms), uniform %v (want ~1s)", geo, arith)
	}
	// Per event, around one run's value.
	events := func(r fault.Range, size bool) (run time.Duration, vs []time.Duration) {
		sys := newSystem("a")
		f := fault.Scheduled("z", fault.Every(time.Second, time.Second), fault.AnyHost(), func(h fault.Host, i *fault.Injection) fault.Undo {
			if size {
				vs = append(vs, i.Size())
			} else {
				vs = append(vs, i.For(nil).After)
			}
			return fault.Undo{}
		}, r, fault.OffShare(0))
		fixed := fault.Scheduled("z", fault.Every(time.Second, time.Second), fault.AnyHost(), func(h fault.Host, i *fault.Injection) fault.Undo {
			if size {
				run = i.Size()
			} else {
				run = i.For(nil).After
			}
			return fault.Undo{}
		}, r.PerEvent(fault.Fixed()), fault.OffShare(0))
		in, fin := f.ForRun(settings(3), fault.Run{}), fixed.ForRun(settings(3), fault.Run{})
		fin.Inject(fin.Choose(sys, settings(1)), settings(1))
		rr := rand.New(rand.NewPCG(1, 2))
		for range 4000 {
			in.Inject(in.Choose(sys, rr), rr)
		}
		return run, vs
	}
	run, vs := events(fault.Lasting(lo, hi), false)
	var sum time.Duration
	for _, v := range vs {
		sum += v
	}
	if m := sum / time.Duration(len(vs)); m < run*9/10 || m > run*11/10 {
		t.Errorf("Exponential(): mean %v, the run's value %v", m, run)
	}
	run, vs = events(fault.Size(lo, hi).PerEvent(fault.Around(0.5, 1.5)), true)
	for _, v := range vs {
		if v < run/2 || v > run*3/2 {
			t.Fatalf("Around(0.5, 1.5): %v for a run value of %v", v, run)
		}
	}
	run, vs = events(fault.Size(lo, hi), true)
	for _, v := range vs {
		if v < lo || v > run {
			t.Fatalf("UpTo(): %v outside [%v, %v]", v, lo, run)
		}
	}
}

// Verifies: [compose]
// Fails if: Together doesn't inject every part at a turn or doesn't end
// them together; Then doesn't inject its second part on the first's
// targets after the delay, or doesn't end with it.
func TestCompose(t *testing.T) {
	sys := newSystem("a", "b")
	var log []string
	mk := func(name string, l time.Duration) fault.Fault {
		return fault.Scheduled(name, fault.Every(time.Second, time.Second), fault.AnyHost(), func(h fault.Host, inj *fault.Injection) fault.Undo {
			log = append(log, name+" "+h.Name())
			return fault.Undo{After: l, Do: func() { log = append(log, "end "+name) }}
		}, fault.OffShare(0))
	}
	r := rand.New(rand.NewPCG(1, 1))
	tog := fault.Together("both", fault.Periodic(time.Second), mk("p", time.Second), mk("q", 3*time.Second)).(fault.Settable).With(fault.OffShare(0))
	inj := tog.ForRun(settings(1), fault.Run{})
	u := inj.Inject(inj.Choose(sys, r), r)
	if len(log) != 2 || !strings.HasPrefix(log[0], "p ") || !strings.HasPrefix(log[1], "q ") || u.After != 3*time.Second {
		t.Fatalf("Together: %v, undo after %v", log, u.After)
	}
	u.Do()
	if !slices.Equal(log[2:], []string{"end p", "end q"}) {
		t.Fatalf("Together's end: %v", log)
	}
	// Then: second part after 2s on the same host; first ends at 1s on its own.
	log = nil
	th := fault.Then("t", mk("first", time.Second), 2*time.Second, mk("second", 5*time.Second))
	inj = th.ForRun(settings(1), fault.Run{})
	on := inj.Choose(sys, r)
	u = inj.Inject(on, r)
	at := u.After
	for u.Do != nil || u.Next != nil {
		if u.Do != nil {
			u.Do()
		}
		if u.Next == nil {
			break
		}
		u = u.Next()
		at += u.After
		if len(log) > 10 {
			t.Fatal("Then never ends")
		}
	}
	want := []string{"first " + on[0].Name(), "end first", "second " + on[0].Name(), "end second"}
	if !slices.Equal(log, want) || at != 1*time.Second+1*time.Second+5*time.Second {
		t.Fatalf("Then: %v ending at %v, want %v ending at 7s", log, at, want)
	}
}

// Verifies: [either-picks]
// Fails if: Either's turns aren't part a in about the run's share (its
// Level) and b in the rest; its parts' own on/off draws apply (each is
// off in 99% of runs here); a shared Lasting isn't the one length both
// parts' injections last; Level(0, 1).Ends(0.25) doesn't put a quarter
// of runs at 1, a quarter at 0 and the rest strictly between; or Either
// isn't off in about a third of runs by default.
func TestEitherPicks(t *testing.T) {
	sys := newSystem("a", "b", "c")
	part := func(name string, last time.Duration) fault.Fault {
		return fault.Scheduled(name, fault.Every(time.Hour, time.Hour), fault.AnyHost(), func(h fault.Host, inj *fault.Injection) fault.Undo {
			return inj.For(func() {})
		}, fault.Lasting(last, last).PerEvent(fault.Fixed()), fault.OffShare(0.99))
	}
	e := fault.Either("e", fault.Every(time.Second, time.Second), fault.Level(0.3, 0.3), part("pa", time.Second), part("pb", time.Minute),
		fault.Lasting(100*time.Millisecond, 100*time.Millisecond).PerEvent(fault.Fixed())).(fault.Settable).With(fault.OffShare(0))
	inj := e.ForRun(settings(1), fault.Run{})
	if inj == nil {
		t.Fatal("Either off with OffShare(0), or its parts' own off draws applied")
	}
	r := rand.New(rand.NewPCG(2, 2))
	for range 200 {
		on := inj.Choose(sys, r)
		if len(on) != 1 {
			t.Fatalf("a turn chose %v", names(on))
		}
		if u := inj.Inject(on, r); u.After != 100*time.Millisecond {
			t.Fatalf("an injection lasts %v, not the shared 100ms", u.After)
		}
	}
	if s := inj.(fault.SettingsReporter).Settings(); s.Level != 0.3 || s.Lasting != 100*time.Millisecond {
		t.Fatalf("settings %+v, want Level 0.3 and Lasting 100ms", s)
	}
	// The pick itself, by a part that records it.
	var got [2]int
	rec := func(i int) fault.Fault {
		return fault.Scheduled([]string{"ra", "rb"}[i], fault.Every(time.Hour, time.Hour), fault.AnyHost(), func(h fault.Host, inj *fault.Injection) fault.Undo {
			got[i]++
			return fault.Undo{}
		})
	}
	inj = fault.Either("e2", fault.Every(time.Second, time.Second), fault.Level(0.3, 0.3), rec(0), rec(1)).(fault.Settable).With(fault.OffShare(0)).ForRun(settings(3), fault.Run{})
	for range 4000 {
		inj.Inject(inj.Choose(sys, r), r)
	}
	if share := float64(got[0]) / 4000; math.Abs(share-0.3) > 0.03 {
		t.Fatalf("part a took %.3f of turns (%v), want about 0.3", share, got)
	}
	// Ends, and the default off share.
	var ends [3]int
	off := 0
	ef := fault.Either("e3", fault.Every(time.Second, time.Second), fault.Level(0, 1).Ends(0.25), rec(0), rec(1))
	for seed := range uint64(6000) {
		in := ef.ForRun(settings(seed), fault.Run{})
		if in == nil {
			off++
			continue
		}
		switch l := in.(fault.SettingsReporter).Settings().Level; {
		case l == 1:
			ends[0]++
		case l == 0:
			ends[1]++
		default:
			ends[2]++
		}
	}
	on := float64(6000 - off)
	if f := float64(off) / 6000; math.Abs(f-1.0/3) > 0.03 {
		t.Fatalf("Either off in %.3f of runs, want about a third", f)
	}
	if math.Abs(float64(ends[0])/on-0.25) > 0.03 || math.Abs(float64(ends[1])/on-0.25) > 0.03 || math.Abs(float64(ends[2])/on-0.5) > 0.03 {
		t.Fatalf("Ends(0.25): at 1, at 0, between: %v of %v runs, want a quarter, a quarter, a half", ends, on)
	}
}

// Verifies: [group-subset]
// Fails if: a group with Subset(1/3, 1, 2) turns members off in other
// than about a third of runs; leaves other than one or two (about half
// each) of the members that are on; turns off a member that isn't on,
// or the last one on; draws differently by what is on (the stream after
// Off isn't the same); or a group without Subset turns anything off.
func TestGroupSubset(t *testing.T) {
	members := []string{"m1", "m2", "m3", "m4", "m5", "m6"}
	g := fault.Group("g", members...).Subset(1.0/3, 1, 2)
	all := func(string) bool { return true }
	some := func(n string) bool { return n == "m2" || n == "m5" || n == "m6" }
	one := func(n string) bool { return n == "m4" }
	subsets, kept := 0, [3]int{}
	for seed := range uint64(6000) {
		off := g.Off(settings(seed), all)
		if len(off) > 0 {
			subsets++
			if left := len(members) - len(off); left < 1 || left > 2 {
				t.Fatalf("seed %d: %d left on", seed, left)
			} else {
				kept[left]++
			}
		}
		for _, n := range g.Off(settings(seed), some) {
			if !some(n) {
				t.Fatalf("seed %d: turned off %s, which wasn't on", seed, n)
			}
		}
		if off := g.Off(settings(seed), one); len(off) > 0 {
			t.Fatalf("seed %d: turned off the only member on: %v", seed, off)
		}
		a, b := settings(seed), settings(seed)
		g.Off(a, all)
		g.Off(b, one)
		if a.Uint64() != b.Uint64() {
			t.Fatalf("seed %d: Off draws differently by what is on", seed)
		}
		if off := fault.Group("plain", members...).Off(settings(seed), all); off != nil {
			t.Fatalf("a group without Subset turned off %v", off)
		}
	}
	if f := float64(subsets) / 6000; math.Abs(f-1.0/3) > 0.03 {
		t.Fatalf("a subset in %.3f of runs, want about a third", f)
	}
	if f := float64(kept[1]) / float64(subsets); math.Abs(f-0.5) > 0.05 {
		t.Fatalf("one member kept in %.3f of subsets (%v), want about half", f, kept)
	}
}

// Verifies: [scheduled-chance]
// Fails if: a scheduled fault with Chance(0.3, 0.3) chooses targets on
// other than about 0.3 of its turns, or one without Chance skips a turn.
func TestScheduledChance(t *testing.T) {
	sys := newSystem("a", "b")
	mk := func(p ...fault.Param) fault.Injector {
		return fault.Scheduled("c", fault.Every(time.Second, time.Second), fault.AnyHost(), func(h fault.Host, inj *fault.Injection) fault.Undo {
			return fault.Undo{}
		}, append(p, fault.OffShare(0))...).ForRun(settings(1), fault.Run{})
	}
	r := rand.New(rand.NewPCG(5, 5))
	with, without := mk(fault.Chance(0.3, 0.3)), mk()
	chose := 0
	for range 4000 {
		if len(with.Choose(sys, r)) > 0 {
			chose++
		}
		if len(without.Choose(sys, r)) == 0 {
			t.Fatal("a fault without Chance skipped a turn")
		}
	}
	if f := float64(chose) / 4000; math.Abs(f-0.3) > 0.03 {
		t.Fatalf("Chance(0.3): %.3f of turns chose targets", f)
	}
}

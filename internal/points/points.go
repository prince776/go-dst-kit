// Package points is the registry behind dst.Inject, dst.Buggify and
// dst.Work: the per-simulation decisions of named fault points, and how
// long marked work takes.
//
// Each point's configuration is drawn when it is first used, from a random
// stream derived from the seed and the point's name, and each call's
// decision comes from that point's own stream: adding a point, or calling
// one more often, leaves every other point's configuration and decisions
// as they were. Nothing fires while the registry is inactive (outside the
// fault phase), and an inactive or quiet call draws nothing from the
// scheduler, so code with fault points schedules exactly as without them.
//
// Verified:
//   - [points-independent] A point's configuration and its sequence of
//     decisions don't depend on which other points exist or how often
//     they are called.
//   - [points-vary-by-seed] Each fault point fails in some seeds and is
//     quiet in others; each Buggify point fires in some seeds and never in
//     others.
//   - [inactive-is-quiet] An inactive registry never injects or fires.
//   - [outage-fails-a-service] While a service is down, every call to a
//     point under it fails, and only those.
//   - [overrides-by-prefix] An override applies to the points its prefix
//     matches; the longest matching prefix wins.
//   - [stops-only-stepped] A point's calls stop partway only once one of
//     its calls took a Step (Stepped); until then, and while its Stop is
//     0, deciding a call draws exactly what it drew before Steps existed,
//     and its Stop setting comes from a stream of its own.
//   - [work-varies-by-seed] While the registry is active, work takes from
//     a sixteenth of its typical time to twelve times it: a speed per name
//     and seed, and each call within half of that. Inactive, or with
//     ExactWork, it takes the typical time and draws nothing. A name's
//     times don't depend on the other names.
//
// Depends on: nothing
package points

import (
	"hash/fnv"
	"math"
	"math/bits"
	"math/rand/v2"
	"slices"
	"strings"
	"time"
)

// Kind is a fault point's decision.
type Kind int

const (
	None      Kind = iota
	Fail           // the operation didn't happen; the caller sees an error
	FailAfter      // the operation happened; the caller sees an error anyway
)

func (k Kind) String() string {
	switch k {
	case Fail:
		return "fail"
	case FailAfter:
		return "fail-after"
	}
	return "none"
}

// Config is a point's behaviour for a seed. The zero Config never fires.
type Config struct {
	Fail      float64       // chance a call fails without happening
	FailAfter float64       // chance a call fails after happening
	Slow      float64       // chance a call is slowed
	Latency   time.Duration // mean added latency of a slowed call (exponential, capped at 10x)
	Fire      float64       // Buggify points: chance a call returns true
	// Stop is the chance a call whose operation takes Steps (dst.Step)
	// stops at one of them, StopCrash the share of those stops that crash
	// the service host. Drawn for a point once one of its calls took a
	// Step (Stepped), unless an override sets the point.
	Stop, StopCrash float64
}

// Registry holds one simulation's fault points.
// Gate is the path from a caller's host to a service host (dsttest's
// Harness.Service), which dst.Call crosses: nil from Registry.Gate when
// no service host has that name.
type Gate interface {
	// Refused: the service host is off (an outage) or its process is
	// dead: the request is refused at once.
	Refused() bool
	// Held: the request (back false) or the reply (back true) can't
	// cross now: a cut link, or a paused service. It waits.
	Held(back bool) bool
	// Delay is a slow link's added latency, one way.
	Delay(back bool) time.Duration
	// Crash kills the service host's process: a call stopped partway
	// that took the service down with it.
	Crash()
	// ServeWorld is the service host's main process's World (as any: a
	// *dst.World; points can't import dst), for the goroutine the call's
	// service side runs as. It is read once the request has arrived and
	// the service wasn't refused, so the host is up and its process live.
	ServeWorld() any
}

type Registry struct {
	// Gate, if set, is the path from host caller to service host svc, or
	// nil (no service host svc).
	Gate      func(caller, svc string) Gate
	seed      uint64
	active    bool
	overrides map[string]Config
	pts       map[string]*point
	down      map[string]bool // services in an outage
	// Logf, if set, logs each point's configuration when first used.
	Logf func(format string, args ...any)
	// Cover, if set, counts a point's firing ("point NAME: fail", ...).
	Cover func(name string)
	// Enabled, if set, says which points are on; the others are quiet.
	Enabled func(name string) bool
	// Named, if set, is called with each point's name when first used,
	// while the registry is inactive too.
	Named func(name string)
	// SlowOnly makes the points that aren't on (without Enabled, all) add
	// latency and never fail (Buggify points never fire): so crashes can
	// land between a request's steps when fault points are otherwise off.
	SlowOnly bool
	// Slowed, if set, is called for each call SlowOnly's latency slowed:
	// the firing of the fault that slows the points (points.latency).
	Slowed func()
	// NewRand, if set, makes each point's stream of per-call decisions
	// (so a fork of the run reseeds them); else they come from the seed.
	NewRand func(label string) *rand.Rand
	// ExactWork makes all work take its typical time.
	ExactWork bool
	works     map[string]*workPoint
}

// workPoint is one name's work. It is no fault point: no outage, override
// or Enabled concerns it.
type workPoint struct {
	speed uint64 // of a thousandth of the typical time
	rng   *rand.Rand
}

type point struct {
	cfg      Config
	rng      *rand.Rand
	k        uint64     // the name's hash
	stepped  bool       // a call took a Step
	override bool       // cfg is an override's, or the point isn't on: no stops are drawn
	slowOnly bool       // it only adds latency (Registry.SlowOnly)
	stopRng  *rand.Rand // stop decisions, made when first needed
}

// New returns a registry for the seed; overrides replace the drawn
// configuration of the points their prefix matches (longest wins).
func New(seed uint64, overrides map[string]Config) *Registry {
	return &Registry{seed: seed, overrides: overrides, pts: map[string]*point{}, down: map[string]bool{}}
}

// SetActive turns injection on (the fault phase) or off.
func (r *Registry) SetActive(on bool) { r.active = on }

// Active reports whether injection is on.
func (r *Registry) Active() bool { return r.active }

// Service is a point's service: its name up to the first ".".
func Service(name string) string {
	s, _, _ := strings.Cut(name, ".")
	return s
}

// Services lists the services of the points used so far, sorted.
func (r *Registry) Services() []string {
	var out []string
	for name := range r.pts {
		if s := Service(name); !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out
}

// SetDown starts or ends an outage of a service.
func (r *Registry) SetDown(service string, down bool) {
	if down {
		r.down[service] = true
	} else {
		delete(r.down, service)
	}
}

func (r *Registry) get(name string, buggify bool) *point {
	if p := r.pts[name]; p != nil {
		return p
	}
	h := fnv.New64a()
	h.Write([]byte(name))
	k := h.Sum64()
	rng := rand.New(rand.NewPCG(r.seed, k))
	if r.NewRand != nil {
		rng = r.NewRand("point/" + name)
	}
	p := &point{
		rng: rng,
		k:   k,
		cfg: draw(rand.New(rand.NewPCG(r.seed^0x9e3779b97f4a7c15, k)), buggify),
	}
	off := r.Enabled != nil && !r.Enabled(name)
	if c, ok := r.override(name); ok && !off {
		p.cfg, p.override = c, true
	} else if r.SlowOnly && (off || r.Enabled == nil) {
		p.cfg = slowOnly(rand.New(rand.NewPCG(r.seed^0x5bd1e995, k)), buggify)
		p.override, p.slowOnly = true, true
	} else if off {
		p.cfg, p.override = Config{}, true
	}
	r.pts[name] = p
	if r.Named != nil {
		r.Named(name)
	}
	if r.Logf != nil {
		r.Logf("fault point %s: %+v", name, p.cfg)
	}
	return p
}

func (r *Registry) override(name string) (Config, bool) {
	best, found := -1, Config{}
	for prefix, c := range r.overrides {
		if strings.HasPrefix(name, prefix) && len(prefix) > best {
			best, found = len(prefix), c
		}
	}
	return found, best >= 0
}

// draw picks a point's configuration for a seed. Fault points are quiet
// in a third of seeds; otherwise they fail 0.1% to 20% of calls (a random
// share of those after the operation happened), and in some seeds also
// slow calls down by 1ms to 1s. Buggify points follow FoundationDB: active
// in a quarter of seeds, firing on a quarter of calls.
func draw(r *rand.Rand, buggify bool) Config {
	if buggify {
		if r.IntN(4) == 0 {
			return Config{Fire: 0.25}
		}
		return Config{}
	}
	var c Config
	if r.IntN(3) != 0 {
		p := math.Pow(10, -3+float64(2.3*r.Float64()))
		after := r.Float64()
		c.Fail, c.FailAfter = p*(1-after), p*after
	}
	if r.IntN(3) == 0 {
		c.Slow = 0.1 * r.Float64()
		c.Latency = time.Duration(math.Pow(10, 3*r.Float64())) * time.Millisecond
	}
	return c
}

// slowOnly draws a point's latency when it may not fail: two thirds of
// points slow 10% to 50% of calls, by 1ms to 300ms.
func slowOnly(r *rand.Rand, buggify bool) Config {
	if buggify || r.IntN(3) == 0 {
		return Config{}
	}
	return Config{Slow: 0.1 + float64(0.4*r.Float64()), Latency: time.Duration(math.Pow(10, 2.5*r.Float64())) * time.Millisecond}
}

// Inject decides one call of a fault point: whether it fails, and how much
// latency to add.
func (r *Registry) Inject(name string) (Kind, time.Duration) {
	p := r.get(name, false) // registered even when inactive, for Services
	if !r.active {
		return None, 0
	}
	if r.down[Service(name)] {
		r.cover("point " + name + ": outage")
		return Fail, 0
	}
	c := p.cfg
	var lat time.Duration
	if c.Slow > 0 && p.rng.Float64() < c.Slow {
		lat = time.Duration(min(p.rng.ExpFloat64(), 10) * float64(c.Latency))
		r.cover("point " + name + ": slow")
		if p.slowOnly && r.Slowed != nil {
			r.Slowed()
		}
	}
	if c.Fail+c.FailAfter > 0 {
		switch x := p.rng.Float64(); {
		case x < c.Fail:
			r.cover("point " + name + ": fail")
			return Fail, lat
		case x < c.Fail+c.FailAfter:
			r.cover("point " + name + ": fail-after")
			return FailAfter, lat
		}
	}
	return None, lat
}

// Stepped records that a call of point name took a Step: from now on its
// calls may stop partway (StopCall). Its Stop setting is drawn now, from
// a stream of its own (an override's stays): a point no call steps in
// never draws one ([stops-only-stepped]).
func (r *Registry) Stepped(name string) {
	p := r.get(name, false)
	if p.stepped {
		return
	}
	p.stepped = true
	if !p.override {
		p.cfg.Stop, p.cfg.StopCrash = drawStop(rand.New(rand.NewPCG(r.seed^0x2545f4914f6cdd1d, p.k)))
		if r.Logf != nil && p.cfg.Stop > 0 {
			r.Logf("fault point %s: stops at a step %.3g, crashing %.3g", name, p.cfg.Stop, p.cfg.StopCrash)
		}
	}
}

// drawStop picks a stepped point's stops: none in half of seeds; else
// 5% to 50% of calls stop, and in half of those seeds a share of the stops
// crash the service host.
func drawStop(r *rand.Rand) (stop, crash float64) {
	if r.IntN(2) == 0 {
		return 0, 0
	}
	stop = 0.05 + 0.45*r.Float64()
	if r.IntN(2) == 0 {
		crash = r.Float64()
	}
	return stop, crash
}

// StopCall decides whether a call of point name (one Inject let through)
// stops at one of its Steps, and whether that stop crashes the service
// host. It draws nothing while inactive, before the point stepped, or
// while its Stop is 0.
func (r *Registry) StopCall(name string) (stop, crash bool) {
	p := r.get(name, false)
	if !r.active || !p.stepped || p.cfg.Stop == 0 {
		return false, false
	}
	rng := r.stopStream(name, p)
	if rng.Float64() >= p.cfg.Stop {
		return false, false
	}
	crash = p.cfg.StopCrash > 0 && rng.Float64() < p.cfg.StopCrash
	return true, crash
}

// StepStops decides whether a stopping call of point name stops at this
// Step: each Step does with chance 1/2.
func (r *Registry) StepStops(name string) bool {
	p := r.get(name, false)
	if r.stopStream(name, p).IntN(2) != 0 {
		return false
	}
	r.cover("point " + name + ": stopped")
	return true
}

func (r *Registry) stopStream(name string, p *point) *rand.Rand {
	if p.stopRng == nil {
		p.stopRng = rand.New(rand.NewPCG(r.seed^0x61c8864680b583eb, p.k))
		if r.NewRand != nil {
			p.stopRng = r.NewRand("point-stop/" + name)
		}
	}
	return p.stopRng
}

// Buggify decides one call of a Buggify point.
func (r *Registry) Buggify(name string) bool {
	p := r.get(name, true)
	if !r.active || p.cfg.Fire == 0 || p.rng.Float64() >= p.cfg.Fire {
		return false
	}
	r.cover("buggify " + name)
	return true
}

// Work is how long one call of the named work takes. Integers only: every
// platform must draw the same.
func (r *Registry) Work(name string, typical time.Duration) time.Duration {
	r.cover("work " + name)
	if !r.active || r.ExactWork {
		return typical
	}
	p := r.works[name]
	if p == nil {
		h := fnv.New64a()
		h.Write([]byte(name))
		k := h.Sum64()
		// An eighth to eight times: an octave, and where in it.
		cfg := rand.New(rand.NewPCG(r.seed^0xc2b2ae3d27d4eb4f, k))
		p = &workPoint{speed: (1000 + cfg.Uint64N(1000)) << cfg.IntN(6) / 8, rng: rand.New(rand.NewPCG(r.seed^0x165667b19e3779f9, k))}
		if r.NewRand != nil {
			p.rng = r.NewRand("work/" + name)
		}
		if r.works == nil {
			r.works = map[string]*workPoint{}
		}
		r.works[name] = p
	}
	hi, lo := bits.Mul64(uint64(typical), p.speed*(500+p.rng.Uint64N(1001)))
	if hi >= 1_000_000/2 {
		return math.MaxInt64
	}
	d, _ := bits.Div64(hi, lo, 1_000_000)
	return time.Duration(max(d, 1))
}

// Config returns a point's configuration for this seed (drawing it if
// the point is new).
func (r *Registry) Config(name string, buggify bool) Config { return r.get(name, buggify).cfg }

func (r *Registry) cover(name string) {
	if r.Cover != nil {
		r.Cover(name)
	}
}

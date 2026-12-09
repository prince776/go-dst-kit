package fault

import (
	"hash/fnv"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"time"
)

// A Target is one thing in the simulation a fault can act on: a Host, a
// Process, a Link or a Device. The runner implements them; an action that
// would break a limit (MaxDown, MaxCut), take down a spared host, or do
// nothing (power off a host that is off) is refused, and returns false.
// The runner implements it; methods may be added in later releases, so
// don't implement it outside the kit.
type Target interface {
	Name() string
}

// Host is a box with an address, devices and a clock, running one or
// more processes (Processes, the main one first), or a service (a host of its own on the network).
// The runner implements it; methods may be added in later releases, so
// don't implement it outside the kit.
type Host interface {
	Target
	Labels() map[string]string
	Up() bool     // powered and not lost
	Paused() bool // paused (Pause)
	Lost() bool   // gone for good
	// Spared is a host faults never take down (dsttest.NeverCrash()): its
	// PowerOff, Kill and Lose are refused.
	Spared() bool
	// Losable is whether the test lets it be lost now (Harness.OnLoss).
	Losable() bool
	Processes() []Process
	Devices() []Device
	Clock() Clock
	// PowerOff loses power: every process dies and devices lose what they
	// hadn't made durable. PowerOn boots it again.
	PowerOff() bool
	PowerOn()
	// Pause stops it (a VM stall) until Resume.
	Pause() bool
	Resume()
	// Lose takes it down for good, with its devices.
	Lose() bool
}

// Process runs on a host: its goroutines and World.
// The runner implements it; methods may be added in later releases, so
// don't implement it outside the kit.
type Process interface {
	Target
	Host() Host
	Up() bool
	// Kill ends it at once (kill -9): the host and its devices stay up.
	Kill() bool
	// Terminate signals it (SIGTERM) and kills it after grace unless it
	// exits first.
	Terminate(grace time.Duration) bool
	Pause() bool
	Resume()
	// Restart boots it again after a Kill or Terminate.
	Restart()
}

// Link is the path from one host to another, one direction: "a>b".
// The runner implements it; methods may be added in later releases, so
// don't implement it outside the kit.
type Link interface {
	Target
	From() string
	To() string
	Cut() bool // traffic from From to To stops until Heal
	Heal()
}

// Device is one named device on a host ("db1/disk", "db1/disk@/wal",
// "db1/net": the run's network, as that host has it).
// Value is the device itself: a fault asserts the capability it needs
// (device.Filler, device.Staller, ...).
// The runner implements it; methods may be added in later releases, so
// don't implement it outside the kit.
type Device interface {
	Target
	Host() Host
	Value() any
}

// Clock is a host's clock. Step moves the wall reading only (an NTP step,
// a snapshot restore): timers and the monotonic readings behind w.Since
// and w.Until don't move.
// The runner implements it; methods may be added in later releases, so
// don't implement it outside the kit.
type Clock interface {
	Step(d time.Duration)
	Steps() time.Duration // the sum of the steps so far
	Offset() time.Duration
	Rate() float64
}

// Reporter is implemented by the runner's targets: an Injection's Report
// reaches the test through it (Harness.OnCorrupt).
// The runner implements it; methods may be added in later releases, so
// don't implement it outside the kit.
type Reporter interface {
	Report(fault string, v any)
}

// Skipper is implemented by the runner's targets: an Injection's Skip
// reaches the runner through it.
// The runner implements it; methods may be added in later releases, so
// don't implement it outside the kit.
type Skipper interface {
	Skip(fault, reason string)
}

// System is everything a fault can see.
// The runner implements it; methods may be added in later releases, so
// don't implement it outside the kit.
type System interface {
	Hosts() []Host // in creation order (services aside)
	Processes() []Process
	// Links is every ordered pair of distinct hosts (the test's own
	// "test" among them), the test's first.
	Links() []Link
	Devices() []Device
	Services() []Host
	Elapsed() time.Duration // since the fault phase started
}

// A Chooser picks an injection's targets of type T. It is a value: its
// methods return changed copies.
type Chooser[T Target] struct {
	from  func(sys System) []T
	preds []func(T) bool
	all   bool
	some  bool
	share [2]float64 // Some's range; [0] is the run's share once bound
	seed  uint64     // Some's per-run seed, once bound (ForRun)
	bound bool
	pick  func(sys System, r *rand.Rand, cands []T) []T // overrides one-or-all (Split)
	label string
}

// Choose picks one candidate at random (All: every candidate), or none.
func (c Chooser[T]) Choose(sys System, r *rand.Rand) []Target {
	cands := c.candidates(sys)
	var picked []T
	switch {
	case c.pick != nil:
		picked = c.pick(sys, r, cands)
	case len(cands) == 0:
	case c.all:
		picked = cands
	default:
		picked = []T{cands[r.IntN(len(cands))]}
	}
	out := make([]Target, len(picked))
	for i, t := range picked {
		out[i] = t
	}
	return out
}

func (c Chooser[T]) candidates(sys System) []T {
	var out []T
	for _, t := range c.from(sys) {
		if c.keep(t) {
			out = append(out, t)
		}
	}
	return out
}

func (c Chooser[T]) keep(t T) bool {
	for _, p := range c.preds {
		if !p(t) {
			return false
		}
	}
	if c.some {
		h := fnv.New64a()
		h.Write([]byte(t.Name()))
		if rand.New(rand.NewPCG(c.seed, h.Sum64())).Float64() >= c.share[0] {
			return false
		}
	}
	return true
}

// Where keeps only the targets pred accepts ("the current leader").
func (c Chooser[T]) Where(pred func(T) bool) Chooser[T] {
	c.preds = append(slices.Clip(c.preds), pred)
	return c
}

// All picks every candidate instead of one.
func (c Chooser[T]) All() Chooser[T] { c.all = true; return c }

// Some keeps a subset of the targets fixed for the run: each is in with
// a chance drawn per run from share (a Chance), decided by its name. In
// a declaration (Scheduled) the run's settings bind it; ForRun binds it
// by hand.
func (c Chooser[T]) Some(share Param) Chooser[T] {
	var p params
	share.apply(&p)
	c.some, c.share = true, p.chance
	return c
}

// ForRun binds Some's per-run share from settings (a declaration does
// this itself).
func (c Chooser[T]) ForRun(settings *rand.Rand) Chooser[T] {
	if c.some && !c.bound {
		v := uniform(settings, c.share[0], c.share[1])
		c.share, c.seed, c.bound = [2]float64{v, v}, settings.Uint64(), true
	}
	return c
}

func (c Chooser[T]) describe() string {
	if c.some && c.bound {
		return c.label + ", " + percent(c.share[0]) + " of them"
	}
	return c.label
}

// AnyHost is any host that is up and not lost (services aside).
func AnyHost() Chooser[Host] {
	return Chooser[Host]{label: "any host", from: func(sys System) []Host {
		return slices.DeleteFunc(slices.Clone(sys.Hosts()), func(h Host) bool { return !h.Up() || h.Lost() })
	}}
}

// AllHosts is every host, up or not (services aside): for faults that
// filter themselves.
func AllHosts() Chooser[Host] {
	return Chooser[Host]{label: "hosts", from: func(sys System) []Host { return sys.Hosts() }}
}

// Hosts is any of the named hosts that is up and not lost.
func Hosts(names ...string) Chooser[Host] {
	c := AnyHost().Where(func(h Host) bool { return slices.Contains(names, h.Name()) })
	c.label = "hosts " + strings.Join(names, ", ")
	return c
}

// Labeled is any host that is up and has label key=value.
func Labeled(key, value string) Chooser[Host] {
	c := AnyHost().Where(func(h Host) bool { return h.Labels()[key] == value })
	c.label = "hosts " + key + "=" + value
	return c
}

// AnyProcess is any process that is up, on a host that is up.
func AnyProcess() Chooser[Process] {
	return Chooser[Process]{label: "any process", from: func(sys System) []Process {
		return slices.DeleteFunc(slices.Clone(sys.Processes()), func(p Process) bool { return !p.Up() || !p.Host().Up() })
	}}
}

// AnyLink is any one link.
func AnyLink() Chooser[Link] {
	return Chooser[Link]{label: "any link", from: func(sys System) []Link { return sys.Links() }}
}

// Split is every link across a random split of the hosts into two
// non-empty sides, both ways: a partition.
func Split() Chooser[Link] { return split(false) }

// SplitOneWay is Split one way: from one side to the other only.
func SplitOneWay() Chooser[Link] { return split(true) }

func split(oneWay bool) Chooser[Link] {
	c := AnyLink()
	c.label = "a split of the hosts"
	if oneWay {
		c.label += ", one way"
	}
	c.pick = func(sys System, r *rand.Rand, links []Link) []Link {
		var nodes []string
		for _, l := range links {
			for _, n := range []string{l.From(), l.To()} {
				if !slices.Contains(nodes, n) {
					nodes = append(nodes, n)
				}
			}
		}
		if len(nodes) < 2 {
			return nil
		}
		r.Shuffle(len(nodes), func(i, j int) { nodes[i], nodes[j] = nodes[j], nodes[i] })
		a := nodes[:1+r.IntN(len(nodes)-1)]
		var out []Link
		for _, l := range links {
			fa, ta := slices.Contains(a, l.From()), slices.Contains(a, l.To())
			if fa && !ta || !oneWay && !fa && ta {
				out = append(out, l)
			}
		}
		return out
	}
	return c
}

// Service is the named service, when up.
func Service(name string) Chooser[Host] {
	c := AnyService().Where(func(h Host) bool { return h.Name() == name })
	c.label = "service " + name
	return c
}

// AnyService is any service that is up.
func AnyService() Chooser[Host] {
	return Chooser[Host]{label: "any service", from: func(sys System) []Host {
		return slices.DeleteFunc(slices.Clone(sys.Services()), func(h Host) bool { return !h.Up() })
	}}
}

// As reports whether v, or what it wraps, is a T, and returns the first
// T along v's Unwrap chain: a wrapper of a device keeps what the device
// can do. It follows the Unwrap shapes dst.As does (Unwrap() any,
// Unwrap() dst.FS, Unwrap() dst.File), so a fault finds a capability
// wherever the dst helpers do; the dst ones by their names, as this
// package imports only std ([std-only]).
func As[T any](v any) (T, bool) {
	for range 64 { // a cycle can't hang it
		if t, ok := v.(T); ok {
			return t, true
		}
		if v = unwrap(v); v == nil {
			break
		}
	}
	var zero T
	return zero, false
}

// dstPath is package dst's import path.
const dstPath = "github.com/prince776/go-dst-kit/dst"

// unwrap is what v wraps (nil: nothing): its Unwrap() any, or its Unwrap
// returning a dst.FS or a dst.File.
func unwrap(v any) any {
	if u, ok := v.(interface{ Unwrap() any }); ok {
		return u.Unwrap()
	}
	if v == nil {
		return nil
	}
	m, ok := reflect.TypeOf(v).MethodByName("Unwrap")
	if !ok || m.Type.NumIn() != 1 || m.Type.NumOut() != 1 {
		return nil
	}
	if out := m.Type.Out(0); out.Kind() != reflect.Interface || out.PkgPath() != dstPath || out.Name() != "FS" && out.Name() != "File" {
		return nil
	}
	r := reflect.ValueOf(v).Method(m.Index).Call(nil)[0]
	if r.IsNil() {
		return nil
	}
	return r.Interface()
}

// Devices is the devices whose Value (or what it wraps: As) is a T, on hosts that are up and not
// lost, named name ("" any; a device's name is the part after its host's:
// "disk" the root disk, "disk@/wal" a mount, "net" the run's network at
// that host, or the name the test gave a device). A fault on data at rest, which a powered-off
// host's disk suffers too, chooses with DevicesAtRest.
func Devices[T any](name string) Chooser[Device] { return devices[T](name, false) }

// DevicesAtRest is Devices, with the devices of hosts that are down (not
// lost) too: for a fault on what a device holds at rest (silent
// corruption), which strikes a disk whether or not its host is running,
// most tellingly between a crash and the recovery that reads it back.
func DevicesAtRest[T any](name string) Chooser[Device] { return devices[T](name, true) }

func devices[T any](name string, down bool) Chooser[Device] {
	label := "devices"
	if name != "" {
		label = "devices " + name
	}
	return Chooser[Device]{label: label, from: func(sys System) []Device {
		var out []Device
		for _, d := range sys.Devices() {
			if _, ok := As[T](d.Value()); !ok || (!down && !d.Host().Up()) || d.Host().Lost() {
				continue
			}
			if name != "" && strings.TrimPrefix(d.Name(), d.Host().Name()+"/") != name {
				continue
			}
			out = append(out, d)
		}
		return out
	}}
}

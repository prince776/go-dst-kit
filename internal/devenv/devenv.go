// Package devenv implements package device's Env, NetEnv, Machine, Waiter
// and Timer over the scheduler: what the simulation gives a disk or a
// network. simworld makes one per disk and one for the network.
//
// Each is a thin pass-through to the scheduler call it names, with the
// device's stream prefix applied, so a device built on it takes exactly
// the steps and draws it took calling the scheduler itself.
//
// Depends on: device, internal/sched, internal/worldhook
package devenv

import (
	"context"
	"math/rand/v2"
	"path"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/worldhook"
)

// Hooks are the runner's side of an Env: nil fields do nothing.
type Hooks struct {
	// Mark counts a marker (dsttest's Sometimes).
	Mark func(marker string)
	// Faults is the classes the test enabled (nil: none).
	Faults device.FaultSet
	// PowerLoss is told when a disk loses power inside an I/O call, just
	// before the machine crashes (for the runner's restart).
	PowerLoss func(m *sched.Machine)
}

// Classes is a FaultSet of named classes.
type Classes map[string]bool

// Has reports whether class is on.
func (c Classes) Has(class string) bool { return c[class] }

type base struct {
	s      *sched.Scheduler
	h      *Hooks
	prefix string // Rand's stream names
	config string // ConfigRand's stream names, before the label
}

func (b *base) Now() time.Duration    { return b.s.Now() }
func (b *base) Sleep(d time.Duration) { b.s.Sleep(d) }
func (b *base) Yield()                { b.s.Yield() }

func (b *base) At(t time.Duration, fn func()) device.Timer { return timer{b.s.At(t, fn)} }

func (b *base) NewWaiter() device.Waiter { return &waiter{s: b.s} }

func (b *base) AfterDone(ctx context.Context, f func()) (stop func() bool) {
	return worldhook.AfterDoneSync(ctx, f)
}

func (b *base) Rand(label string) *rand.Rand {
	if label == "" {
		return b.s.Rand(b.prefix)
	}
	return b.s.Rand(b.prefix + "/" + label)
}

func (b *base) ConfigRand(label string) *rand.Rand { return b.s.ConfigRand(b.config + label) }

func (b *base) Logf(format string, args ...any) { b.s.Logf(format, args...) }
func (b *base) Verbose() bool                   { return b.s.Verbose() }

func (b *base) Mark(marker string) {
	if b.h != nil && b.h.Mark != nil {
		b.h.Mark(marker)
	}
}

func (b *base) Faults() device.FaultSet {
	if b.h == nil || b.h.Faults == nil {
		return Classes(nil)
	}
	return b.h.Faults
}

// Env is a disk's Env.
type Env struct {
	base
	m     *sched.Machine
	mount string
	// Defaults is what the runner would build this disk with (dsttest's
	// DefaultDisk reads it).
	Defaults any
}

// NewEnv returns the Env of machine m's disk at mount ("" for its root
// disk). Its streams are "machine/NAME/disk" (a mount's
// "machine/NAME/disk@DIR"), then "/" and the label.
func NewEnv(s *sched.Scheduler, m *sched.Machine, mount string, h *Hooks) *Env {
	label := "machine/" + m.Name + "/disk"
	if mount != "" {
		mount = path.Clean(mount)
		label += "@" + mount // a mounted disk: streams of its own
	}
	return &Env{base: base{s: s, h: h, prefix: label, config: "config/" + label + "/"}, m: m, mount: mount}
}

func (e *Env) Self() device.Machine { return Machine{e.m} }
func (e *Env) Mount() string        { return e.mount }

// PowerLoss crashes the machine from the calling goroutine (which never
// returns), after telling the runner.
func (e *Env) PowerLoss() {
	if e.h != nil && e.h.PowerLoss != nil {
		e.h.PowerLoss(e.m)
	}
	e.s.Crash(e.m)
}

// NetEnv is the network's NetEnv.
type NetEnv struct {
	base
	epoch time.Time
	// Defaults is what the runner would build the network with (dsttest's
	// DefaultNetwork reads it).
	Defaults any
}

// NewNetEnv returns the network's NetEnv: its Rand streams are "network"
// and "network/LABEL", its ConfigRand streams "net/LABEL".
func NewNetEnv(s *sched.Scheduler, epoch time.Time, h *Hooks) *NetEnv {
	return &NetEnv{base: base{s: s, h: h, prefix: "network", config: "net/"}, epoch: epoch}
}

func (e *NetEnv) Epoch() time.Time { return e.epoch }

// Machine is a device.Machine over a scheduler machine.
type Machine struct{ M *sched.Machine }

func (m Machine) Name() string                             { return m.M.Name }
func (m Machine) Dead() bool                               { return m.M.Dead() }
func (m Machine) Killed() bool                             { return m.M.Killed() }
func (m Machine) Incarnation() int                         { return m.M.Incarnation }
func (m Machine) LocalNow() time.Duration                  { return m.M.LocalNow() }
func (m Machine) TrueAt(local time.Duration) time.Duration { return m.M.TrueAt(local) }

// Kind is how m went down, for a crash hook.
func Kind(m *sched.Machine) device.CrashKind {
	if m.Killed() {
		return device.Kill
	}
	return device.PowerLoss
}

type timer struct{ t sched.Timer }

func (t timer) Stop() bool { return t.t.Stop() }

// waiter is a wait queue keyed by itself.
type waiter struct{ s *sched.Scheduler }

func (w *waiter) Park(why string) { w.s.ParkOn(w, why) }
func (w *waiter) WakeOne() bool   { return w.s.WakeOne(w) }
func (w *waiter) WakeAll()        { w.s.WakeAll(w) }

var (
	_ device.Env    = (*Env)(nil)
	_ device.NetEnv = (*NetEnv)(nil)
)

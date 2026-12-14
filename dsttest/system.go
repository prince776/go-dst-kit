package dsttest

import (
	"errors"
	"maps"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/devmark"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/sim"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/fault"
)

// The runner's side of package fault: the System a fault sees, and its
// targets. A host runs one or more processes (Harness.Process); it is up
// when it has power and isn't lost, and counts as down for MaxDown when
// its main process is down, or it is frozen or lost. A freeze holds its
// processes as it found them ([host-pause-holds]).
//
// Every action that changes something says so (h.inject.Acted), so the
// injector can tell an injection that did nothing (every action refused: the host was
// spared, already down, or a limit said no) from one that did. The limits
// (fault.MaxDown, MaxCut) are enforced here, at the action, so no
// injector, a test's own included, can break them; the test's own calls
// (Host.PowerOff, Partition) aren't limited, but count. Each action that
// begins something tags it with the fault in progress, for the timeline.

// system is the run's fault.System; with only, the system an AtBoot
// fault sees as a process boots: its host, the process and the host's
// devices alone.
type system struct {
	h    *Harness
	only *Host
}

// hosts are the hosts the system has.
func (s system) hosts() []*Host {
	if s.only != nil {
		return []*Host{s.only}
	}
	return s.h.hosts
}

func (s system) Hosts() []fault.Host {
	var out []fault.Host
	for _, m := range s.hosts() {
		if !m.service {
			out = append(out, hostT{m})
		}
	}
	return out
}

func (s system) Processes() []fault.Process {
	var out []fault.Process
	for _, m := range s.hosts() {
		if !m.service {
			out = append(out, hostT{m}.Processes()...)
		}
	}
	return out
}

func (s system) Links() []fault.Link {
	names := []string{"test"}
	for _, m := range s.h.hosts {
		names = append(names, m.Name())
	}
	var out []fault.Link
	for _, a := range names {
		for _, b := range names {
			if a != b {
				out = append(out, linkT{s.h, a, b})
			}
		}
	}
	return out
}

func (s system) Devices() []fault.Device {
	var out []fault.Device
	for _, m := range s.hosts() {
		out = append(out, hostT{m}.Devices()...)
	}
	return out
}

// Services are the service hosts (Harness.Service), then the services
// only fault points name ("azuretable" of "azuretable.put") that no
// service host stands for.
func (s system) Services() []fault.Host {
	var out []fault.Host
	hosts := map[string]bool{}
	for _, m := range s.h.hosts {
		if m.service {
			out = append(out, hostT{m})
			hosts[m.Name()] = true
		}
	}
	for _, name := range s.h.points.Services() {
		if !hosts[name] {
			out = append(out, svcT{s.h, name})
		}
	}
	return out
}

// gate is the path from a caller's host to a service host (points.Gate).
type gate struct {
	h           *Harness
	caller, svc string
	m           *Host
}

func (g gate) Refused() bool { return g.m.Dead() || g.m.lost }

func (g gate) Crash() { g.m.Kill() }

// ServeWorld is the service host's main process's World, for the
// goroutine a call's service side runs as (points.Gate).
func (g gate) ServeWorld() any { return g.m.procs[0].World() }

func (g gate) Held(back bool) bool {
	from, to := g.caller, g.svc
	if back {
		from, to = to, from
	}
	return g.h.blocked(from, to) || g.m.Paused()
}

func (g gate) Delay(back bool) time.Duration {
	from, to := g.caller, g.svc
	if back {
		from, to = to, from
	}
	return g.h.Link(from, to).Extra
}

func (s system) Elapsed() time.Duration { return s.h.inject.Elapsed() }

// hostT is a host as a fault.Host.
type hostT struct{ m *Host }

func (t hostT) Name() string              { return t.m.Name() }
func (t hostT) Labels() map[string]string { return t.m.labels }
func (t hostT) Up() bool                  { return !t.m.Dead() && !t.m.lost }
func (t hostT) Paused() bool              { return t.m.Paused() }
func (t hostT) Lost() bool                { return t.m.lost }
func (t hostT) Spared() bool              { return t.m.neverCrash }

// Losable asks the test's OnLoss; a fault that asks with no OnLoss fails
// the run: nothing says which hosts a loss may take.
func (t hostT) Losable() bool {
	h := t.m.h
	if h.canLose == nil {
		if !h.lossAsked {
			h.lossAsked = true
			h.Fail(errors.New("dsttest: a fault (host.lose?) asked whether a host may be lost, but the test never called OnLoss to say which hosts a loss may take"))
		}
		return false
	}
	return h.canLose(t.m)
}
func (t hostT) Processes() []fault.Process {
	var out []fault.Process
	for _, p := range t.m.procs {
		out = append(out, procT{p})
	}
	return out
}

func (t hostT) Devices() []fault.Device {
	var out []fault.Device
	for i := range t.m.m.Disks {
		out = append(out, devT{t.m, i})
	}
	for i := range t.m.m.Comps {
		out = append(out, compT{t.m, i})
	}
	return append(out, netT{t.m})
}

// netT is the network at a host as a fault.Device: "HOST/net", its Value
// the run's network, so fault.Devices[T]("net") chooses the hosts for a
// fault of a network's own (T the network's type, or what it wraps).
type netT struct{ m *Host }

func (n netT) Name() string              { return n.m.Name() + "/net" }
func (n netT) Host() fault.Host          { return hostT{n.m} }
func (n netT) Value() any                { return n.m.h.sim.Net }
func (n netT) Report(name string, v any) { n.m.h.report(n.m, name, v) }

// compT is a host's named device (dsttest.Device) as a fault.Device:
// "HOST/NAME", so fault.Devices[T]("NAME") targets it alone.
type compT struct {
	m *Host
	i int
}

func (c compT) Name() string              { return c.m.Name() + "/" + c.m.m.Comps[c.i].Name }
func (c compT) Host() fault.Host          { return hostT{c.m} }
func (c compT) Value() any                { return c.m.m.Comps[c.i].Value }
func (c compT) Report(name string, v any) { c.m.h.report(c.m, name, v) }

func (t hostT) Clock() fault.Clock { return clockT(t) }

func (t hostT) PowerOff() bool {
	m := t.m
	// A service host's outage isn't a host going down: MaxDown leaves
	// it out ([limits-hold]).
	if m.neverCrash || m.lost || m.Dead() || !m.service && !m.h.limitDown(m) {
		m.h.inject.Refused("")
		return false
	}
	m.h.inject.Acted()
	m.h.Logf("inject: power off %s", m.Name())
	m.h.injecting = true
	m.PowerOff()
	m.h.injecting = false
	m.h.tagHost(m)
	return true
}

func (t hostT) PowerOn() {
	m := t.m
	if m.Dead() && !m.lost {
		m.h.inject.Acted()
		m.h.Logf("inject: power on %s", m.Name())
		m.PowerOn()
	}
}

func (t hostT) Pause() bool {
	m := t.m
	if m.Dead() || m.frozen || !m.h.limitDown(m) {
		m.h.inject.Refused("")
		return false
	}
	m.h.inject.Acted()
	m.h.Logf("inject: pause %s", m.Name())
	m.freeze()
	m.h.tagHost(m)
	return true
}

func (t hostT) Resume() {
	m := t.m
	// (Whether or not its main process lived through the freeze: a
	// termination's grace period may end inside one. A host that lost
	// power in it isn't frozen any more: its power-on ends that.)
	if m.frozen && !m.lost && !m.m.Down() {
		m.h.Logf("inject: resume %s", m.Name())
		m.Resume()
	}
}

func (t hostT) Lose() bool {
	m := t.m
	if m.lost || m.neverCrash || !m.h.limitDown(m) || !t.Losable() {
		m.h.inject.Refused("")
		return false
	}
	m.h.inject.Acted()
	m.h.Logf("inject: lose %s for good", m.Name())
	m.h.injecting = true
	m.Lose()
	m.h.injecting = false
	m.h.tagHost(m)
	if m.h.lost != nil {
		m.h.lost(m)
	}
	return true
}

// Report is how an Injection's Report reaches the test: a disk's
// corruption (OnCorrupt).
func (t hostT) Report(name string, v any) { t.m.h.report(t.m, name, v) }

// procT is a process as a fault.Process.
type procT struct{ p *Process }

func (t procT) Name() string     { return t.p.Name() }
func (t procT) Host() fault.Host { return hostT{t.p.host} }
func (t procT) Up() bool         { return !t.p.Dead() && !t.p.host.lost }

// limitProc is MaxDown for an action on p: only the main process's state
// counts (a killed sidecar leaves its host up), so only it is limited.
func (m *Host) limitProc(p *Process) bool { return p != m.procs[0] || m.h.limitDown(m) }

func (t procT) Kill() bool {
	p, m := t.p, t.p.host
	// A frozen host's processes can't be signalled: a freeze holds them
	// ([host-pause-holds]).
	if m.neverCrash || m.lost || m.frozen || p.Dead() || !m.limitProc(p) {
		m.h.inject.Refused("")
		return false
	}
	m.h.inject.Acted()
	m.h.Logf("inject: kill %s", p.Name())
	p.p.Kill()
	m.h.tag(p.Name())
	return true
}

// Terminate sends the process SIGTERM. With no registration for it
// (dst.NotifyContext), it dies at once, as a Go process does: a kill.
// Otherwise it exits when its last goroutine returns, or is killed when
// grace has passed on its clock, whichever comes first; either way it is
// then down as after a kill (its host and disk stay up), until a Restart,
// which also ends a termination still under way ([terminate-exits]).
func (t procT) Terminate(grace time.Duration) bool {
	p, m := t.p, t.p.host
	if m.neverCrash || m.lost || m.frozen || p.Dead() || p.terminating() || !m.limitProc(p) {
		m.h.inject.Refused("")
		return false
	}
	m.h.inject.Acted()
	sm := p.p.M
	if !sm.Signal(syscall.SIGTERM) {
		m.h.Logf("inject: terminate %s: no SIGTERM handler, it dies", p.Name())
		p.p.Kill()
		m.h.tag(p.Name())
		return true
	}
	m.h.Logf("inject: terminate %s, grace %v", p.Name(), grace)
	m.h.Mark("process terminated")
	inc := sm.Incarnation
	p.term = inc + 1
	c, _ := m.h.inject.Cause() // its end is the termination's
	p.endTerm = func(how string) {
		if !sm.Alive(inc) {
			return
		}
		if how == "exited" {
			// The process exited on its own: a clean end. Snapshot its
			// open handles for the exit report before the kill below
			// fires the crash hook, whose discard the registry's handled
			// mark turns into a no-op ([leak-at-exit]).
			if res := m.h.sim.Resources(); res != nil {
				res.SnapshotExited(sm, inc, 0)
			}
		}
		sm.OnDrain(nil)
		m.h.inject.As(c, func() {
			m.h.Logf("inject: %s %s", p.Name(), how)
			p.p.Kill()
			m.h.tag(p.Name())
		})
	}
	if len(sm.Live()) == 0 {
		p.endTerm("exited")
		return true
	}
	sm.OnDrain(func() { p.endTerm("exited") })
	end := p.endTerm
	// The kill runs the harness's code and the devices' crash hooks: under
	// race detection on a goroutine of its own, never on the loop
	// (sched's [race-loop-no-task-clock]).
	m.h.sim.S.AtGo(sched.Inc{}, sm.TrueAfter(grace), func() { end("killed at the end of its grace period") })
	return true
}

// Pause freezes the process alone (process.pause); Resume thaws it.
func (t procT) Pause() bool {
	p, m := t.p, t.p.host
	if m.frozen || p.Dead() || p.Paused() || !m.limitProc(p) {
		m.h.inject.Refused("")
		return false
	}
	m.h.inject.Acted()
	m.h.Logf("inject: pause %s", p.Name())
	p.h.sim.S.Pause(p.p.M)
	m.h.tag(p.Name())
	return true
}

// Resume ends process.pause; on a frozen host the process stays paused,
// now held by the freeze, until the host resumes ([host-pause-holds]).
func (t procT) Resume() {
	p, m := t.p, t.p.host
	if !p.Paused() || m.lost {
		return
	}
	if m.frozen {
		if !slices.Contains(m.held, p) {
			m.held = append(m.held, p)
		}
		return
	}
	p.h.Logf("inject: resume %s", p.Name())
	p.Resume()
}

func (t procT) Restart() {
	p, m := t.p, t.p.host
	if p.terminating() { // the fault phase ended within its grace period
		p.endTerm("killed: restarted while terminating")
	}
	if p.Dead() && !m.lost {
		m.h.inject.Acted()
		m.h.Logf("inject: restart %s", p.Name())
		if p == m.procs[0] {
			m.PowerOn() // the main process: a host that is off powers on
		} else {
			p.Restart()
		}
	}
}

// clockT is a host's clock as a fault.Clock.
type clockT struct{ m *Host }

// Step moves the host's wall clock (w.Now) by d, its local clock
// staying put; a run whose faults don't declare fault.StepsClocks fails,
// once: its times carry no era, so Since couldn't stay monotonic.
func (c clockT) Step(d time.Duration) {
	m := c.m
	if !m.m.M.Step(d) {
		if !m.h.stepAsked {
			m.h.stepAsked = true
			m.h.Fail(errors.New("dsttest: a fault stepped a clock, but no fault on in this run declares fault.StepsClocks"))
		}
		return
	}
	m.h.inject.Acted()
	m.h.Logf("inject: step the clock of %s by %v", m.Name(), d)
}

func (c clockT) Steps() time.Duration  { return c.m.m.M.Era().Steps }
func (c clockT) Offset() time.Duration { o, _ := c.m.Clock(); return o }
func (c clockT) Rate() float64         { _, r := c.m.Clock(); return r }

// devT is one of a host's disks as a fault.Device: "db1/disk", or
// "db1/disk@/wal" for the one mounted at /wal.
type devT struct {
	m *Host
	i int
}

func (d devT) Name() string {
	if dir := d.m.m.Dirs[d.i]; dir != "" {
		return d.m.Name() + "/disk@" + path.Clean(dir)
	}
	return d.m.Name() + "/disk"
}
func (d devT) Host() fault.Host          { return hostT{d.m} }
func (d devT) Value() any                { return d.m.m.Disks[d.i] }
func (d devT) Report(name string, v any) { d.m.h.report(d.m, name, v) }

// linkT is the path from one node to another, one way.
type linkT struct {
	h        *Harness
	from, to string
}

func (l linkT) Name() string { return l.from + ">" + l.to }
func (l linkT) From() string { return l.from }
func (l linkT) To() string   { return l.to }

func (l linkT) Cut() bool {
	if l.h.blocked(l.from, l.to) || !l.h.limitCut() {
		l.h.inject.Refused("")
		return false
	}
	l.h.inject.Acted()
	l.h.block(l.from, l.to)
	l.h.tag(l.Name())
	return true
}

func (l linkT) Heal() { l.h.unblock(l.from, l.to) }

// svcT is a service (fault points named "svc.op") as a host: powering it
// off fails every point of it until it is back.
type svcT struct {
	h    *Harness
	name string
}

func (s svcT) Name() string               { return s.name }
func (s svcT) Labels() map[string]string  { return nil }
func (s svcT) Up() bool                   { return !s.h.svcDown[s.name] }
func (s svcT) Paused() bool               { return false }
func (s svcT) Lost() bool                 { return false }
func (s svcT) Spared() bool               { return false }
func (s svcT) Losable() bool              { return false }
func (s svcT) Processes() []fault.Process { return nil }
func (s svcT) Devices() []fault.Device    { return nil }
func (s svcT) Clock() fault.Clock         { return nil }
func (s svcT) Pause() bool                { return false }
func (s svcT) Resume()                    {}
func (s svcT) Lose() bool                 { return false }

func (s svcT) PowerOff() bool {
	if s.h.svcDown[s.name] {
		s.h.inject.Refused("")
		return false
	}
	s.h.inject.Acted()
	if s.h.svcDown == nil {
		s.h.svcDown = map[string]bool{}
	}
	s.h.svcDown[s.name] = true
	if s.h.svcSpans == nil {
		s.h.svcSpans = map[string][]svcSpan{}
	}
	c, _ := s.h.inject.Cause()
	s.h.svcSpans[s.name] = append(s.h.svcSpans[s.name], svcSpan{sim.Span{From: s.h.sim.S.Now(), Open: true}, c})
	s.h.Logf("inject: outage of %s", s.name)
	s.h.points.SetDown(s.name, true)
	return true
}

func (s svcT) PowerOn() {
	if s.h.svcDown[s.name] {
		delete(s.h.svcDown, s.name)
		if sp := s.h.svcSpans[s.name]; len(sp) > 0 && sp[len(sp)-1].Open {
			sp[len(sp)-1].To, sp[len(sp)-1].Open = s.h.sim.S.Now(), false
		}
		s.h.Logf("inject: %s is back", s.name)
		s.h.points.SetDown(s.name, false)
	}
}

// report hands an Injection's Report to the test.
func (h *Harness) report(m *Host, name string, v any) {
	if c, ok := v.(device.Corruption); ok {
		h.Logf("inject: silent corruption on %s: %s at %d of %s (%d bytes)", m.Name(), c.Kind, c.Off, c.File, c.Size)
		h.Mark("silent corruption (" + c.Kind + ")")
		if h.onCorrupt != nil {
			h.onCorrupt(m, Corruption(c))
		}
	}
}

// blocked reports whether traffic from one node to another is cut.
func (h *Harness) blocked(from, to string) bool {
	c := h.cuts[[2]string{from, to}]
	return len(c) > 0 && c[len(c)-1].Open
}

// unblock heals one link: through the network's Unblock if it has one,
// else by healing everything and cutting the rest again.
func (h *Harness) unblock(from, to string) {
	k := [2]string{from, to}
	c := h.cuts[k]
	if len(c) == 0 || !c[len(c)-1].Open {
		return
	}
	// Another still holds it (the test's Partition under a fault's cut):
	// it stays cut ([cut-owners]).
	if h.cutOwners[k]--; h.cutOwners[k] > 0 {
		return
	}
	c[len(c)-1].To, c[len(c)-1].Open = h.sim.S.Now(), false
	if u, ok := dst.As[device.Unblocker](h.sim.Net); ok {
		if sched.RaceSim() {
			devmark.Call2(h.sim.S, u.Unblock, from, to) // race detection: device code
		} else {
			u.Unblock(from, to)
		}
		return
	}
	if sched.RaceSim() {
		devmark.Call(h.sim.S, h.sim.Net.Heal)
	} else {
		h.sim.Net.Heal()
	}
	for _, k2 := range slices.SortedFunc(maps.Keys(h.cuts), func(a, b [2]string) int { return strings.Compare(a[0]+">"+a[1], b[0]+">"+b[1]) }) {
		if c2 := h.cuts[k2]; len(c2) > 0 && c2[len(c2)-1].Open {
			if sched.RaceSim() {
				devmark.Call2(h.sim.S, h.sim.Net.Block, k2[0], k2[1])
			} else {
				h.sim.Net.Block(k2[0], k2[1])
			}
		}
	}
}

// down reports whether a host counts as down for MaxDown: crashed,
// killed, lost or frozen.
func (m *Host) down() bool { return m.Dead() || m.lost || m.Paused() || m.terminating() }

// terminating reports whether the host's main process has been sent
// SIGTERM and hasn't exited yet (it goes down at its exit or grace:
// MaxDown counts the host as down). Another process's state never
// counts: a killed sidecar leaves its host up.
func (m *Host) terminating() bool { return m.procs[0].terminating() }

// mayGoDown reports whether MaxDown lets m go down now: it is down
// already, or fewer than MaxDown hosts are.
func (h *Harness) mayGoDown(m *Host) bool {
	if h.maxDown < 0 || m.down() {
		return true
	}
	n := 0
	for _, o := range h.hosts {
		if !o.service && o.down() { // services aside, as MaxDown's doc says
			n++
		}
	}
	return n < h.maxDown
}

// skip is a test's own fault refusing its injection (fault.Injection.Skip),
// as a limit refuses a built-in one.
func (h *Harness) skip(reason string) { h.inject.Refused(reason) }

func (t hostT) Skip(_, reason string) { t.m.h.skip(reason) }
func (c compT) Skip(_, reason string) { c.m.h.skip(reason) }
func (t procT) Skip(_, reason string) { t.p.host.h.skip(reason) }
func (d devT) Skip(_, reason string)  { d.m.h.skip(reason) }
func (l linkT) Skip(_, reason string) { l.h.skip(reason) }
func (s svcT) Skip(_, reason string)  { s.h.skip(reason) }

var _ = []fault.Skipper{hostT{}, compT{}, procT{}, devT{}, linkT{}, svcT{}}

// limitDown is mayGoDown for an action, noting a refusal's limit.
func (h *Harness) limitDown(m *Host) bool {
	if h.mayGoDown(m) {
		return true
	}
	h.inject.Refused("MaxDown")
	return false
}

// limitCut reports whether MaxCut lets one more link be cut, noting a
// refusal's limit.
func (h *Harness) limitCut() bool {
	if h.maxCut < 0 {
		return true
	}
	n := 0
	for k := range h.cuts {
		if h.blocked(k[0], k[1]) {
			n++
		}
	}
	if n < h.maxCut {
		return true
	}
	h.inject.Refused("MaxCut")
	return false
}

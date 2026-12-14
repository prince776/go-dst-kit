package dsttest

import (
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/injector"
)

// injEnv is the Harness as the injector's Env.
type injEnv struct{ h *Harness }

func (e injEnv) Logf(format string, args ...any) { e.h.Logf(format, args...) }
func (e injEnv) Mark(marker string)              { e.h.Mark(marker) }

// System: the run's; a boot's narrows it to the booting host.
func (e injEnv) System(boot fault.Host) fault.System {
	if b, ok := boot.(hostT); ok {
		return system{h: e.h, only: b.m}
	}
	return system{h: e.h}
}

// Injected records an injection that acted: a fault event of the
// FaultLog, the timeline's Injected entries, the hosts it hit, and what
// it began on a device (device.Period), its cause's.
func (e injEnv) Injected(in injector.Injection) {
	h := e.h
	h.faultsDone = append(h.faultsDone, FaultEvent{N: in.N, Class: in.Class, At: in.Elapsed, Step: h.sim.S.Steps()})
	rec := injection{n: in.N, fault: in.Fault, at: in.At}
	for _, t := range in.On {
		h.noteHit(in.Fault, t)
		rec.targets = append(rec.targets, t.Name())
		if _, ok := t.(devT); ok {
			h.tag(t.Name())
		}
	}
	h.injections = append(h.injections, rec)
}

// callFault records a per-call fault's firing, numbered n in the call
// faults' own sequence ([call-faults-numbered]): the log line ("inject:
// call fault N at T: NAME on COMPONENT", ", dropped" for a Path.DropCalls
// one) and, if not dropped, an entry of Result.CallLog. Nothing it does
// draws or steps.
func (h *Harness) callFault(n int, c *injector.Call, on string, dropped bool) {
	at := h.inject.Elapsed()
	if h.sim.S.Verbose() {
		if dropped {
			h.Logf("inject: call fault %d at %v: %s on %s, dropped", n, at, c.Name, on)
		} else {
			h.Logf("inject: call fault %d at %v: %s on %s", n, at, c.Name, on)
		}
	}
	if !dropped && (h.opts.callLog || h.sim.S.Verbose()) {
		h.callsDone = append(h.callsDone, FaultEvent{N: n, Class: c.Name, At: at, Step: h.sim.S.Steps()})
	}
}

// noteHit records that fault name hit target's host (Host.Faulted).
func (h *Harness) noteHit(name string, t fault.Target) {
	var m *Host
	switch x := t.(type) {
	case hostT:
		m = x.m
	case procT:
		m = x.p.host
	case devT:
		m = x.m
	case compT:
		m = x.m
	default:
		return
	}
	if h.hit == nil {
		h.hit = map[string]map[string]bool{}
	}
	if h.hit[name] == nil {
		h.hit[name] = map[string]bool{}
	}
	h.hit[name][m.Name()] = true
}

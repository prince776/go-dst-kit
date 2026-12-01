package dsttest

import (
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/injector"
)

// injEnv is the Harness as the injector's Env.
type injEnv struct{ h *Harness }

func (e injEnv) Logf(format string, args ...any) { e.h.Logf(format, args...) }
func (e injEnv) Mark(marker string)              { e.h.Sometimes(marker) }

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
	h.faultsDone = append(h.faultsDone, FaultEvent{N: in.N, Class: in.Class, At: in.Elapsed})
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

// noteHit records that fault name hit target's machine (Machine.Faulted).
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

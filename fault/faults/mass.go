package faults

import (
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/prince776/go-dst-kit/fault"
)

// massRestart is HostMassRestart: an Injector of its own, on the public
// API. Its turns are an event's head (which picks the hosts and their
// offsets) and then one turn per host it takes down. kills is its Level:
// the share of events that are kills rather than power loss (a Set of
// fault.Level overrides it: Level(0, 0) for power loss alone).
type massRestart struct{ kills *fault.CallFault }

// massKills declares host.mass-restart's Params: its on/off share (the
// swarm's default, OffShare overrides it) and its kill share (Level). Its
// timing is drawn by massRestart itself, so it takes no Schedule,
// Lasting, Size, Chance or Cap (Ignores says so, and a Set of one fails
// the run).
var massKills = fault.PerCall("host.mass-restart", fault.Chance(1, 1), fault.Level(0, 1).Ends(0.25))

func (massRestart) Name() string { return "host.mass-restart" }

func (m massRestart) With(p ...fault.Param) fault.Fault {
	return massRestart{m.kills.With(p...).(*fault.CallFault)}
}

// Ignores: everything but OffShare and Level.
func (massRestart) Ignores(p fault.Param) bool {
	switch fault.ParamKind(p) {
	case "offshare", "level":
		return false
	}
	return true
}

func (m massRestart) ForRun(settings *rand.Rand, run fault.Run) fault.Injector {
	kin := m.kills.ForRun(settings, run) // the on/off draw: the settings stream's first, as every fault's
	if kin == nil {
		return nil
	}
	mr := &massRun{
		every:  time.Duration(2000+settings.IntN(6000)) * time.Millisecond,
		share:  0.5 + 0.5*settings.Float64(),
		spread: time.Duration(10 * math.Pow(1000, settings.Float64()) * float64(time.Millisecond)),
		down:   time.Duration(10 * math.Pow(300, settings.Float64()) * float64(time.Millisecond)),
		phase:  run.FaultPhase,
	}
	if settings.IntN(4) == 0 {
		mr.share = 1
	}
	if settings.IntN(4) == 0 {
		mr.spread = 0
	}
	mr.killShare = kin.(fault.CallInjector).Injection(settings).Level()
	return mr
}

type massRun struct {
	every, spread, down, phase time.Duration
	share, killShare           float64

	at      time.Duration // the time of the turn Wait set up, from the phase's start
	head    bool          // that turn is an event's head
	members []string      // the event's hosts still to take down, in order
	gaps    []time.Duration
	kill    bool
}

// Settings: the events' mean gap, a host's mean downtime, the kill share.
func (m *massRun) Settings() fault.RunSettings {
	return fault.RunSettings{Every: m.every, Lasting: m.down, Level: m.killShare}
}

func (m *massRun) Wait(r *rand.Rand) (time.Duration, bool) {
	if len(m.gaps) > 0 {
		d := m.gaps[0]
		m.gaps = m.gaps[1:]
		m.at += d
		return d, true
	}
	m.head, m.members = true, nil
	d := time.Duration(r.ExpFloat64() * float64(m.every))
	m.at += d
	return d, true
}

func (m *massRun) candidates(sys fault.System) []fault.Host {
	var out []fault.Host
	for _, h := range sys.Hosts() {
		if !h.Lost() && !h.Spared() {
			out = append(out, h)
		}
	}
	return out
}

func (m *massRun) Choose(sys fault.System, r *rand.Rand) []fault.Target {
	if sys.Elapsed() < m.at { // a strike: one host, as an event would
		var up []fault.Target
		for _, h := range m.candidates(sys) {
			if h.Up() {
				up = append(up, h)
			}
		}
		if len(up) == 0 {
			return nil
		}
		return up[r.IntN(len(up)):][:1]
	}
	if m.head {
		m.head = false
		cands := m.candidates(sys)
		n := int(math.Ceil(m.share * float64(len(cands))))
		m.kill = r.Float64() < m.killShare
		offs := make([]time.Duration, len(cands))
		for i := range offs {
			offs[i] = time.Duration(r.Float64() * float64(m.spread))
		}
		picked := r.Perm(len(cands))[:n]
		if n == 0 || m.phase > 0 && sys.Elapsed()+m.spread > m.phase {
			return nil // it wouldn't finish in the fault phase: skipped
		}
		slices.SortStableFunc(picked, func(a, b int) int { return int(offs[a] - offs[b]) })
		last := time.Duration(0)
		m.members, m.gaps = nil, nil
		for _, i := range picked {
			m.members = append(m.members, cands[i].Name())
			m.gaps = append(m.gaps, offs[i]-last)
			last = offs[i]
		}
		// This turn takes the first member; the gaps after it are the
		// others' (the first's own offset is its gap from now: taken now
		// if 0, else at a turn of its own).
		if m.gaps[0] > 0 {
			return nil
		}
		m.gaps = m.gaps[1:]
	}
	if len(m.members) == 0 {
		return nil
	}
	name := m.members[0]
	m.members = m.members[1:]
	for _, h := range sys.Hosts() {
		if h.Name() == name && h.Up() && !h.Lost() {
			return []fault.Target{h}
		}
	}
	return nil // down already: it counts
}

func (m *massRun) Inject(on []fault.Target, r *rand.Rand) fault.Undo {
	var undos []fault.Undo
	for _, t := range on {
		h := t.(fault.Host)
		down := time.Duration(r.ExpFloat64() * float64(m.down))
		if m.kill {
			for _, p := range h.Processes() {
				if p.Kill() {
					undos = append(undos, fault.Undo{After: down, Do: p.Restart})
				}
			}
		} else if h.PowerOff() {
			undos = append(undos, fault.Undo{After: down, Do: h.PowerOn})
		}
	}
	return fault.Join(undos...) // every process taken comes back ([mass-restart])
}

func (m *massRun) Summary() string {
	return fmt.Sprintf("every ~%v, %.0f%% of hosts within %v, down ~%v, %.0f%% of events kills",
		m.every, 100*m.share, m.spread.Round(time.Millisecond), m.down.Round(time.Millisecond), 100*m.killShare)
}

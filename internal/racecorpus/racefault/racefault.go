// Package racefault is a user-written fault for the race POC's corpus
// (Design BD): declared on the fault package's public API only, as a
// user's would be, with its own unlocked state touched from every part
// the runner calls (Wait, Choose, Inject, the Undo), as a built-in
// fault's chooser keeps its rhythm (fault's rhythmRun). It also acts on a
// device (a link's cut) the way a built-in fault does.
package racefault

import (
	"math/rand/v2"
	"time"

	"github.com/prince776/go-dst-kit/fault"
)

// State is the fault's own bookkeeping, unlocked.
type State struct {
	Waits, Chosen, Injected, Undone int
}

// Fault is the user-written fault: every Every, cut the first link Choose
// finds for a little while.
type Fault struct {
	St    *State
	Every time.Duration
}

func (f Fault) Name() string { return "user.flaky-link" }

func (f Fault) ForRun(settings *rand.Rand, run fault.Run) fault.Injector {
	return &injector{f: f}
}

type injector struct{ f Fault }

func (i *injector) Wait(r *rand.Rand) (time.Duration, bool) {
	i.f.St.Waits++
	return i.f.Every, i.f.St.Waits < 50
}

func (i *injector) Choose(sys fault.System, r *rand.Rand) []fault.Target {
	i.f.St.Chosen++
	ls := sys.Links()
	if len(ls) == 0 {
		return nil
	}
	return []fault.Target{ls[i.f.St.Chosen%len(ls)]}
}

func (i *injector) Inject(on []fault.Target, r *rand.Rand) fault.Undo {
	i.f.St.Injected++
	l := on[0].(fault.Link)
	l.Cut()
	return fault.Undo{After: i.f.Every / 3, Do: func() {
		i.f.St.Undone++
		l.Heal()
	}}
}

func (i *injector) Summary() string { return "a user's link cut" }

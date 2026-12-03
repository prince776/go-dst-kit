//dst:simulated
package unsetworld

import "github.com/prince776/go-dst-kit/dst"

// Store has a World; left unset, it falls back to the real one.
type Store struct {
	w    *dst.World
	name string
}

// setWorld sets s's World: a setter.
func (s *Store) setWorld(w *dst.World) { s.w = w }

// init2 sets it through a setter: also a setter.
func (s *Store) init2(w *dst.World) { s.setWorld(w) }

// rename doesn't touch the World: not a setter.
func (s *Store) rename(n string) { s.name = n }

type Env struct{ W *dst.World }

type Outer struct{ env Env }

// A World as a parameter.
func fromParam(w *dst.World) *Store {
	return &Store{name: "a"} // want `Store literal leaves w unset while w is at hand`
}

// A World two selections away, through the receiver.
func (o *Outer) fromReceiver() Store {
	return Store{name: "b"} // want `Store literal leaves w unset while o.env.W is at hand`
}

// Set in the literal.
func setInLiteral(w *dst.World) *Store { return &Store{w: w, name: "c"} }

// Unkeyed: every field set.
func unkeyed(w *dst.World) Store { return Store{w, "d"} }

// No World at hand.
func noWorld() *Store { return &Store{name: "e"} }

// Set by assignment afterwards.
func assignedLater(w *dst.World) *Store {
	s := &Store{name: "f"}
	s.w = w
	return s
}

// Set before the literal is assigned over it: the assignment wipes the set
// (as pebble's recordQueue.init did: q.world = world, then *q = T{...}).
func (s *Store) setBeforeOverwrite(w *dst.World) {
	s.w = w
	*s = Store{name: "k"} // want `Store literal leaves w unset while w is at hand`
}

// Set after the literal is assigned over the receiver: excused.
func (s *Store) setAfterOverwrite(w *dst.World) {
	*s = Store{name: "l"}
	s.w = w
}

// Set by a setter afterwards, directly or through another setter.
func setterLater(w *dst.World) *Store {
	s := &Store{name: "g"}
	s.setWorld(w)
	t := &Store{name: "h"}
	t.init2(w)
	return s
}

// A method that isn't a setter doesn't count.
func notASetter(w *dst.World) *Store {
	s := &Store{name: "i"} // want `Store literal leaves w unset while w is at hand`
	s.rename("j")
	return s
}

// The literal's own variable isn't a World at hand: it is what is being
// set up.
func ownVariable() {
	var s Store
	s = Store{name: "k"}
	_ = s
}

// Nested in a literal whose variable reaches a World: that variable is
// being set up too, so it isn't a World at hand.
type Sched struct {
	world *dst.World
	ts    Store
}

func nestedInOwn() *Sched {
	s := &Sched{ts: Store{name: "m"}}
	return s
}

// Excused.
func excused(w *dst.World) *Store {
	return &Store{name: "l"} //dst:ok a probe that never runs in a simulation
}

// A literal nested in another, each with its own World field.
type Child struct{ w *dst.World }

type Parent struct {
	w     *dst.World
	child *Child
}

// Only the child's World is set afterwards: the parent's stays nil.
func childSetOnly(w *dst.World) *Parent {
	p := &Parent{child: &Child{}} // want `Parent literal leaves w unset while w is at hand`
	p.child.w = w
	return p
}

// Both set afterwards, each on its own path: nothing to report.
func bothSet(w *dst.World) *Parent {
	p := &Parent{child: &Child{}}
	p.child.w = w
	p.w = w
	return p
}

// The parent's set doesn't set the nested child's.
func parentSetOnly(w *dst.World) *Parent {
	p := &Parent{child: &Child{}} // want `Child literal leaves w unset while w is at hand`
	p.w = w
	return p
}

// A literal assigned to a field binds to that field's path.
func assignedToField(w *dst.World, p *Parent) {
	p.child = &Child{}
	p.child.w = w
}

func (c *Child) setWorld(w *dst.World) { c.w = w }

// A setter called on the nested path sets the nested literal's World.
func setterOnChild(w *dst.World) *Parent {
	p := &Parent{w: w, child: &Child{}}
	p.child.setWorld(w)
	return p
}

// D3: a set counts only when it always runs after the literal.

// Set only in a branch that may not run.
func setInBranch(w *dst.World, never bool) *Store {
	s := &Store{name: "br"} // want `Store literal leaves w unset while w is at hand.*set later only on some paths`
	if never {
		s.w = w
	}
	return s
}

// Set in both branches: still reported (each set is in a branch); the
// message says how to excuse it.
func setInBothBranches(w *dst.World, fast bool) *Store {
	s := &Store{name: "both"} // want `set it in the literal or right after it, or excuse a set made on every path with //dst:ok unset-world: why`
	if fast {
		s.w = w
	} else {
		s.setWorld(w)
	}
	return s
}

// The same, excused.
func setInBothBranchesExcused(w *dst.World, fast bool) *Store {
	s := &Store{name: "both"} //dst:ok unset-world: both branches set it
	if fast {
		s.w = w
	} else {
		s.w = w
	}
	return s
}

// An early return before the set: the set still runs before the later
// return, so it counts.
func setAfterEarlyReturn(w *dst.World, err error) (*Store, error) {
	s := &Store{name: "early"}
	if err != nil {
		return nil, err
	}
	s.w = w
	return s, nil
}

// A literal inside a branch, set after the branch in the enclosing
// block: counts.
func setAfterTheBranch(w *dst.World, big bool) *Store {
	var s *Store
	if big {
		s = &Store{name: "big"}
	} else {
		s = &Store{name: "small"}
	}
	s.w = w
	return s
}

// Set in a deferred closure: doesn't count.
func setInDefer(w *dst.World) (s *Store) {
	s = &Store{name: "defer"} // want `Store literal leaves w unset while w is at hand.*set later only on some paths`
	defer func() { s.w = w }()
	return s
}

// A deferred setter: doesn't count either.
func setterDeferred(w *dst.World) (s *Store) {
	s = &Store{name: "defer2"} // want `Store literal leaves w unset while w is at hand.*set later only on some paths`
	defer s.setWorld(w)
	return s
}

// Set in a closure: doesn't count.
func setInClosure(w *dst.World) *Store {
	s := &Store{name: "closure"} // want `Store literal leaves w unset while w is at hand.*set later only on some paths`
	set := func() { s.w = w }
	_ = set
	return s
}

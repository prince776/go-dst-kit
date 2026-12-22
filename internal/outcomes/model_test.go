// Package outcomes holds the kit's locks, WaitGroup, Cond, Once, atomics
// and timers to Go's: small random programs, whose possible outcomes a
// model of Go's rules lists in full. (internal/sched's TestChanMatchesGo
// does it for channels and select.)
package outcomes

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
)

type kind int

const (
	kLock kind = iota
	kUnlock
	kTryLock
	kRLock
	kRUnlock
	kTryRLock
	kWLock
	kWUnlock
	kTryWLock
	kNote // appends to the program's one list of events
	kAdd  // an atomic's, its result logged
	kLoad
	kCheck // whether the atomic is still 0, for the ops with try
	kDone
	kWait
	kCondWait // with mutex 0 held
	kSignal
	kBroadcast
	kOnce // its function notes
	kSleep
	kAfterFunc // a function that notes, the goroutine's one timer
	kStop      // that timer's, its result logged
	kSelect    // on two new timers, the one that won logged
)

var names = [...]string{"Lock", "Unlock", "TryLock", "RLock", "RUnlock", "TryRLock", "WLock", "WUnlock", "TryWLock", "note", "Add", "Load", "Check",
	"Done", "Wait", "cond.Wait", "Signal", "Broadcast", "Once", "Sleep", "AfterFunc", "Stop", "Select"}

// op is one operation. n is the mutex, or a time in units; m a second
// time. try: skipped unless the goroutine's last Try succeeded.
type op struct {
	k    kind
	n, m int
	try  bool
}

type program struct {
	wg int // the WaitGroup's count at the start
	g  [][]op
}

func (p program) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "wg %d;", p.wg)
	for i, ops := range p.g {
		fmt.Fprintf(&b, " g%d:", i)
		for _, o := range ops {
			q := ""
			if o.try {
				q = "?"
			}
			fmt.Fprintf(&b, " %s%s(%d,%d)", q, names[o.k], o.n, o.m)
		}
	}
	return b.String()
}

// gen makes a program of the given family, so that each is small and its
// goroutines meet.
func gen(r *rand.Rand, family string) program {
	var p program
	note := op{k: kNote}
	var item func(depth int) []op
	block := func(depth int, lock, unlock kind, n int, try bool) []op {
		ops := []op{{k: lock, n: n}, note}
		if depth == 0 && !try && r.IntN(3) == 0 {
			ops = append(ops, item(1)...)
		}
		ops = append(ops, op{k: unlock, n: n})
		if try {
			ops[1].try, ops[2].try = true, true
		}
		return ops
	}
	item = func(depth int) []op {
		switch family {
		case "mutex":
			switch r.IntN(4) {
			case 0:
				return block(depth, kTryLock, kUnlock, r.IntN(2), true)
			case 1:
				return []op{{k: kAdd}}
			}
			n := r.IntN(2)
			if depth > 0 {
				n = 1 // a mutex inside itself is only a deadlock
			}
			return block(depth, kLock, kUnlock, n, false)
		case "rwmutex":
			switch r.IntN(7) {
			case 0:
				return block(1, kTryRLock, kRUnlock, 0, true)
			case 1:
				return block(1, kTryWLock, kWUnlock, 0, true)
			case 2, 3, 4:
				return block(1, kRLock, kRUnlock, 0, false)
			}
			return block(1, kWLock, kWUnlock, 0, false)
		case "wait":
			switch r.IntN(8) {
			case 0, 1:
				return []op{{k: kDone}, note}
			case 2:
				return []op{{k: kWait}, note}
			case 3, 4:
				if depth > 0 {
					return []op{{k: kSignal}}
				}
				return []op{{k: kLock}, {k: kCondWait}, note, {k: kUnlock}}
			case 5:
				return []op{{k: kSignal}}
			case 6:
				return []op{{k: kBroadcast}}
			}
			return []op{{k: kOnce}, note}
		case "cond":
			// A condition (the atomic) checked under the lock, and set and
			// signalled under it, after it or without it.
			switch r.IntN(8) {
			case 0, 1, 2:
				return []op{{k: kLock}, {k: kCheck}, {k: kCondWait, try: true}, note, {k: kUnlock}}
			case 3, 4:
				return []op{{k: kAdd}, {k: kSignal}}
			case 5:
				return []op{{k: kAdd}, {k: kBroadcast}}
			case 6:
				return []op{{k: kLock}, {k: kAdd}, {k: kSignal}, {k: kUnlock}}
			}
			return []op{{k: kLock}, {k: kAdd}, {k: kUnlock}, {k: kSignal}}
		case "atomic":
			if r.IntN(2) == 0 {
				return []op{{k: kLoad}}
			}
			return []op{{k: kAdd}}
		}
		d := 1 + r.IntN(2)
		if family == "held" {
			// Locks held while time passes, and asked for at different
			// times: who waits, since when, shows in the order they get it.
			var ops []op
			if r.IntN(3) > 0 {
				ops = append(ops, op{k: kSleep, n: 1 + r.IntN(3)})
			}
			switch r.IntN(8) {
			case 0, 1:
				ops = append(ops, op{k: kLock}, note, op{k: kSleep, n: d}, op{k: kUnlock})
			case 2, 3:
				ops = append(ops, op{k: kRLock}, note, op{k: kSleep, n: d}, op{k: kRUnlock})
			case 4, 5:
				ops = append(ops, op{k: kWLock}, note, op{k: kSleep, n: d}, op{k: kWUnlock})
			case 6:
				ops = append(ops, op{k: kTryRLock}, op{k: kSleep, n: d, try: true}, op{k: kRUnlock, try: true})
			case 7:
				ops = append(ops, op{k: kTryWLock}, op{k: kSleep, n: d, try: true}, op{k: kWUnlock, try: true})
			}
			return ops
		}
		// time
		switch r.IntN(6) {
		case 0:
			return []op{{k: kAfterFunc, n: d}, {k: kSleep, n: 1 + r.IntN(2)}, {k: kStop}}
		case 1:
			return []op{{k: kSelect, n: d, m: 1 + r.IntN(2)}}
		case 2:
			return []op{{k: kLock}, note, {k: kUnlock}}
		}
		return []op{{k: kSleep, n: d}, note}
	}
	goroutines := 2 + r.IntN(2)
	if family == "held" {
		goroutines = 3 + r.IntN(2)
	}
	for range goroutines {
		var ops []op
		for range 1 + r.IntN(2) {
			ops = append(ops, item(0)...)
		}
		p.g = append(p.g, ops)
	}
	for _, ops := range p.g {
		for _, o := range ops {
			if o.k == kDone {
				p.wg++
			}
		}
	}
	if family == "wait" && p.wg > 0 && r.IntN(8) == 0 {
		p.wg-- // too many Dones
	}
	return p
}

// gState is a goroutine of the model.
type gState struct {
	pc, sub int
	ok      bool // the last Try's
	granted bool // what it waits for has come
	seen    bool // the lock it is about to Try was held since it came to it
	log     string
}

type timer struct {
	due int
	g   int  // whose
	fn  bool // an AfterFunc's; else it wakes g
	arm int  // a Select's
}

type state struct {
	g        []gState
	mu       [2]bool
	w        bool // the RWMutex's writers' lock
	pending  bool // a writer holds it or waits for the readers there were
	readers  int
	departed int // readers the pending writer still waits for
	wg       int
	cond     []int // waiting, longest first
	once     int   // 0 not begun, 1 running, 2 done
	at       int
	now      int
	timers   []timer
	fns      []int // AfterFuncs fired and not run, by goroutine
	notes    string
	panicked bool
	late     bool // the last to wait on the Cond may, to others, still hold mutex 0
}

func (s state) clone() state {
	s.g, s.cond, s.timers, s.fns = slices.Clone(s.g), slices.Clone(s.cond), slices.Clone(s.timers), slices.Clone(s.fns)
	return s
}

// model explores a program. fine adds what only a goroutine preempted
// inside an operation, or between one and the plain code after it, can
// see, and what Go leaves open but its implementation doesn't do. rescue
// adds a goroutine that may Broadcast at any time.
type model struct {
	p      program
	fine   bool
	rescue bool
}

// outcomes is every outcome of the program; nil if there is too much to
// explore.
func (m model) outcomes() map[string]bool {
	out, seen := map[string]bool{}, map[string]bool{}
	first := state{g: make([]gState, len(m.p.g)), wg: m.p.wg}
	todo := []state{first}
	for len(todo) > 0 {
		s := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		key := fmt.Sprint(s)
		if seen[key] {
			continue
		}
		seen[key] = true
		if len(seen) > 20_000 {
			return nil
		}
		if s.panicked {
			out["panic"] = true
			continue
		}
		next := m.next(s)
		if len(next) == 0 {
			status := "ok"
			for i, g := range s.g {
				if g.pc < len(m.p.g[i]) {
					status = "deadlock"
				}
			}
			out[outcome(status, s.notes, func(i int) string { return s.g[i].log }, len(s.g))] = true
		}
		todo = append(todo, next...)
	}
	return out
}

func outcome(status, notes string, log func(int) string, n int) string {
	for i := range n {
		status += " " + log(i) + "|"
	}
	return status + " " + notes
}

func (m model) next(s state) (out []state) {
	for i := range s.g {
		if s.g[i].pc < len(m.p.g[i]) {
			for _, n := range m.step(s, i) {
				out = append(out, m.plain(n, i)...)
			}
		}
	}
	if m.rescue && len(s.cond) > 0 {
		n := s.clone()
		for _, j := range n.cond {
			n.g[j].granted = true
		}
		n.cond, n.late = nil, false
		out = append(out, n)
	}
	for i, g := range s.fns {
		n := s.clone()
		n.fns = slices.Delete(n.fns, i, i+1)
		n.notes += fmt.Sprintf("f%d ", g)
		out = append(out, n)
	}
	due, later := false, -1
	for i, t := range s.timers {
		if t.due > s.now {
			if later < 0 || t.due < later {
				later = t.due
			}
			continue
		}
		due = true
		n := s.clone()
		n.timers = slices.Delete(n.timers, i, i+1)
		switch {
		case t.fn:
			n.fns = append(n.fns, t.g)
		case t.arm > 0:
			n.g[t.g].granted = true
			n.g[t.g].log += fmt.Sprintf("arm%d ", t.arm)
			n.timers = slices.DeleteFunc(n.timers, func(o timer) bool { return o.g == t.g && o.arm > 0 })
		default:
			n.g[t.g].granted = true
		}
		out = append(out, n)
	}
	// Time passes when nothing can happen now; preempted goroutines can
	// find that it passed at any moment.
	if later >= 0 && (m.fine || !due && len(out) == 0) {
		n := s.clone()
		n.now, n.late = later, false
		out = append(out, n)
	}
	return out
}

// plain runs what follows an operation with it, for it is no scheduling
// point: the plain code, what only lets others go on (a release, a Done, a
// Signal), a finished Once's Do and a Wait at zero. In the fine model each
// is apart.
func (m model) plain(s state, i int) []state {
	for {
		g := &s.g[i]
		if g.pc >= len(m.p.g[i]) || s.panicked {
			return []state{s}
		}
		o := m.p.g[i][g.pc]
		switch {
		case o.try && !g.ok:
			g.pc++
			continue
		case m.fine:
			return []state{s}
		}
		switch o.k {
		case kNote, kUnlock, kRUnlock, kWUnlock, kDone, kSignal, kBroadcast:
		case kOnce:
			if s.once != 2 {
				return []state{s}
			}
		case kWait:
			if s.wg != 0 {
				return []state{s}
			}
		default:
			return []state{s}
		}
		next := m.step(s, i)
		if len(next) == 1 {
			s = next[0]
			continue
		}
		var out []state
		for _, n := range next {
			out = append(out, m.plain(n, i)...)
		}
		return out
	}
}

// released notes that a lock was let go by i: one of tries that another
// goroutine is about to make may have looked before.
func (m model) released(s *state, i int, tries ...op) {
	for j := range s.g {
		if j == i || s.g[j].pc >= len(m.p.g[j]) {
			continue
		}
		next := m.p.g[j][s.g[j].pc]
		for _, t := range tries {
			if next.k == t.k && next.n == t.n {
				s.g[j].seen = true
			}
		}
	}
}

// step is what goroutine i's next operation can do now: nothing if it
// has to wait.
func (m model) step(s state, i int) []state {
	o := m.p.g[i][s.g[i].pc]
	s = s.clone()
	g := &s.g[i]
	done := func() []state { g.pc++; g.sub, g.granted, g.seen = 0, false, false; return []state{s} }
	goOn := func(sub int) []state { g.sub = sub; return []state{s} }
	try := func(ok bool) []state {
		g.ok = ok
		g.log += fmt.Sprintf("%v ", ok)
		return done()
	}
	var out []state
	if g.seen { // it may have looked while the lock was held
		f := s.clone()
		h := &f.g[i]
		h.ok, h.seen = false, false
		h.log += "false "
		h.pc++
		out = append(out, f)
	}
	switch o.k {
	case kLock:
		if s.mu[o.n] {
			return nil
		}
		s.mu[o.n] = true
		s.late = s.late && o.n != 0
		return done()
	case kUnlock:
		s.mu[o.n] = false
		m.released(&s, i, op{k: kTryLock, n: o.n})
		return done()
	case kTryLock:
		if m.fine && !s.mu[o.n] { // it can lose a race with a waiter's own update
			f := s.clone()
			f.g[i].ok = false
			f.g[i].log += "false "
			f.g[i].pc++
			out = append(out, f)
		}
		free := !s.mu[o.n]
		s.mu[o.n] = true
		s.late = s.late && o.n != 0
		return append(out, try(free)...)
	case kRLock:
		switch {
		case g.granted:
			return done()
		case g.sub == 1:
			return nil
		case s.pending:
			return goOn(1)
		}
		s.readers++
		return done()
	case kTryRLock:
		if s.pending {
			return try(false)
		}
		s.readers++
		return append(out, try(true)...)
	case kRUnlock:
		s.readers--
		m.released(&s, i, op{k: kTryWLock})
		if s.pending {
			s.departed--
		}
		return done()
	case kWLock:
		switch g.sub {
		case 0:
			if s.w {
				return nil
			}
			s.w = true
			if m.fine {
				return goOn(1)
			}
			fallthrough
		case 1:
			s.pending, s.departed = true, s.readers
			if s.departed > 0 || m.fine {
				return goOn(2)
			}
		default:
			if s.departed > 0 {
				return nil
			}
		}
		return done()
	case kWUnlock:
		if g.sub == 0 {
			m.released(&s, i, op{k: kTryRLock}, op{k: kTryWLock})
			// Every reader waiting goes in before the next writer.
			s.pending = false
			for j := range s.g {
				if h := &s.g[j]; h.sub == 1 && !h.granted && h.pc < len(m.p.g[j]) && m.p.g[j][h.pc].k == kRLock {
					h.granted = true
					s.readers++
				}
			}
			if m.fine {
				return goOn(1)
			}
		}
		s.w = false
		return done()
	case kTryWLock:
		if g.sub == 0 {
			if s.w {
				return try(false)
			}
			s.w = true
			if m.fine {
				return goOn(1)
			}
		}
		if s.readers > 0 {
			s.w = false
			return try(false)
		}
		s.pending, s.departed = true, 0
		return append(out, try(true)...)
	case kNote:
		s.notes += fmt.Sprintf("%d ", i)
		return done()
	case kAdd:
		s.at++
		g.log += fmt.Sprintf("%d ", s.at)
		return done()
	case kLoad:
		g.log += fmt.Sprintf("=%d ", s.at)
		return done()
	case kCheck:
		g.ok = s.at == 0
		g.log += fmt.Sprintf("zero=%v ", g.ok)
		return done()
	case kDone:
		s.wg--
		if s.wg < 0 {
			s.panicked = true
			return []state{s}
		}
		if s.wg == 0 {
			for j := range s.g {
				if h := &s.g[j]; h.sub == 1 && h.pc < len(m.p.g[j]) && m.p.g[j][h.pc].k == kWait {
					h.granted = true
				}
			}
		}
		return done()
	case kWait:
		switch {
		case g.granted || g.sub == 0 && s.wg == 0:
			return done()
		case g.sub == 1:
			return nil
		}
		return goOn(1)
	case kCondWait:
		switch {
		case g.sub == 0:
			s.mu[0] = false
			m.released(&s, i, op{k: kTryLock})
			s.cond = append(s.cond, i)
			s.late = true
			return goOn(1)
		case !g.granted || s.mu[0]:
			return nil
		}
		s.mu[0], s.late = true, false
		return done()
	case kSignal:
		if len(s.cond) == 0 {
			return done()
		}
		g.pc++
		if s.late && len(s.cond) == 1 {
			out = append(out, s.clone()) // before it waits: lost
		}
		for q := range s.cond {
			if q > 0 && !m.fine {
				break // Go's wakes the one that waited longest, and doesn't promise it
			}
			n := s.clone()
			n.g[s.cond[q]].granted = true
			n.cond = slices.Delete(n.cond, q, q+1)
			out = append(out, n)
		}
		return out
	case kBroadcast:
		g.pc++
		wake := func(all int) {
			n := s.clone()
			for _, j := range n.cond[:all] {
				n.g[j].granted = true
			}
			n.cond = n.cond[all:]
			out = append(out, n)
		}
		wake(len(s.cond))
		if s.late && len(s.cond) > 0 {
			wake(len(s.cond) - 1) // before the last one waits
		}
		return out
	case kOnce:
		switch {
		case g.sub == 1:
			s.notes += fmt.Sprintf("once%d ", i)
			return goOn(2)
		case g.sub == 2:
			s.once = 2
			return done()
		case s.once == 1:
			return nil
		case s.once == 2:
			return done()
		}
		if !m.fine { // its function is plain code
			s.notes += fmt.Sprintf("once%d ", i)
			s.once = 2
			return done()
		}
		s.once = 1
		return goOn(1)
	case kSleep:
		switch {
		case g.granted:
			return done()
		case g.sub == 1:
			return nil
		}
		s.timers = append(s.timers, timer{due: s.now + o.n, g: i})
		return goOn(1)
	case kAfterFunc:
		s.timers = append(s.timers, timer{due: s.now + o.n, g: i, fn: true})
		return done()
	case kStop:
		at := slices.IndexFunc(s.timers, func(t timer) bool { return t.g == i && t.fn })
		if at >= 0 {
			s.timers = slices.Delete(s.timers, at, at+1)
		}
		g.log += fmt.Sprintf("stop=%v ", at >= 0)
		return done()
	case kSelect:
		switch {
		case g.granted:
			return done()
		case g.sub == 1:
			return nil
		}
		s.timers = append(s.timers, timer{due: s.now + o.n, g: i, arm: 1}, timer{due: s.now + o.m, g: i, arm: 2})
		return goOn(1)
	}
	panic("no such operation")
}

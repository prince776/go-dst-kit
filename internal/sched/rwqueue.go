package sched

// The simulated goroutines with a claim on an RWMutex (key, as parked
// on): the readers waiting for it, and the readers its last write Unlock
// let in that haven't run yet, which hold it as far as writers go
// (sync.RWMutex counts them as holding it from the Unlock on). A lock
// nobody waits for has none. They are kept as wait queues are.
//
// These functions loop by hand: the race detector sees what package
// slices' do, whoever calls them, and would report the kit's lists as
// the program's race.
type rwReaders struct {
	key any
	in  bool // let in, else waiting
}

// RWWait notes the running task as a reader waiting for key.
//
//go:norace
func (s *Scheduler) RWWait(key any) {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	k := rwReaders{key, false}
	if q := s.queueOf(k); indexTask(q, s.cur) < 0 {
		s.setQueue(k, append(q, s.cur))
	}
	raceOn()
}

// RWAdmit lets every reader waiting for key in.
//
//go:norace
func (s *Scheduler) RWAdmit(key any) {
	raceOff()
	if q := s.queueOf(rwReaders{key, false}); len(q) > 0 {
		in := rwReaders{key, true}
		for _, t := range q {
			if !t.killed {
				s.setQueue(in, append(s.queueOf(in), t))
			}
		}
		s.setQueue(rwReaders{key, false}, nil)
	}
	raceOn()
}

// RWAdmitted reports whether the running task was let in.
//
//go:norace
func (s *Scheduler) RWAdmitted(key any) bool {
	raceOff()
	ok := indexTask(s.queueOf(rwReaders{key, true}), s.cur) >= 0
	raceOn()
	return ok
}

// RWOwed reports whether a reader let in has yet to take key. A killed
// one never will.
//
//go:norace
func (s *Scheduler) RWOwed(key any) bool {
	raceOff()
	ok := false
	for _, t := range s.queueOf(rwReaders{key, true}) {
		ok = ok || !t.killed
	}
	raceOn()
	return ok
}

// RWTook drops the running task's claim: it has the read lock.
//
//go:norace
func (s *Scheduler) RWTook(key any) {
	raceOff()
	for _, in := range []bool{false, true} {
		k := rwReaders{key, in}
		q := s.queueOf(k)
		if i := indexTask(q, s.cur); i >= 0 {
			for ; i < len(q)-1; i++ {
				q[i] = q[i+1]
			}
			q[len(q)-1] = nil
			s.setQueue(k, q[:len(q)-1])
		}
	}
	raceOn()
}

// rwClaimed reports whether key is an RWMutex readers have claims on.
//
//go:norace
func (s *Scheduler) rwClaimed(key any) bool {
	return len(s.queueOf(rwReaders{key, false})) > 0 || len(s.queueOf(rwReaders{key, true})) > 0
}

//go:norace
func indexTask(q []*Task, t *Task) int {
	for i, x := range q {
		if x == t {
			return i
		}
	}
	return -1
}

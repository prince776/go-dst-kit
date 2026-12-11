package dst

import (
	"runtime"
	"strconv"
	"sync"
	"weak"

	"github.com/prince776/go-dst-kit/internal/resourcetrack"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// This file, trackfs.go, tracknet.go and the generated trackvar.go are
// the tracking layer: the wrappers around a simulated World's FS and Net
// that feed internal/resourcetrack (the registry's laws,
// [leak-registered] on). The wrappers forward everything they don't
// intercept verbatim, hold no state the scheduler notices, and never
// wait or yield: tracking doesn't schedule ([leak-no-schedule-change],
// dsttest's). They are made only for a simulated World with a registry
// (newWorld); the real World's FS and Net stay the os and net packages'
// exactly ([real-is-std]).
//
// trackvar.go holds the handle wrappers' variants -- one type per
// membership combination over each kind's optional-interface list --
// generated from the tables in internal/genvariants. After editing a
// table, regenerate:

//go:generate go run ./internal/genvariants/cmd

// trackHandle is what the wrappers hold in common: the run's registry
// and the machine of the process whose World they wrap.
type trackHandle struct {
	reg *resourcetrack.Registry
	m   *sched.Machine
}

// newTracked registers a handle the user holds in holder: the entry's
// liveness is holder's, weakly -- when holder is unreachable the handle
// is gone from the user's view, whatever the device or the scheduler
// still pins ([leak-unreachable-while-open]). It returns the entry
// whether or not the registry took it: at the cap the handle works like
// any other but stays unregistered ([leak-cap]).
func newTracked[H any](th trackHandle, kind, name string, holder *H) *resourcetrack.Entry {
	e := &resourcetrack.Entry{
		Kind: kind,
		Name: name,
		Host: th.m.Name,
		Task: currentTaskName(),
		Inc:  th.m.Incarnation,
		M:    th.m,
		PCs:  openPCs(),
	}
	wp := weak.Make(holder)
	e.Alive = func() bool { return wp.Value() != nil }
	th.reg.Register(e)
	return e
}

// acceptName is the name of an accepted conn's entry: the listener's
// recorded address and the accept's ordinal, 1-based. The name comes
// from the user's arguments only ([leak-registered], "the name the user
// asked for"): the peer's address would be a device call the user never
// made (the conn's RemoteAddr), and it is not even a name the user
// asked for.
func acceptName(addr string, ordinal int) string {
	return addr + "#" + strconv.Itoa(ordinal)
}

// currentTaskName is the running task's name ("" outside a task).
func currentTaskName() string {
	if t := sched.CurrentTask(); t != nil {
		return t.Name
	}
	return ""
}

// openPCs is the open site's PCs, captured now and symbolized only when
// a report is rendered (lockdep's capture-cheap, symbolize-late rule).
func openPCs() []uintptr {
	pcs := make([]uintptr, 16)
	n := runtime.Callers(2, pcs)
	return pcs[:n]
}

// trackClose is the Close interception the handles share: unregister
// once, then let the Close forwarded by the embedding wrapper run
// verbatim (a second Close reports what the wrapped handle reports).
type trackClose struct {
	th     trackHandle
	entry  *resourcetrack.Entry
	mu     sync.Mutex
	closed bool
}

// close unregisters the entry, once. The mutex is never held across a
// forwarded call (a Close that reaches the device must not carry kit
// state into it).
func (t *trackClose) close() {
	t.mu.Lock()
	if !t.closed {
		t.closed = true
		t.th.reg.Closed(t.entry)
	}
	t.mu.Unlock()
}

package hsm_test

import (
	"github.com/prince776/go-dst-kit/examples/systems/hsm"
	"github.com/prince776/go-dst-kit/sim"
)

// Fake is a simulated HSM: a few sessions, each the process's that
// opened it, ended when that process dies (ProcessGone) or the host loses
// power (Crash), as a real module's are; busy while hsm.fail lasts.
type Fake struct {
	env      sim.Env
	next     int
	sessions map[int]string // session -> the process that opened it
	busy     bool
}

// MaxSessions is how many sessions the module holds at once.
const MaxSessions = 4

// NewFake returns an HSM with no sessions.
func NewFake(env sim.Env) *Fake { return &Fake{env: env, sessions: map[int]string{}} }

// #region open
// Open logs the caller in: a new session, its own.
func (f *Fake) Open() (int, error) {
	f.env.World().Gosched()
	if len(f.sessions) >= MaxSessions {
		return 0, hsm.ErrNoSessions
	}
	f.next++
	f.sessions[f.next] = f.env.Caller()
	return f.next, nil
}

// #endregion open

// Sign signs msg in session.
func (f *Fake) Sign(session int, msg string) (string, error) {
	f.env.World().Gosched()
	switch {
	case f.busy:
		return "", hsm.ErrBusy
	case f.sessions[session] == "":
		return "", hsm.ErrSession
	}
	return "sig(" + msg + ")", nil
}

// #region lifecycle
// ProcessGone ends the dead process's sessions; Crash ends them all.
func (f *Fake) ProcessGone(p string) {
	for id, owner := range f.sessions {
		if owner == p {
			delete(f.sessions, id)
		}
	}
}
func (f *Fake) Crash() { clear(f.sessions) }

// #endregion lifecycle

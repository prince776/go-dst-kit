// Package hsm is a signing service in front of a hardware security
// module: it logs in to the HSM (a session), and signs requests with it.
// The HSM is a device of the host; in a test it is a fake (Fake, a
// dsttest.Device), in production the real module's client
// (realworld.Options.Devices), both reached with dst.Device. Ordinary Go
// written against a dst.World.
//
// A real HSM ends a process's sessions when the process dies, and every
// session when it loses power. Bugs plants the mistake of keeping a
// session ID across restarts; the test shows a kill catches it, through
// the fake's ProcessGone.
//
// Verified:
//   - [every-request-signed] Every request a client makes is signed by
//     the end of the recovery phase, under process kills and power
//     losses.
//
// Depends on: dst, sim
//
//dst:simulated
package hsm

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/sim"
)

// Module is what the service needs of an HSM.
type Module interface {
	Open() (int, error)
	Sign(session int, msg string) (string, error)
}

// ErrSession is a session the HSM doesn't know (any more).
var ErrSession = errors.New("hsm: no such session")

// Fake is a simulated HSM: sessions belong to the process that opened
// them, and end when it dies (ProcessGone) or the host loses power
// (Crash), as a real module's do.
type Fake struct {
	env      sim.Env
	next     int
	sessions map[int]string // session -> the process that opened it
}

// NewFake returns an HSM with no sessions.
func NewFake(env sim.Env) *Fake { return &Fake{env: env, sessions: map[int]string{}} }

// Open logs in: a new session, the caller's.
func (f *Fake) Open() (int, error) {
	f.env.World().Gosched()
	f.next++
	f.sessions[f.next] = f.env.Caller()
	return f.next, nil
}

// Sign signs msg in session.
func (f *Fake) Sign(session int, msg string) (string, error) {
	f.env.World().Gosched()
	if _, ok := f.sessions[session]; !ok {
		return "", ErrSession
	}
	return "sig(" + msg + ")", nil
}

// ProcessGone ends the dead process's sessions.
func (f *Fake) ProcessGone(p string) {
	for id, owner := range f.sessions {
		if owner == p {
			delete(f.sessions, id)
		}
	}
}

// Crash ends every session.
func (f *Fake) Crash() { clear(f.sessions) }

// Bugs are planted mistakes.
type Bugs struct {
	// ReuseSession keeps the session ID in a file and logs in again only
	// if there is none: "a session outlives a restart".
	ReuseSession bool
}

// Service signs requests: "SIGN msg" -> "sig(msg)" or "ERR ...".
type Service struct {
	w       *dst.World
	m       Module
	bugs    Bugs
	session int
}

// NewService logs in (or, ReuseSession, reuses the stored session).
func NewService(w *dst.World, m Module, bugs Bugs) (*Service, error) {
	s := &Service{w: w, m: m, bugs: bugs}
	if bugs.ReuseSession {
		if data, err := dst.ReadFile(w.FS(), "session"); err == nil {
			if id, err := strconv.Atoi(string(data)); err == nil {
				s.session = id
				return s, nil
			}
		}
	}
	if err := s.login(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Service) login() error {
	id, err := s.m.Open()
	if err != nil {
		return err
	}
	s.session = id
	if s.bugs.ReuseSession {
		dst.WriteFile(s.w.FS(), "session", []byte(strconv.Itoa(id)), 0o644)
		dst.SyncDir(s.w.FS(), ".")
	}
	return nil
}

// sign signs msg, logging in again if the session is gone (unless the
// bug says it can't be).
func (s *Service) sign(msg string) (string, error) {
	sig, err := s.m.Sign(s.session, msg)
	if errors.Is(err, ErrSession) && !s.bugs.ReuseSession {
		if err := s.login(); err != nil {
			return "", err
		}
		return s.m.Sign(s.session, msg)
	}
	return sig, err
}

// Serve answers one request per connection.
func (s *Service) Serve(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		s.w.Go(func() {
			defer c.Close()
			line, err := bufio.NewReader(c).ReadString('\n')
			if err != nil {
				return
			}
			sig, err := s.sign(strings.TrimPrefix(strings.TrimSpace(line), "SIGN "))
			if err != nil {
				fmt.Fprintf(c, "ERR %v\n", err)
				return
			}
			fmt.Fprintf(c, "%s\n", sig)
		})
	}
}

// Sign asks the service at addr to sign msg, once.
func Sign(w *dst.World, addr, msg string) (string, error) {
	c, err := w.Net().Dial("tcp", addr)
	if err != nil {
		return "", err
	}
	defer c.Close()
	c.SetDeadline(w.Now().Add(200 * time.Millisecond))
	fmt.Fprintf(c, "SIGN %s\n", msg)
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		return "", err
	}
	line = strings.TrimSpace(line)
	if strings.HasPrefix(line, "ERR ") {
		return "", errors.New(line)
	}
	return line, nil
}

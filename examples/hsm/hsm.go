// Package hsm is a signing service, the vertical slice of a simulation
// with every kind of component a test may add: on host db1, a process db
// signs requests with a hardware security module (a named device, hsm-a)
// and records each in a write-ahead log on a disk of its own (wal) and in
// Azure Table (a service, reached by dst.Call); a second process, a
// sidecar, checks the module's health in a session of its own. In a test
// the module, its fault and the table are fakes of the test's own
// (fake_test.go, fault_test.go, table_test.go); in production the real
// module's client (realworld.Options.Devices) and the real table client.
// Ordinary Go written against a dst.World.
//
// Bugs plants the mistake of keeping a session ID across restarts; the
// test shows a kill or a termination catches it, through the fake's
// ProcessGone.
//
// Verified:
//   - [every-request-signed] Every request a client makes is signed,
//     logged and stored by the end of the recovery phase, and each stored
//     signature is the request's, under terminations, power losses, cut
//     links, clock steps and a busy HSM.
//
// Depends on: dst
//
//dst:simulated
package hsm

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// Module is what the service needs of an HSM.
type Module interface {
	Open() (int, error)
	Sign(session int, msg string) (string, error)
}

// What a module reports.
var (
	ErrSession    = errors.New("hsm: no such session")
	ErrNoSessions = errors.New("hsm: no session free")
	ErrBusy       = errors.New("hsm: busy")
)

// Store is where signed records go (Azure Table, in production).
type Store interface{ Put(key, val string) }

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
	store   Store
	bugs    Bugs
	session int
	wal     dst.File
}

// NewService logs in (or, ReuseSession, reuses the stored session) and
// opens the log under its lock.
func NewService(w *dst.World, m Module, store Store, bugs Bugs) (*Service, error) {
	s := &Service{w: w, m: m, store: store, bugs: bugs}
	if _, err := dst.LockFile(w.FS(), "wal/LOCK"); err != nil {
		return nil, err
	}
	wal, err := w.FS().OpenFile("wal/log", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	s.wal = wal
	if err := dst.SyncDir(w.FS(), "wal"); err != nil { // the log's own entry survives a power loss
		return nil, err
	}
	if data, err := dst.ReadFile(w.FS(), "session"); err == nil && bugs.ReuseSession {
		if id, err := strconv.Atoi(string(data)); err == nil {
			s.session = id
			return s, nil
		}
	}
	return s, s.login()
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

// sign signs msg, waiting out a busy module and logging in again if the
// session is gone (unless the bug says it can't be).
func (s *Service) sign(msg string) (string, error) {
	for {
		sig, err := s.m.Sign(s.session, msg)
		switch {
		case errors.Is(err, ErrBusy):
			s.w.Sleep(20 * time.Millisecond)
		case errors.Is(err, ErrSession) && !s.bugs.ReuseSession:
			if err := s.login(); err != nil {
				return "", err
			}
		default:
			return sig, err
		}
	}
}

// handle signs msg, logs it durably and stores it.
func (s *Service) handle(msg string) error {
	sig, err := s.sign(msg)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(s.wal, "%s %s\n", msg, sig); err != nil {
		return err
	}
	if err := dst.Fdatasync(s.wal); err != nil {
		return err
	}
	for {
		ctx, cancel := dst.WithTimeout(s.w, context.Background(), 200*time.Millisecond)
		_, err := dst.Call(ctx, s.w, "azuretable.put", dst.Errors{}, func() (struct{}, error) {
			s.store.Put(msg, sig)
			return struct{}{}, nil
		})
		cancel()
		if err == nil {
			return nil
		}
		s.w.Sleep(20 * time.Millisecond)
	}
}

// Serve answers one request per connection until SIGTERM, then finishes
// the requests in hand and returns.
func (s *Service) Serve(ln net.Listener) {
	ctx, stop := dst.NotifyContext(s.w, context.Background(), syscall.SIGTERM)
	defer stop()
	dst.AfterDone(ctx, func() { ln.Close() })
	var wg dst.WaitGroup
	for {
		c, err := ln.Accept()
		if err != nil {
			wg.Wait()
			return
		}
		wg.Go(s.w, func() {
			defer c.Close()
			line, err := bufio.NewReader(c).ReadString('\n')
			if err != nil {
				return
			}
			msg := strings.TrimPrefix(strings.TrimSpace(line), "SIGN ")
			if err := s.handle(msg); err != nil {
				fmt.Fprintf(c, "ERR %v\n", err)
				return
			}
			fmt.Fprintf(c, "OK\n")
		})
	}
}

// Health checks the module every period in a session of the caller's
// own (the sidecar), logging in again as needed.
func Health(w *dst.World, m Module, period time.Duration) {
	session := 0
	for {
		if _, err := m.Sign(session, "ping"); errors.Is(err, ErrSession) {
			if id, err := m.Open(); err == nil {
				session = id
			}
		}
		w.Sleep(period)
	}
}

// Sign asks the service at addr to sign msg, once.
func Sign(w *dst.World, addr, msg string) error {
	c, err := w.Net().Dial("tcp", addr)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(w.Now().Add(time.Second))
	fmt.Fprintf(c, "SIGN %s\n", msg)
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		return err
	}
	if line = strings.TrimSpace(line); line != "OK" {
		return errors.New(line)
	}
	return nil
}

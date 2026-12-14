// Package kv is the tutorial's key-value store as chapter 2 leaves it:
// a server on one host, clients reaching it over the network, each write
// carrying a request id so a retry applies once.
//
//dst:simulated
package kv

import (
	"bufio"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// Store holds string values, each key with a version (chapter 1),
// remembering the version each request id got.
type Store struct {
	w    *dst.World
	mu   dst.Mutex
	vals map[string]string
	vers map[string]int
	done map[string]int // request id -> the version it got
}

func NewStore(w *dst.World) *Store {
	return &Store{w: w, vals: map[string]string{}, vers: map[string]int{}, done: map[string]int{}}
}

// #region put

// Put stores val under key for request id and returns the key's new
// version. A request id it has seen gets its version again, unapplied.
func (s *Store) Put(id, key, val string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.done[id]; ok {
		return v // a retry of a write already applied
	}
	v := s.vers[key] + 1
	s.w.Sleep(time.Millisecond)
	s.vals[key], s.vers[key], s.done[id] = val, v, v
	return v
}

// #endregion put

// Get returns key's value and version (0 if it was never written).
func (s *Store) Get(key string) (string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.vals[key], s.vers[key]
}

// AppliedIDs are the request ids the store has applied, sorted. It takes
// no lock and is nil-safe, so a Watch can read it between steps, before
// the host that makes the store has started.
func (s *Store) AppliedIDs() []string {
	if s == nil {
		return nil
	}
	ids := make([]string, 0, len(s.done))
	for id := range s.done {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// #region serve

// Serve answers requests on ln, one line each: "PUT id key value" gets
// "OK version".
func Serve(w *dst.World, ln net.Listener, s *Store) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		w.Go(func() {
			defer c.Close()
			r := bufio.NewReader(c)
			for {
				line, err := r.ReadString('\n')
				if err != nil {
					return
				}
				f := strings.Fields(line)
				if len(f) != 4 || f[0] != "PUT" {
					fmt.Fprintf(c, "ERR bad request\n")
					continue
				}
				fmt.Fprintf(c, "OK %d\n", s.Put(f[1], f[2], f[3]))
			}
		})
	}
}

// #endregion serve

// #region client

// Client writes to the store at addr, retrying until a write is
// acknowledged.
type Client struct {
	w    *dst.World
	addr string
	name string // makes its request ids unique
	n    int    // requests made
	bugs Bugs
}

// Bugs are mistakes the tutorial plants.
type Bugs struct {
	// NewIDPerAttempt gives each retry a request id of its own.
	NewIDPerAttempt bool
}

func NewClient(w *dst.World, addr, name string, bugs Bugs) *Client {
	return &Client{w: w, addr: addr, name: name, bugs: bugs}
}

// Put writes val under key and returns its version, retrying (with the
// same request id) until the store answers.
func (c *Client) Put(key, val string) int {
	c.n++
	id := fmt.Sprintf("%s-%d", c.name, c.n)
	for attempt := 1; ; attempt++ {
		if c.bugs.NewIDPerAttempt {
			id = fmt.Sprintf("%s-%d-%d", c.name, c.n, attempt)
		}
		if v, err := c.try(id, key, val); err == nil {
			return v
		}
		c.w.Sleep(20 * time.Millisecond)
	}
}

// try is one attempt: a connection, the request, the reply, all within
// 100ms.
func (c *Client) try(id, key, val string) (int, error) {
	conn, err := c.w.Net().Dial("tcp", c.addr)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	conn.SetDeadline(c.w.Now().Add(100 * time.Millisecond))
	if _, err := fmt.Fprintf(conn, "PUT %s %s %s\n", id, key, val); err != nil {
		return 0, err
	}
	reply, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return 0, err
	}
	v, ok := strings.CutPrefix(strings.TrimSpace(reply), "OK ")
	if !ok {
		return 0, fmt.Errorf("store: %s", reply)
	}
	return strconv.Atoi(v)
}

// #endregion client

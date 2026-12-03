// Package kv is the tutorial's key-value store as chapter 7 leaves it:
// chapter 6's, reporting how many writes wait on the index.
//
//dst:simulated
package kv

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// Store holds string values, each key with a version (chapter 1), and
// the version each request id got (chapter 2), in memory and in a log on
// the host's disk that Open replays.
type Store struct {
	w     *dst.World
	index Index
	mu    dst.Mutex
	log   dst.File
	vals  map[string]string
	vers  map[string]int
	done  map[string]int
	bugs  Bugs

	mirroring atomic.Int64 //dst:ok atomic: a gauge the test reads between steps; its writers race on nothing
}

// #region gauge

// Mirroring is how many writes are waiting on the index now: a gauge to
// export in production, and a progress quantity in a test.
func (s *Store) Mirroring() int64 { return s.mirroring.Load() }

// #endregion gauge

// #region open

// Open opens the store's log, replaying it: every complete record, up to
// the first that isn't (a crash can leave the end of the log torn, or
// holding zeros where data never landed), which it cuts off with the rest.
func Open(w *dst.World, index Index, bugs Bugs) (*Store, error) {
	s := &Store{w: w, index: index, vals: map[string]string{}, vers: map[string]int{}, done: map[string]int{}, bugs: bugs}
	_, statErr := w.FS().Stat("log")
	f, err := w.FS().OpenFile("log", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if statErr != nil { // a new file's name is durable once its directory is synced
		if err := dst.SyncDir(w.FS(), "."); err != nil {
			f.Close()
			return nil, err
		}
	}
	data, err := dst.ReadFile(w.FS(), "log")
	if err != nil {
		f.Close()
		return nil, err
	}
	good := 0
	for good < len(data) {
		end := bytes.IndexByte(data[good:], '\n')
		if end < 0 || !s.replay(string(data[good:good+end])) {
			break
		}
		good += end + 1
	}
	if good < len(data) {
		if err := f.Truncate(int64(good)); err != nil {
			f.Close()
			return nil, err
		}
	}
	if _, err := f.Seek(int64(good), io.SeekStart); err != nil {
		f.Close()
		return nil, err
	}
	s.log = f
	return s, nil
}

// replay applies one log record, "id key value version", reporting
// whether it was one.
func (s *Store) replay(rec string) bool {
	if strings.IndexByte(rec, 0) >= 0 {
		return false // a hole: part of the record never reached the disk
	}
	f := strings.Split(rec, " ")
	if len(f) != 4 {
		return false
	}
	v, err := strconv.Atoi(f[3])
	if err != nil || v != s.vers[f[1]]+1 {
		return false
	}
	s.vals[f[1]], s.vers[f[1]] = f[2], v
	if f[0] != "-" {
		s.done[f[0]] = v
	}
	return true
}

// #endregion open

// #region put

// Put stores val under key for request id, mirrors it to the index, and
// returns the key's new version. A request id it has seen gets its
// version again, unapplied, and mirrored again: the index ignores a
// document key it has.
func (s *Store) Put(id, key, val string) (int, error) {
	v, err := s.apply(id, key, val)
	if err != nil {
		return 0, err
	}
	s.mirror(id, key, val)
	return v, nil
}

func (s *Store) apply(id, key, val string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.done[id]; ok {
		return v, nil
	}
	v := s.vers[key] + 1
	logged := id
	if s.bugs.IDsNotLogged {
		logged = "-"
	}
	if _, err := fmt.Fprintf(s.log, "%s %s %s %d\n", logged, key, val, v); err != nil {
		return 0, err
	}
	if err := s.log.Sync(); err != nil {
		return 0, err
	}
	s.vals[key], s.vers[key], s.done[id] = val, v, v
	return v, nil
}

// #endregion put

// Get returns key's value and version (0 if it was never written).
func (s *Store) Get(key string) (string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.vals[key], s.vers[key]
}

// #region serve

// Serve answers requests on ln, one line each: "PUT id key value" gets
// "OK version", "GET key" gets "VAL version value" ("VAL 0 -" for a key
// never written).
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
				if len(f) == 2 && f[0] == "GET" {
					val, ver := s.Get(f[1])
					fmt.Fprintf(c, "VAL %d %s\n", ver, orDash(val))
					continue
				}
				if len(f) != 4 || f[0] != "PUT" {
					fmt.Fprintf(c, "ERR bad request\n")
					continue
				}
				v, err := s.Put(f[1], f[2], f[3])
				if err != nil {
					fmt.Fprintf(c, "ERR %v\n", err)
					continue
				}
				fmt.Fprintf(c, "OK %d\n", v)
			}
		})
	}
}

// #endregion serve

// #region mirror

// Index is the search index's client: Add indexes val under key, once per
// document key (an idempotency key).
type Index interface {
	Add(docKey, key, val string) error
}

// ErrRefused is what the index's client returns when the index refused a
// request: it was down, or overloaded.
var ErrRefused = errors.New("index: request refused")

// mirror adds a write to the index, retrying until it succeeds, under the
// write's request id as the document key.
func (s *Store) mirror(id, key, val string) {
	s.mirroring.Add(1)
	defer s.mirroring.Add(-1)
	docKey := id
	for attempt := 1; ; attempt++ {
		ctx, cancel := dst.WithTimeout(s.w, context.Background(), 100*time.Millisecond)
		_, err := dst.Call(s.w, ctx, "index.add", dst.Errors{Before: func() error { return ErrRefused }},
			func() (struct{}, error) { return struct{}{}, s.index.Add(docKey, key, val) })
		cancel()
		dst.Logf(s.w, "mirror %s: attempt %d as %s: %v", id, attempt, docKey, err) // in the replay's log
		if err == nil {
			return
		}
		if s.bugs.NewKeyOnRefused && errors.Is(err, ErrRefused) {
			docKey = fmt.Sprintf("%s-%d", id, attempt) // "refused: nothing happened"
		}
		s.w.Sleep(20 * time.Millisecond)
	}
}

// #endregion mirror

// #region replica

// Replicate keeps the replica at addr up to date: every 50ms it sends the
// latest value of every key. A replica a cut or a restart left behind
// catches up on the next round.
func (s *Store) Replicate(addr string) {
	for {
		s.w.Sleep(50 * time.Millisecond)
		s.mu.Lock()
		var msg strings.Builder
		for k, v := range s.vals {
			fmt.Fprintf(&msg, "SET %s %s %d\n", k, v, s.vers[k])
		}
		s.mu.Unlock()
		if c, err := s.w.Net().Dial("tcp", addr); err == nil {
			c.SetDeadline(s.w.Now().Add(100 * time.Millisecond))
			io.WriteString(c, msg.String())
			c.Close()
		}
	}
}

// Replica is a copy of the store, in memory, a little behind.
type Replica struct {
	mu   dst.Mutex
	vals map[string]string
	vers map[string]int
}

func NewReplica() *Replica { return &Replica{vals: map[string]string{}, vers: map[string]int{}} }

// ServeReplica answers on ln: "SET key value version" from the store
// (applied if newer), "GET key" from clients, as Serve.
func ServeReplica(w *dst.World, ln net.Listener, r *Replica) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		w.Go(func() {
			defer c.Close()
			rd := bufio.NewReader(c)
			for {
				line, err := rd.ReadString('\n')
				if err != nil {
					return
				}
				f := strings.Fields(line)
				r.mu.Lock()
				switch {
				case len(f) == 4 && f[0] == "SET":
					if v, err := strconv.Atoi(f[3]); err == nil && v > r.vers[f[1]] {
						r.vals[f[1]], r.vers[f[1]] = f[2], v
					}
				case len(f) == 2 && f[0] == "GET":
					fmt.Fprintf(c, "VAL %d %s\n", r.vers[f[1]], orDash(r.vals[f[1]]))
				}
				r.mu.Unlock()
			}
		})
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// #endregion replica

// #region client

// Client writes to the store at addr, retrying until a write is
// acknowledged.
type Client struct {
	w    *dst.World
	addr string // the store
	rep  string // its replica
	name string // makes its request ids unique
	n    int    // requests made
	bugs Bugs
}

// Bugs are mistakes the tutorial plants.
type Bugs struct {
	// NewIDPerAttempt gives each retry a request id of its own.
	NewIDPerAttempt bool
	// IDsNotLogged logs each write's value but not its request id, so the
	// ids a restart replays are none.
	IDsNotLogged bool
	// ReadFromReplica sends reads to the replica, which is behind.
	ReadFromReplica bool
	// NewKeyOnRefused retries a refused mirror under a new document key,
	// as if a refusal meant nothing happened.
	NewKeyOnRefused bool
	// NoWriteDeadline sends a write and waits for its reply with no
	// deadline.
	NoWriteDeadline bool
}

func NewClient(w *dst.World, addr, replica, name string, bugs Bugs) *Client {
	return &Client{w: w, addr: addr, rep: replica, name: name, bugs: bugs}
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
	if !c.bugs.NoWriteDeadline {
		conn.SetDeadline(c.w.Now().Add(100 * time.Millisecond))
	}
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

// Get reads key: its value, and whether it was ever written. One
// attempt: an error means the client doesn't know the answer.
func (c *Client) Get(key string) (string, bool, error) {
	addr := c.addr
	if c.bugs.ReadFromReplica {
		addr = c.rep
	}
	conn, err := c.w.Net().Dial("tcp", addr)
	if err != nil {
		return "", false, err
	}
	defer conn.Close()
	conn.SetDeadline(c.w.Now().Add(100 * time.Millisecond))
	if _, err := fmt.Fprintf(conn, "GET %s\n", key); err != nil {
		return "", false, err
	}
	reply, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return "", false, err
	}
	f := strings.Fields(reply)
	if len(f) != 3 || f[0] != "VAL" {
		return "", false, fmt.Errorf("store: %s", reply)
	}
	if f[1] == "0" {
		return "", false, nil
	}
	return f[2], true, nil
}

// #endregion client

// Package kv is the tutorial's key-value store as chapter 3 leaves it:
// chapter 2's server and clients, the store's writes and request ids in
// a log on its host's disk, replayed when the host restarts.
//
//dst:simulated
package kv

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// Store holds string values, each key with a version (chapter 1), and
// the version each request id got (chapter 2), in memory and in a log on
// the host's disk that Open replays.
type Store struct {
	w    *dst.World
	mu   dst.Mutex
	log  dst.File
	vals map[string]string
	vers map[string]int
	done map[string]int
	bugs Bugs
}

// #region open

// Open opens the store's log, replaying it: every complete record, up to
// the first that isn't (a crash can leave the end of the log torn, or
// holding zeros where data never landed), which it cuts off with the rest.
func Open(w *dst.World, bugs Bugs) (*Store, error) {
	s := &Store{w: w, vals: map[string]string{}, vers: map[string]int{}, done: map[string]int{}, bugs: bugs}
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

// Put stores val under key for request id and returns the key's new
// version, once the write is on disk. A request id it has seen gets its
// version again, unapplied.
func (s *Store) Put(id, key, val string) (int, error) {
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
	// IDsNotLogged logs each write's value but not its request id, so the
	// ids a restart replays are none.
	IDsNotLogged bool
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

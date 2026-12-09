// Package lease is the quickstart's lock service, store and worker, at
// one step of the page.
//
//dst:simulated
package lease

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/integration/dsthttp"
)

// TTL is how long a lease lasts.
const TTL = time.Second

// #region lock
// Lock leases one resource to one worker at a time, for TTL from when it
// grants it. Each new lease gets a larger token.
type Lock struct {
	w     *dst.World
	mu    dst.Mutex
	owner string
	until time.Time
	token int
}

func NewLock(w *dst.World) *Lock { return &Lock{w: w} }

// Acquire handles POST /acquire?worker=NAME. It grants or renews the
// worker's lease and answers its token, or 409 while another worker holds
// it.
func (l *Lock) Acquire(rw http.ResponseWriter, r *http.Request) {
	worker := r.FormValue("worker")
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.w.Now()
	if worker != l.owner && now.Before(l.until) {
		http.Error(rw, "held by "+l.owner, http.StatusConflict)
		return
	}
	if worker != l.owner {
		l.owner, l.token = worker, l.token+1
		dst.Logf(l.w, "lock: lease %d to %s", l.token, worker)
	}
	l.until = now.Add(TTL)
	fmt.Fprint(rw, l.token)
}

// #endregion lock

// #region store
// Store is what the lease protects: a log that one writer at a time
// appends to. Each entry records the token of its writer's lease.
type Store struct {
	w       *dst.World
	mu      dst.Mutex
	Entries []Entry
}

func NewStore(w *dst.World) *Store { return &Store{w: w} }

type Entry struct {
	Token  int
	Worker string
}

// Write handles POST /write?token=N&worker=NAME.
func (s *Store) Write(rw http.ResponseWriter, r *http.Request) {
	token, _ := strconv.Atoi(r.FormValue("token"))
	s.mu.Lock()
	defer s.mu.Unlock()
	// #region fence
	if n := len(s.Entries); n > 0 && token < s.Entries[n-1].Token {
		http.Error(rw, "fenced: a newer lease has written", http.StatusConflict)
		return
	}
	// #endregion fence
	s.Entries = append(s.Entries, Entry{token, r.FormValue("worker")})
	dst.Logf(s.w, "store: %s wrote under lease %d", r.FormValue("worker"), token)
	fmt.Fprintln(rw, "ok")
}

// #endregion store

// #region worker
// Work takes the lease, writes to the store while it holds it, and
// renews it, forever.
func Work(w *dst.World, name string) {
	client := dsthttp.Client(w, &http.Client{Timeout: TTL})
	for {
		start := w.Now() // the lease can't have started before we asked
		token, err := post(client, "http://lock:80/acquire", url.Values{"worker": {name}})
		if err != nil {
			w.Sleep(100 * time.Millisecond)
			continue
		}
		for w.Since(start) < TTL/2 { // stop well before the lease ends
			w.Sleep(100 * time.Millisecond) // the work: build the next entry
			_, err := post(client, "http://store:80/write", url.Values{"token": {token}, "worker": {name}})
			if err != nil {
				break // fenced, or the store is unreachable: take the lease again
			}
		}
	}
}

// #endregion worker

// post sends a form and returns the body of a 200 reply.
func post(c *http.Client, url string, form url.Values) (string, error) {
	resp, err := c.PostForm(url, form)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: %s", resp.Status, body)
	}
	return string(body), nil
}

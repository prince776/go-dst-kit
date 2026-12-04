// Package escapes is a database client with the three ways an audit of
// real libraries found code escaping a simulation, each a planted
// mistake (Bugs) beside the World's way of doing the same:
//
//   - RealRateLimiter paces queries with golang.org/x/time/rate, whose
//     Wait sleeps on a real timer: the stall watcher warns (blocked in a
//     select at rate.(*Limiter).wait), and -dst.strict fails the run.
//   - RealBackoff retries a refused dial after time.Sleep, as an AWS
//     SDK-style retryer does: warned (blocked in time.Sleep), strict fails.
//   - CancelWatcher closes a query's connection when its context ends from
//     a goroutine of its own (go func() { <-ctx.Done(); conn.Close() }),
//     as database/sql's and pgx's cancel watchers do: the goroutine
//     isn't the World's, and calling Done on a simulated context from it
//     fails the run outright (an EscapeError).
//
// The World's ways: a limiter on w.Sleep (integration/x/rate is x/time/rate
// on the World's clock), a backoff on w.Sleep, and dst.AfterDone. A real wait shorter than the watcher's StallWarn (250ms)
// slips under it; dstlint flags those statically.
//
// Verified:
//   - [queries-answered] Every query the client makes is answered, across
//     power losses of the server, with no escape warned of (run with
//     StrictEscapes).
//
// Depends on: dst, golang.org/x/time/rate
//
//dst:simulated
package escapes

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"golang.org/x/time/rate"

	"github.com/prince776/go-dst-kit/dst"
)

// Bugs are planted escapes.
type Bugs struct {
	RealRateLimiter bool
	RealBackoff     bool
	CancelWatcher   bool
}

// Serve answers "Q text" lines on ln with "A text", one per connection.
func Serve(w *dst.World, ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		w.Go(func() {
			defer c.Close()
			line, err := bufio.NewReader(c).ReadString('\n')
			if err == nil {
				fmt.Fprintf(c, "A %s", strings.TrimPrefix(line, "Q "))
			}
		})
	}
}

// Client queries a server at most every Interval.
type Client struct {
	w    *dst.World
	addr string
	bugs Bugs
	real *rate.Limiter
	next time.Time // the World limiter's next free slot
}

// Interval is the client's pace: a query at most this often.
const Interval = 500 * time.Millisecond

// NewClient returns a client of the server at addr.
func NewClient(w *dst.World, addr string, bugs Bugs) *Client {
	return &Client{w: w, addr: addr, bugs: bugs, real: rate.NewLimiter(rate.Every(Interval), 1)}
}

// wait paces the client.
func (c *Client) wait(ctx context.Context) error {
	if c.bugs.RealRateLimiter {
		return c.real.Wait(ctx) // a real timer: an escape
	}
	if d := c.w.Until(c.next); d > 0 {
		c.w.Sleep(d)
	}
	c.next = c.w.Now().Add(Interval)
	return ctx.Err()
}

// dial connects, retrying a refused dial after a growing backoff.
func (c *Client) dial(ctx context.Context) (net.Conn, error) {
	backoff := 500 * time.Millisecond
	for {
		conn, err := c.w.Net().Dial("tcp", c.addr)
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if c.bugs.RealBackoff {
			time.Sleep(backoff) // real time: an escape
		} else {
			c.w.Sleep(backoff)
		}
		backoff = min(2*backoff, 2*time.Second)
	}
}

// watch closes conn when ctx ends, until the returned stop.
func (c *Client) watch(ctx context.Context, conn net.Conn) (stop func()) {
	if c.bugs.CancelWatcher {
		done := make(chan struct{})
		// #region watcher
		go func() { // a raw goroutine: an escape
			select {
			case <-ctx.Done():
				conn.Close()
			case <-done:
			}
		}()
		// #endregion watcher
		return func() { close(done) }
	}
	stopWatch := dst.AfterDone(ctx, func() { conn.Close() })
	return func() { stopWatch() }
}

// Query asks the server q, giving up when ctx ends.
func (c *Client) Query(ctx context.Context, q string) (string, error) {
	if err := c.wait(ctx); err != nil {
		return "", err
	}
	conn, err := c.dial(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	defer c.watch(ctx, conn)()
	if _, err := fmt.Fprintf(conn, "Q %s\n", q); err != nil {
		return "", err
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(strings.TrimPrefix(line, "A "), "\n"), nil
}

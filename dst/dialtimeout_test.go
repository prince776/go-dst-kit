package dst_test

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
	"github.com/prince776/go-dst-kit/realworld"
)

// ctxNet is a network of a test's own for the real World: it connects
// unless its context is over, and records whether that had a deadline.
type ctxNet struct {
	dst.Net
	deadline *bool
}

func (n ctxNet) Dial(network, address string) (net.Conn, error) {
	return n.DialContext(context.Background(), network, address)
}

func (n ctxNet) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	_, *n.deadline = ctx.Deadline()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c, _ := net.Pipe()
	return c, nil
}

// Verifies: [dial-timeout-is-net]
// Fails if: DialTimeout with a timeout of 0 gives its Dial a deadline
// (in a simulated World it then fails at once, or before the network
// gives up), or one with a negative timeout connects or fails with
// something that isn't a timeout.
func TestDialTimeoutZeroAndNegative(t *testing.T) {
	timedOut := func(err error) bool {
		var ne net.Error
		return errors.As(err, &ne) && ne.Timeout()
	}

	var deadline bool
	w := realworld.New(realworld.Options{Net: ctxNet{deadline: &deadline}})
	if _, err := dst.DialTimeout(w, "tcp", "x:1", 0); err != nil || deadline {
		t.Errorf("own network, timeout 0: %v, deadline %v; want a connection with none", err, deadline)
	}
	if _, err := dst.DialTimeout(w, "tcp", "x:1", -time.Second); !timedOut(err) {
		t.Errorf("own network, negative timeout: %v, want a timeout", err)
	}
	if _, err := dst.DialTimeout(w, "tcp", "x:1", time.Minute); err != nil || !deadline {
		t.Errorf("own network, a minute: %v, deadline %v; want a connection with one", err, deadline)
	}

	sim := simworld.New(simworld.Options{Seed: 1, MaxTime: time.Hour})
	srv := sim.Machine("srv")
	srv.Start = func(w *dst.World) {
		ln, err := w.Net().Listen("tcp", "srv:7")
		if err != nil {
			panic(err)
		}
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			io.WriteString(c, "hi")
			c.Close()
		}
	}
	res := sim.Run(func(w *dst.World) {
		srv.Boot()
		w.Sleep(time.Millisecond)
		c, err := dst.DialTimeout(w, "tcp", "srv:7", 0)
		if err != nil {
			t.Errorf("simulated, timeout 0: %v", err)
		} else {
			c.Close()
		}
		if c, err := dst.DialTimeout(w, "tcp", "srv:7", -time.Second); !timedOut(err) {
			t.Errorf("simulated, negative timeout: %v, %v; want a timeout", c, err)
		}
		// With nothing answering, no timeout means the kernel's own
		// give-up.
		sim.SimNet().Block("main", "srv")
		start := w.Now()
		_, err = dst.DialTimeout(w, "tcp", "srv:7", 0)
		if d := w.Since(start); !timedOut(err) || errors.Is(err, os.ErrDeadlineExceeded) || d < 2*time.Minute {
			t.Errorf("simulated, timeout 0 across a partition: %v after %v; want ETIMEDOUT after the SYN retransmissions", err, d)
		}
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
}

package simnet_test

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// These tests hold simnet to what the network oracle measured on a real
// kernel (tools/oracle/net: the same scenarios, there as netcase's
// cases).

// oracleRun runs steps at main against a server at srv, which greets
// each connection with "k" and then does what mode says (echo: writes
// back what it reads; reset: writes "data" and closes with SetLinger(0)
// after 200ms; drop: reads and drops). steps gets the connection after
// the greeting, and a log to append what it saw to.
func oracleRun(t *testing.T, seed uint64, mode string, steps func(w *dst.World, sim *simworld.Sim, srv *simworld.Machine, c net.Conn, say func(string, ...any))) []string {
	t.Helper()
	sim := simworld.New(simworld.Options{Seed: seed, MaxTime: 30 * time.Minute})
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
			w.Go(func() {
				dst.SetKeepAlive(c, false)
				c.Write([]byte("k"))
				switch mode {
				case "echo":
					io.Copy(c, c)
				case "reset":
					c.Write([]byte("data"))
					w.Sleep(200 * time.Millisecond)
					dst.SetLinger(c, 0)
					c.Close()
				default:
					io.Copy(io.Discard, c)
				}
			})
		}
	}
	var lines []string
	res := sim.Run(func(w *dst.World) {
		srv.Boot()
		w.Sleep(time.Millisecond)
		c, err := w.Net().Dial("tcp", "srv:7")
		if err != nil {
			lines = append(lines, "dial: "+err.Error())
			return
		}
		if _, err := c.Read(make([]byte, 1)); err != nil {
			lines = append(lines, "greeting: "+err.Error())
			return
		}
		zero := w.Now()
		steps(w, sim, srv, c, func(format string, args ...any) {
			lines = append(lines, fmt.Sprintf("%.1f ", w.Since(zero).Seconds())+fmt.Sprintf(format, args...))
		})
	})
	if res.Err != nil {
		t.Fatalf("seed %d: %v", seed, res.Err)
	}
	return lines
}

func errName(err error) string {
	switch {
	case err == nil:
		return "ok"
	case err == io.EOF:
		return "EOF"
	case errors.Is(err, syscall.ECONNRESET):
		return "ECONNRESET"
	case errors.Is(err, syscall.EPIPE):
		return "EPIPE"
	case errors.Is(err, syscall.ETIMEDOUT):
		return "ETIMEDOUT"
	case errors.Is(err, os.ErrDeadlineExceeded):
		return "deadline"
	}
	return err.Error()
}

func readSays(w *dst.World, c net.Conn) string {
	c.SetReadDeadline(w.Now().Add(5 * time.Second))
	buf := make([]byte, 64)
	n, err := c.Read(buf)
	if n > 0 {
		return fmt.Sprintf("%q", buf[:n])
	}
	return errName(err)
}

func writeSays(c net.Conn) string {
	_, err := c.Write([]byte("x"))
	return errName(err)
}

func sameLines(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// Verifies: [error-once] [reset-keeps-received]
// Fails if: after a peer's reset (it wrote "data", then closed with
// SetLinger(0)), the reads at the other end aren't "data", ECONNRESET,
// then EOF, with a Write then failing with EPIPE (the reset destroyed
// what had arrived, or the error is reported twice, or never); or, when
// a Write is the first operation after the reset, it isn't the one that
// gets ECONNRESET, the next Write EPIPE, and the Reads "data" then EOF;
// or, when the reset arrives after the peer's FIN was read (its process
// was killed, and the write that followed drew the reset), a Read says
// anything but EOF or a Write anything but EPIPE.
func TestErrorReportedOnce(t *testing.T) {
	for seed := uint64(1); seed <= 5; seed++ {
		got := oracleRun(t, seed, "reset", func(w *dst.World, _ *simworld.Sim, _ *simworld.Machine, c net.Conn, say func(string, ...any)) {
			w.Sleep(time.Second)
			say("read %s", readSays(w, c))
			say("read %s", readSays(w, c))
			say("read %s", readSays(w, c))
			say("write %s", writeSays(c))
			say("write %s", writeSays(c))
		})
		if want := []string{`1.0 read "data"`, "1.0 read ECONNRESET", "1.0 read EOF", "1.0 write EPIPE", "1.0 write EPIPE"}; !sameLines(got, want) {
			t.Fatalf("seed %d, reads first: %q, want %q", seed, got, want)
		}
		got = oracleRun(t, seed, "reset", func(w *dst.World, _ *simworld.Sim, _ *simworld.Machine, c net.Conn, say func(string, ...any)) {
			w.Sleep(time.Second)
			say("write %s", writeSays(c))
			say("write %s", writeSays(c))
			say("read %s", readSays(w, c))
			say("read %s", readSays(w, c))
		})
		if want := []string{"1.0 write ECONNRESET", "1.0 write EPIPE", `1.0 read "data"`, "1.0 read EOF"}; !sameLines(got, want) {
			t.Fatalf("seed %d, a write first: %q, want %q", seed, got, want)
		}
		got = oracleRun(t, seed, "drop", func(w *dst.World, _ *simworld.Sim, srv *simworld.Machine, c net.Conn, say func(string, ...any)) {
			srv.Kill()
			say("read %s", readSays(w, c))
			say("write %s", writeSays(c))
			w.Sleep(time.Second)
			say("read %s", readSays(w, c))
			say("write %s", writeSays(c))
			say("write %s", writeSays(c))
		})
		if want := []string{"0.0 read EOF", "0.0 write ok", "1.0 read EOF", "1.0 write EPIPE", "1.0 write EPIPE"}; !sameLines(got, want) {
			t.Fatalf("seed %d, a reset after the FIN: %q, want %q", seed, got, want)
		}
	}
}

// Verifies: [heal-waits-retransmission]
// Fails if: data written into a partition healed 30s later, or to a host
// frozen whole and thawed 30s later, is echoed at the heal and not at
// the sender's next retransmission after it (52.664s after the write:
// retransmissions at 26.552s and 52.664s), to 100ms; or, when the sender
// writes again a second after the heal, that write gets anything through
// before that retransmission (both must be echoed at 52.664s, in order);
// or data written to a healthy peer waits for anything.
func TestHealWaitsRetransmission(t *testing.T) {
	cut := func(sim *simworld.Sim) { sim.SimNet().Partition([]string{"main"}, []string{"srv"}) }
	echo := func(w *dst.World, c net.Conn, n int, say func(string, ...any)) {
		buf := make([]byte, n)
		if _, err := io.ReadFull(c, buf); err != nil {
			say("echo %v", err)
			return
		}
		say("echo %s", buf)
	}
	near := func(line string, at time.Duration, what string) bool {
		var secs float64
		var rest string
		if _, err := fmt.Sscanf(line, "%f echo %s", &secs, &rest); err != nil || rest != what {
			return false
		}
		return (time.Duration(secs*float64(time.Second)) - at).Abs() <= 100*time.Millisecond
	}
	for seed := uint64(1); seed <= 5; seed++ {
		for _, how := range []string{"partition", "freeze"} {
			got := oracleRun(t, seed, "echo", func(w *dst.World, sim *simworld.Sim, srv *simworld.Machine, c net.Conn, say func(string, ...any)) {
				if how == "partition" {
					cut(sim)
				} else {
					freeze(srv)
				}
				c.Write([]byte("held"))
				w.Go(func() {
					w.Sleep(30 * time.Second)
					if how == "partition" {
						sim.SimNet().Heal()
					} else {
						thaw(srv)
					}
				})
				echo(w, c, 4, say)
			})
			if len(got) != 1 || !near(got[0], 52664*time.Millisecond, "held") {
				t.Fatalf("seed %d, a %s ended at 30s: %q, want the echo at the next retransmission, 52.7s", seed, how, got)
			}
		}
		got := oracleRun(t, seed, "echo", func(w *dst.World, sim *simworld.Sim, _ *simworld.Machine, c net.Conn, say func(string, ...any)) {
			cut(sim)
			c.Write([]byte("held"))
			w.Go(func() {
				w.Sleep(30 * time.Second)
				sim.SimNet().Heal()
				w.Sleep(time.Second)
				c.Write([]byte("more"))
			})
			echo(w, c, 8, say)
		})
		if len(got) != 1 || !near(got[0], 52664*time.Millisecond, "heldmore") {
			t.Fatalf("seed %d, a write a second after the heal: %q, want both echoed at the next retransmission, 52.7s", seed, got)
		}
		got = oracleRun(t, seed, "echo", func(w *dst.World, _ *simworld.Sim, _ *simworld.Machine, c net.Conn, say func(string, ...any)) {
			w.Sleep(30 * time.Second)
			c.Write([]byte("free"))
			echo(w, c, 4, say)
		})
		if len(got) != 1 || !near(got[0], 30*time.Second, "free") {
			t.Fatalf("seed %d, no partition: %q, want the echo at once", seed, got)
		}
	}
}

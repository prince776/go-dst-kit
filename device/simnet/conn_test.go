package simnet_test

import (
	"errors"
	"io"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Verifies: [power-loss-drops-held]
// Fails if: bytes a partition held from a host reach its peer after the
// host lost power and the partition healed (they lived only in the lost
// kernel's send queue); or (the negative) bytes written on an uncut link
// just before the loss, already on the wire, don't arrive.
func TestPowerLossDropsHeld(t *testing.T) {
	run := func(cut bool) string {
		sim := simworld.New(simworld.Options{Seed: 1})
		srv, cli := sim.Machine("srv"), sim.Machine("cli")
		var got []byte
		srv.Start = func(w *dst.World) {
			ln, _ := w.Net().Listen("tcp", "srv:7")
			c, _ := ln.Accept()
			b := make([]byte, 64)
			n, _ := c.Read(b)
			got = append(got, b[:n]...)
		}
		wrote := false
		cli.Start = func(w *dst.World) {
			c, err := w.Net().Dial("tcp", "srv:7")
			if err != nil {
				return
			}
			for !wrote {
				w.Sleep(time.Millisecond)
				if sim.SimNet().Partitioned() == cut {
					c.Write([]byte("sent-before-power-loss"))
					wrote = true
				}
			}
			w.Sleep(time.Hour)
		}
		res := sim.Run(func(w *dst.World) {
			srv.Boot()
			w.Sleep(time.Millisecond)
			cli.Boot()
			w.Sleep(50 * time.Millisecond)
			if cut {
				sim.SimNet().Partition([]string{"cli"}, []string{"srv"})
				w.Sleep(50 * time.Millisecond)
			} else {
				for !wrote {
					w.Sleep(time.Microsecond)
				}
			}
			cli.Crash() // its kernel's send queue is gone
			w.Sleep(time.Second)
			sim.SimNet().Heal()
			w.Sleep(time.Second)
		})
		if res.Err != nil {
			t.Fatal(res.Err)
		}
		return string(got)
	}
	if got := run(true); got != "" {
		t.Errorf("bytes a partition held from a host that then lost power arrived: %q", got)
	}
	if got := run(false); got != "sent-before-power-loss" {
		t.Errorf("bytes on the wire before the power loss: got %q, want them delivered", got)
	}
}

// Verifies: [close-unread-resets]
// Fails if: a server that closes (or is killed) with the client's request
// arrived and unread lets the client read EOF, on any seed (Linux sends a
// reset, which the client sees after the response, or instead of it);
// or (the negative) a server that read the request and closes doesn't
// deliver its response and then EOF.
func TestCloseUnreadResets(t *testing.T) {
	run := func(seed uint64, how string) ([]byte, error) {
		sim := simworld.New(simworld.Options{Seed: seed})
		srv := sim.Machine("srv")
		srv.Start = func(w *dst.World) {
			ln, _ := w.Net().Listen("tcp", "srv:7")
			c, _ := ln.Accept()
			w.Sleep(100 * time.Millisecond) // the request has arrived
			if how == "read" {
				c.Read(make([]byte, 100))
			}
			c.Write([]byte("response"))
			if how == "kill" {
				w.Sleep(time.Hour) // killed with the request unread
			}
			c.Close()
		}
		var got []byte
		var err error
		res := sim.Run(func(w *dst.World) {
			srv.Boot()
			w.Sleep(time.Millisecond)
			c, _ := w.Net().Dial("tcp", "srv:7")
			c.Write([]byte("request"))
			w.Sleep(150 * time.Millisecond)
			if how == "kill" {
				srv.Kill()
			}
			w.Sleep(150 * time.Millisecond)
			got, err = io.ReadAll(c)
		})
		if res.Err != nil {
			t.Fatal(res.Err)
		}
		return got, err
	}
	for seed := uint64(1); seed <= 20; seed++ {
		for _, how := range []string{"close", "kill"} {
			got, err := run(seed, how)
			if !errors.Is(err, syscall.ECONNRESET) || len(got) > 0 && string(got) != "response" {
				t.Fatalf("seed %d, %s with the request unread: client read %q, %v; want a reset", seed, how, got, err)
			}
		}
		if got, err := run(seed, "read"); err != nil || string(got) != "response" {
			t.Fatalf("seed %d, close after reading: client read %q, %v; want the response, then EOF", seed, got, err)
		}
	}
}

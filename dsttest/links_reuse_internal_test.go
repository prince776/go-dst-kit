package dsttest

import (
	"io"
	"net"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/sim"
)

// reuseServer accepts n connections on srv:7000 after waiting first, and
// drains each to its EOF.
func reuseServer(n int, first time.Duration) func(w *dst.World) {
	return func(w *dst.World) {
		ln, err := w.Net().Listen("tcp", "srv:7000")
		if err != nil {
			return
		}
		w.Sleep(first)
		for range n {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			w.Go(func() {
				io.Copy(io.Discard, c)
				c.Close()
			})
		}
		w.Sleep(time.Hour)
	}
}

// srvLinks are the run's links of the server host's goroutines, of kind.
func srvLinks(res Result, kind string) []bundle.Link {
	var out []bundle.Link
	for _, l := range res.links {
		if host, _ := bundle.SplitTask(l.Task); host == "srv" && l.Kind == kind {
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ret < out[j].Ret })
	return out
}

// Verifies: [reset-named-once]
// Fails if an unknown reset (the links' "a reset of A -> B" phrase in
// What) that the network's log line makes "probably" keeps the phrase in
// What (the bundle's words then read "a reset of a reset of"), or isn't
// made "probably" at the logged step.
func TestResetNamedOnce(t *testing.T) {
	ls := []bundle.Link{{Task: "test/w#6", Ret: 70, Wake: 69, Cause: bundle.Cause{Kind: "reset", What: "a reset of kv:7000 -> test:40758", Sure: "unknown", Why: "the peer has no failing call"}}}
	annotateLinks(ls, []bundle.Event{{Step: 69, Kind: "net", Msg: "network: reset kv:7000 -> test:40758 (keep-alive probe)"}})
	c := ls[0].Cause
	if c.Sure != "probably" || c.Step != 69 || c.What != "kv:7000 -> test:40758" || strings.Contains(c.Text(), "a reset of a reset") {
		t.Errorf("an unknown reset made probably: %+v: %q", c, c.Text())
	}
}

// Verifies: [links-opaque-wake]
// Fails if, for the review's case (a user-written network whose
// connections implement WriteTo, echoing with io.Copy(c, c) and reading
// the echo with io.Copy, 3 seeds), a connection's io.Copy from it that
// waited gets no row on either side, or such a row is "certain" or has no
// reason naming the fast path; or (vacuous) a seed has fewer than 5
// connections.
func TestLinksOpaqueWake(t *testing.T) {
	for seed := uint64(1); seed <= 3; seed++ {
		var echoed string
		o := linkOptions()
		o.Network = func(env sim.Env) device.Network { return conveyor{DefaultNetwork(env)} }
		res := linkRun(Path{Seed: seed}, o, copyProgram(&echoed))
		accepts, rows := 0, map[string]int{}
		for _, l := range res.links {
			host, _ := bundle.SplitTask(l.Task)
			switch {
			case l.Kind == "accept":
				accepts++
			case strings.Contains(l.Why, "WriteTo fast path"):
				rows[host]++
				if l.Sure == "certain" {
					t.Errorf("seed %d: a fast path's wake called certain: %+v", seed, l)
				}
			case l.Kind == "bytes" || l.Kind == "eof":
				t.Errorf("seed %d: a stream link that isn't the fast path's: %+v", seed, l)
			}
		}
		if accepts < 5 {
			t.Fatalf("seed %d: %d connections: vacuous", seed, accepts)
		}
		// Each connection's two io.Copy calls from it (srv's echo, c1's read
		// of the echo) wait for bytes; the last connection may be cut by
		// the run's end.
		if rows["srv"] < accepts-1 || rows["c1"] < accepts-1 {
			t.Errorf("seed %d: %d connections, fast-path rows: srv %d, c1 %d", seed, accepts, rows["srv"], rows["c1"])
		}
	}
}

// Verifies: [links-port-reuse]
// Fails if, on the review's hostile network whose connections all report
// one client address: (a) a client that dials, closes, and dials again
// after the server accepted the first has the first accept linked to
// anything but the first dial (certain, its step), or the second to
// anything but the second; (b) two dials made before the server accepts
// either give a "certain" accept, bytes or EOF link on the server, or an
// uncertain one without its reason; or (vacuous) (b) has fewer than two
// accept and bytes links, or the same program on the plain network has no
// certain accept (the reuse, not the program, takes certainty away).
func TestLinksPortReuseAmbiguous(t *testing.T) {
	for seed := uint64(1); seed <= 4; seed++ {
		var mu sync.Mutex
		var began []uint64
		dial := func(w *dst.World) net.Conn {
			mu.Lock()
			began = append(began, stepsOf(w))
			mu.Unlock()
			c, err := w.Net().Dial("tcp", "srv:7000")
			if err != nil {
				t.Errorf("seed %d: dial: %v", seed, err)
				return nil
			}
			return c
		}
		// (a) one connection after the other.
		serial := func(h *Harness) {
			h.Host("srv", reuseServer(2, 0))
			h.Host("c1", func(w *dst.World) {
				for range 2 {
					c := dial(w)
					if c == nil {
						return
					}
					w.Sleep(20 * time.Millisecond)
					c.Write([]byte("hello"))
					w.Sleep(20 * time.Millisecond)
					c.Close()
					w.Sleep(20 * time.Millisecond)
				}
				w.Sleep(time.Hour)
			})
		}
		o := linkOptions()
		o.Network = hostile("reuse")
		began = nil
		res := linkRun(Path{Seed: seed}, o, serial)
		acc := srvLinks(res, "accept")
		if len(acc) != 2 || len(began) != 2 {
			t.Fatalf("seed %d (a): %d accept links, %d dials: %+v", seed, len(acc), len(began), acc)
		}
		for i, l := range acc {
			if l.Sure != "certain" || l.Step != began[i] {
				t.Errorf("seed %d (a): accept %d: %+v, want certain, the dial that began at step %d", seed, i+1, l, began[i])
			}
		}

		// (b) two dials before the server accepts either.
		overlap := func(h *Harness) {
			h.Host("srv", reuseServer(2, 0))
			h.Host("c1", func(w *dst.World) {
				for range 2 { // both dials begin before the first accept returns (the network's latency)
					w.Go(func() {
						c := dial(w)
						if c == nil {
							return
						}
						w.Sleep(10 * time.Millisecond) // the server's reads wait
						c.Write([]byte("same:00001;"))
						w.Sleep(100 * time.Millisecond)
						c.Close()
					})
				}
				w.Sleep(time.Hour)
			})
		}
		began = nil
		res = linkRun(Path{Seed: seed}, o, overlap)
		acc, bytesL := srvLinks(res, "accept"), srvLinks(res, "bytes")
		if len(acc) < 2 || len(bytesL) < 2 {
			t.Fatalf("seed %d (b): %d accept links, %d bytes links: vacuous", seed, len(acc), len(bytesL))
		}
		for _, kind := range []string{"accept", "bytes", "eof"} {
			for _, l := range srvLinks(res, kind) {
				if l.Sure == "certain" || l.Why == "" {
					t.Errorf("seed %d (b): %s link %+v: two connections share an address, so it can't be certain, and needs its reason", seed, kind, l)
				}
			}
		}
		// Control: the plain network pairs them.
		plain := linkRun(Path{Seed: seed}, linkOptions(), overlap)
		certain := 0
		for _, l := range srvLinks(plain, "accept") {
			if l.Sure == "certain" {
				certain++
			}
		}
		if certain == 0 {
			t.Errorf("seed %d: no certain accept on the plain network: the hostile run proves nothing", seed)
		}
	}
}

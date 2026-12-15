package dsttest

import (
	"bufio"
	"sync"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/racecorpus/userdev/hubnet"
	"github.com/prince776/go-dst-kit/sim"
)

// Verifies: [links-port-reuse]
// Fails if, on a user-written network (hubnet: a dial returns before the
// server accepts) that reports one client address for every connection,
// and a program that dials and closes (c1), dials again while the server
// sleeps (c2), has both accepted, writes and closes c2, dials c3 from the
// same address, and has every handler reply with the same bytes: the
// client's read of the reply is "certain", or names a write other than
// its own handler's (the third accept's); or any bytes or EOF link is
// "certain" (every pairing here is by address alone); or (vacuous) the
// client has no bytes link, or the same program on the plain network (its
// ports differ) has no certain client bytes link naming the right write.
func TestLinksPortReuseAcceptBetween(t *testing.T) {
	for seed := uint64(1); seed <= 4; seed++ {
		var mu sync.Mutex
		var wsteps map[int]uint64
		sys := func(h *Harness) {
			wsteps = map[int]uint64{}
			h.Host("srv", func(w *dst.World) {
				ln, err := w.Net().Listen("tcp", "srv:7000")
				if err != nil {
					return
				}
				w.Sleep(10 * time.Millisecond) // a backlog builds up
				for k := 1; ; k++ {
					c, err := ln.Accept()
					if err != nil {
						return
					}
					w.Go(func() {
						defer c.Close()
						if _, err := bufio.NewReader(c).ReadString('\n'); err != nil {
							return
						}
						mu.Lock()
						wsteps[k] = stepsOf(w)
						mu.Unlock()
						c.Write([]byte("ok\n")) // the same bytes from every handler
					})
				}
			})
			h.Host("cli", func(w *dst.World) {
				w.Sleep(time.Millisecond)
				c1, _ := w.Net().Dial("tcp", "srv:7000")
				c1.Close()
				c2, _ := w.Net().Dial("tcp", "srv:7000")
				w.Sleep(20 * time.Millisecond)
				c2.Write([]byte("hi\n"))
				c2.Close()
				c3, _ := w.Net().Dial("tcp", "srv:7000")
				c3.Write([]byte("hi\n"))
				bufio.NewReader(c3).ReadString('\n')
				w.Sleep(time.Hour)
			})
		}
		cliBytes := func(res Result) (out []bundle.Link) {
			for _, l := range res.links {
				if host, _ := bundle.SplitTask(l.Task); host == "cli" && l.Kind == "bytes" {
					out = append(out, l)
				}
			}
			return out
		}
		o := linkOptions()
		o.Network = func(env sim.Env) device.Network {
			return hostileNet{Network: hubnet.New(env, hubnet.Bugs{}), mode: "reuse"}
		}
		res := linkRun(Path{Seed: seed}, o, sys)
		cb := cliBytes(res)
		if len(cb) == 0 || wsteps[3] == 0 {
			t.Fatalf("seed %d: %d client bytes links, third handler wrote at %d: vacuous", seed, len(cb), wsteps[3])
		}
		for _, l := range cb {
			if l.Sure == "certain" || (l.Step != 0 && l.Step != wsteps[3]) {
				t.Errorf("seed %d: client read link %+v: want not certain, naming no write but step %d (the third handler's)", seed, l, wsteps[3])
			}
		}
		for _, l := range res.links {
			if (l.Kind == "bytes" || l.Kind == "eof") && l.Sure == "certain" {
				t.Errorf("seed %d: %s link %+v is certain though every pairing is by address alone", seed, l.Kind, l)
			}
		}
		// Control: ports that differ pair, certainly and rightly.
		plain := linkRun(Path{Seed: seed}, linkOptions(), sys)
		ok := false
		for _, l := range cliBytes(plain) {
			ok = ok || (l.Sure == "certain" && l.Step == wsteps[3])
		}
		if !ok {
			t.Errorf("seed %d: no certain client bytes link naming step %d on the plain network: the reuse proves nothing: %+v", seed, wsteps[3], cliBytes(plain))
		}
	}
}

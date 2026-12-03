package simnet_test

import (
	"bytes"
	"io"
	"testing"

	"github.com/prince776/go-dst-kit/device/simnet"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Verifies: [writes-whole]
// Fails if: three goroutines each making one Write of 4 windows' worth of
// one byte to one connection deliver bytes of one Write between another's
// (a Write parked on the full window let another in), over a few seeds.
func TestVerifyNetMark(t *testing.T) {
	t.Cleanup(func() { t.Logf("VERIFY net marks: %d", simnet.VerifyCount()) })
	const window, writers = 64 << 10, 3
	const size = 4 * window
	for seed := range uint64(5) {
		sim := simworld.New(simworld.Options{Seed: seed, Net: simnet.Options{Window: window}})
		srv, cli := sim.Machine("srv"), sim.Machine("cli")
		var got []byte
		srv.Start = func(w *dst.World) {
			ln, _ := w.Net().Listen("tcp", "srv:7")
			c, err := ln.Accept()
			if err != nil {
				return
			}
			got, _ = io.ReadAll(c)
		}
		cli.Start = func(w *dst.World) {
			c, err := w.Net().Dial("tcp", "srv:7")
			if err != nil {
				return
			}
			var wg dst.WaitGroup
			for g := range writers {
				wg.Go(w, func() { c.Write(bytes.Repeat([]byte{byte('a' + g)}, size)) })
			}
			wg.Wait()
			c.Close()
		}
		res := sim.Run(func(w *dst.World) {
			srv.Boot()
			cli.Boot()
			for len(got) < writers*size {
				w.Sleep(1e6)
			}
		})
		if res.Err != nil {
			t.Fatalf("seed %d: %v", seed, res.Err)
		}
		seen := map[byte]bool{}
		for i := 0; i < len(got); i += size {
			run := got[i:min(i+size, len(got))]
			if len(run) < size || seen[run[0]] || bytes.Count(run, run[:1]) != size {
				t.Fatalf("seed %d: the run at %d (of %d bytes) isn't one Write's whole", seed, i, len(got))
			}
			seen[run[0]] = true
		}
	}
}

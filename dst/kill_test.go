package dst_test

import (
	"fmt"
	"hash/fnv"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Verifies: [kill-in-run-unchanged]
// Fails if: crashes, kills and a self-crash mid-run (goroutines blocked
// with deferred World operations and recovers) take different scheduling
// steps than when the end-of-run unwind was a panic. The want hash was
// main 95c7e6a's, before the change; re-pinned at stage 2, whose hosts
// have a devices machine (an ID of its own, crashed with its host); and
// re-pinned at fix/core, where a dead incarnation's timers no longer fire
// or enter the fingerprint ([dead-runs-nothing]): every seed's step
// count is what it was (checked by diffing them), only the hash moved.
func TestKillInRunUnchanged(t *testing.T) {
	h := fnv.New64a()
	for seed := uint64(1); seed <= 30; seed++ {
		s := simworld.New(simworld.Options{Seed: seed})
		a, b, c := s.Machine("a"), s.Machine("b"), s.Machine("c")
		res := s.Run(func(w *dst.World) {
			ch := dst.MakeChan[int](w, 0)
			for _, m := range []*simworld.Machine{a, b, c} {
				mw := m.World
				var mu dst.Mutex
				for i := range 3 {
					mw.Go(func() {
						defer func() { recover() }()
						for j := 0; ; j++ {
							mu.Lock()
							mw.Sleep(time.Millisecond)
							mu.Unlock()
							mw.Sleep(time.Duration(1+i) * time.Millisecond)
							if j%3 == i {
								ch.TrySend(j)
							}
						}
					})
				}
			}
			cw := c.World
			cw.Go(func() {
				cw.Sleep(7 * time.Millisecond)
				c.Crash() // a self-crash
			})
			w.Go(func() {
				for {
					ch.Recv()
				}
			})
			w.Sleep(3 * time.Millisecond)
			a.Crash()
			w.Sleep(2 * time.Millisecond)
			b.Kill()
			w.Sleep(10 * time.Millisecond)
		})
		if res.Err != nil {
			t.Fatalf("seed %d: %v", seed, res.Err)
		}
		fmt.Fprintf(h, "%d %x %d\n", seed, res.Fingerprint, res.Steps)
	}
	const want uint64 = 0xa9333ad1c3e60522 // re-recorded when events due together began to fire in a seeded order
	if got := h.Sum64(); got != want {
		t.Fatalf("fingerprints hash %#x, want %#x", got, want)
	}
}

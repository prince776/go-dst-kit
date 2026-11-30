package dst_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

type pooled struct{ from string }

// Verifies: [pools-reuse], [pools-dont-cross-seeds] (machines, crashes)
// Fails if: inside a simulation a Get never returns an object Put
// earlier on the same machine, or always does; a seed's choices differ
// when it replays; a Get on machine b returns an object machine a Put;
// or one on a returns an object a Put before it crashed.
func TestPoolReuse(t *testing.T) {
	pool := &dst.Pool{New: func() any { return &pooled{from: "new"} }}
	run := func(seed uint64) (string, error) {
		var log string
		s := simworld.New(simworld.Options{Seed: seed})
		a, b := s.Machine("a"), s.Machine("b")
		res := s.Run(func(w *dst.World) {
			get := func(mw *dst.World, who string) {
				done := dst.MakeChan[struct{}](w, 0)
				mw.Go(func() {
					for i := range 6 {
						x := pool.Get().(*pooled)
						log += x.from + " "
						pool.Put(&pooled{from: fmt.Sprintf("%s%d", who, i)})
					}
					done.Send(struct{}{})
				})
				done.Recv()
			}
			get(a.World, "a")
			get(b.World, "b")
			a.Crash()
			s.S.Restart(a.M)
			log += "| "
			get(a.World, "A")
			w.Sleep(time.Millisecond)
		})
		return log, res.Err
	}
	reused, fresh := 0, 0
	for seed := uint64(1); seed <= 50; seed++ {
		log, err := run(seed)
		if err != nil {
			t.Fatal(err)
		}
		if again, _ := run(seed); again != log {
			t.Fatalf("seed %d doesn't replay:\n%s\n%s", seed, log, again)
		}
		var gets []string
		for _, f := range splitFields(log) {
			gets = append(gets, f)
		}
		// gets: 6 on a, 6 on b, "|", 6 on a after its crash.
		for i, g := range gets {
			switch {
			case g == "|" || g == "new":
				if g == "new" {
					fresh++
				}
			case i < 6 && g[0] == 'a', i >= 6 && i < 12 && g[0] == 'b', i > 12 && g[0] == 'A':
				reused++
			default:
				t.Fatalf("seed %d: get %d returned %q (from another machine, or from before a crash): %s", seed, i, g, log)
			}
		}
	}
	if reused == 0 || fresh == 0 {
		t.Fatalf("vacuous: %d reused, %d fresh", reused, fresh)
	}
	t.Logf("50 seeds: %d Gets reused an object, %d called New", reused, fresh)
}

func splitFields(s string) []string {
	var out []string
	cur := ""
	for _, c := range s {
		if c == ' ' {
			if cur != "" {
				out = append(out, cur)
			}
			cur = ""
			continue
		}
		cur += string(c)
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

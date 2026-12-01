package dsttest

import (
	"context"
	"fmt"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
)

// Verifies: [overlap-refused]
// Fails if: a second cut of a link already cut (by a fault of either
// kind, or the test), a second freeze of a frozen host, a second power-off,
// or a second pause, kill or termination of a process, takes effect: the
// first injection's Undo would then end the second's effect early. Or
// the first's Undo doesn't end its own (the link heals, the host thaws,
// the process resumes).
func TestOverlapRefused(t *testing.T) {
	var got []string
	check := func(ok bool, format string, args ...any) {
		if !ok {
			got = append(got, fmt.Sprintf(format, args...))
		}
	}
	reached := false
	res := runSeed(1, Options{Faults: fault.Mix{}, FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond}, func(h *Harness) {
		idle := func(w *dst.World) {
			ctx, stop := dst.NotifyContext(w, context.Background(), syscall.SIGTERM)
			defer stop()
			dst.Done(ctx).Recv()
			w.Sleep(time.Hour) // takes the whole grace period
		}
		a := h.Host("a", idle)
		b := h.Host("b", idle)
		side := h.Process(b, "side", idle)
		h.Go(func(w *dst.World) {
			w.Sleep(10 * time.Millisecond)
			link := linkT{h, "a", "b"}
			check(link.Cut(), "the first cut was refused")
			check(!link.Cut(), "a second cut of a cut link took effect")
			check(!(linkT{h, "a", "b"}).Cut(), "a one-way cut of a cut link took effect")
			link.Heal()
			check(!h.blocked("a", "b"), "the first cut's undo didn't heal it")
			h.block("a", "b") // the test's own
			check(!link.Cut(), "a fault's cut of a link the test cut took effect")
			h.unblock("a", "b")

			host := hostT{a}
			check(host.Freeze(), "the first freeze was refused")
			check(!host.Freeze(), "a second freeze took effect")
			host.Thaw()
			check(!a.Paused(), "the first freeze's undo didn't thaw")
			check(host.PowerOff(), "the first power-off was refused")
			check(!host.PowerOff(), "a second power-off took effect")
			host.PowerOn()

			p := procT{side}
			check(p.Pause(), "the first pause was refused")
			check(!p.Pause(), "a second pause took effect")
			p.Resume()
			check(!side.Paused(), "the first pause's undo didn't resume")
			check(p.Terminate(time.Second), "the first termination was refused")
			check(!p.Terminate(time.Second), "a second termination took effect")
			check(!p.Kill() || side.Dead(), "a kill of a terminating process left it up")
			check(!p.Kill(), "a second kill took effect")
			reached = true
		})
	}, nil)
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if len(got) > 0 || !reached {
		t.Fatalf("reached the end: %v\n%s", reached, strings.Join(got, "\n"))
	}
}

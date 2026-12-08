package dsttest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
)

// Verifies: [call-crosses-to-services]
// Fails if: a dst.Call to a service host doesn't run op and return its
// result; one while the service host is off isn't refused (Before, op not
// run); one whose request is cut isn't held until ctx ends (op not run),
// or until the heal (then it completes); one whose reply is cut doesn't
// run op and return ctx.Err(); one to a paused service isn't held until
// it resumes; another host's call is held by the first host's cut; or
// the service host is among the hosts host faults choose, or isn't among
// the services (once).
func TestCallCrossesToServices(t *testing.T) {
	var got []string
	check := func(ok bool, format string, args ...any) {
		if !ok {
			got = append(got, fmt.Sprintf(format, args...))
		}
	}
	errRefused, errLost := errors.New("refused"), errors.New("reply lost")
	errs := dst.Errors{Before: func() error { return errRefused }, After: func() error { return errLost }}
	reached := false
	res := runSeed(1, Options{Faults: fault.Mix{}, FaultPhase: 2 * time.Second, RecoveryPhase: 100 * time.Millisecond}, func(h *Harness) {
		ran := 0
		svc := h.Service("svc", func(w *dst.World) { w.Sleep(time.Hour) })
		call := func(w *dst.World, d time.Duration) (int, error) {
			ctx := context.Background()
			if d > 0 {
				var cancel context.CancelFunc
				ctx, cancel = dst.WithTimeout(w, ctx, d)
				defer cancel()
			}
			return dst.Call(w, ctx, "svc.put", errs, func(context.Context) (int, error) { ran++; return 42, nil })
		}
		var other error = errors.New("never called")
		h.Host("d", func(w *dst.World) {
			w.Sleep(200 * time.Millisecond) // during test's cut
			_, other = call(w, 50*time.Millisecond)
			w.Sleep(time.Hour)
		})
		h.Go(func(w *dst.World) {
			w.Sleep(10 * time.Millisecond)
			v, err := call(w, 0)
			check(v == 42 && err == nil && ran == 1, "a plain call: %d, %v, ran %d", v, err, ran)

			svc.PowerOff()
			_, err = call(w, 0)
			check(errors.Is(err, errRefused) && ran == 1, "a call while the service is off: %v, ran %d", err, ran)
			svc.PowerOn()

			h.block("test", "svc")
			_, err = call(w, 50*time.Millisecond)
			check(errors.Is(err, context.DeadlineExceeded) && ran == 1, "a cut request: %v, ran %d", err, ran)
			w.Sleep(200 * time.Millisecond) // d's call happens now
			w.AfterFunc(20*time.Millisecond, func() { h.unblock("test", "svc") })
			start := w.Now()
			v, err = call(w, 0)
			check(v == 42 && err == nil && ran == 3 && w.Since(start) >= 20*time.Millisecond, "a request held until the heal: %d, %v, ran %d, after %v", v, err, ran, w.Since(start))

			h.block("svc", "test")
			_, err = call(w, 50*time.Millisecond)
			check(errors.Is(err, context.DeadlineExceeded) && ran == 4, "a cut reply: %v, ran %d", err, ran)
			h.unblock("svc", "test")

			svc.Pause()
			w.AfterFunc(20*time.Millisecond, svc.Resume)
			start = w.Now()
			v, err = call(w, 0)
			check(v == 42 && err == nil && w.Since(start) >= 20*time.Millisecond, "a call to a paused service: %v, after %v", err, w.Since(start))
			check(other == nil, "d's call during test's cut: %v", other)

			sys := system{h: h}
			var hosts, svcs []string
			for _, x := range sys.Hosts() {
				hosts = append(hosts, x.Name())
			}
			for _, x := range sys.Services() {
				svcs = append(svcs, x.Name())
			}
			check(!slices.Contains(hosts, "svc"), "the service host is among the hosts: %v", hosts)
			check(slices.Equal(svcs, []string{"svc"}), "services: %v, want [svc] once", svcs)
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

// Verifies: [call-crosses-to-services]
// Fails if: service.outage never takes a service host down (powers it
// off), or a host fault (host.power-loss) does.
func TestServiceOutageTakesServiceHosts(t *testing.T) {
	var outages, powerLosses int
	for seed := uint64(1); seed <= 5; seed++ {
		res := runSeed(seed, Options{Faults: fault.Enable("service.outage", "host.power-loss").
			Set("service.outage", fault.OffShare(0)).Set("host.power-loss", fault.OffShare(0)),
			FaultPhase: 3 * time.Second, RecoveryPhase: 100 * time.Millisecond}, func(h *Harness) {
			idle := func(w *dst.World) { w.Sleep(time.Hour) }
			svc := h.Service("svc", idle)
			h.Host("db", idle)
			h.Final("count", func(*dst.World) error {
				if svc.Faulted("service.outage") && len(svc.Timeline().Of(Down).Intervals()) > 0 {
					outages++
				}
				if svc.Faulted("host.power-loss") {
					powerLosses++
				}
				return nil
			})
		}, nil)
		if res.Err != nil {
			t.Fatal(res.Err)
		}
	}
	if outages == 0 || powerLosses > 0 {
		t.Fatalf("over 5 seeds: %d with service.outage taking the service host down (want some), %d with host.power-loss hitting it (want none)", outages, powerLosses)
	}
}

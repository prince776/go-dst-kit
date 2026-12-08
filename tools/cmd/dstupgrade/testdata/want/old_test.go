package old

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dst/dstbugs"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/dsttest/check"
	"github.com/prince776/go-dst-kit/dsttest/shrink"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
	"github.com/prince776/go-dst-kit/sim"
)

var _ check.Options
var _ = dstbugs.Bug

// mk is a disk maker.
func mk(env sim.Env) device.Disk { return simdisk.New(env, simdisk.Options{}) }

var _ *simdisk.Disk

// node is the system's: its own Crash and Restart stay.
type node struct{}

func (node) Crash()   {}
func (node) Restart() {}

// fake is a service's fake, for the dst.Call operations.
type fake struct{}

func (fake) serve(ctx context.Context) (int, error) { return 1, nil }
func (fake) del() (int, error)                      { return 0, nil }

func serve(ctx context.Context, w *dst.World) {
	_, _ = dst.Call(w, ctx, "rpc.get", dst.Errors{}, func(ctx context.Context) (int, error) { return 1, nil })
	// The operation captures ctx: the parameter is named after it, so the
	// body picks up the operation's context through shadowing, unchanged.
	_, _ = dst.Call(w, ctx, "rpc.put", dst.Errors{}, func(ctx context.Context) (int, error) {
		return fake{}.serve(ctx)
	})
	// A named-function operation is reported, not rewritten.
	_, _ = dst.Call(w, ctx, "rpc.del", dst.Errors{}, fake{}.del)
	if dst.Buggify(w, "slow") {
		dst.Logf(w, "slow %d", 1)
	}
	if dst.Simulated(w) || dst.Simulated(dst.Current()) {
		var l dst.FileLocker
		_ = l
	}
	_ = dst.OnlyDevice[device.Disk](w)
	w.Exit(1)
	_ = 1 //dst:ok dst-current, context-watcher: the reason
	_ = 2 //dst:ok: Note: excused every rule
	_ = 3 //dst:ok: every rule, already
	var n node
	n.Crash()
	n.Restart()
}

func setup(h *dsttest.Harness) {
	var m *dsttest.Host = h.Host("a", func(w *dst.World) {}, dsttest.NeverCrash(), dsttest.RootDisk(mk), dsttest.Mount("/data", dsttest.Disk(mk)))
	var _ []dsttest.HostOption
	_ = h.Hosts()
	m.PowerOff()
	m.PowerOn()
	var s dsttest.Settings = h.Settings()
	_ = s
	if h.FaultOn("link.cut") && h.FaultSettings("link.cut").Rate > 0 {
		h.Logf("%s", h.FaultSummary("link.cut"))
	}
	var fh fault.Host
	fh.Pause()
	fh.Resume()
	var p fault.Process
	p.Restart()
	var env sim.Env
	_ = env.Elapsed()
	_ = fault.Uniform
	if errors.Is(nil, os.ErrDeadlineExceeded) {
		time.Sleep(0)
	}
}

func TestOld(t *testing.T) {
	o := dsttest.Options{Seeds: 10, Explore: dsttest.ExploreOptions{Runs: 50, By: []string{"markers", "states"}, Strike: 3}}
	o.Faults = fault.Enable(faults.PowerLossEffects()...)
	o.Faults = fault.Enable(faults.Network()...)
	o.Faults = dsttest.DefaultFaults()
	o.Explore.By = []string{"pairs"}
	o.Explore.Fresh = 2
	by := "markers"
	o.Explore.By = strings.Split(by, ",")
	if o.Explore.Runs > 10 {
		o.Explore.Runs = 10
	}
	rep := dsttest.Sweep(t, o, setup)
	var _ []dsttest.Stall = rep.Stalls
	for _, r := range rep.Results {
		_ = r.Settings
		for _, f := range r.Faults {
			_ = f.Summary
		}
	}
	_ = dsttest.Explore(t, o, setup)
	_ = shrink.Run(t, o, setup, dsttest.Path{}, 10)
}

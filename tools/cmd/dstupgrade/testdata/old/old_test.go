package old

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/check"
	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/device/simnet"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dstbugs"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/experimental/shrink"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/faults"
	"github.com/prince776/go-dst-kit/sim"
)

var _ check.Options
var _ = dstbugs.Bug

// mk is a disk maker.
func mk(env sim.Env) device.Disk { return simdisk.New(env, simdisk.Options{}) }

var _ *simdisk.FS

// node is the system's: its own Crash and Restart stay.
type node struct{}

func (node) Crash()   {}
func (node) Restart() {}

// fake is a service's fake, for the dst.Call operations.
type fake struct{}

func (fake) serve(ctx context.Context) (int, error) { return 1, nil }
func (fake) del() (int, error)                      { return 0, nil }

func serve(ctx context.Context, w *dst.World) {
	_, _ = dst.Call(ctx, w, "rpc.get", dst.Errors{}, func() (int, error) { return 1, nil })
	// The operation captures ctx: the parameter is named after it, so the
	// body picks up the operation's context through shadowing, unchanged.
	_, _ = dst.Call(ctx, w, "rpc.put", dst.Errors{}, func() (int, error) {
		return fake{}.serve(ctx)
	})
	// A named-function operation is reported, not rewritten.
	_, _ = dst.Call(ctx, w, "rpc.del", dst.Errors{}, fake{}.del)
	if w.Buggify("slow") {
		w.Logf("slow %d", 1)
	}
	if w.Simulated() || dst.Current().Simulated() {
		var l dst.Locker
		_ = l
	}
	_ = dst.Get[device.Disk](w)
	dst.Exit(w, 1)
	_ = 1 //dst:ok current, ctx-watcher: the reason
	_ = 2 //dst:ok Note: excused every rule
	_ = 3 //dst:ok: every rule, already
	var n node
	n.Crash()
	n.Restart()
}

func setup(h *dsttest.Harness) {
	var m *dsttest.Machine = h.Machine("a", func(w *dst.World) {}, dsttest.NeverCrash, dsttest.WithDisk(mk), dsttest.WithMount("/data", mk))
	var _ []dsttest.MachineOption
	_ = h.Machines()
	m.Crash()
	m.Restart()
	var s dsttest.Swarm = h.Swarm()
	_ = s
	if h.On("link.cut") && h.Rate("link.cut") > 0 {
		h.Logf("%s", h.Summary("link.cut"))
	}
	var fh fault.Host
	fh.Freeze()
	fh.Thaw()
	var p fault.Process
	p.Restart()
	var env sim.Env
	_ = env.Now()
	_ = fault.Span
	if errors.Is(nil, simnet.ErrTimeout) {
		time.Sleep(0)
	}
}

func TestOld(t *testing.T) {
	o := dsttest.Options{Seeds: 10, Explore: 50, ExploreBy: "markers,states", ExploreStrike: 3, StrictIdentity: true}
	o.Faults = fault.Enable(faults.Disk()...)
	o.Faults = fault.Enable(faults.Network...)
	o.Faults = dsttest.AllFaults
	o.ExploreBy = "pairs"
	o.ExploreFresh = 2
	by := "markers"
	o.ExploreBy = by
	o.StrictIdentity = false
	if o.Explore > 10 {
		o.Explore = 10
	}
	rep := dsttest.Sweep(o, setup)
	var _ []dsttest.Escape = rep.Escapes
	for _, r := range rep.Results {
		_ = r.Swarm
		for _, f := range r.Faults {
			_ = f.Settings
		}
	}
	_ = dsttest.Explore(o, setup)
	_ = shrink.Run(o, setup, dsttest.Path{}, 10)
}

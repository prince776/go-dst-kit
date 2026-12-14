// Package worldhook lets the World implementations (realworld, the
// simulator) construct a *dst.World without dst exporting a constructor
// that users could misuse. dst sets NewWorld in its init function.
package worldhook

import (
	"context"
	"time"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// Spec describes a World. A nil Sched means the real World.
type Spec struct {
	Sched   *sched.Scheduler
	Machine *sched.Machine
	Epoch   time.Time // simulated time zero
	FS      any       // a dst.FS, or nil
	Net     any       // a dst.Net, or nil
	// Resources is the run's resource registry (an
	// *internal/resourcetrack.Registry): a simulated World with one wraps
	// its FS and Net so every handle they make is tracked
	// (internal/resourcetrack). nil: no tracking.
	Resources any
	// Links is the run's I/O link log (an *internal/links.Log), made only
	// in a run that records its steps: a simulated World with one wraps
	// its FS and Net so the calls that returned after a wake name what
	// woke them. nil: no links.
	Links any
	// Devices are the World's named devices (dst.Device), by name.
	Devices map[string]any
	// Process is a real World's process name (dst.ProcessName); a
	// simulated World's is its machine's.
	Process string
	// Procs and CPUs are what a simulated World's GOMAXPROCS and NumCPU
	// report (0: 1, and at least Procs).
	Procs, CPUs int
	// OSNet says Net is the operating system's network (the real World's
	// default): helpers may then call the net and net/http packages
	// directly. False for a simulated network or a user's own
	// (realworld.Options.Net), which every helper must go through.
	OSNet bool
}

// OSNet reports whether w's (a *dst.World's) network is the operating
// system's (Spec.OSNet). dst sets it in its init function.
var OSNet func(w any) bool

// NewWorld returns a *dst.World (as any, to avoid an import cycle).
var NewWorld func(Spec) any

// RealDefault returns dst's default real World (a *dst.World): the one
// dst.Current returns outside a simulation, with the os filesystem and
// network, whatever the program links; realworld.Default returns it.
// dst sets it in its init function.
var RealDefault func() any

// OSFS returns dst's os filesystem (a dst.FS), rooted at dir ("" for no
// root), and OSNetwork its os network (a dst.Net): realworld.New's. dst
// sets them in its init function.
var (
	OSFS      func(dir string) any
	OSNetwork func() any
)

// CwdFS wraps a simulated process's filesystem (a dst.FS, as any) with a
// working directory of its own that starts at start ("" for the
// filesystem's root), so relative names the process's FS calls take
// resolve against it (dst.Chdir). The result implements
// interface{ ResetCwd() }, which the process's launcher calls at every
// boot: a restarted process is relaunched in its start directory. dst
// sets it in its init function.
var CwdFS func(fsys any, start string) any

// AfterDoneSync is dst's AfterDone with f run synchronously by whoever
// ends a simulated context (the library's own network and HTTP plumbing,
// which must react within the same step); dst.AfterDone runs f in its
// own goroutine, as context.AfterFunc does. dst sets it in its init
// function.
var AfterDoneSync func(ctx context.Context, f func()) (stop func() bool)

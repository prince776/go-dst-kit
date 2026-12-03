// Package devicehook lets the simulation (internal/simworld) reach what
// simdisk keeps unexported: its mux, to build a host's tree over several
// disks, and its release, to empty a disk once a run's result is
// complete. simdisk sets the vars when it is linked in, and uses nothing
// else of this package ([public-face]).
package devicehook

import (
	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/sim"
)

// NewMux mounts each disk at its directory (dirs[i] for mounts[i]) in
// root's tree. Set by simdisk's init.
var NewMux func(env sim.Env, root device.Disk, dirs []string, mounts []device.Disk) dst.FS

// ReleaseDisk empties d if it is a simdisk (its trees, pending
// operations, locks and handles' table): the run is over, and a parked
// goroutine that still holds the disk never uses it again. Set by
// simdisk's init.
var ReleaseDisk func(d any)

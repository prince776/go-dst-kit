// Package devicehook lets the simulation (internal/simworld) reach what
// the built-in devices keep unexported: simdisk's mux, to build a host's
// tree over several disks, and simdisk's and simnet's releases, to empty
// a device once a run's result is complete. Each device sets its vars
// when it is linked in, and uses nothing else of this package
// ([public-face]).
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

// ReleaseNet empties d if it is a simnet (its connections' unread and
// in-flight data, its sockets' datagrams, its tables): the run is over,
// and a parked goroutine that still holds a connection never uses it
// again. Set by simnet's init.
var ReleaseNet func(d any)

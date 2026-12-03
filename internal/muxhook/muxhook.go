// Package muxhook lets the simulation (internal/simworld) build a host's
// tree over several disks with simdisk's mux, which isn't public API:
// simdisk sets New when it is linked in.
package muxhook

import (
	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/sim"
)

// New mounts each disk at its directory (dirs[i] for mounts[i]) in root's
// tree. Set by simdisk's init.
var New func(env sim.Env, root device.Disk, dirs []string, mounts []device.Disk) dst.FS

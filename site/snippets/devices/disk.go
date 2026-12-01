// Package devices holds the "Your own filesystem or network" guide's
// samples.
package devices

import (
	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/realworld"
	"github.com/prince776/go-dst-kit/sim"
)

func production(companyFS dst.FS, myNet dst.Net) *dst.World {
	// #region production
	w := realworld.New(realworld.Options{FS: companyFS, Net: myNet})
	// #endregion production
	return w
}

// #region quota
// quota is a disk with a size limit, on top of another.
type quota struct {
	device.Disk
	limit int64
}

func withQuota(d device.Disk, limit int64) device.Disk { return quota{d, limit} }

// Unwrap keeps what the wrapped disk can do (file locks, hard links,
// fdatasync): the dst helpers and the faults find it through Unwrap.
func (q quota) Unwrap() dst.FS { return q.Disk }

// #endregion quota

// #region skeleton
// FS is a simulated disk of your own. Beyond dst.FS (embedded here, so
// the skeleton compiles), a disk answers three lifecycle calls:
type FS struct {
	dst.FS
	env sim.Env
}

func New(env sim.Env) *FS { return &FS{env: env} }

func (f *FS) Crash()               {} // the host lost power: keep only what your rules made durable
func (f *FS) ProcessGone(p string) {} // a process died, its host didn't: release its handles and locks
func (f *FS) StopFaults()          {} // the fault phase ended: inject nothing more

var _ device.Disk = (*FS)(nil)

// #endregion skeleton

var _ = production

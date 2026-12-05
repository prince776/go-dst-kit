package simdisk_test

import (
	"time"

	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// testOpts are a test disk's simdisk.Options plus the faults it injects
// (package faults' disk ones), as the rates they used to be options of:
// each per-call fault at exactly its rate in every run (the swarm never
// turns it off), and UnorderedDirs the disk.dirs-unordered property.
type testOpts struct {
	Ordered        bool
	SyncLatency    time.Duration
	NoDurability   bool
	PageSize       int
	EIOLatency     time.Duration
	NoSpaceLatency time.Duration

	TornWriteProb, IOCrashProb, HoleProb                       float64
	TornBytesProb                                              float64 // disk.torn-bytes
	StrictFsync                                                bool    // disk.fsync-strict
	WritebackProb                                              float64 // disk.data-writeback
	UnorderedDirs                                              bool
	SyncErrProb, WriteErrProb, ReadErrProb                     float64
	MetaErrProb, MetaNoSpaceProb, DirSyncErrProb, CloseErrProb float64
}

func (o testOpts) disk() simdisk.Options {
	return simdisk.Options{Ordered: o.Ordered, SyncLatency: o.SyncLatency, NoDurability: o.NoDurability, PageSize: o.PageSize,
		EIOLatency: o.EIOLatency, NoSpaceLatency: o.NoSpaceLatency}
}

// rates are o's per-call faults and their rates.
func (o testOpts) rates() map[*fault.CallFault]float64 {
	return map[*fault.CallFault]float64{
		faults.DiskTorn(): o.TornWriteProb, faults.DiskTornBytes(): o.TornBytesProb, faults.DiskPowerLossInIO(): o.IOCrashProb, faults.DiskHoles(): o.HoleProb, faults.DiskDataWriteback(): o.WritebackProb,
		faults.DiskErrorsFsync(): o.SyncErrProb, faults.DiskErrorsWrite(): o.WriteErrProb, faults.DiskErrorsRead(): o.ReadErrProb,
		faults.DiskErrorsMeta(): o.MetaErrProb, faults.DiskErrorsNoSpace(): o.MetaNoSpaceProb,
		faults.DiskErrorsDirFsync(): o.DirSyncErrProb, faults.DiskErrorsClose(): o.CloseErrProb,
	}
}

// mix is the faults of every opts (a simulation has one Mix: a fault on
// in any of them is on, at the highest rate).
func mix(opts ...testOpts) fault.Mix {
	var m fault.Mix
	rate := map[*fault.CallFault]float64{}
	dirs, strict := false, false
	for _, o := range opts {
		for f, p := range o.rates() {
			rate[f] = max(rate[f], p)
		}
		dirs = dirs || o.UnorderedDirs
		strict = strict || o.StrictFsync
	}
	for _, f := range faults.All() {
		c, ok := f.(*fault.CallFault)
		if !ok || rate[c] <= 0 {
			continue
		}
		m = m.Enable(c.Name()).Set(c.Name(), fault.Chance(rate[c], rate[c]), fault.OffShare(0))
	}
	if dirs {
		m = m.Enable(faults.DiskDirsUnordered().Name()).Set(faults.DiskDirsUnordered().Name(), fault.Chance(1, 1), fault.OffShare(0))
	}
	if strict {
		m = m.Enable(faults.DiskFsyncStrict().Name()).Set(faults.DiskFsyncStrict().Name(), fault.Chance(1, 1), fault.OffShare(0))
	}
	return m
}

// newSim is a simulation whose disks have the faults of opts.
func newSim(seed uint64, opts ...testOpts) *simworld.Sim {
	return simworld.New(simworld.Options{Seed: seed, Faults: mix(opts...)})
}

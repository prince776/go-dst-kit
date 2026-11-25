// Package platform defines the only ways a simulatable component may touch
// the outside world: files, the network, the clock and randomness.
//
// A component written against these interfaces, with no goroutines and no
// direct use of time, os, net or math/rand, is deterministic: given the same
// sequence of inputs and the same platform behaviour, it does the same
// thing. In production you wire it to package osplatform. In tests you wire
// it to the simulator (packages sim, simfs, simnet), which decides every
// timing, failure and random number from one seed.
//
// The interfaces are deliberately small. The ones that matter most are the
// durability rules of FS, which the simulator enforces adversarially (see
// FS).
//
// Children: FS, File, Transport, Clock, Rand
package platform

import "time"

// FS is a flat directory of append-only files with explicit durability.
//
// Its contract follows POSIX, which simfs models adversarially:
//   - A write is durable only after File.Sync on that file.
//   - A create, rename or remove is durable only after SyncDir.
//   - On a crash, any non-durable suffix of operations may be lost, and the
//     last lost append may be torn (a prefix of it survives).
//   - Rename is atomic: after a crash, a name refers to either its old or
//     its new file, never to a mix.
//
// Names are plain file names (no directories).
//
// Assumes:
//   - The real filesystem gives at least these guarantees when fsync and
//     directory fsync are used (true of ext4, xfs and APFS for the
//     operations used here).
type FS interface {
	// Create creates name, or truncates it if it exists, and opens it for
	// appending.
	Create(name string) (File, error)
	// OpenAppend opens an existing file for appending. It fails with an
	// error satisfying errors.Is(err, fs.ErrNotExist) if name doesn't exist.
	OpenAppend(name string) (File, error)
	// ReadFile returns the current contents of name, including writes that
	// are not yet durable.
	ReadFile(name string) ([]byte, error)
	// Exists reports whether name currently exists.
	Exists(name string) bool
	// Rename atomically replaces newname with oldname.
	Rename(oldname, newname string) error
	// Remove deletes name.
	Remove(name string) error
	// SyncDir makes all preceding Create, Rename and Remove calls durable.
	SyncDir() error
}

// File is an open, append-only file.
type File interface {
	// Write appends p to the end of the file.
	Write(p []byte) (int, error)
	// Truncate shrinks the file to size bytes.
	Truncate(size int64) error
	// Sync makes all preceding writes and truncates on this file durable.
	Sync() error
	// Close releases the file. It does not imply Sync.
	Close() error
}

// Transport sends opaque messages to peers, best effort.
//
// Send must not block and must not retain p after it returns. Delivery may
// be delayed, reordered, duplicated or dropped. The receiving side is wired
// by the driver, which hands incoming payloads to the component.
type Transport interface {
	Send(to uint64, p []byte)
}

// Clock reports the current time. A simulatable component reads time only
// through a Clock, and it never waits: time passing is an input (a Tick
// call from the driver), not something the component sleeps for.
type Clock interface {
	Now() time.Time
}

// Rand is the randomness a component may use. A simulator supplies a seeded
// implementation, so random choices replay.
type Rand interface {
	// Intn returns a uniformly distributed int in [0, n). It panics if n <= 0.
	Intn(n int) int
	// Uint64 returns a uniformly distributed uint64.
	Uint64() uint64
}

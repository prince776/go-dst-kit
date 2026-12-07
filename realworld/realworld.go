// Package realworld provides the production World: real goroutines, the
// real clock, real randomness, the operating system's files and network.
// Every operation is the plain Go one, so code written against a
// *dst.World runs in production with negligible overhead.
//
// Verified:
//   - [real-is-plain-go] Every World operation behaves as the plain Go
//     operation it replaces (the contract suite passes).
//   - [create-like-os] Concurrent creates of one file or directory
//     (OpenFile with O_CREATE, LockFile, MkdirAll) succeed as the os
//     package's do: the FS is the os package's (os.Root's openat(2)
//     failed them on macOS, and its MkdirAll before Go 1.25.7).
//   - [fs-is-os] With no Dir, every name reaches the os package exactly as
//     the program gave it: absolute, relative to the working directory,
//     or climbing out of it with "..", with os's results and errors and
//     the *os.File itself. With a Dir, names are relative to it and
//     checked as a simulated disk checks them, so both reject the same
//     names.
//   - [devices-plug-in] Options.FS and Options.Net, if set, are the
//     World's filesystem and network, exactly: every w.FS() and w.Net()
//     call reaches them and nothing else, and nothing of the os or net
//     packages is used for them. Nil, they are the os package's and the
//     net package's, as with no Options at all; Dir with FS panics.
//   - [default-is-one] Default returns one World every time, from any
//     goroutine: New(Options{}) (the os filesystem, no root), and the
//     World dst.Current gives a goroutine no simulated World started, so
//     its filesystem and network work there too. It allocates nothing.
//
// Depends on: dst
package realworld

import (
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/worldhook"
)

// Options configure the real World.
type Options struct {
	// Dir, if set, roots the World's filesystem there: w.FS() names are
	// relative to it, and absolute names and names that climb out of it
	// ("..") are rejected, as a simulated disk rejects them (tests and
	// examples use this). The check is lexical: a symbolic link inside
	// Dir can still lead outside it. Like a simulated World's, the
	// filesystem has a working directory of the World's own (dst.Chdir),
	// started at the root — where the production filesystem's is the
	// process's, as os's is.
	//
	// Empty, the production default, means no root at all: w.FS() is the
	// os package, and every name reaches it as the program gave it.
	Dir string
	// FS, if set, is the World's filesystem instead of the os package's:
	// an in-memory one, a wrapper adding encryption or metrics, a remote
	// store. Every w.FS() call reaches it unchanged. Dir roots only the
	// os filesystem, so setting both is a mistake: New panics.
	FS dst.FS
	// Net, if set, is the World's network instead of the net package's:
	// a proxy, a test transport, an overlay. Every w.Net() call reaches it
	// unchanged.
	Net dst.Net
	// Devices are the World's named devices (dst.Device): the production
	// ones a simulation gives its hosts as fakes ("hsm-a": the HSM's
	// client). Each is returned as it is given.
	Devices Named
	// Process names the program for dst.ProcessName (a log handler's
	// "process" attribute: dstslog). Empty by default.
	Process string
}

// Named are devices by name (Options.Devices).
type Named map[string]any

// New returns a real World. It panics if opts sets both Dir and FS.
func New(opts Options) *dst.World {
	fsys := opts.FS
	if fsys == nil {
		fsys = worldhook.OSFS(opts.Dir).(dst.FS)
	} else if opts.Dir != "" {
		panic("realworld: Options.Dir roots the os filesystem; it can't apply to Options.FS")
	}
	network := opts.Net
	if network == nil {
		network = worldhook.OSNetwork().(dst.Net)
	}
	return worldhook.NewWorld(worldhook.Spec{FS: fsys, Net: network, OSNet: opts.Net == nil, Devices: opts.Devices, Process: opts.Process}).(*dst.World)
}

// Default returns the process's real World: what New(Options{}) makes,
// made once by package dst, so its filesystem is the os package's with
// no root. It is the World dst.Current and dst.Or(nil) return to a
// goroutine no simulated World started, also in a program that never
// links this package.
//
// It is for an entry point, where the real World is meant. Code given a
// World that may be nil (a library's Config field) falls back with
// dst.Or instead, which is this World in production and the process's
// inside a simulation (reported as a warning), where falling back to
// Default would silently run the real World:
//
//	func (c *Config) world() *dst.World { return dst.Or(c.World) }
func Default() *dst.World { return def }

// def is Default's World: dst's, which is initialized before this
// package.
var def = worldhook.RealDefault().(*dst.World)

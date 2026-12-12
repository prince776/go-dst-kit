package corpus

import (
	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/racecorpus/racedev"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// capCases (stage 7, [race-device-package]): a device's own capability,
// a method the program reaches through dst.As, which no marker wraps. Its
// frames are device code by their type (a run's device type: the disk's,
// or a handle's it handed out), so:
//
//   - cap/state-safe: one task writes a file (the device counts it),
//     another reads the count through the capability: both accesses the
//     device's own state, a device pair, quiet (without the package rule,
//     a false alarm: the capability's read looked like the program's);
//   - cap/peek-racy: the capability writes the caller's buffer while
//     another task reads it: the device against the program, caught;
//   - cap/file-state-safe, cap/file-peek-racy: the same through a
//     capability of the file handle the disk handed out (dst.As on the
//     World's file).
//
// Each over the built-in disk and a user-written one.
func capCases() []corpusCase {
	capOn := func(base baseDisk) func(m *simworld.MachineOptions) {
		return func(m *simworld.MachineOptions) {
			m.NewDisk = func(env *devenv.Env, mount string) device.Disk { return &racedev.CapDisk{Disk: base(env)} }
		}
	}
	type writes interface{ Writes() int }
	type peek interface{ Peek(p []byte) }
	state := func(w *dst.World) {
		c, ok := dst.As[writes](w.FS())
		if !ok {
			panic("corpus: no Writes capability through dst.As")
		}
		f := corpusFile(w, "")
		wait2(w, func() { f.Write([]byte("x")) }, func() { use(c.Writes()) })
		f.Close()
	}
	peekRacy := func(w *dst.World) {
		c, ok := dst.As[peek](w.FS())
		if !ok {
			panic("corpus: no Peek capability through dst.As")
		}
		buf := make([]byte, 4)
		wait2(w, func() { c.Peek(buf) }, func() { use(buf[0]) })
	}
	type filePeek interface{ PeekFile(p []byte) }
	fileState := func(w *dst.World) {
		f := corpusFile(w, "")
		c, ok := dst.As[writes](f)
		if !ok {
			panic("corpus: no Writes capability on the file through dst.As")
		}
		wait2(w, func() { f.Write([]byte("x")) }, func() { use(c.Writes()) })
		f.Close()
	}
	filePeekRacy := func(w *dst.World) {
		f := corpusFile(w, "")
		c, ok := dst.As[filePeek](f)
		if !ok {
			panic("corpus: no PeekFile capability on the file through dst.As")
		}
		buf := make([]byte, 4)
		wait2(w, func() { c.PeekFile(buf) }, func() { use(buf[0]) })
		f.Close()
	}
	var out []corpusCase
	for _, d := range []struct {
		name string
		base baseDisk
	}{{"builtin", builtinDisk}, {"user", userDisk}} {
		out = append(out,
			corpusCase{name: "cap/state-safe-on-" + d.name, kind: "2b", mo: capOn(d.base), prog: state},
			corpusCase{name: "cap/peek-racy-on-" + d.name, kind: "2b", racy: true, mo: capOn(d.base), planted: deviceVsProgramStd, prog: peekRacy},
			corpusCase{name: "cap/file-state-safe-on-" + d.name, kind: "2b", mo: capOn(d.base), prog: fileState},
			corpusCase{name: "cap/file-peek-racy-on-" + d.name, kind: "2b", racy: true, mo: capOn(d.base), planted: deviceVsProgramStd, prog: filePeekRacy},
		)
	}
	return out
}

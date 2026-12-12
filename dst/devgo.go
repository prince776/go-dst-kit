package dst

import "github.com/prince776/go-dst-kit/internal/devmark"

// devGoBody is fn as the body of a goroutine w starts (World.Go,
// AfterFunc, AfterDone), under race detection only (DESIGN-RACE §4.6):
// a device goroutine's (devmark.Go) when w is a device's World (a machine
// of the simulation's own: a host's devices, the network fabric) or the
// starter is inside a device call; else fn itself. The callers call it
// only with race detection on: off, the goroutine runs fn, main's path.
func devGoBody(w *World, fn func()) func() {
	if w.s == nil || !(w.m != nil && w.m.Internal || w.s.DevInside()) {
		return fn
	}
	return devmark.Body(fn)
}

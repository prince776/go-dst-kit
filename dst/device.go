package dst

import (
	"fmt"
	"maps"
	"slices"
)

// Device returns the World's device named name as a T (it, or what it
// wraps: As): a hardware security module, a second disk, a GPU, a
// sensor. In a simulation a test gives a host its devices
// (dsttest.Device), and a fault can target one alone; in production,
// realworld.Options.Devices. A simulated World also has its host's root
// disk as "root" and the run's network as "net", each as the test's
// factory returned it (a test's handle on them: code under test uses
// w.FS() and w.Net(), which a real World has too). It panics if the World has no device named
// name, or it isn't a T.
//
// Verified:
//   - [devices-by-name] Device finds a World's device by name, as a T or
//     through its Unwrap chain; Devices lists every T in name order;
//     OnlyDevice returns the only one; each panics, naming what it wanted,
//     when there is none (or, OnlyDevice, more than one) or it isn't a T,
//     where LookupDevice reports false. A host's processes see the same
//     devices. In a simulation a fault chooses one by its name alone
//     (fault.Devices[T]("hsm-a")), on a host or a service host;
//     fault.DevicesAtRest also while its host is down or its service in
//     an outage. In a simulation "root" is the host's own root disk and
//     "net" the run's network, in every World of the run (the harness's
//     too), as their factories returned them and through what they wrap;
//     a host can't be given a device of either name; and a fault chooses
//     the network at a host as "HOST/net", the root disk as "HOST/disk".
func Device[T any](w *World, name string) T {
	v, ok := w.devices[name]
	if !ok {
		panic(fmt.Sprintf("dst: no device %q (devices: %v)", name, slices.Sorted(maps.Keys(w.devices))))
	}
	t, ok := As[T](v)
	if !ok {
		panic(fmt.Sprintf("dst: device %q is a %T, not a %T", name, v, *new(T)))
	}
	return t
}

// LookupDevice is Device without the panic: ok is false if the World has
// no device named name, or it isn't a T. Production code that may run
// without a device (a realworld.Named that lacks it) asks this way.
func LookupDevice[T any](w *World, name string) (t T, ok bool) {
	v, found := w.devices[name]
	if !found {
		return t, false
	}
	return As[T](v)
}

// Devices returns every device of the World that is a T, in name order.
func Devices[T any](w *World) []T {
	var out []T
	for _, name := range slices.Sorted(maps.Keys(w.devices)) {
		if t, ok := As[T](w.devices[name]); ok {
			out = append(out, t)
		}
	}
	return out
}

// OnlyDevice returns the World's only device that is a T. It panics if
// there is none, or more than one.
func OnlyDevice[T any](w *World) T {
	all := Devices[T](w)
	if len(all) != 1 {
		panic(fmt.Sprintf("dst: OnlyDevice wants exactly one device that is a %T; the World has %d", *new(T), len(all)))
	}
	return all[0]
}

package simworld

import (
	"reflect"
	"slices"
	"sort"

	"github.com/prince776/go-dst-kit/dst"
)

// DevicePkgs is the package paths of the run's devices, for race
// detection's filter ([race-device-package]): each host's disks and named
// devices and the network, every layer a device wraps (Unwrap) included,
// sorted. Call it before Release. Built-in and user-written devices are
// listed alike; a value whose type has no package (an unnamed type) adds
// none.
func (s *Sim) DevicePkgs() []string {
	seen := map[string]bool{}
	add := func(v any) {
		for range 64 { // a cycle can't hang it
			if v == nil {
				return
			}
			t := reflect.TypeOf(v)
			for t.Kind() == reflect.Pointer {
				t = t.Elem()
			}
			if p := t.PkgPath(); p != "" {
				seen[p] = true
			}
			switch u := v.(type) { // as dst.As unwraps
			case dst.Unwrapper:
				v = u.Unwrap()
			case interface{ Unwrap() dst.FS }:
				v = u.Unwrap()
			default:
				return
			}
		}
	}
	add(s.Net)
	for _, m := range s.order {
		for _, d := range m.Disks {
			add(d)
		}
		for _, v := range m.devices {
			add(v)
		}
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return slices.Clip(out)
}

package simworld

import (
	"slices"
	"sort"

	"github.com/prince776/go-dst-kit/internal/devtypes"
)

// DeviceTypes is the run's device types, for race detection's filter
// ([race-device-package]): each host's disks and named devices and the
// network, every handle a device handed out through the World layer and
// every resource a fake behind dst.Call registered with dst.Opened (as
// the scheduler recorded them, RaceNoteDevice), and the types each wraps (every layer of its Unwrap chain, as
// dst.As unwraps, and its embedded fields', recursively), each as
// "package/path.Name" (no pointer, no type arguments), sorted. Call it
// before Release. Built-in and user-written devices are listed alike; an
// unnamed type adds none.
func (s *Sim) DeviceTypes() []string {
	seen := map[string]bool{}
	devtypes.Add(seen, s.Net)
	for _, n := range s.S.RaceDeviceTypes() { // the handles devices handed out, fakes' Opened resources
		seen[n] = true
	}
	for _, m := range s.order {
		for _, d := range m.Disks {
			devtypes.Add(seen, d)
		}
		for _, v := range m.devices {
			devtypes.Add(seen, v)
		}
	}
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return slices.Clip(out)
}

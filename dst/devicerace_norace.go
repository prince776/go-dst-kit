//go:build !race

package dst

// DeviceReads and DeviceWrote do nothing without -race: see
// devicerace_race.go.
func DeviceReads(p []byte) {}
func DeviceWrote(p []byte) {}

//go:build !race

package dst

// raceWrapFS and raceWrapNet: no wrapping without -race (kitdev_race.go).
func raceWrapFS(w *World, f FS) FS    { return f }
func raceWrapNet(w *World, n Net) Net { return n }

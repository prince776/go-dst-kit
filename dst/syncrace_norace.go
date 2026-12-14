//go:build !race

package dst

import "unsafe"

// raceReadWord and raceWriteWord: nothing without -race (syncrace_race.go).
func raceReadWord(p unsafe.Pointer)  {}
func raceWriteWord(p unsafe.Pointer) {}

//go:build !race

package dst

import "github.com/prince776/go-dst-kit/internal/sched"

// Nothing without -race (trackrace_race.go): the race path that calls
// these never runs.

func raceReadDone(s *sched.Scheduler, p []byte, n int, err error, ioSync bool) {}
func raceWriteDone(p []byte, n int)                                            {}

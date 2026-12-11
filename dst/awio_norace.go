//go:build !race

package dst

import "github.com/prince776/go-dst-kit/internal/sched"

// Nothing without -race (awio_race.go).

func awReadDone(s *sched.Scheduler, p []byte, n int, err error, io bool) {}
func awWriteDone(p []byte, n int)                                        {}

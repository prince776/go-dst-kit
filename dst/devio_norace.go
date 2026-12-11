//go:build !race

package dst

import "github.com/prince776/go-dst-kit/internal/sched"

// Design D's buffer hand-off without -race: the copies (devio_race.go).

func devCopyIn(p []byte) []byte { kb := make([]byte, len(p)); copy(kb, p); return kb }

func devCopyOut(s *sched.Scheduler, p, kb []byte, acquire bool) { copy(p, kb) }

func devIOWrite(s *sched.Scheduler) {}

func devReadDone(p []byte) {}

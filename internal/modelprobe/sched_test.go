package modelprobe

// Not copied to main when recording: main has no race switch.

import (
	"errors"

	"github.com/prince776/go-dst-kit/internal/sched"
)

func init() {
	if raceEnv != sched.RaceEnv {
		panic("modelprobe: raceEnv is not sched.RaceEnv")
	}
	childCheck = func() error {
		if raceBuild && !sched.RaceSim() {
			return errors.New("off, in a -race build with " + raceEnv + "=1")
		}
		return nil
	}
}

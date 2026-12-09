//go:build race

package execution

import "runtime"

// raceErrors is how many data races the race detector has reported in
// this process.
func raceErrors() int { return runtime.RaceErrors() }

const raceBuild = true

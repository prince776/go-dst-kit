//go:build !race

package execution

// raceErrors is how many data races the race detector has reported in
// this process: none without it.
func raceErrors() int { return 0 }

const raceBuild = false

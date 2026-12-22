//go:build race

package outcomes

// raceBuild: the race detector slows a run some twenty times, and has
// nothing to find here that fewer programs don't show.
const raceBuild = true

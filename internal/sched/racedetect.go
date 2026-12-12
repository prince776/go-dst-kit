package sched

// Race detection under simulation (racedetect_race.go; DESIGN-RACE §4.1,
// §4.2): with the switch on, in a -race build, the kit's own
// synchronisation is hidden from the race detector and the program's real
// happens-before edges are added back, so the detector reports the
// program's data races as it would on the real program.
//
// Verified:
//   - [race-program-edges] With race detection on, a simulated program's
//     race is reported in every seed when Go's memory model leaves its two
//     accesses unordered, and never when one of Go's edges orders them:
//     goroutine spawn; channel send, receive and close, buffered and
//     unbuffered, and select; Mutex, RWMutex, Once, WaitGroup, Cond; a
//     context's cancel seen by Done and Err; a timer's arming before its
//     AfterFunc; an atomic store seen by a load. The kit's hand-offs of
//     the baton add no edge between two goroutines.

// RaceEnv is the environment variable that turns race detection under
// simulation on for a process (RaceSim): set to "1" by dsttest for the
// worker processes serving a test with Options.Race or -dst.race, read
// once as the process starts, and only in a -race build. It is the
// kit's own hand-off between processes, not a user setting.
const RaceEnv = "DST_EXECUTION_RACE"

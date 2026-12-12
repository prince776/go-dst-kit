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
//   - [race-timer-chan-edge] With race detection on, a timer's or
//     ticker's arming (NewTimer, NewTicker, Reset; After and Tick)
//     happens before the receive of a value it sends on its channel
//     (plain, select or TryRecv), as Go's resetTimer release reaches the
//     receive through the timer's run and its send: the value carries
//     the timer's token from the loop's send, and the loop itself never
//     acquires it (rule L). A write after the arming still races with
//     the receive; a dropped tick and a Stop's drain carry no edge.
//     Not copied: Go's per-P timer context, which also orders a timer's
//     receiver after every other timer that P ran before.
//   - [race-device-timer] A device's own timer (sim.Env.After) runs, with
//     race detection on, ordered after its arming and before nothing:
//     its writes race with the program's later reads and with what every
//     other task did before it fired, never with what the arming
//     goroutine did before arming it; and its own sync is seen, as an
//     AfterFunc callback's (a device's lock it takes orders it before
//     the device's later calls that take that lock); for a built-in and
//     a user-written device alike. Without race detection a device's
//     timer is a plain scheduler timer on the loop.
//   - [race-loop-locks] With race detection on, the run's loop (a
//     callback between steps) taking and releasing a program's dst.Mutex
//     or dst.RWMutex never breaks Go's order between two tasks' critical
//     sections under it: the loop acquires no task's clock and its
//     release merges into the lock's instead of replacing it. A device
//     timer's fire goroutine, which passes for the loop for scheduling
//     only, takes and releases such a lock as Go does (RaceLoop is false
//     on it).

// RaceEnv is the environment variable that turns race detection under
// simulation on for a process (RaceSim): set to "1" by dsttest for the
// worker processes serving a test with Options.Race or -dst.race, read
// once as the process starts, and only in a -race build. It is the
// kit's own hand-off between processes, not a user setting.
const RaceEnv = "DST_EXECUTION_RACE"

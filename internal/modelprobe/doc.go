// Package modelprobe holds the probes that race detection leaves the
// kit's execution model as it was: what a seed runs, what a program can
// observe, and the stacks it is shown are main's. Each probe prints what it
// measures, and its test compares that with the output recorded on main
// before race detection was built (testdata/*.golden, main 5091f3a).
//
// The probes run in every build: without -race (the race code compiled
// away), and under -race both with race detection off (this process) and
// on (a child process with the switch, sched.RaceEnv). Race detection is
// opt-in, so a program can't tell the kit from main with it off; with it
// on, the run is the same run.
//
// To re-record a golden, run the test on main's code with -probe.record
// (copy this package and the devices it uses, internal/racecorpus, into a
// worktree of main): the goldens are main's by definition, never the
// branch's.
//
// Verified:
//   - [race-steps-same] Every step of 9 device-heavy runs (the built-in
//     devices, a user's disk and network, a user's disk that flushes from
//     a goroutine of its own; 3 seeds each) is main's: each step record
//     (hash, time, task, sites, streams, wakes, the object it waited on)
//     hashed, with the step count, the fingerprint and the pair count,
//     equal to main's recorded ones, with race detection off and on.
//   - [race-behaviour-same] What a program observes is main's: the types
//     the World hands out and what type assertions and the dst helpers
//     find on them, io.Copy through a connection, a device's panic and
//     misuse stacks (as function chains), a stall warning, where
//     -dst.breakat stops, and the goroutines a run leaves parked and
//     Release frees.
//   - [race-stacks-same] The stacks a failure shows are main's, function
//     by function and file by file: a panic in a device's timer, in a
//     fault's act and in a device's crash hook, and the goroutine dump of
//     parked tasks (a Mutex, a channel receive, a Sleep).
package modelprobe

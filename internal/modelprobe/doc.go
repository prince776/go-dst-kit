// Package modelprobe holds the probes that race detection leaves the
// kit's execution model as it was: what a seed runs, what a program can
// observe, and the stacks it is shown are main's. Each probe prints what it
// measures, and its test compares that with the output recorded on main
// before race detection was built (testdata/*.golden, main d7b71c4).
//
// The output is the same on every Go version, so one golden serves CI's
// lanes: a closure is named by its enclosing function (normFunc; Go
// numbers closures, and names inlined ones, differently by version), and
// a step's sites by function and line (none for the standard library's,
// whose lines move between versions), not by their hashed names. The
// comparison is still on one toolchain: main's output on it against the
// branch's.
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
//     Release frees. With race detection on, every handle the World
//     hands out is the World layer's wrapper (race detection's one
//     visible difference, by type: DESIGN-RACE §9, limit 6), so the
//     probe takes the types, the concrete-type assertion and the raw
//     assertions of kit-only socket methods (behind dst.As on the
//     wrapper, as with tracking on) on the handle under it, and sets
//     aside one marker and one layer frame in each device stack.
//   - [race-stacks-same] The stacks a failure shows are main's, function
//     by function and file by file: a panic in a device's timer, in a
//     fault's act and in a device's crash hook, and the goroutine dump of
//     parked tasks (a Mutex, a channel receive, a Sleep). With race
//     detection on, the parked tasks' stacks have no marker frame
//     (internal/devmark), the fault's, the hook's and the device timer's
//     only theirs, set aside before comparing, and the device timer's
//     runs on a goroutine of its own: its goroutine frames are its fire
//     goroutine's (exactly), in place of the loop's.
//   - [race-device-paths-same] The stack shown on every path by which the
//     kit calls into a device (construction and attach, lifecycle hooks,
//     a fault's Choose, Inject and Undo, the harness's network calls,
//     Latency, StopFaults, Describe, Timeline, OpenFiles, Release) or
//     starts a goroutine (World.Go, AfterFunc and AfterDone on a device's
//     World, from inside a device call, and the program's own) is main's,
//     for a user-written disk and network wrapping the built-in ones, a
//     named device and a fault of the test's own. With race detection on
//     it is main's plus marker frames, exactly one per device call the
//     path is inside and one for a device goroutine's body, and none on
//     the program's code or a named device's.
//   - [race-wrapper-paths-same] The stack a device is shown on every path
//     by which the program reaches it through the World (the FS's, a
//     file's, a listener's, a conn's and a packet conn's methods, a
//     file's ReadFrom and WriteTo and the program's reader and writer
//     they call, and the dst helpers that find a capability, WalkDir's
//     callback included), with resource tracking off and on, is main's,
//     for a user-written disk and network wrapping the built-in ones.
//     With race detection on it is main's plus marker frames, one per
//     device call and one Prog for the program called back from one,
//     and the World layer's frames: one per wrapper method the call goes
//     through (main's too with tracking on), the shim's, and none on a
//     helper's path past a wrapper.
package modelprobe

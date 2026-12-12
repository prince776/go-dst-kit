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
//   - [race-afterdone-edge] With race detection on, a dst.AfterDone
//     callback happens after its registration (and after every
//     registration on the context made before the cancel) and after the
//     canceller up to the cancel, as context.AfterFunc's in Go; a write
//     after the registration, or by the canceller after the cancel (a
//     later registration on the context too), still races with it.
//   - [race-wg-add-wait] With race detection on, a WaitGroup's Add from 0
//     unordered with a Wait that blocks is reported, as Go reports it on
//     the sema word (sync/waitgroup.go); an Add ordered before the Wait
//     isn't.
//   - [race-chan-close-send] With race detection on, a channel's close
//     unordered with a send (plain, TrySend or a select's send arm it
//     polls) is reported, as Go reports it on the channel's own word
//     (runtime/chan.go raceaddr); a send ordered before the close isn't.
//   - [race-zero-size-slots] With race detection on, a buffered channel
//     of a zero-size element keeps one sync object for every slot, as Go's
//     racenotify does: each send and receive is ordered after every
//     earlier one (a semaphore's users aren't reported against each
//     other), and a write after a send still races.
//   - [race-timer-token-per-arm] With race detection on, each arming of a
//     timer or ticker (NewTimer, Reset, AfterFunc, NewTicker) has a token
//     of its own: a value or callback it fired, not yet taken, carries
//     that arming's clock even if the timer is Reset meanwhile, as in
//     Go, where the fired timer's run acquired it already.
//   - [race-depth-bounded] In the kit's own test binaries with race
//     detection on, a race annotation made at a hidden depth past the
//     bound raceTry searches (raceMaxDepth) panics as a kit bug instead of
//     being skipped; at the bound it takes effect.
//   - [race-gomaxprocs-pinned] A process with race detection on runs
//     with GOMAXPROCS 1, whatever its environment says, so the runtime's
//     per-P timer race context is made with sync seen at init.
//   - [race-off-main-path] Without -race, the types race detection
//     touches are main's size and the World operations it touches
//     allocate what main's do (dst's TestRaceOffMainPath).
//   - [race-iosync-eof] With race detection on, a stream read through
//     the World layer acquires ioSync whenever an underlying read
//     succeeded, as syscall.Read and Pread do: with no error, at io.EOF
//     (a successful read of 0 bytes, a short ReadAt), or with bytes read
//     before an error.
//   - [race-shim-method-set] The reader or writer race detection hands a
//     device's ReadFrom or WriteTo in place of the program's keeps the
//     method set a device may look for (a *io.LimitedReader, io.WriterTo,
//     io.ReaderFrom, io.StringWriter), so a device behaves as with race
//     detection off (dst's trackrace.go).
//   - [race-loop-locks] With race detection on, a callback between steps
//     (an AfterStep check, a device's timer) taking and releasing a
//     program's dst.Mutex or dst.RWMutex never breaks Go's order between
//     two tasks' critical sections under it, and never orders them when
//     Go doesn't: the callback runs on a fire goroutine, which passes for
//     the loop for scheduling only and takes and releases such a lock as
//     Go does (RaceLoop is false on it). The run's loop itself taking
//     one under race detection is a kit bug, and fails the run with a
//     KitBugError.
//   - [race-loop-no-task-clock] With race detection on, the run's loop
//     never takes a task's clock: every callback between steps that runs
//     code other than the kit's own bookkeeping (a context's deadline
//     cancel, an AfterStep check, a device's timer, a harness's AtGo
//     timer) runs on a fire goroutine of its own, ordered after its
//     arming (the AfterStep checks: after the check before) and before
//     nothing, and the loop doesn't take its clock. So whatever sync a
//     task shares with such a callback (a context's mutex through Done,
//     Cause, AfterDone or a std child; an atomic; a mutex), and after
//     each of the loop's own callbacks (a sleep's wake, a timer's or
//     ticker's send, AfterFunc, a Cond's timeout, a fork), the task's
//     write is still reported against a later task's unsynchronized read,
//     as plain -race reports it.

// RaceEnv is the environment variable that turns race detection under
// simulation on for a process (RaceSim): set to "1" by dsttest for the
// worker processes serving a test with Options.Race or -dst.race, read
// once as the process starts, and only in a -race build. It is the
// kit's own hand-off between processes, not a user setting.
const RaceEnv = "DST_EXECUTION_RACE"

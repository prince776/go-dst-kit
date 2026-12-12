// Code for the race spike: each Scheduler entry point a task reaches hides
// its synchronisation from the race detector (raceOff/raceOn are nothing
// without -race, and inline away). Race POC AW3 folded A's *Sync bodies
// back into the entry points (raceOff first, raceOn before each return),
// so stacks and goroutine dumps show main's frames; none is left here.

package sched

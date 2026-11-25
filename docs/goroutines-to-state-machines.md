# Turning goroutine code into state machines

A simulator works by deciding the order in which everything happens, from
a seed, so that replaying the seed replays the bug. When logic lives in
goroutines, the Go scheduler decides that order instead. You can't seed it,
you can't step it, and it decides differently every run.

This guide shows the transformation that fixes that: logic becomes a
state machine with methods, the world reaches it through interfaces, and
concurrency moves to a thin shell around it. Production stays exactly as
concurrent as before.

## The problem, in one example

A leader that sends heartbeats and handles messages, written the usual
way:

```go
func (l *Leader) run() {
	t := time.NewTicker(100 * time.Millisecond)
	for {
		select {
		case <-t.C:
			for _, p := range l.peers {
				go p.send(heartbeat)
			}
		case m := <-l.inbox:
			l.handle(m)
		}
	}
}
```

Three things here are decided by something other than your code:

1. **The ticker** follows the real clock, so "timer or message first" depends
   on the machine.
2. **`select`** picks randomly when both cases are ready, by design.
3. **`go p.send(...)`** lets the scheduler decide which heartbeat goes first,
   and when.

A bug that needs "node 3's message arrives just before the timer, while
node 2's send is slow" happens once in a million runs, and never again on
purpose.

## Three moves

**1. Each `case` becomes a method; the goroutine's local variables become
fields.** The `select` was only a dispatcher.

```go
func (l *Leader) Tick()             { /* was: case <-t.C */ }
func (l *Leader) Receive(m Message) { /* was: case m := <-l.inbox */ }
```

**2. The outside world is handed in, not reached for.** Time is not a
ticker inside the code: the driver calls `Tick()`. Sending is not
`go p.send()`: it's a call on an injected `platform.Transport` that returns
at once. The same goes for files (`platform.FS`) and randomness
(`platform.Rand`).

**3. Blocking waits become pending records.** A goroutine can send a
request, wait, and continue. A method can't wait, so it records what it's
waiting for and returns. A later call (the reply arriving) picks the work
up:

```go
// before: blocks in the middle
resp := callPeer(req)
apply(resp)

// after: split at the wait
func (l *Leader) Start(req Request) {
	l.pending[req.ID] = req
	l.net.Send(peer, encode(req))
}
func (l *Leader) Receive(m Message) {
	if req, ok := l.pending[m.ID]; ok {
		delete(l.pending, m.ID)
		apply(req, m)
	}
}
```

After the three moves, the logic is a struct with methods that never
waits, never starts a goroutine and never looks at the clock.
`examples/raftkv` does exactly this to etcd's raftexample: `Submit` records
a client request as pending, and the reply goes out when the entry comes
out of the raft log.

## Who calls the methods

```
              SIMULATION                                PRODUCTION
   ┌──────────────────────────────┐        ┌──────────────────────────────────┐
   │ event queue, ordered by time │        │ one goroutine per component:     │
   │  t=1.230 tick node 2         │        │   for { select {                 │
   │  t=1.234 deliver msg 1->3    │        │   case <-ticker.C: n.Tick()      │
   │  t=1.301 crash node 1        │        │   case m := <-inbox: n.Receive(m)│
   │  t=1.400 client put, node 3  │        │   case r := <-reqs: n.Submit(r)  │
   │ pop one, call it, repeat     │        │   } }                            │
   └──────────────┬───────────────┘        └────────────────┬─────────────────┘
                  └─────────────┐        ┌──────────────────┘
                                ▼        ▼
                  ┌───────────────────────────────────┐
                  │ component (a state machine)        │
                  │ Tick() / Receive(m) / Submit(r)    │
                  │ acts through FS, Transport, Rand   │
                  └───────────────────────────────────┘
```

**In a simulation**, one `sim.Loop` pops the next event and calls the
method. When the component calls `Transport.Send`, `simnet` doesn't deliver
anything yet: it schedules a delivery event at now plus a seeded latency,
or drops it, or duplicates it, or holds it behind a partition. Crashes are
events too. Every "who goes first" is answered by the seed, so the same
seed gives the same run on any machine. Waiting costs nothing, because the
loop jumps to the next event's time.

**In production**, the `select` loop is back, but outside the logic, one
line per case. Production is just as concurrent; the concurrency sits in a
shell instead of being mixed into the logic.

**Why this is a valid test.** Every order the simulator produces (a
message delayed, reordered, lost or duplicated; a crash at any point) is
one real networks and machines can produce, so a bug it finds is real. The
orders production adds come only from the shell, which is a few lines with
no logic; `-race` and a real-cluster test (`examples/raftkv/server`) cover
it.

## A worker pool, converted

`examples/workerpool` is the full, tested version of this section.

### The usual version

```go
type Pool struct {
	jobs    chan Job
	results chan Result
}

func NewPool(workers int) *Pool {
	p := &Pool{jobs: make(chan Job, 100), results: make(chan Result, 100)}
	for range workers {
		go p.worker()
	}
	return p
}

func (p *Pool) worker() {
	for j := range p.jobs {
		res, err := process(j) // slow: a request, a disk write
		if err != nil && j.Attempt < 3 {
			j.Attempt++
			time.Sleep(backoff(j.Attempt))
			p.jobs <- j // re-enqueue
			continue
		}
		p.results <- Result{ID: j.ID, Val: res, Err: err}
	}
}
```

It has bugs tests almost never hit. When the queue is full and every
worker fails at once, each worker blocks on `p.jobs <- j` while the producer
blocks too: a deadlock under one particular load and timing. Results come
out in scheduler order. A crash loses whatever was in flight.

### The key idea

**A worker isn't a goroutine; it's a slot.** The goroutine did two things:
hold a place ("4 of 8 busy") and wait for slow work. Holding a place is
bookkeeping (a queue, a set of running jobs, a limit). Waiting for slow
work is an effect: "start this job, tell me when it's done". Starting
returns at once, and finishing is an event that comes back later.

```go
type Executor interface{ Start(j Job) } // returns at once; outcome via Complete

func (p *Pool) CanAccept() bool                                      // room under Capacity?
func (p *Pool) Submit(j Job)                                         // only when CanAccept; panics otherwise
func (p *Pool) Complete(id JobID, v []byte, err error, now time.Time) // "a worker finished"
func (p *Pool) Tick(now time.Time)                                   // releases retries whose backoff passed
```

| Goroutine version | State machine |
|---|---|
| `go p.worker()` × N | `Workers` and a `running` set |
| a worker blocked in `process(j)` | an entry in `running`, waiting for `Complete` |
| `time.Sleep(backoff)` | a retry record with a due time, released by `Tick` |
| `p.jobs <- j` blocking when full | the driver stops reading new jobs while `!CanAccept()` |
| `p.results <- r` | a `Result`, taken by the driver |

### One bound, so nothing inside can overflow

The deadlock came from a retry needing room in a queue that was already
full. The fix is TigerBeetle's: size things so overflow can't happen, then
assert it. `Capacity` bounds every job accepted and not yet collected
(queued, running, waiting to retry, or finished with the result not yet
taken). A retry was counted when its job was accepted, so re-queuing it
never needs new room. A slow consumer holds results, which hold
capacity, which slows producers down: backpressure all the way through,
and bounded memory.

So "full" is never a state the core has to handle. The pool accepts work
only when `CanAccept()` is true, and `Submit` on a full pool is a bug
that panics. TigerBeetle does the same: every queue is sized from the
configuration at startup so it provably can't overflow, assertions check
it, and the one place where load can still exceed capacity (client
requests) is bounded at the edge (one request in flight per client) and
otherwise looks like a lost packet that the client retries.

### Callers keep ordinary Go

None of this reaches callers. `Runner` wraps the pool and gives the usual
blocking API:

```go
r := workerpool.Start(ctx, workerpool.Config{Workers: 8, Capacity: 64, MaxAttempts: 3}, process, 10*time.Millisecond)
err := r.Submit(ctx, job) // blocks while the pool is full, like a channel send
res := <-r.Results()
```

Inside, its loop uses the standard idiom for backpressure, a nil channel
that disables a `select` case:

```go
in := r.in
if !p.CanAccept() {
	in = nil // Submit callers block until a completion frees room
}
select {
case j := <-in:                 p.Submit(j)
case c := <-exec.Done():        p.Complete(c.ID, c.Value, c.Err, time.Now())
case now := <-ticker.C:         p.Tick(now)
case out <- next:               pending = pending[1:]
}
```

The core reads differently from straight-line goroutine code; that is the
cost of this approach, and the reason to convert only components where
timing bugs are expensive. The edge, where most code lives, stays
ordinary Go.

### Eight real workers in production

`Start` creates a `GoExecutor` with `Workers` goroutines, so `process`
runs on 8 goroutines, in parallel, as before. The pool never
starts more than `Workers` jobs, so `Start` never blocks, and each
completion frees a slot that is refilled at once: all 8 stay busy while
work is queued.

```
                one goroutine (Runner)            8 goroutines (GoExecutor)
  submit ──► ┌───────────────────────────┐ Start ┌──────────────────────────┐
             │ Pool: queue, running (≤8),│ ────► │ process(j) process(j) ×8 │
  tick   ──► │ retries                   │ ◄──── │ (the real, slow work)    │
             │ microseconds per event    │ Complete                         │
             └───────────────────────────┘       └──────────────────────────┘
```

Only the bookkeeping is serialized, and it takes microseconds per event
against the work's milliseconds or seconds, so throughput doesn't change.
This is how Redis, TigerBeetle and FoundationDB get high throughput from
single-threaded cores. If the bookkeeping itself ever becomes the
bottleneck, shard: several independent state machines, each with its own
goroutine.

**The one rule:** workers compute and return; they never touch the pool's
state. Only `Complete`, on the owning goroutine, applies a result. That is
"share memory by communicating", made strict, and it is what removes the
races.

### Eight logical workers in a simulation

The simulated executor schedules each job's completion at a seeded time,
failing with a seeded probability:

```go
func (e *simExecutor) Start(j Job) {
	d := e.rng.Exp(time.Millisecond, 40*time.Millisecond)
	fail := e.rng.Chance(e.failProb)
	e.loop.After(d, func() { e.pool.Complete(j.ID, value, errIf(fail), e.now()) })
}
```

The 8 workers still exist as 8 slots, up to 8 jobs overlapping in
simulated time, finishing in any order: job 5 before job 2, three at the
same instant. The seed decides durations, failures, retry timing, producer
bursts, how fast the consumer collects results, and duplicate reports. The
simulated producer waits whenever `CanAccept` is false, as a goroutine
blocked in `Submit` would, so a sweep of seeds explores those orders
and checks the pool's laws after every event. What it can't test is a data
race inside `process` or the executor; keep those small and generic and
test them with `-race` (`TestLaw_RealParallelism`,
`TestLaw_RunProcessesEverything`).

## Concurrency inside one component

When a component wants parallel work (compaction in the background, many
disk writes in flight), model it the same way: submit now, completion as a
later event. In production the executor runs it on goroutines; in a
simulation the completion is scheduled at a seeded time, possibly out of
order, or never (the component crashes first). TigerBeetle drives io_uring
this way.

## The general recipe

| Goroutine idiom | State-machine equivalent |
|---|---|
| a goroutine with `for { select { ... } }` | a struct with one method per case |
| `time.After`, tickers, context deadlines | a deadline field checked in `Tick`, or a timer event the driver schedules |
| a blocking request and reply | a pending record, completed by the method that receives the reply |
| writing to a channel, calling the network | a call on an injected interface |
| a worker pool | slots plus an executor; completions are inputs |
| a mutex around shared state | not needed: one goroutine owns the struct |

Code that is "one loop with a select" converts almost mechanically. The
hard part is a function that blocks in the middle of its logic (send,
wait, branch, send again): it must be split at every wait into "state so
far" plus "what to do when the reply arrives". That is a real redesign;
do it one component at a time (see `adopting-incrementally.md`).

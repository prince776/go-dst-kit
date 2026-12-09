# Quickstart

In ten minutes you'll test a distributed lock, the kind that systems
use to pick a leader or guard a resource, and watch the simulation
break it twice: once with a slow network, and once with a pause. Then
you'll fix it the way real systems do, with fencing tokens. The
finished code is in
[`site/snippets/quickstart/lease/fenced`](https://github.com/prince776/go-dst-kit/tree/main/site/snippets/quickstart/lease/fenced).

Add the module to your project:

```sh
go get github.com/prince776/go-dst-kit   # Go 1.25 or later; no dependencies
```

## The system

Four hosts: a lock service, a store, and two workers. A worker takes a
one-second *lease* from the lock, appends entries to the store while it
holds the lease, and renews it. Every new lease gets a larger number,
its *token*. The system promises one thing:

- **One writer at a time.** Once the store has an entry written under a
  newer lease, no entry from an older lease may follow it.

The lock grants a lease for `TTL`, timed on its own clock:

<<< @/snippets/quickstart/lease/naive/lease.go#lock

A worker writes while its lease lasts. Each entry takes a little work
to build:

<<< @/snippets/quickstart/lease/naive/lease.go#worker

The store appends what it's sent, and records each entry's token:

<<< @/snippets/quickstart/lease/naive/lease.go#store

The code takes a `*dst.World` for everything that waits or tells time:
`w.Now`, `w.Sleep`, its locks, and its HTTP client and server through
the kit's `dsthttp` adapter. In production, those are the standard
library's own calls. In a test, they run on a simulated clock and a
simulated network, one goroutine at a time.

## The test

The test declares the four hosts and checks the promise after every
step of the run. It lives in an ordinary `_test.go` file:

<<< @/snippets/quickstart/lease/naive/lease_test.go#test

- **`h.Host`** declares a host: a simulated machine with its own clock
  and network address. Its function is the host's main function.
- **`store`** lives in the test, outside the hosts, so the check can
  read it.
- **`h.Always`** runs its check after every scheduling step, so it sees
  a bad entry the moment it lands.
- **`Seeds: 100`** runs a hundred different histories. Each seed decides
  how slow each message is, which goroutine runs next, and every other
  choice.
- **`Faults`** starts with network delays: slow links and latency
  spikes. Enabling one family of faults at a time keeps each failure
  easy to read.

## Run it

<!-- recorded: site/snippets/quickstart/lease/naive -->
```text
$ go test -run TestOneWriter
--- FAIL: TestOneWriter (0.12s)
    8 seeds from 1: 2m35.255s simulated in 87ms (1785x), 88875 steps
    seed 2 failed: invariant "one writer at a time" broken: worker1 wrote under lease 11 after worker2 wrote under lease 12
        faults: link.latency-spike (100% of targets); 1 off
        replay: go test -run '^TestOneWriter$' -v github.com/prince776/go-dst-kit/site/snippets/quickstart/lease/naive -dst.seed=2 -dst.v
```

Two workers wrote at once. Replay seed 2 with its log. It runs the same
history again, step for step:

<!-- recorded: site/snippets/quickstart/lease/naive -->
```text
$ go test -run '^TestOneWriter$' -dst.seed=2 -dst.v
14.532367504s store: worker1 wrote under lease 11
14.911589262s lock: lease 12 to worker2
14.955595276s store: worker1 wrote under lease 11
15.230908037s store: worker2 wrote under lease 12
15.255227652s store: worker1 wrote under lease 11
```

The lock gave lease 12 to worker2, so lease 11 had expired, but worker1
kept writing. A latency spike had held up the lock's reply to worker1.
Worker1 timed its lease from when the reply *arrived*, so its lease ran
later than the lock's. **Bug one: a lease starts when the lock grants
it, not when you hear about it.** Start the clock before asking, and
stop well before the end:

<<< @/snippets/quickstart/lease/margin/lease.go#worker

Run it again, and the hundred seeds pass.

## Add pauses

Processes stop for a while now and then: a long garbage-collection
pause, a VM migrated to another host, a laptop lid closed. Add that
family:

<<< @/snippets/quickstart/lease/margin/lease_test.go#faults

<!-- recorded: site/snippets/quickstart/lease/margin | go test -run TestOneWriter -->
```text
seed 4 failed: invariant "one writer at a time" broken: worker2 wrote under lease 3 after worker2 wrote under lease 5
```

It fails again, on several seeds. Seed 6 tells the story most simply:

<!-- recorded: site/snippets/quickstart/lease/margin | go test -run '^TestOneWriter$' -dst.seed=6 -dst.v -->
```text
5.244594753s store: worker2 wrote under lease 1
 5.27637558s pause store
6.199949144s lock: lease 2 to worker1
6.492802972s resume store
6.492802972s store: worker1 wrote under lease 2
6.492802972s store: worker2 wrote under lease 1
```

Worker2 sent a write while it held lease 1, but the store froze before
handling it. Worker2's lease ran out, and worker1 took lease 2. When the
store woke up, it handled worker1's write first, then worker2's old one.
In other seeds a worker is the one that freezes. In seed 103, worker2
freezes for a second, wakes up, and writes under lease 1 after worker1
has written under lease 2.

**Bug two: no timing makes a lease safe.** A worker can be frozen, or
its message delayed, between any check it makes and its write landing.
A shorter lease or a larger margin only makes the window smaller.

## Fencing

Only the store can tell an old write from a new one, because it sees
them in the order they land. So it checks each write's token and
refuses any older than the last one it accepted. A refused worker stops
using its lease and asks for a new one:

<<< @/snippets/quickstart/lease/fenced/lease.go#fence

Turn on everything: the network's faults (cuts, resets, lost and slow
packets), pauses, and clock jumps.

<<< @/snippets/quickstart/lease/fenced/lease_test.go#faults

<!-- recorded: site/snippets/quickstart/lease/fenced -->
```text
$ go test -v -run TestOneWriter
    100 seeds from 1: 33m20s simulated in 362ms (5529x), 863182 steps
--- PASS: TestOneWriter (0.36s)
```

That is over half an hour of cut links, frozen processes and jumping
clocks in under half a second. A pass means that these hundred sampled
histories never let two writers through. It doesn't prove that no
history could.

## What just happened

You found the two classic ways a lease fails, the ones Martin
Kleppmann describes in [How to do distributed
locking](https://martin.kleppmann.com/2016/02/08/how-to-do-distributed-locking.html):
a delayed message and a paused process. Each showed up within the first
few seeds and replayed exactly, so you could read what happened instead
of guessing. The fix moved the check to the one place that sees writes
in order. ZooKeeper's zxids and etcd's revisions can serve as
fencing tokens in just this way.

## Where next

- [The mental model](/start/concepts): hosts, processes, devices,
  services and faults.
- [The tutorial](/tutorial/1-a-store-on-a-host): a replicated KV
  store in seven steps, with disks and crashes.
- [Migrating your code](/guides/migrating): bring an existing project
  onto a World.
- [Finding rare bugs](/guides/guided-exploration): `-dst.explore=N` forks
  runs at rare states and works from day one, with no setup.

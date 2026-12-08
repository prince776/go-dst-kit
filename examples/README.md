# Examples

Three groups, one module:

- **[`tutorial/`](tutorial)**: the code behind the site. `quickstart` is
  the quickstart's notes store; `ch1` to `ch7` are the tutorial's
  key-value store, one directory per chapter.
- **[`mistakes/`](mistakes)**: small, correct systems, each with
  switches for the classic mistakes in it. The test asserts the correct
  one passes its seeds and every planted bug is caught, for the right
  reason.
- **[`systems/`](systems)**: larger systems, each showing a kind of
  component a test can add: services, devices, processes, shutdown.

## mistakes/

| Example | Planted bugs, all caught |
|---|---|
| [wal](mistakes/wal): checksummed write-ahead log | no fsync, no directory fsync, appending after a torn tail, a checksum that doesn't cover the length (zeros read as records; found only with holes) |
| [dedupe](mistakes/dedupe): exactly-once over retries | dedupe set in memory, "seen" logged separately from the effect |
| [objstore](mistakes/objstore): a log client on an object store, tested with a fake, a fault wrapper and a service host | blind retry after a timeout (duplicates), timeout reported as failure (lost ack), writes without an ETag precondition (lost update) |
| [heartbeat](mistakes/heartbeat): UDP failure detector | no sequence numbers (found only with UDP faults), sequence numbers that restart with the process, a monitor that learns members from heartbeats |
| [lease](mistakes/lease): lock service with leases and fenced writes | lease timed from the reply, no step-down, restarted server forgets, no drift margin, trusting the server's timestamp, no fencing (found only with pauses) |
| [gcounter](mistakes/gcounter): gossiped CRDT counter | merge by sum, rename without fsync |
| [twophase](mistakes/twophase): two-phase commit | participant decides alone, decision sent before logged, prepare not logged |
| [workerpool](mistakes/workerpool): bounded parallel map | `wg.Add` in the worker, goroutine leak on error, channel closed early |
| [escapes](mistakes/escapes): a database client | three escapes from real libraries (a cancel watcher on a simulated context, `x/time/rate`'s `Wait`, a retryer's `time.Sleep`), each beside its fix; CI checks dstlint reports them, line for line (`dstlint.golden`) |

## systems/

| Example | What it shows |
|---|---|
| [payments](systems/payments): orders paid through a bank | a service the system calls but doesn't run: a fake on a service host, `dst.Step` for half-done calls |
| [hsm](systems/hsm): a signing service | every kind of component at once: a named device, its own fault, a second process, a service |
| [blobfs](systems/blobfs): a filesystem kept in an object store | a third-party disk device, run against the FS contract suite |
| [hubnet](systems/hubnet): a network of one switch | a third-party network device, run against the Net contract suites, with a fault of its own |
| [sidecar](systems/sidecar): a lock server behind a proxy | a second process on the same host, killed alone |
| [consumer](systems/consumer): a queue consumer | graceful shutdown under `process.terminate` |
| [ledger](systems/ledger): money moved between accounts | testify assertions reused inside the simulation through `h.T(check)`: one T per check, shared by every goroutine; a split lock and a lost update, each caught by the check its assertions name |

# Examples

Each example is a small, correct system plus switches for the classic
mistakes in it. The test asserts the correct one passes its seeds and
every planted bug is caught, for the right reason.

| Example | Planted bugs, all caught |
|---|---|
| [wal](wal): checksummed write-ahead log | no fsync, no directory fsync, appending after a torn tail, a checksum that doesn't cover the length (zeros read as records; found only with holes) |
| [dedupe](dedupe): exactly-once over retries | dedupe set in memory, "seen" logged separately from the effect |
| [objstore](objstore): a fake object store with fault points, and a log client on it | blind retry after a timeout (duplicates), timeout reported as failure (lost ack), writes without an ETag precondition (lost update) |
| [heartbeat](heartbeat): UDP failure detector | no sequence numbers (found only with UDP faults), sequence numbers that restart with the process, a monitor that learns members from heartbeats |
| [lease](lease): lock service with leases and fenced writes | lease timed from the reply, no step-down, restarted server forgets, no drift margin, trusting the server's timestamp, no fencing (found only with pauses) |
| [gcounter](gcounter): gossiped CRDT counter | merge by sum, rename without fsync |
| [twophase](twophase): two-phase commit | participant decides alone, decision sent before logged, prepare not logged |
| [workerpool](workerpool): bounded parallel map | `wg.Add` in the worker, goroutine leak on error, channel closed early |

Also here: [`quickstart`](quickstart) and [`tutorial`](tutorial), the
code behind the site's quickstart and tutorial, and more systems:
[`payments`](payments), [`hsm`](hsm), [`blobfs`](blobfs), [`hubnet`](hubnet),
[`sidecar`](sidecar), [`consumer`](consumer) and [`escapes`](escapes).

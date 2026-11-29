# Writing a simulation test

A simulation test describes three things: the **system** (machines
running your code), the **traffic** (workload goroutines playing your
clients) and the **promises** (checks). The runner supplies the rest:
seeds, faults, phases, and a replay command for any failure.

Here's a test of a three-node key-value service:

```go
func TestKV(t *testing.T) {
	dsttest.Run(t, dsttest.Options{Seeds: 300, Faults: dsttest.AllFaults}, func(h *dsttest.Harness) {
		servers := map[string]*kv.Server{} // the current incarnation of each
		for _, name := range []string{"kv1", "kv2", "kv3"} {
			h.Machine(name, func(w *dst.World) {
				s := kv.Start(w, name, peers(name)) // recovers from w.FS()
				servers[name] = s
				s.Serve()
			})
		}
		hist := check.NewHistory[check.KVInput, check.KVOutput](h.World())
		for c := range 3 {
			h.Go(func(w *dst.World) { clientLoop(w, h, hist, c) })
		}
		h.Always("at most one leader per term", func() error { return oneLeader(servers) })
		h.Final("linearizable", func(*dst.World) error {
			return check.Linearizable(check.KVModel(), hist.Ops(), check.Options{}).Err()
		})
		h.Expect("leader changed")
	})
}
```

The rest of this page goes through it piece by piece.

## The setup function runs once per seed

Everything a run uses is created inside the setup function, because the
function runs once per seed, and seeds run in parallel. A variable
declared outside it would be shared between seeds, and the seeds would
depend on each other.

## Put each piece where it lives in production

**Your servers go on machines.** `h.Machine(name, start)` boots a machine
whose `start` function is the server's `main`. It runs again after every
restart, so it has to recover from durable state. Anything holding a
handle to a server must use the current incarnation's, which is why the
test above keeps `servers[name]` up to date.

**Your clients go on the test machine.** `h.Go(fn)` starts a workload
goroutine on a machine that never crashes. Workload goroutines must
finish by the end of the run. One still blocked is reported as a
deadlock or a leak, with what it waits for.

**Services you don't run go outside every machine.** A fake object store,
a fake payments API, and the model of what the system should contain are
created in the setup function. They survive crashes because they aren't
on a crashing machine. See [Faking the services you
call](/guides/fakes).

## Let the runner turn faults on and off

Don't inject faults yourself. The runner draws fault rates per seed:
some seeds have one crash, some many, some none. It also times the
phases and makes every failure replayable. Your code reads `h.Phase()` if
it needs to know where it is:

```go
for range 100 {
	if h.Phase() != dsttest.Faulty {
		return // stop starting work once the faults are over
	}
	doOneOperation(w)
}
```

**Start with faults off.** Leaving `Faults` zero runs the scenario with
exact checks across hundreds of interleavings: concurrency bugs first.
Then turn on crashes and disk faults, then the rest, adjusting the checks
as each class goes on. `dsttest.AllFaults` turns on everything a typical
system should survive.

## Phases are timed, not driven by the test

Each seed runs a fault phase (`FaultPhase`, default ten seconds of
simulated time), then a recovery phase (`RecoveryPhase`, default ten
seconds) with every machine up and no faults, then the final checks.
Set `FaultPhase` to a few runs' worth of work, and `RecoveryPhase` to
comfortably more than one clean run.

If the workload is still running when recovery ends, the runner gives the
system one more recovery phase to tell two cases apart. Goroutines that
finish then are reported as **slow**: the phase is too short, or progress
is too slow. Those still blocked are **stuck**: a deadlock, a leak or
lost liveness.

## Designing the workload

The simulation explores timing: interleavings, crashes, lost replies. It
can only find bugs in what the workload does. Most of a sweep's power
comes from the workload.

- **Do what real clients do.** Retry the same request (same ID, same body)
  after an error or timeout. Resend after a lost reply and expect the same
  answer. A client that does less misses bugs; one that does things real
  clients never do reports bugs that aren't.
- **Call every writer of shared state.** List what writes each record and
  make the workload call all of them, often. Lost updates and double
  counting need two writers in the same window.
- **Exercise every kind of answer.** Not only success: the outcomes the
  code branches on (not found, refused, quota exceeded), and inputs near
  limits (sizes near chunk and page boundaries).
- **Draw data from the World.** Sizes, orders and ratios from `w.Rand()`,
  so seeds vary the data, not just the timing.
- **Loop for the whole fault phase.** Repeated operations reach states one
  operation never does: a merge over an earlier merge's output, a crash
  during recovery from a crash.
- **Leave parts out sometimes.** `h.Feature(name)` is on in half the
  seeds. Use it to drop whole parts of the workload: a seed without some
  actions does the others more often, and some bugs only show when a
  behaviour that crowds them out is absent.

## Keep a model outside the machines

Record what each client was told, and what it sent *before* it sent it.
A request whose reply was lost may still have taken effect. At the end,
check the system's state against the model. The quickstart's `acked`
slice is the smallest possible model.

For linearizability, `check.History` records each operation's call and
outcome on the World's clock:

```go
call := hist.Invoke(client, check.KVInput{Op: check.KVPut, Key: k, Value: v})
switch err := put(w, k, v); {
case err == nil:
	call.Return(check.KVOutput{})
case errors.Is(err, errNotApplied): // the server said it definitely didn't happen
	call.Fail()
default: // a timeout: it may or may not have happened
	call.Abandon()
}
```

Getting the third case right matters most. A timed-out write may still
take effect later, and the checker allows exactly that.

## Scale: many seeds, short runs

Most coverage comes from seeds: hundreds in CI, tens of thousands
nightly. Keep each seed to a few seconds of simulated time, so failures
replay and debug fast. Don't try to make one seed do everything; the
swarm already gives some seeds a single fault and others many.

For a narrow window (between copying a file and deleting its source), put
a `w.Buggify` point or a fault point there. Random crashes rarely land in
a window that small.

Next: [Checks that mean something](/guides/checks).

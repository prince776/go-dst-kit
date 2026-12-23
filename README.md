# <img src="site/public/favicon.svg" width="40" height="40" align="top" alt=""> go-dst-kit

Deterministic simulation testing for ordinary Go.
Docs: **[go-dst-kit.prince776.dev](https://go-dst-kit.prince776.dev)**

[![A 77-second demo: a distributed lock broken by the simulation, replayed from its seed, then fixed](site/media/go-dst-kit-demo-poster.png)](https://go-dst-kit.prince776.dev/#see-it-in-80-seconds)

Distributed and storage systems usually fail in the gap between two
steps, for example:

- A crash after a write but before its fsync.
- A partition during a leader change.
- A retry that lands after its request timed out.

Ordinary tests rarely reach these, and can't repeat them when they do.
go-dst-kit runs a whole cluster in one process under crashes, power
loss, partitions and disk errors. One seed decides every choice, so a
failing seed replays step for step.

Your code takes a `*dst.World` and uses it for goroutines, channels,
time, files and the network. In production, the World is exactly the
standard library. In tests, it is a simulation.

## A first test

A notes store promises that a note survives a crash once `Add` returns
nil. This test cuts the power at random moments and checks every
acknowledged note after each restart:

<!-- sample: snippets/readme/readme_test.go#test (checksamples keeps this copy in sync) -->
```go
func TestNotes(t *testing.T) {
	opts := dsttest.Options{Seeds: 100, Faults: fault.With(faults.HostPowerLoss()).Enable(faults.PowerLossEffects()...)}
	dsttest.Run(t, opts, func(h *dsttest.Harness) {
		var acked []string // the test's record: it survives the host's crashes

		h.Host("db", func(w *dst.World) { // runs at boot and after every restart
			s, err := notes.Open(w, "notes.log")
			if err != nil {
				h.Failf("open after a restart: %v", err)
				return
			}
			got, _ := s.All(w, "notes.log")
			if len(got) < len(acked) || !slices.Equal(got[:len(acked)], acked) {
				h.Failf("after a restart: %d notes acknowledged, %d on disk", len(acked), len(got))
				return
			}
			for acked = got; ; w.Sleep(time.Millisecond) {
				note := fmt.Sprint("note ", len(acked))
				if s.Add(note) != nil {
					return
				}
				acked = append(acked, note)
			}
		})
	})
}
```

Against the store's first version, which never calls `Sync`:

```text
$ go test -run TestNotes
--- FAIL: TestNotes (0.23s)
    8 seeds from 1: 19.193s simulated in 223ms (86x), 22518 steps
    seed 1 failed: after a restart: 637 notes acknowledged, 0 on disk
        faults: disk.holes (rate 98%); disk.power-loss-in-io (rate 0.149%); disk.torn (rate 72.5%); host.power-loss (every ~1.57s, for ~416ms, any host); 1 off
        replay: go test -run '^TestNotes$' -v ./ -dst.seed=1 -dst.v
```

In the [quickstart](site/start/quickstart.md) you test a distributed lock,
and fix the two bugs the simulation finds, in ten minutes.

## What you get

- **Faults** for hosts (power loss, kills, pauses), disks (torn writes,
  lost unsynced data, I/O errors), the network (cuts, resets, slow
  links), clocks and the services you fake. Each seed draws its own mix.
- **Detectors** that fail a seed on their own: deadlocks, stuck work,
  panics, nondeterminism, and code escaping the World. Turn on more for
  data races, lock order and leaks (experimental).
- **Guided exploration** (`-dst.explore=N`): forks runs at rare states,
  finding bugs a plain sweep needs thousands of seeds for. Use it from
  day one; it needs no setup.
- **Debugging**: replay any seed with a log of every step. `dst explain`
  says where to look. [Time travel](site/guides/time-travel.md)
  (experimental) stops a failing run at any moment, in Delve too, and
  `dst why` says which faults the failure needs.
- **Checks you can trust**: a planted bug proves each check catches what
  it's for (`dsttest.Plants`).
- **Migration tools**: `dstmigrate` rewrites a package onto the World and
  `dstlint` reports what's left.

Everything is listed in [What you get out of the box](site/start/out-of-the-box.md).

## Install

```sh
go get github.com/prince776/go-dst-kit   # Go 1.25 or later; no dependencies
```

**Status:** 0.x. A minor release may break the API, and the
[CHANGELOG](CHANGELOG.md) lists every breaking change
([compatibility](site/reference/compatibility.md)).

## Learn more

- [Why simulate?](site/start/why.md) and the [quickstart](site/start/quickstart.md)
- [The tutorial](site/tutorial/1-a-store-on-a-host.md): a replicated KV store in seven chapters
- [Migrating your code](site/guides/migrating.md)
- [Using with coding agents](site/start/agents.md): skills, llms.txt, JSON output
- [FAQ](site/start/faq.md): code changes, cost, limits, how it compares
- [Case studies](site/case-studies/index.md): what it found in real
  projects:
  - 15 bugs in hashicorp/raft
  - 15 in rosedb
  - 38 findings in cockroachdb/pebble
  - 11 in hashicorp/memberlist
  - 5 bugs in go-diskqueue

## License

[Apache-2.0](LICENSE).

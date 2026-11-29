# Quickstart

In ten minutes you'll write a tiny store, write a simulation test for it,
and watch the simulation find three bugs in twenty lines of code that
look correct. The finished code is in
[`examples/quickstart`](https://github.com/prince776/go-dst-kit/tree/main/examples/quickstart).

```sh
go get github.com/prince776/go-dst-kit   # Go 1.25 or later; no dependencies
```

## The store

A notes store appends notes to a file, one per line. Its one promise:
when `Add` returns nil, the note survives a crash.

```go
package notes

type Store struct{ f dst.File }

func Open(w *dst.World, name string) (*Store, error) {
	f, err := w.FS().OpenFile(name, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	return &Store{f: f}, nil
}

func (s *Store) Add(note string) error {
	_, err := s.f.Write([]byte(note + "\n"))
	return err
}
```

The only unusual thing is `w.FS()` where you'd write `os.OpenFile`. The
store takes a `*dst.World`, and everything that touches the outside world
goes through it. In production you pass the real World and `w.FS()` is
the `os` package. In a test it's a simulated disk.

## The test

The test runs the store on a simulated machine, adds notes until the
machine crashes, and checks after every restart that every acknowledged
note is still there.

```go
func TestStore(t *testing.T) {
	opts := dsttest.Options{Seeds: 100, Faults: dsttest.Faults{Crash: true, Disk: true}}
	dsttest.Run(t, opts, func(h *dsttest.Harness) {
		var acked []string // lives in the test, so it survives the machine's crashes

		h.Machine("db", func(w *dst.World) { // runs at boot, and again after every restart
			s, err := notes.Open(w, "notes.log")
			if err != nil {
				return
			}
			got, _ := s.All(w, "notes.log")
			for i, note := range acked {
				if i >= len(got) {
					h.Failf("after a restart: %d notes acknowledged, only %d on disk", len(acked), len(got))
					return
				}
				if got[i] != note {
					h.Failf("after a restart: note %d should be %q, the file has %q", i, note, got[i])
					return
				}
			}
			acked = got
			for {
				note := fmt.Sprintf("note %d", len(acked))
				if s.Add(note) != nil {
					return
				}
				acked = append(acked, note)
				w.Sleep(time.Millisecond)
			}
		})
	})
}
```

A few things to notice:

- **`h.Machine`** declares a machine. Its function is the machine's
  process: it runs at boot and again after every restart, with a World
  whose disk keeps only what was durable.
- **`acked`** is declared outside the machine, so it survives the
  machine's crashes. It's the test's memory of what the store promised.
- **`Faults`** chooses what can go wrong. Here: machines crash, and the
  disk behaves like a real disk under power loss, keeping only what was
  synced, sometimes tearing the last write.
- **`Seeds: 100`** runs a hundred different histories. Each seed decides
  when crashes happen, which unsynced writes survive, and everything else.

## Run it

```text
$ go test -run TestStore
--- FAIL: TestStore (0.41s)
    8 seeds from 1: 27.977s simulated in 392ms (71x), 48685 steps
    seed 1 failed: after a restart: 556 notes acknowledged, only 0 on disk
        faults: crash every ~1.753s (down ~1.717s), disk{ordered false, torn 0.00,
                power-loss-in-io 0.0012, holes 0.21, unordered dirs true}, ...
        replay: go test -run '^TestStore$' -dst.seed=1 -dst.v
```

Every note gone. Replay seed 1 with its event log to see why:

```text
$ go test -run '^TestStore$' -dst.seed=1 -dst.v
          0s machine db clock: offset -8.437754ms, rate 1.000051
555.971795ms power loss on db inside an I/O call
555.971795ms disk of db crashed: 467 unsynced operations lost, torn=false, ...
555.971795ms disk of db lost: notes.log (466 writes); directory: create notes.log
1.353926757s restart db (incarnation 1)
```

The disk lost 466 writes, because nothing was ever synced. `Write`
returns once the data is in the operating system's page cache, not on the
disk. **Bug one: `Add` never calls `Sync`.**

```go
func (s *Store) Add(note string) error {
	if _, err := s.f.Write([]byte(note + "\n")); err != nil {
		return err
	}
	return s.f.Sync()
}
```

## Run it again

```text
seed 1 failed: after a restart: 184 notes acknowledged, only 0 on disk
```

Fewer notes this time, but still all of them lost. Look at the last line
of that log again: `directory: create notes.log`. The file's data was
synced, but the file's *name* lives in its directory, and that change was
never made durable. The crash kept the data and lost the name that points
to it. **Bug two: a new file's directory has to be synced too.**

```go
func Open(w *dst.World, name string) (*Store, error) {
	_, statErr := w.FS().Stat(name)
	f, err := w.FS().OpenFile(name, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	if statErr != nil { // we just created it
		if err := dst.SyncDir(w.FS(), "."); err != nil {
			return nil, err
		}
	}
	return &Store{f: f}, nil
}
```

This one is easy to miss. A real filesystem commits the directory change
on its own within seconds, so only a crash inside that window shows the
bug, and a laptop test never crashes there. The simulated disk crashes
inside it whenever the seed says so.

## And again

```text
seed 2 failed: after a restart: note 514 should be "note 514", the file has "notnote 514"
```

Now nothing is missing, but a note is wrong. A crash tore a write: the
last line reached the disk as `not`, with no newline. The next boot opened
the file and appended `note 514\n` right after the fragment. The
recovered file reads `notnote 514`. **Bug three: before appending, cut the
file back to its last complete line.**

```go
data, err := dst.ReadFile(w.FS(), name)
if err != nil {
	return nil, err
}
if end := bytes.LastIndexByte(data, '\n') + 1; end < len(data) {
	if err := dst.Truncate(w.FS(), name, int64(end)); err != nil {
		return nil, err
	}
	if err := f.Sync(); err != nil {
		return nil, err
	}
}
```

## Green

```text
$ go test -v -run TestStore
    100 seeds from 1: 33m20s simulated in 1.76s (1137x), 3537139 steps
--- PASS: TestStore (1.76s)
```

A hundred histories, over half an hour of simulated time with crashes and
power loss, in under two seconds.

## What just happened

Three bugs, each a classic of storage code, each one invisible to an
ordinary test, because an ordinary test never crashes the machine at the
wrong moment. None needed a clever test. The test stated the promise
("acknowledged notes survive") and the simulation supplied the
histories.

## Where next

- [The mental model](/start/concepts) explains the pieces you just used:
  Worlds, machines, seeds, phases and checks.
- [Writing a simulation test](/guides/writing-tests) shows how to test a
  real service: workloads, several machines, checks that hold under
  faults.
- [Migrating your code](/guides/migrating) brings an existing project
  onto a World, mostly with one command.

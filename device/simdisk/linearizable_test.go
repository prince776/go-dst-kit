package simdisk_test

import (
	"errors"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/check"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/fsmodel"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// concurrentHistory runs clients goroutines, each making each random
// operations on one disk at once (on handles of their own and on three
// shared ones: read-write and append on "a", read-write on "d/x"), under
// seed's schedule, and returns what each operation returned and when.
// With stalls, a fourth goroutine stalls the disk now and then, and
// fsync takes time. wrap, if not nil, wraps the disk.
func concurrentHistory(t *testing.T, seed uint64, opts testOpts, stalls bool, clients, each int, wrap func(dst.FS) dst.FS) []check.Op[fsmodel.In, fsmodel.Out] {
	t.Helper()
	sw := newSim(seed, opts)
	disk := sw.AddMachine("disk", simworld.MachineOptions{Disk: opts.disk()})
	var hist *check.History[fsmodel.In, fsmodel.Out]
	res := sw.Run(func(w *dst.World) {
		fsys, hs := disk.World.FS(), fsmodel.Handles{}
		if wrap != nil {
			fsys = wrap(fsys)
		}
		hist = check.NewHistory[fsmodel.In, fsmodel.Out](w)
		do := func(client int, in fsmodel.In) fsmodel.Out {
			call := hist.Invoke(client, in)
			out := fsmodel.Run(fsys, hs, in)
			call.Return(out)
			return out
		}
		shared := []string{"s.rw", "s.append", "s.x"}
		for _, in := range []fsmodel.In{
			{Kind: fsmodel.Mkdir, Path: "d"},
			{Kind: fsmodel.Open, H: shared[0], Path: "a", Flag: os.O_RDWR | os.O_CREATE},
			{Kind: fsmodel.Open, H: shared[1], Path: "a", Flag: os.O_WRONLY | os.O_APPEND},
			{Kind: fsmodel.Open, H: shared[2], Path: "d/x", Flag: os.O_RDWR | os.O_CREATE},
		} {
			// An injected failure here leaves the handle unopened: the
			// clients then see "no such handle", as the model does.
			do(0, in)
		}
		var wg dst.WaitGroup
		for c := 1; c <= clients; c++ {
			wg.Go(w, func() {
				r := disk.World.Rand().Stream(fmt.Sprint("client", c))
				g := &fsmodel.Gen{IntN: r.IntN, Client: string(rune('A' + c - 1)), Shared: shared}
				for range each {
					in := g.Next()
					g.Did(in, do(c, in))
				}
			})
		}
		if stalls {
			wg.Go(w, func() {
				r := disk.World.Rand().Stream("stalls")
				for range 3 {
					w.Sleep(time.Duration(r.IntN(3)) * time.Millisecond)
					disk.SimDisk(0).Stall(time.Duration(1+r.IntN(5)) * time.Millisecond)
				}
			})
		}
		wg.Wait()
	})
	if res.Err != nil {
		t.Fatalf("seed %d: %v", seed, res.Err)
	}
	return hist.Ops()
}

// Verifies: [linearizable]
// Fails if: for any of 400 schedules of 4 goroutines making 8 random
// operations each on one disk at once (every kind of operation, on their
// own handles and on shared ones, with and without O_APPEND), the results
// they saw are not those of the operations run one at a time in some
// order that respects which finished before which started, on a
// sequential POSIX file system (internal/fsmodel, itself checked against
// the operating system): an operation that reads the disk's state, lets
// another goroutine run, and then acts on what it read. The same on a
// disk that stalls and whose fsync takes time (200 schedules), and on one
// whose reads, writes, fsyncs and directory operations fail at random,
// slowly (200): there an operation that failed must also have done
// nothing. A search that runs out of budget fails the test. Or, the
// negative case, a disk whose append is a seek and then a write passes 50
// schedules.
func TestLinearizable(t *testing.T) {
	for _, tc := range []struct {
		name   string
		opts   testOpts
		stalls bool
		seeds  uint64
		faults fsmodel.Faults
	}{
		{name: "a plain disk", seeds: 400},
		{name: "stalls and slow fsync", opts: testOpts{SyncLatency: 2 * time.Millisecond}, stalls: true, seeds: 200},
		{name: "injected errors", opts: testOpts{WriteErrProb: 0.1, ReadErrProb: 0.1, MetaErrProb: 0.1, MetaNoSpaceProb: 0.05, SyncErrProb: 0.2, EIOLatency: time.Millisecond, NoSpaceLatency: time.Millisecond}, stalls: true, seeds: 200,
			faults: fsmodel.Faults{Errors: []string{"EIO", "ENOSPC"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seeds := tc.seeds
			if testing.Short() {
				seeds /= 4
			}
			failed := 0
			for seed := uint64(1); seed <= seeds; seed++ {
				ops := concurrentHistory(t, seed, tc.opts, tc.stalls, 4, 8, nil)
				for _, a := range ops {
					for _, e := range tc.faults.Errors {
						if a.Output.Err == e {
							failed++
						}
					}
				}
				res := check.Linearizable(fsmodel.Model(tc.faults), ops, check.Options{})
				if res.Verdict != check.Pass {
					t.Fatalf("seed %d: %v: the disk's results are not those of any order of these operations on a POSIX file system\n%s", seed, res.Verdict, res.Explanation)
				}
			}
			if len(tc.faults.Errors) > 0 && failed < int(seeds) {
				t.Fatalf("vacuous: %d operations failed with an injected error in %d schedules", failed, seeds)
			}
			t.Logf("%d schedules, %d injected failures", seeds, failed)
		})
	}
	// The negative case: the same disk behind an append that isn't one
	// step (seek to the end, then write) is found out within 50 schedules.
	found := false
	for seed := uint64(1); seed <= 50 && !found; seed++ {
		ops := concurrentHistory(t, seed, testOpts{}, false, 4, 8, func(fsys dst.FS) dst.FS { return twoStepAppend{fsys} })
		found = check.Linearizable(fsmodel.Model(fsmodel.Faults{}), ops, check.Options{}).Verdict == check.Violation
	}
	if !found {
		t.Fatal("an append made of a seek and a write passed 50 schedules: the test can't tell an operation that isn't one step")
	}
}

// twoStepAppend is a disk whose O_APPEND handles seek to the end and then
// write: two operations, with a scheduling point between them.
type twoStepAppend struct{ dst.FS }

func (fsys twoStepAppend) OpenFile(name string, flag int, perm os.FileMode) (dst.File, error) {
	f, err := fsys.FS.OpenFile(name, flag&^os.O_APPEND, perm)
	if err != nil || flag&os.O_APPEND == 0 {
		return f, err
	}
	return twoStepFile{f}, nil
}

type twoStepFile struct{ dst.File }

func (f twoStepFile) Write(p []byte) (int, error) {
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		return 0, err
	}
	return f.File.Write(p)
}

func (f twoStepFile) WriteAt(p []byte, off int64) (int, error) {
	if _, err := f.Stat(); err != nil {
		return 0, err // closed
	}
	return 0, errors.New("os: invalid use of WriteAt on file opened with O_APPEND")
}

package simdisk_test

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Verifies: [append-is-atomic]
// Fails if: goroutines writing at once, each a distinct record of one
// length (through O_APPEND handles of their own, through one shared
// O_APPEND handle, or through one shared handle without O_APPEND), leave
// a record missing or twice in the file, on a disk that answers at once or
// one stalled while they write: a write that took the file's end or the
// handle's offset before the disk let it in lands where another did.
func TestAppendIsAtomic(t *testing.T) {
	const writers, each = 4, 5
	for _, how := range []string{"own O_APPEND handles", "one O_APPEND handle", "one handle"} {
		for _, stall := range []bool{false, true} {
			for seed := range uint64(5) {
				sw := simworld.New(simworld.Options{Seed: seed})
				disk := sw.AddMachine("disk", simworld.MachineOptions{})
				var failure string
				res := sw.Run(func(w *dst.World) {
					fsys := disk.World.FS()
					flag := os.O_CREATE | os.O_WRONLY | os.O_APPEND
					if how == "one handle" {
						flag = os.O_CREATE | os.O_WRONLY
					}
					shared, err := fsys.OpenFile("log", flag, 0o644)
					if err != nil {
						failure = err.Error()
						return
					}
					if stall {
						disk.SimDisk(0).Stall(50 * time.Millisecond)
					}
					var wg dst.WaitGroup
					for g := range writers {
						wg.Go(w, func() {
							f := shared
							if how == "own O_APPEND handles" {
								var err error
								if f, err = fsys.OpenFile("log", flag, 0o644); err != nil {
									failure = err.Error()
									return
								}
							}
							for i := range each {
								if _, err := fmt.Fprintf(f, "w%d-%d\n", g, i); err != nil {
									failure = err.Error()
								}
							}
						})
					}
					wg.Wait()
					data, err := dst.ReadFile(fsys, "log")
					if err != nil {
						failure = err.Error()
						return
					}
					got := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
					var want []string
					for g := range writers {
						for i := range each {
							want = append(want, fmt.Sprintf("w%d-%d", g, i))
						}
					}
					slices.Sort(got)
					if !slices.Equal(got, want) {
						failure = fmt.Sprintf("records %q, want each of %q once", got, want)
					}
				})
				if res.Err != nil {
					t.Fatalf("%s, stall %v, seed %d: %v", how, stall, seed, res.Err)
				}
				if failure != "" {
					t.Fatalf("%s, stall %v, seed %d: %s", how, stall, seed, failure)
				}
			}
		}
	}
}

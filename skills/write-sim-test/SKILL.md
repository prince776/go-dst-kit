---
name: write-sim-test
description: Write a go-dst-kit simulation test for a Go system - servers on hosts, a workload of clients, and checks that state what the system guarantees - then grow its faults and prove it.
---

# Write a simulation test

The test below is the shape to start from: servers on hosts, clients in
the workload, the model outside every host, and checks named for what
the system guarantees. Site pages `tutorial/1-a-store-on-a-host` to
`tutorial/4-checks` build one step by step; `guides/workload` and
`guides/checks` are the design advice.

```go complete
package store_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
)

func TestStore(t *testing.T) {
	opts := dsttest.Options{Seeds: 200, Faults: fault.Enable("host.crash", "link.cut")}
	dsttest.Run(t, opts, func(h *dsttest.Harness) {
		for _, name := range []string{"db1", "db2", "db3"} {
			h.Host(name, func(w *dst.World) { serve(w, name) }) // runs again after each restart
		}
		acked := map[string]string{} // the model: outside every host, so it survives crashes
		h.Go(func(w *dst.World) { // a client, on the test's own host, which never fails
			for i := 0; h.Phase() == dsttest.Faulty; i++ {
				k, v := fmt.Sprint("k", w.Rand().IntN(8)), fmt.Sprint(i)
				if put(w, k, v) == nil {
					acked[k] = v
					h.Sometimes("write acked")
				}
				w.Sleep(10 * time.Millisecond)
			}
		})
		h.Expect("write acked") // a sweep where no write succeeds tested nothing
		h.Final("acknowledged writes survive", func(w *dst.World) error { return readBack(w, acked) })
	})
}

// Your system's, in place of these.
func serve(w *dst.World, name string)                       {}
func put(w *dst.World, k, v string) error                   { return nil }
func readBack(w *dst.World, acked map[string]string) error { return nil }
```

1. **Hosts.** `h.Host` boots a server; its start function is the server's
   `main`, run again on what the disk kept after every restart. Anything
   a run uses is created inside the setup function: seeds run in parallel.
2. **Workload.** Clients go in `h.Go`, doing what real clients do, as
   variously as a run allows. Every workload goroutine must return by the
   end of the run, or the seed fails as stuck.
3. **Checks.** Use `h.Always` for what holds at every step and `h.Final`
   for what holds once faults stop. For linearizability, record the
   clients' calls with `check.NewHistory` and check them with
   `check.Linearizable`. Pair each `h.Sometimes` with `h.Expect` so a
   sweep that never reached it fails.
4. **Faults.** Start with none and get a clean pass. Then enable one
   family at a time, up to `dsttest.DefaultFaults()`.
5. **Prove it.** Run `go test -run TestStore -dst.seeds=500` (the flag
   reaches `dsttest.Run`, not `Sweep`). Read the
   coverage table: a marker few seeds reach is barely tested. Then plant
   a bug per check (skill `write-plant`).

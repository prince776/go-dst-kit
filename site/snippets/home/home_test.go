package home

import (
	"testing"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/site/snippets/home/store"
)

func workload(w *dst.World, h *dsttest.Harness) {}
func checkLeaders() error                       { return nil }
func checkConverged(w *dst.World) error         { return nil }

// #region test
func TestStore(t *testing.T) {
	dsttest.Run(t, dsttest.Options{Seeds: 500, Faults: dsttest.DefaultFaults()}, func(h *dsttest.Harness) {
		for _, name := range []string{"db1", "db2", "db3"} {
			h.Host(name, func(w *dst.World) { store.Serve(w, name) }) // reruns after every restart
		}
		h.Go(func(w *dst.World) { workload(w, h) })   // clients, on a host that never fails
		h.Always("one leader per term", checkLeaders) // after every scheduling step
		h.Final("converged", checkConverged)          // once faults stop and the workload is done
	})
}

// #endregion test

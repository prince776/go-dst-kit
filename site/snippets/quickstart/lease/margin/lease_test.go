package lease_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
	"github.com/prince776/go-dst-kit/integration/dsthttp"
	lease "github.com/prince776/go-dst-kit/site/snippets/quickstart/lease/margin"
)

// #region test
func TestOneWriter(t *testing.T) {
	// #region faults
	opts := dsttest.Options{Seeds: 100, Faults: fault.With(faults.LinkSlow(), faults.LinkLatencySpike(), faults.ProcessPause())}
	// #endregion faults
	dsttest.Run(t, opts, func(h *dsttest.Harness) {
		var store *lease.Store // in the test, so the check can read it

		h.Host("lock", func(w *dst.World) {
			mux := http.NewServeMux()
			mux.HandleFunc("POST /acquire", lease.NewLock(w).Acquire)
			dsthttp.ListenAndServe(w, &http.Server{Addr: "lock:80", Handler: mux})
		})
		h.Host("store", func(w *dst.World) {
			store = lease.NewStore(w)
			mux := http.NewServeMux()
			mux.HandleFunc("POST /write", store.Write)
			dsthttp.ListenAndServe(w, &http.Server{Addr: "store:80", Handler: mux})
		})
		for _, name := range []string{"worker1", "worker2"} {
			h.Host(name, func(w *dst.World) { lease.Work(w, name) })
		}

		// After every scheduling step: the store's entries are in lease
		// order. A write under an older lease after one under a newer
		// lease means two workers held the lease at once.
		h.Always("one writer at a time", func() error {
			if store == nil {
				return nil
			}
			for i := 1; i < len(store.Entries); i++ {
				prev, e := store.Entries[i-1], store.Entries[i]
				if e.Token < prev.Token {
					return fmt.Errorf("%s wrote under lease %d after %s wrote under lease %d",
						e.Worker, e.Token, prev.Worker, prev.Token)
				}
			}
			return nil
		})
	})
}

// #endregion test

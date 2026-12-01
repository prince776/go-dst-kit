package graceful_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/contrib/graceful"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsthttp"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
)

// closeOnTerm is the plant: on SIGTERM it Closes the server, cutting the
// requests in progress, instead of shutting down.
func closeOnTerm(w *dst.World, ln net.Listener, h http.Handler, _ time.Duration) error {
	srv := dsthttp.NewServer(w, h)
	ctx, stop := dst.NotifyContext(w, context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	w.Go(func() { srv.Serve(ln) })
	dst.Done(ctx).Recv()
	return srv.Close()
}

func harness(serve func(*dst.World, net.Listener, http.Handler, time.Duration) error) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		started, answered := map[string]bool{}, map[string]bool{}
		h.Host("api", func(w *dst.World) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /req/{id}", func(rw http.ResponseWriter, r *http.Request) {
				started[r.PathValue("id")] = true
				w.Sleep(30 * time.Millisecond)
				rw.Write([]byte("ok " + r.PathValue("id")))
			})
			ln, err := w.Net().Listen("tcp", "api:80")
			if err != nil {
				return
			}
			serve(w, ln, mux, 2*time.Second)
		})
		h.Go(func(w *dst.World) {
			cli := dsthttp.Client(w)
			for i := 0; h.Phase() == dsttest.Faulty; i++ {
				id := fmt.Sprint(i)
				ctx, cancel := dst.WithTimeout(w, context.Background(), time.Second)
				req, _ := http.NewRequestWithContext(ctx, "GET", "http://api:80/req/"+id, nil)
				if resp, err := cli.Do(req); err == nil {
					b, err := io.ReadAll(resp.Body)
					resp.Body.Close()
					answered[id] = err == nil && resp.StatusCode == 200 && string(b) == "ok "+id
				}
				cancel()
				w.Sleep(10 * time.Millisecond)
			}
		})
		h.Final("no request dropped", func(*dst.World) error {
			var dropped []string
			for id := range started {
				if !answered[id] {
					dropped = append(dropped, id)
				}
			}
			if len(dropped) > 0 {
				return fmt.Errorf("%d requests started and never answered: %s", len(dropped), strings.Join(dropped[:min(5, len(dropped))], " "))
			}
			return nil
		})
	}
}

func opts(seeds int) dsttest.Options {
	return dsttest.Options{Seeds: seeds, Faults: fault.Enable("process.terminate"), FaultPhase: 5 * time.Second, RecoveryPhase: 3 * time.Second}
}

// Verifies: [no-request-dropped]
// Fails if: under process.terminate, a request whose handler started
// isn't answered in full (closeOnTerm's plant shows the check can fail).
func TestNoRequestDropped(t *testing.T) {
	dsttest.Run(t, opts(100), harness(graceful.Serve))
}

// A server that Closes on SIGTERM drops the requests in progress.
func TestPlantedCloseOnTerm(t *testing.T) {
	o := opts(50)
	o.DeterminismChecks = -1
	rep := dsttest.Sweep(o, harness(closeOnTerm))
	if len(rep.Failed) == 0 {
		t.Fatalf("%d seeds never caught a Close on SIGTERM", rep.Runs)
	}
	if f := rep.Failed[0]; !strings.Contains(f.Err.Error(), `"no request dropped"`) {
		t.Fatalf("caught at seed %d for another reason: %v", f.Seed, f.Err)
	}
}

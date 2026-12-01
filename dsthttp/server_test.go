package dsthttp_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsthttp"
	"github.com/prince776/go-dst-kit/internal/simworld"
	"github.com/prince776/go-dst-kit/realworld"
)

type result struct {
	status int
	body   string
	err    error
}

func get(cli *dst.World, ctx context.Context, url string) result {
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	resp, err := dsthttp.Client(cli).Do(req)
	if err != nil {
		return result{err: err}
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return result{resp.StatusCode, string(b), err}
}

// shutdownScenario: a request in progress when Shutdown begins is
// answered; Shutdown returns nil once it is; Serve returns
// ErrServerClosed; a new request is refused; a later Serve returns
// ErrServerClosed. Then, with a request longer than Shutdown's context,
// Shutdown returns the context's error and Close ends the request.
func shutdownScenario(srv, cli *dst.World, unit time.Duration) error {
	m := http.NewServeMux()
	var finished atomic.Bool // the handler returned
	m.HandleFunc("GET /work", func(rw http.ResponseWriter, r *http.Request) {
		srv.Sleep(2 * unit)
		rw.Write([]byte("done"))
		finished.Store(true)
	})
	m.HandleFunc("GET /long", func(rw http.ResponseWriter, r *http.Request) {
		srv.Sleep(40 * unit)
		rw.Write([]byte("late"))
	})
	for _, long := range []bool{false, true} {
		ln, err := srv.Net().Listen("tcp", "localhost:0")
		if err != nil {
			return err
		}
		url := "http://" + ln.Addr().String()
		s := dsthttp.NewServer(srv, m)
		served := dst.MakeChan[error](cli, 1)
		srv.Go(func() { served.Send(s.Serve(ln)) })
		got := dst.MakeChan[result](cli, 1)
		path := "/work"
		if long {
			path = "/long"
		}
		cli.Go(func() {
			ctx, cancel := dst.WithTimeout(cli, context.Background(), 100*unit)
			defer cancel()
			got.Send(get(cli, ctx, url+path))
		})
		cli.Sleep(unit) // the handler has started
		limit := 20 * unit
		if long {
			limit = 4 * unit
		}
		ctx, cancel := dst.WithTimeout(srv, context.Background(), limit)
		err = s.Shutdown(ctx)
		cancel()
		if long {
			if !errors.Is(err, context.DeadlineExceeded) {
				return fmt.Errorf("Shutdown with a request longer than its context: %v, want DeadlineExceeded", err)
			}
			s.Close()
			if r, _ := got.Recv(); r.err == nil && r.status == 200 {
				return fmt.Errorf("Close didn't end the request in progress: %+v", r)
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("Shutdown: %v", err)
		}
		if !finished.Load() {
			return fmt.Errorf("Shutdown returned before the request in progress was handled")
		}
		if r, _ := got.Recv(); r.err != nil || r.status != 200 || r.body != "done" {
			return fmt.Errorf("the request in progress at Shutdown: %+v", r)
		}
		if err, _ := served.Recv(); !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("Serve returned %v, want ErrServerClosed", err)
		}
		ctx, cancel = dst.WithTimeout(cli, context.Background(), 5*unit)
		r := get(cli, ctx, url+"/work")
		cancel()
		if r.err == nil {
			return fmt.Errorf("a request after Shutdown was answered: %+v", r)
		}
		ln2, err := srv.Net().Listen("tcp", "localhost:0")
		if err != nil {
			return err
		}
		if err := s.Serve(ln2); !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("Serve after Shutdown: %v", err)
		}
	}
	return nil
}

// Verifies: [shutdown-finishes-inflight] [shutdown-refuses-new]
// Fails if: in either World, a request in progress when Shutdown begins
// isn't answered in full before Shutdown returns nil, Serve doesn't
// return ErrServerClosed (then, or when called later), a request after
// Shutdown is answered, or with a request longer than its context
// Shutdown doesn't return the context's error and Close leave the
// request unanswered.
func TestShutdown(t *testing.T) {
	w := realworld.New(realworld.Options{})
	if err := shutdownScenario(w, w, 20*time.Millisecond); err != nil {
		t.Fatalf("real: %v", err)
	}
	for seed := uint64(1); seed <= 20; seed++ {
		sim := simworld.New(simworld.Options{Seed: seed, MaxSteps: 1_000_000}) // a spinning Shutdown fails, not hangs
		srv := sim.Machine("srv")
		var err error
		res := sim.Run(func(w *dst.World) { err = shutdownScenario(srv.World, w, 20*time.Millisecond) })
		if res.Err != nil || err != nil {
			t.Fatalf("sim seed %d: %v %v", seed, res.Err, err)
		}
	}
}

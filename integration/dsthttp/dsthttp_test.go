package dsthttp_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/integration/dsthttp"
	"github.com/prince776/go-dst-kit/internal/simworld"
	"github.com/prince776/go-dst-kit/realworld"
)

func mux(w *dst.World) *http.ServeMux {
	m := http.NewServeMux()
	m.HandleFunc("GET /hello/{name}", func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("X-Test", "yes")
		fmt.Fprintf(rw, "hello %s", r.PathValue("name"))
	})
	m.HandleFunc("POST /echo", func(rw http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		rw.WriteHeader(http.StatusCreated)
		rw.Write([]byte(strings.ToUpper(string(b))))
	})
	m.HandleFunc("GET /slow", func(rw http.ResponseWriter, r *http.Request) {
		w.Sleep(10 * time.Second)
		rw.Write([]byte("finally"))
	})
	m.HandleFunc("GET /boom", func(http.ResponseWriter, *http.Request) { panic("handler bug") })
	return m
}

// exercise serves the mux from srv, listening on address, and calls it
// from cli.
func exercise(srv, cli *dst.World, address string) error {
	ln, err := srv.Net().Listen("tcp", address)
	if err != nil {
		return err
	}
	defer ln.Close()
	srv.Go(func() { dsthttp.Serve(srv, &http.Server{Handler: mux(srv)}, ln) })
	c := dsthttp.Client(cli, nil)
	base := "http://" + ln.Addr().String()
	get := func(method, path, body string) (int, string, http.Header, error) {
		req, _ := http.NewRequest(method, base+path, strings.NewReader(body))
		resp, err := c.Do(req)
		if err != nil {
			return 0, "", nil, err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b), resp.Header, err
	}
	checks := []struct {
		method, path, body string
		status             int
		want               string
	}{
		{"GET", "/hello/bob", "", 200, "hello bob"},
		{"POST", "/echo", "abc", 201, "ABC"},
		{"GET", "/missing", "", 404, "404 page not found\n"},
		{"HEAD", "/hello/x", "", 200, ""},
	}
	for _, ch := range checks {
		status, body, hdr, err := get(ch.method, ch.path, ch.body)
		if err != nil {
			return fmt.Errorf("%s %s: %v", ch.method, ch.path, err)
		}
		if status != ch.status || body != ch.want {
			return fmt.Errorf("%s %s: %d %q, want %d %q", ch.method, ch.path, status, body, ch.status, ch.want)
		}
		if ch.path == "/hello/bob" && hdr.Get("X-Test") != "yes" {
			return fmt.Errorf("header X-Test = %q", hdr.Get("X-Test"))
		}
	}
	return nil
}

// Verifies: [handlers-run-unchanged]
// Fails if: the same handlers and client code behave differently in the
// simulated World than on real net/http.
func TestHandlersRunUnchanged(t *testing.T) {
	w := dst.Current() // the default real World: real request contexts carry none, and FromContext falls back to it
	if err := exercise(w, w, "localhost:0"); err != nil {
		t.Fatalf("real: %v", err)
	}
	for seed := uint64(1); seed <= 20; seed++ {
		sim := simworld.New(simworld.Options{Seed: seed})
		srv := sim.Machine("srv")
		var err error
		res := sim.Run(func(w *dst.World) { err = exercise(srv.World, w, ":0") })
		if res.Err != nil || err != nil {
			t.Fatalf("sim seed %d: %v %v", seed, res.Err, err)
		}
	}
}

// Verifies: [client-honours-context]
// Fails if: a request outlives its context's deadline or cancellation.
func TestClientHonoursContext(t *testing.T) {
	for _, tc := range []struct {
		name string
		ctx  func(w *dst.World) context.Context
		want error
		max  time.Duration
	}{
		{"deadline", func(w *dst.World) context.Context {
			ctx, _ := dst.WithTimeout(w, context.Background(), 100*time.Millisecond)
			return ctx
		}, context.DeadlineExceeded, 200 * time.Millisecond},
		{"cancel", func(w *dst.World) context.Context {
			ctx, cancel := dst.WithCancel(w, context.Background())
			w.AfterFunc(50*time.Millisecond, cancel)
			return ctx
		}, context.Canceled, 200 * time.Millisecond},
		// Negative: without a deadline the request waits for the slow server.
		{"none", func(*dst.World) context.Context { return context.Background() }, nil, 11 * time.Second},
	} {
		sim := simworld.New(simworld.Options{Seed: 1})
		srv := sim.Machine("srv")
		var err error
		var took time.Duration
		res := sim.Run(func(w *dst.World) {
			ln, _ := srv.World.Net().Listen("tcp", "srv:80")
			srv.World.Go(func() { dsthttp.Serve(srv.World, &http.Server{Handler: mux(srv.World)}, ln) })
			start := w.Now()
			req, _ := http.NewRequestWithContext(tc.ctx(w), "GET", "http://srv/slow", nil)
			var resp *http.Response
			resp, err = dsthttp.Client(w, nil).Do(req)
			if err == nil {
				io.ReadAll(resp.Body)
				resp.Body.Close()
			}
			took = w.Since(start)
		})
		if res.Err != nil {
			t.Fatalf("%s: %v", tc.name, res.Err)
		}
		if !errors.Is(err, tc.want) || took > tc.max || (tc.want == nil && took < 10*time.Second) {
			t.Fatalf("%s: err %v after %v, want %v within %v", tc.name, err, took, tc.want, tc.max)
		}
	}
}

// Verifies: [handler-panic-fails-run]
// Fails if: a handler panic is swallowed in simulation.
func TestHandlerPanicFailsRun(t *testing.T) {
	sim := simworld.New(simworld.Options{Seed: 1})
	srv := sim.Machine("srv")
	res := sim.Run(func(w *dst.World) {
		ln, _ := srv.World.Net().Listen("tcp", "srv:80")
		srv.World.Go(func() { dsthttp.Serve(srv.World, &http.Server{Handler: mux(srv.World)}, ln) })
		ctx, _ := dst.WithTimeout(w, context.Background(), time.Second)
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://srv/boom", nil)
		dsthttp.Client(w, nil).Do(req)
		w.Sleep(time.Second)
	})
	if res.Err == nil || !strings.Contains(res.Err.Error(), "handler bug") {
		t.Fatalf("got %v", res.Err)
	}
}

// Verifies: [no-unpassable-option]
// DefaultClient is http.DefaultClient itself in the real World, and in a
// simulation one client per World (a setting made on it lasts, as on
// http.DefaultClient); ListenAndServe serves on the World's network, and
// http.Get-style calls through DefaultClient reach it.
// Fails if: the real World hands out another client, a simulated World a
// new one each call (or one shared with another World), or
// ListenAndServe doesn't serve.
func TestDefaultClientAndListenAndServe(t *testing.T) {
	if dsthttp.DefaultClient(realworld.New(realworld.Options{})) != http.DefaultClient {
		t.Fatal("the real World's DefaultClient isn't http.DefaultClient")
	}
	sim := simworld.New(simworld.Options{Seed: 1})
	srv := sim.Machine("srv")
	other := sim.Machine("other")
	var body string
	res := sim.Run(func(w *dst.World) {
		srv.World.Go(func() { dsthttp.ListenAndServe(srv.World, &http.Server{Addr: ":80", Handler: mux(srv.World)}) })
		c := dsthttp.DefaultClient(w)
		c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		if dsthttp.DefaultClient(w) != c || dsthttp.DefaultClient(w).CheckRedirect == nil {
			panic("a simulated World's DefaultClient isn't one client")
		}
		if dsthttp.DefaultClient(other.World) == c {
			panic("two Worlds share a DefaultClient")
		}
		for {
			resp, err := dsthttp.DefaultClient(w).Get("http://srv:80/hello/sim")
			if err != nil {
				w.Sleep(time.Millisecond) // the server may not listen yet
				continue
			}
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			body = string(b)
			return
		}
	})
	if res.Err != nil || body != "hello sim" {
		t.Fatalf("%v, body %q", res.Err, body)
	}
}

// Verifies: [ctx-carries-world]
// Fails if: in a simulation, a handlers request context does not carry
// the World of the machine serving it (dst.FromContext of it is not that
// World), or a real request.
func TestHandlerContextCarriesWorld(t *testing.T) {
	// The real World: request contexts carry none, so FromContext falls
	// back to the real World the handler runs on.
	w := dst.Current() // the default real World: real request contexts carry none, and FromContext falls back to it
	if err := serveAndCheck(w, w, "localhost:0"); err != nil {
		t.Fatal(err)
	}
	sim := simworld.New(simworld.Options{Seed: 1})
	srv := sim.Machine("srv")
	var err error
	res := sim.Run(func(cli *dst.World) { err = serveAndCheck(srv.World, cli, ":0") })
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// serveAndCheck serves a handler from srv and makes one request from cli;
// the handler checks the World its request context carries with FromContext.
func serveAndCheck(srv, cli *dst.World, address string) error {
	ln, err := srv.Net().Listen("tcp", address)
	if err != nil {
		return err
	}
	defer ln.Close()
	m := http.NewServeMux()
	m.HandleFunc("GET /world", func(rw http.ResponseWriter, r *http.Request) {
		if dst.FromContext(r.Context()) != srv {
			rw.WriteHeader(http.StatusInternalServerError)
			return
		}
		rw.Write([]byte("ok"))
	})
	srv.Go(func() { dsthttp.Serve(srv, &http.Server{Handler: m}, ln) })
	c := dsthttp.Client(cli, nil)
	resp, err := c.Get("http://" + ln.Addr().String() + "/world")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("the handler got a context without the serving World: %s", resp.Status)
	}
	return nil
}

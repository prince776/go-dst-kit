package dsthttp_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/integration/dsthttp"
	"github.com/prince776/go-dst-kit/internal/simworld"
	"github.com/prince776/go-dst-kit/realworld"
)

// inBothWorlds runs body with a server World, a client World, an address
// to listen on and a sleep, in the real World and then in a simulation.
// A sandbox that forbids binding a port (EPERM) runs the simulated half
// only; any other listener failure fails the test, so CI runs the real
// half.
func inBothWorlds(t *testing.T, body func(name string, srv, cli *dst.World, addr string)) {
	t.Helper()
	rw := realworld.New(realworld.Options{})
	ln, err := rw.Net().Listen("tcp", "127.0.0.1:0")
	switch {
	case err == nil:
		ln.Close()
		body("real", rw, rw, "127.0.0.1:0")
	case errors.Is(err, syscall.EPERM):
		t.Logf("real World skipped: %v", err)
	default:
		t.Fatalf("real World listener: %v", err)
	}
	sim := simworld.New(simworld.Options{Seed: 1})
	srv := sim.Machine("srv")
	res := sim.Run(func(w *dst.World) { body("sim", srv.World, w, "srv:80") })
	if res.Err != nil {
		t.Fatalf("sim: %v", res.Err)
	}
}

// Verifies: [handler-ctx-ends-with-client]
// Fails if: a handler waiting on its request's context keeps waiting
// after the client gave up (it should end within moments of the client's
// 100ms deadline, not at its own 1h timer), or the context ends while the
// client is still waiting (the negative: a client that waits 2s sees the
// handler answer after 1s, its context alive).
func TestHandlerContextEndsWithClient(t *testing.T) {
	inBothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		ln, err := srv.Net().Listen("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		ended := dst.MakeChan[string](srv, 4)
		mux := http.NewServeMux()
		mux.HandleFunc("/poll", func(rw http.ResponseWriter, r *http.Request) {
			fired := false
			dst.Select2(srv, dst.OnDone(r.Context(), nil), dst.OnRecv(srv.After(time.Hour), func(time.Time, bool) { fired = true }))
			ended.Send(fmt.Sprint("poll timer fired: ", fired))
		})
		mux.HandleFunc("/wait", func(rw http.ResponseWriter, r *http.Request) {
			io.ReadAll(r.Body) // the body is read: the watch is on
			dst.Select2(srv, dst.OnDone(r.Context(), nil), dst.OnRecv(srv.After(time.Second), nil))
			ended.Send(fmt.Sprint("wait ctx err: ", r.Context().Err()))
			fmt.Fprint(rw, "answered")
		})
		srv.Go(func() { dsthttp.Serve(srv, &http.Server{Handler: mux}, ln) })
		c := dsthttp.Client(cli, nil)
		base := "http://" + ln.Addr().String()

		ctx, cancel := dst.WithTimeout(cli, context.Background(), 100*time.Millisecond)
		req, _ := http.NewRequestWithContext(ctx, "GET", base+"/poll", nil)
		start := cli.Now()
		if _, err := c.Do(req); err == nil {
			t.Fatalf("%s: /poll answered", name)
		}
		cancel()
		got, ok := ended.Recv() // a 1h timer would fail the simulation's limit, or the test's timeout
		if took := cli.Since(start); !ok || got != "poll timer fired: false" || took > 10*time.Second {
			t.Fatalf("%s: handler after the client left: %q after %v", name, got, took)
		}

		ctx2, cancel2 := dst.WithTimeout(cli, context.Background(), 2*time.Second)
		defer cancel2()
		req2, _ := http.NewRequestWithContext(ctx2, "POST", base+"/wait", strings.NewReader("body"))
		resp, err := c.Do(req2)
		if err != nil {
			t.Fatalf("%s: /wait: %v", name, err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if got, _ := ended.Recv(); got != "wait ctx err: <nil>" || string(b) != "answered" {
			t.Fatalf("%s: a waiting client's handler: %q, body %q", name, got, b)
		}
	})
}

// Verifies: [flush-streams]
// Fails if: a client doesn't get the status, headers and the first event
// of a stream while its handler still runs (blocked until the client has
// read that event), or the stream's later events and end are lost, with
// a chunked body or with the handler's own Content-Length; or a handler
// that never flushes is streamed (the negative: its Content-Length is
// set, as a buffered response's is).
func TestFlushStreams(t *testing.T) {
	inBothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		ln, err := srv.Net().Listen("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		read := dst.MakeChan[struct{}](srv, 0) // the client read the first event
		mux := http.NewServeMux()
		mux.HandleFunc("/events", func(rw http.ResponseWriter, r *http.Request) {
			rw.Header().Set("Content-Type", "text/event-stream")
			if r.URL.Query().Get("len") != "" {
				rw.Header().Set("Content-Length", "14")
			}
			fmt.Fprint(rw, "data: one\n\n")
			rw.(http.Flusher).Flush()
			read.Recv() // blocks until the client has the first event
			fmt.Fprint(rw, "two")
		})
		mux.HandleFunc("/plain", func(rw http.ResponseWriter, r *http.Request) { fmt.Fprint(rw, "plain") })
		srv.Go(func() { dsthttp.Serve(srv, &http.Server{Handler: mux}, ln) })
		c := dsthttp.Client(cli, nil)
		base := "http://" + ln.Addr().String()
		for _, q := range []string{"", "?len=1"} {
			ctx, cancel := dst.WithTimeout(cli, context.Background(), 5*time.Second)
			req, _ := http.NewRequestWithContext(ctx, "GET", base+"/events"+q, nil)
			resp, err := c.Do(req)
			if err != nil {
				cancel()
				t.Fatalf("%s%s: the stream's headers never came: %v", name, q, err)
			}
			br := bufio.NewReader(resp.Body)
			line, err := br.ReadString('\n')
			if err != nil || line != "data: one\n" || resp.Header.Get("Content-Type") != "text/event-stream" {
				cancel()
				t.Fatalf("%s%s: first event %q, %v, header %v", name, q, line, err, resp.Header)
			}
			read.Send(struct{}{})
			rest, err := io.ReadAll(br)
			resp.Body.Close()
			cancel()
			chunked := len(resp.TransferEncoding) > 0 && resp.TransferEncoding[0] == "chunked"
			if err != nil || string(rest) != "\ntwo" || chunked != (q == "") {
				t.Fatalf("%s%s: rest %q, %v, transfer encoding %v", name, q, rest, err, resp.TransferEncoding)
			}
		}
		resp, err := c.Get(base + "/plain")
		if err != nil {
			t.Fatalf("%s: /plain: %v", name, err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(b) != "plain" || resp.ContentLength != 5 {
			t.Fatalf("%s: /plain: %q, Content-Length %d", name, b, resp.ContentLength)
		}
	})
}

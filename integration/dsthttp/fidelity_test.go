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
)

// listenAndServe serves srv on a new listener at addr and returns its
// URL; served receives what Serve returned.
func listenAndServe(t *testing.T, w *dst.World, addr string, srv *http.Server) (url string, served dst.Chan[error]) {
	t.Helper()
	ln, err := w.Net().Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	served = dst.MakeChan[error](w, 1)
	w.Go(func() { served.Send(dsthttp.Serve(w, srv, ln)) })
	return "http://" + ln.Addr().String(), served
}

// read is a GET's body, or its error.
func read(c *http.Client, url string) (string, error) {
	resp, err := c.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return string(b), err
}

// authRT is a user's middleware: it adds a header and sends through
// next.
type authRT struct{ next http.RoundTripper }

func (a authRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "token")
	return a.next.RoundTrip(r)
}

// Verifies: [client-transport-kept]
// Fails if: a client's own RoundTripper is dropped (the server doesn't
// get its header, with or without a Timeout, or a fake's answer isn't
// the client's), or a client with an *http.Transport gets no answer, in
// either World.
func TestClientKeepsRoundTripper(t *testing.T) {
	inBothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		s := &http.Server{Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			io.WriteString(rw, "auth="+r.Header.Get("Authorization"))
		})}
		url, _ := listenAndServe(t, srv, addr, s)
		defer dsthttp.Close(srv, s)
		for _, c := range []struct {
			c    *http.Client
			want string
		}{
			{&http.Client{Transport: authRT{dsthttp.Transport(cli, nil)}}, "auth=token"},
			{&http.Client{Transport: authRT{dsthttp.Transport(cli, nil)}, Timeout: time.Minute}, "auth=token"},
			{&http.Client{Transport: &http.Transport{}}, "auth="},
			{&http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("fake")), Request: r}, nil
			})}, "fake"},
		} {
			got, err := read(dsthttp.Client(cli, c.c), url)
			if err != nil || got != c.want {
				t.Errorf("%s: a client with %T: %q, %v; want %q", name, c.c.Transport, got, err, c.want)
			}
		}
	})
}

// Verifies: [client-transport-kept]
// Fails if: a simulated run whose client's RoundTripper sends through an
// *http.Transport, the operating system's network, doesn't fail saying
// so.
func TestRoundTripperOutsideSimulationFails(t *testing.T) {
	for _, next := range []http.RoundTripper{http.DefaultTransport, &http.Transport{}} {
		res := simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
			c := dsthttp.Client(w, &http.Client{Transport: authRT{next}})
			read(c, "http://127.0.0.1:1/")
		})
		if res.Err == nil || !strings.Contains(res.Err.Error(), "outside the simulation") {
			t.Errorf("the run: %v, want it failed for leaving the simulation", res.Err)
		}
	}
}

// Verifies: [write-timeout-ends-response]
// Fails if: with a WriteTimeout the handler outlives, a client gets an
// answer or an error other than io.EOF, a large write by the handler
// after it succeeds, the handler's context goes on after that failed
// write, or a streaming handler's doesn't end when its writes fail; or a
// handler within the timeout isn't answered. In either World.
func TestWriteTimeoutEndsResponse(t *testing.T) {
	inBothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		wrote := dst.MakeChan[string](srv, 4)
		mux := http.NewServeMux()
		mux.HandleFunc("/fast", func(rw http.ResponseWriter, r *http.Request) { io.WriteString(rw, "fast") })
		mux.HandleFunc("/slow", func(rw http.ResponseWriter, r *http.Request) {
			srv.Sleep(600 * time.Millisecond)
			_, small := io.WriteString(rw, "too late")
			_, large := rw.Write(make([]byte, 1<<16))
			// net/http ends the context as the write fails.
			dst.Select2(srv, dst.OnDone(r.Context(), nil), dst.OnRecv(srv.After(5*time.Second), nil))
			wrote.Send(fmt.Sprintf("small failed %v, large failed %v, ctx %v", small != nil, large != nil, r.Context().Err()))
		})
		mux.HandleFunc("/stream", func(rw http.ResponseWriter, r *http.Request) {
			for i := 0; i < 100 && r.Context().Err() == nil; i++ {
				io.WriteString(rw, "tick\n")
				rw.(http.Flusher).Flush()
				srv.Sleep(100 * time.Millisecond)
			}
			wrote.Send(fmt.Sprintf("ctx %v", r.Context().Err()))
		})
		s := &http.Server{Handler: mux, WriteTimeout: 300 * time.Millisecond}
		url, _ := listenAndServe(t, srv, addr, s)
		defer dsthttp.Close(srv, s)
		// One connection per request in both: net/http sends a GET again
		// when a kept-alive connection closes on it.
		c := dsthttp.Client(cli, &http.Client{Transport: &http.Transport{DisableKeepAlives: true}})

		if got, err := read(c, url+"/fast"); err != nil || got != "fast" {
			t.Fatalf("%s: /fast: %q, %v", name, got, err)
		}
		if got, err := read(c, url+"/slow"); !errors.Is(err, io.EOF) {
			t.Errorf("%s: /slow: %q, %v, want io.EOF", name, got, err)
		}
		if got, _ := wrote.Recv(); got != "small failed false, large failed true, ctx context canceled" {
			t.Errorf("%s: /slow's handler: %s", name, got)
		}
		if got, err := read(c, url+"/stream"); err == nil {
			t.Errorf("%s: /stream ended cleanly: %q", name, got)
		}
		if got, _ := wrote.Recv(); got != "ctx context canceled" {
			t.Errorf("%s: /stream's handler: %s", name, got)
		}
	})
}

// Verifies: [close-cuts]
// Fails if: after Close, while its handler is still running, a waiting
// client doesn't get io.EOF, a client reading a stream (under a
// WriteTimeout) doesn't get an error, or the handler's context goes on
// or its Flush succeeds; in either World.
func TestCloseCutsAtOnce(t *testing.T) {
	inBothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		for _, path := range []string{"/wait", "/stream"} {
			entered := dst.MakeChan[struct{}](srv, 1)
			release := dst.MakeChan[struct{}](srv, 0)
			handler := dst.MakeChan[string](srv, 1)
			s := &http.Server{WriteTimeout: time.Minute, Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/stream" {
					io.WriteString(rw, "one")
					rw.(http.Flusher).Flush()
				}
				entered.Send(struct{}{})
				release.Recv() // still running when the client is told
				// The client can hear of it before net/http's server does.
				for i := 0; i < 500 && r.Context().Err() == nil; i++ {
					srv.Sleep(10 * time.Millisecond)
				}
				ctxErr := r.Context().Err()
				io.WriteString(rw, "two")
				ferr := http.NewResponseController(rw).Flush()
				handler.Send(fmt.Sprintf("ctx %v, flush failed %v", ctxErr, ferr != nil))
			})}
			url, _ := listenAndServe(t, srv, addr, s)

			type answer struct {
				body string
				err  error
			}
			got := dst.MakeChan[answer](cli, 1)
			cli.Go(func() {
				body, err := read(dsthttp.Client(cli, &http.Client{Timeout: 5 * time.Second}), url+path)
				got.Send(answer{body, err})
			})
			entered.Recv()
			cli.Sleep(100 * time.Millisecond) // the stream's first part arrives
			dsthttp.Close(srv, s)
			a, _ := got.Recv()
			switch {
			case path == "/wait" && !errors.Is(a.err, io.EOF):
				t.Errorf("%s %s: %q, %v, want io.EOF", name, path, a.body, a.err)
			case path == "/stream" && (a.body != "one" || !errors.Is(a.err, io.ErrUnexpectedEOF)):
				t.Errorf("%s %s: %q, %v, want one and an unexpected EOF", name, path, a.body, a.err)
			}
			release.Close()
			if h, _ := handler.Recv(); h != "ctx context canceled, flush failed true" {
				t.Errorf("%s %s: the handler: %s", name, path, h)
			}
		}
	})
}

// Verifies: [server-options-modelled]
// Fails if: a client's Timeout starts again at a redirect (four requests
// of 400ms are answered under a Timeout of 1s), or a request whose
// redirects fit in the Timeout, or the next request of the same client,
// isn't answered; in either World.
func TestClientTimeoutSpansRedirects(t *testing.T) {
	inBothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		s := &http.Server{Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			srv.Sleep(400 * time.Millisecond)
			if left := r.URL.Path[1:]; left != "" {
				http.Redirect(rw, r, "/"+left[1:], http.StatusFound)
				return
			}
			io.WriteString(rw, "done")
		})}
		url, _ := listenAndServe(t, srv, addr, s)
		defer dsthttp.Close(srv, s)
		c := dsthttp.Client(cli, &http.Client{Timeout: time.Second})
		for range 2 { // each request has its own Timeout
			if got, err := read(c, url+"/x"); err != nil || got != "done" {
				t.Errorf("%s: one redirect, 800ms: %q, %v", name, got, err)
			}
		}
		start := cli.Now()
		got, err := read(c, url+"/xxx")
		if took := cli.Since(start); !errors.Is(err, context.DeadlineExceeded) || took > 1400*time.Millisecond {
			t.Errorf("%s: three redirects, 1.6s: %q, %v after %v, want the deadline at 1s", name, got, err, took)
		}
	})
}

// Verifies: [serve-returns-on-shutdown]
// Fails if: after Shutdown begins, Serve doesn't return
// http.ErrServerClosed while a handler is still running, or Shutdown
// returns before that handler ends; in either World.
func TestServeReturnsAsShutdownBegins(t *testing.T) {
	inBothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		entered := dst.MakeChan[struct{}](srv, 1)
		release := dst.MakeChan[struct{}](srv, 0)
		s := &http.Server{Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			entered.Send(struct{}{})
			release.Recv()
			io.WriteString(rw, "drained")
		})}
		url, served := listenAndServe(t, srv, addr, s)
		got := dst.MakeChan[string](cli, 1)
		cli.Go(func() {
			body, err := read(dsthttp.Client(cli, nil), url)
			got.Send(fmt.Sprint(body, " ", err))
		})
		entered.Recv()

		down := dst.MakeChan[error](srv, 1)
		srv.Go(func() { down.Send(dsthttp.Shutdown(srv, s, context.Background())) })
		ctx, cancel := dst.WithTimeout(srv, context.Background(), 5*time.Second)
		defer cancel()
		dst.Select2(srv,
			dst.OnRecv(served, func(err error, _ bool) {
				if err != http.ErrServerClosed {
					t.Errorf("%s: Serve returned %v", name, err)
				}
			}),
			dst.OnDone(ctx, func() { t.Errorf("%s: Serve waits for the handler", name) }))
		srv.Sleep(100 * time.Millisecond)
		if _, _, returned := down.TryRecv(); returned {
			t.Errorf("%s: Shutdown returned with a handler running", name)
		}
		release.Close()
		if err, _ := down.Recv(); err != nil {
			t.Errorf("%s: Shutdown: %v", name, err)
		}
		if b, _ := got.Recv(); b != "drained <nil>" {
			t.Errorf("%s: the call in flight: %s", name, b)
		}
	})
}

// Verifies: [client-transport-kept]
// Fails if: a client's RoundTripper answering with no Body, no response
// at all, or a length and no Body, is taken differently from net/http
// (an empty body, or net/http's error), with or without a Timeout, or
// panics; in either World.
func TestRoundTripperWithoutBody(t *testing.T) {
	inBothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		for _, c := range []struct {
			resp *http.Response
			want string
		}{
			{&http.Response{StatusCode: 204}, `"" <nil>`},
			{nil, `"" Get "http://x/": http: RoundTripper implementation (dsthttp_test.roundTripperFunc) returned a nil *Response with a nil error`},
			{&http.Response{StatusCode: 200, ContentLength: 5}, `"" Get "http://x/": http: RoundTripper implementation (dsthttp_test.roundTripperFunc) returned a *Response with content length 5 but a nil Body`},
		} {
			for _, timeout := range []time.Duration{0, time.Second} {
				rt := roundTripperFunc(func(*http.Request) (*http.Response, error) {
					if c.resp == nil {
						return nil, nil
					}
					r := *c.resp
					return &r, nil
				})
				body, err := read(dsthttp.Client(cli, &http.Client{Timeout: timeout, Transport: rt}), "http://x/")
				if got := fmt.Sprintf("%q %v", body, err); got != c.want {
					t.Errorf("%s, Timeout %v: %s, want %s", name, timeout, got, c.want)
				}
			}
		}
	})
}

// Verifies: [close-cuts], [handler-ctx-ends-with-client]
// Fails if: a handler whose read of its request body fails, because the
// server was closed or the client went away, has a context that goes on;
// or it ends while the read is still waiting; in either World.
func TestFailedBodyReadEndsContext(t *testing.T) {
	inBothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		for _, cut := range []string{"close", "client gone"} {
			ctxs := dst.MakeChan[context.Context](srv, 1)
			got := dst.MakeChan[string](srv, 1)
			s := &http.Server{Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				ctxs.Send(r.Context())
				_, err := io.ReadAll(r.Body)
				got.Send(fmt.Sprintf("read failed %v, ctx %v", err != nil, r.Context().Err()))
			})}
			url, _ := listenAndServe(t, srv, addr, s)
			c, err := cli.Net().Dial("tcp", strings.TrimPrefix(url, "http://"))
			if err != nil {
				t.Fatal(err)
			}
			// Three bytes of a body of ten.
			io.WriteString(c, "POST / HTTP/1.1\r\nHost: x\r\nContent-Length: 10\r\n\r\nabc")
			ctx, _ := ctxs.Recv()
			srv.Sleep(100 * time.Millisecond)
			if err := ctx.Err(); err != nil {
				t.Errorf("%s %s: the context ended during the read: %v", name, cut, err)
			}
			if cut == "close" {
				dsthttp.Close(srv, s)
			} else {
				c.Close()
			}
			if g, _ := got.Recv(); g != "read failed true, ctx context canceled" {
				t.Errorf("%s %s: the handler: %s", name, cut, g)
			}
			c.Close()
			dsthttp.Close(srv, s)
			// The same address serves the next round.
			addr = strings.Replace(addr, "srv:80", "srv:81", 1)
		}
	})
}

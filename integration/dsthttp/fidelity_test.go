package dsthttp_test

import (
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

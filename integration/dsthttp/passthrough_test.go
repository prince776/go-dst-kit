package dsthttp_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"syscall"
	"testing"

	"github.com/prince776/go-dst-kit/integration/dsthttp"
	"github.com/prince776/go-dst-kit/realworld"
)

// Verifies: [no-unpassable-option]
// Fails if: the real World hands anything but the objects given (a
// Transport that isn't the one passed, a Client that isn't the one
// passed, a DefaultClient that isn't http.DefaultClient), or serves
// with anything but the *http.Server passed: a client's own
// RoundTripper must see the request, a server's BaseContext must
// supply its value to the handler.
func TestRealWorldPassthrough(t *testing.T) {
	w := realworld.New(realworld.Options{})

	// Transport(w, base) is base; Transport(w, nil) is
	// http.DefaultTransport.
	base := &http.Transport{}
	if dsthttp.Transport(w, base) != http.RoundTripper(base) {
		t.Fatal("Transport(w, base) isn't base")
	}
	if dsthttp.Transport(w, nil) != http.DefaultTransport {
		t.Fatal("Transport(w, nil) isn't http.DefaultTransport")
	}

	// Client(w, c) is c; Client(w, nil) is http.DefaultClient;
	// DefaultClient(w) is http.DefaultClient.
	c := &http.Client{}
	if dsthttp.Client(w, c) != c {
		t.Fatal("Client(w, c) isn't c")
	}
	if dsthttp.Client(w, nil) != http.DefaultClient || dsthttp.DefaultClient(w) != http.DefaultClient {
		t.Fatal("Client(w, nil) or DefaultClient(w) isn't http.DefaultClient")
	}

	// A client's own RoundTripper sees the request, as it would.
	errMarked := errors.New("marked round trip")
	rt := roundTripperFunc(func(*http.Request) (*http.Response, error) { return nil, errMarked })
	if _, err := dsthttp.Client(w, &http.Client{Transport: rt}).Get("http://x/"); !errors.Is(err, errMarked) {
		t.Fatalf("a client doesn't keep its RoundTripper: %v", err)
	}

	// Serve uses the *http.Server given: its BaseContext supplies the
	// value the handler asks for. (A real server listens on the OS
	// network, which the sandbox may refuse.)
	srv := &http.Server{
		Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if r.Context().Value(ctxKey{}) != "from-base-context" {
				t.Error("the handler's context isn't srv.BaseContext's")
			}
			io.WriteString(rw, "ok")
		}),
		BaseContext: func(net.Listener) context.Context {
			return context.WithValue(context.Background(), ctxKey{}, "from-base-context")
		},
	}
	ln, err := w.Net().Listen("tcp", "127.0.0.1:0")
	if errors.Is(err, syscall.EPERM) {
		t.Skipf("no real listener in this sandbox: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go dsthttp.Serve(w, srv, ln)
	resp, err := dsthttp.DefaultClient(w).Get("http://" + ln.Addr().String() + "/")
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if err := dsthttp.Shutdown(w, srv, context.Background()); err != nil {
		t.Fatal(err)
	}
}

type ctxKey struct{}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

package dsthttp_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"testing"
	"time"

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

// Verifies: [no-unpassable-option], [own-net-through-it]
// Fails if: with a network of the program's own (realworld.Options.Net),
// Client drops any field of the client given (Timeout, Jar,
// CheckRedirect), drops its *http.Transport's settings, or replaces a
// RoundTripper of its own; or its transport dials anything but that
// network (the negative: a request through it reaches the network, which
// refuses it).
func TestOwnNetClientKeepsFields(t *testing.T) {
	n := &refuseNet{}
	w := realworld.New(realworld.Options{Net: n})
	jar := &memJar{}
	redirected := false
	base := &http.Transport{MaxIdleConnsPerHost: 7, DisableCompression: true, ResponseHeaderTimeout: 3 * time.Second}
	c := &http.Client{
		Timeout:       42 * time.Second,
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { redirected = true; return nil },
		Transport:     base,
	}
	got := dsthttp.Client(w, c)
	if got.Timeout != c.Timeout || got.Jar != http.CookieJar(jar) || got.CheckRedirect == nil {
		t.Fatalf("Client dropped a field: Timeout %v, Jar %v, CheckRedirect set %v", got.Timeout, got.Jar, got.CheckRedirect != nil)
	}
	got.CheckRedirect(nil, nil)
	if !redirected {
		t.Error("Client's CheckRedirect isn't the one given")
	}
	tr, ok := got.Transport.(*http.Transport)
	if !ok || tr == base {
		t.Fatalf("Client's Transport is %T (the given one: %v); want a clone dialing the World's network", got.Transport, tr == base)
	}
	if tr.MaxIdleConnsPerHost != 7 || !tr.DisableCompression || tr.ResponseHeaderTimeout != 3*time.Second {
		t.Errorf("the Transport's settings were dropped: %+v", tr)
	}
	if _, err := got.Get("http://127.0.0.1:1/"); !errors.Is(err, errRefusedNet) || n.dials != 1 {
		t.Errorf("a request: %v after %d dials, want the World's network's refusal", err, n.dials)
	}
	if base.DialContext != nil {
		t.Error("the caller's Transport was changed")
	}

	// No Transport: DefaultTransport's settings, through the network.
	got = dsthttp.Client(w, &http.Client{Timeout: time.Second})
	if got.Timeout != time.Second {
		t.Errorf("Timeout dropped: %v", got.Timeout)
	}
	if _, err := got.Get("http://127.0.0.1:1/"); !errors.Is(err, errRefusedNet) || n.dials != 2 {
		t.Errorf("a request with no Transport: %v after %d dials, want the World's network's refusal", err, n.dials)
	}

	// A RoundTripper of the caller's own is kept.
	errMarked := errors.New("marked round trip")
	rt := roundTripperFunc(func(*http.Request) (*http.Response, error) { return nil, errMarked })
	if _, err := dsthttp.Client(w, &http.Client{Transport: rt}).Get("http://x/"); !errors.Is(err, errMarked) {
		t.Errorf("a client's own RoundTripper was replaced: %v", err)
	}
}

// refuseNet is a network of the program's own that refuses every dial.
type refuseNet struct{ dials int }

var errRefusedNet = errors.New("refuseNet: refused")

func (n *refuseNet) Listen(string, string) (net.Listener, error) { return nil, errRefusedNet }
func (n *refuseNet) Dial(string, string) (net.Conn, error)       { n.dials++; return nil, errRefusedNet }
func (n *refuseNet) DialContext(context.Context, string, string) (net.Conn, error) {
	n.dials++
	return nil, errRefusedNet
}
func (n *refuseNet) ListenPacket(string, string) (net.PacketConn, error) { return nil, errRefusedNet }

// memJar is a cookie jar that keeps nothing.
type memJar struct{}

func (*memJar) SetCookies(*url.URL, []*http.Cookie) {}
func (*memJar) Cookies(*url.URL) []*http.Cookie     { return nil }

type ctxKey struct{}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

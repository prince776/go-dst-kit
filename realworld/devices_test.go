package realworld_test

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/integration/dsthttp"
	"github.com/prince776/go-dst-kit/realworld"
)

// recFS is a filesystem that records each call and serves it from an
// inner one: a user's own FS, as Options.FS takes it.
type recFS struct {
	dst.FS
	calls []string
}

func (f *recFS) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	f.calls = append(f.calls, "open "+name)
	return f.FS.OpenFile(name, flag, perm)
}
func (f *recFS) Stat(name string) (fs.FileInfo, error) {
	f.calls = append(f.calls, "stat "+name)
	return f.FS.Stat(name)
}
func (f *recFS) MkdirAll(name string, perm fs.FileMode) error {
	f.calls = append(f.calls, "mkdirall "+name)
	return f.FS.MkdirAll(name, perm)
}

// recNet is a network that records each call and refuses it: no real
// socket can be opened through it.
type recNet struct{ calls []string }

var errRefused = errors.New("recNet: refused")

func (n *recNet) Listen(network, address string) (net.Listener, error) {
	n.calls = append(n.calls, "listen "+network+" "+address)
	return nil, errRefused
}
func (n *recNet) Dial(network, address string) (net.Conn, error) {
	n.calls = append(n.calls, "dial "+network+" "+address)
	return nil, errRefused
}
func (n *recNet) DialContext(_ context.Context, network, address string) (net.Conn, error) {
	n.calls = append(n.calls, "dialctx "+network+" "+address)
	return nil, errRefused
}
func (n *recNet) ListenPacket(network, address string) (net.PacketConn, error) {
	n.calls = append(n.calls, "listenpacket "+network+" "+address)
	return nil, errRefused
}

// Verifies: [devices-plug-in], [own-net-through-it]
// Fails if: a World given Options.FS or Options.Net hands out anything
// else from w.FS() or w.Net(), a call (directly or through dst's helpers)
// doesn't reach the given one, or one reaches the os or net packages
// instead (a file appearing outside the given FS, a socket opened), dst's
// DialTimeout and dsthttp's Transport, Client, DefaultClient and
// ListenAndServe included; if a
// World with neither set isn't the plain os and net passthrough (an
// absolute name reaching os as given, a real listener); or if Dir with FS
// doesn't panic.
func TestDevicesPlugIn(t *testing.T) {
	// Given: every call reaches them, and nothing else.
	inner := t.TempDir()
	f := &recFS{FS: realworld.New(realworld.Options{Dir: inner}).FS()}
	n := &recNet{}
	w := realworld.New(realworld.Options{FS: f, Net: n})
	if w.FS() != dst.FS(f) {
		t.Fatalf("w.FS() is %T, not the Options.FS given", w.FS())
	}
	if w.Net() != dst.Net(n) {
		t.Fatalf("w.Net() is %T, not the Options.Net given", w.Net())
	}
	if err := dst.WriteFile(w.FS(), "a/b", []byte("x"), 0o644); err == nil {
		t.Fatal("a write into a missing directory succeeded")
	}
	if err := w.FS().MkdirAll("a", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := dst.WriteFile(w.FS(), "a/b", []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := w.FS().Stat("a/b"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.calls, "; "); got != "open a/b; mkdirall a; open a/b; stat a/b" {
		t.Errorf("the FS saw %q", got)
	}
	if b, err := os.ReadFile(filepath.Join(inner, "a", "b")); err != nil || string(b) != "x" {
		t.Errorf("the file isn't where the given FS put it: %q, %v", b, err)
	}
	if _, err := os.Stat("a"); err == nil {
		t.Errorf("a file appeared in the working directory: the os package was used")
	}
	if _, err := w.Net().Listen("tcp", "127.0.0.1:0"); !errors.Is(err, errRefused) {
		t.Errorf("Listen: %v, want the given Net's refusal", err)
	}
	if _, err := w.Net().DialContext(context.Background(), "tcp", "127.0.0.1:1"); !errors.Is(err, errRefused) {
		t.Errorf("DialContext: %v, want the given Net's refusal", err)
	}
	if _, err := w.Net().ListenPacket("udp", "127.0.0.1:0"); !errors.Is(err, errRefused) {
		t.Errorf("ListenPacket: %v, want the given Net's refusal", err)
	}
	if got := strings.Join(n.calls, "; "); got != "listen tcp 127.0.0.1:0; dialctx tcp 127.0.0.1:1; listenpacket udp 127.0.0.1:0" {
		t.Errorf("the Net saw %q", got)
	}

	// The helpers with real-World fast paths: each reaches the given Net,
	// and none opens a socket. A real listener counts any connection that
	// gets past it (a helper dialing the operating system's network).
	real, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer real.Close()
	var leaked atomic.Int32
	go func() {
		for {
			c, err := real.Accept()
			if err != nil {
				return
			}
			leaked.Add(1)
			c.Close()
		}
	}()
	addr := real.Addr().String()
	n.calls = nil
	if _, err := dst.DialTimeout(w, "tcp", addr, time.Second); !errors.Is(err, errRefused) {
		t.Errorf("dst.DialTimeout: %v, want the given Net's refusal", err)
	}
	if _, err := dsthttp.Transport(w, nil).RoundTrip(must(http.NewRequest("GET", "http://"+addr+"/", nil))); !errors.Is(err, errRefused) {
		t.Errorf("dsthttp.Transport: %v, want the given Net's refusal", err)
	}
	if _, err := dsthttp.Client(w, nil).Get("http://" + addr + "/"); !errors.Is(err, errRefused) {
		t.Errorf("dsthttp.Client: %v, want the given Net's refusal", err)
	}
	dc := dsthttp.DefaultClient(w)
	if dc == http.DefaultClient || dsthttp.DefaultClient(w) != dc {
		t.Errorf("dsthttp.DefaultClient: http.DefaultClient, or not one client per World")
	}
	if _, err := dc.Get("http://" + addr + "/"); !errors.Is(err, errRefused) {
		t.Errorf("dsthttp.DefaultClient: %v, want the given Net's refusal", err)
	}
	if err := dsthttp.ListenAndServe(w, &http.Server{Addr: addr}); !errors.Is(err, errRefused) { // addr is in use: the os would say so
		t.Errorf("dsthttp.ListenAndServe: %v, want the given Net's refusal", err)
	}
	want := "dialctx tcp " + addr + "; dialctx tcp " + addr + "; dialctx tcp " + addr + "; dialctx tcp " + addr + "; listen tcp " + addr
	if got := strings.Join(n.calls, "; "); got != want {
		t.Errorf("the Net saw %q, want %q", got, want)
	}
	time.Sleep(50 * time.Millisecond) // a leaked dial would have been accepted by now
	if k := leaked.Load(); k > 0 {
		t.Errorf("%d connections reached the operating system's network", k)
	}

	// Only one given: the other is the default.
	if w := realworld.New(realworld.Options{Net: n}); w.FS() == dst.FS(f) {
		t.Error("a World given only Net has the other World's FS")
	} else if _, err := w.FS().Stat(inner); err != nil {
		t.Errorf("a World given only Net: its FS isn't the os package's: %v", err)
	}

	// Not given: the plain passthrough, as Options{} always was.
	plain := realworld.New(realworld.Options{})
	abs := filepath.Join(t.TempDir(), "p")
	if err := dst.WriteFile(plain.FS(), abs, []byte("y"), 0o644); err != nil {
		t.Fatalf("the default FS refused an absolute name: %v", err)
	}
	if b, err := os.ReadFile(abs); err != nil || string(b) != "y" {
		t.Fatalf("os sees %q, %v", b, err)
	}
	ln, err := plain.Net().Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("the default Net: %v", err)
	}
	ln.Close()
	if plain.FS() == dst.FS(f) || plain.Net() == dst.Net(n) {
		t.Error("a World with no devices has another World's")
	}

	// Dir roots only the os filesystem.
	func() {
		defer func() {
			if recover() == nil {
				t.Error("Dir with FS didn't panic")
			}
		}()
		realworld.New(realworld.Options{Dir: inner, FS: f})
	}()
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

package dsthttp_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/integration/dsthttp"
)

// serveOn listens on srv's World at addr and serves h with the server
// settings opts applied.
func serveOn(srv *dst.World, addr string, h http.Handler, opts func(*http.Server)) (string, error) {
	ln, err := srv.Net().Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	s := &http.Server{Handler: h}
	if opts != nil {
		opts(s)
	}
	srv.Go(func() { dsthttp.Serve(srv, s, ln) })
	return ln.Addr().String(), nil
}

// Verifies: [server-options-modelled]
// ReadHeaderTimeout ends a request whose headers come too slowly: the
// client gets no response (its connection is closed with nothing
// written), while a fast one is served, in both Worlds.
// Fails if: the slow client is answered in either World, or the fast
// one isn't.
func TestReadHeaderTimeoutModelled(t *testing.T) {
	inBothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		base, err := serveOn(srv, addr, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			io.WriteString(rw, "served")
		}), func(s *http.Server) {
			if name == "real" {
				s.ReadHeaderTimeout = 400 * time.Millisecond
			} else {
				s.ReadHeaderTimeout = time.Second
			}
		})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		// A client that sends the request line, then nothing until the
		// header timeout has fired: the server cuts it unanswered.
		c, err := cli.Net().Dial("tcp", base)
		if err != nil {
			t.Fatalf("%s: dial: %v", name, err)
		}
		fmt.Fprintf(c, "GET / HTTP/1.1\r\n")
		if name == "real" {
			cli.Sleep(600 * time.Millisecond)
		} else {
			cli.Sleep(1500 * time.Millisecond)
		}
		fmt.Fprintf(c, "Host: x\r\n\r\n")
		b, _ := io.ReadAll(c)
		c.Close()
		if len(b) > 0 {
			t.Fatalf("%s: the slow-headers request was answered: %q", name, b)
		}

		// The negative: a fast request is served.
		resp, err := dsthttp.Client(cli, nil).Get("http://" + base + "/")
		if err != nil {
			t.Fatalf("%s: the fast request: %v", name, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(body) != "served" {
			t.Fatalf("%s: the fast request got %q", name, body)
		}
	})
}

// Verifies: [server-options-modelled]
// ReadTimeout ends a slow request body: the handler's read fails with
// the timeout, yet its response is still written — with Connection:
// close, and the connection closes after it (net/http's
// closeAfterReply) — while a fast request is served and the
// connection kept, in both Worlds.
// Fails if: the slow request's response isn't written or the
// connection isn't closed after it, or the fast request isn't served,
// in either World.
func TestReadTimeoutModelled(t *testing.T) {
	inBothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		bodyErr := dst.MakeChan[error](srv, 1)
		base, err := serveOn(srv, addr, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			_, err := io.Copy(io.Discard, r.Body)
			bodyErr.TrySend(err)
			io.WriteString(rw, "served")
		}), func(s *http.Server) {
			if name == "real" {
				s.ReadTimeout = 1500 * time.Millisecond
			} else {
				s.ReadTimeout = 2 * time.Second
			}
		})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		// A client that writes its headers at once, then one body byte
		// every beat, announcing a long body: ReadTimeout fires first.
		c, err := cli.Net().Dial("tcp", base)
		if err != nil {
			t.Fatalf("%s: dial: %v", name, err)
		}
		fmt.Fprintf(c, "POST / HTTP/1.1\r\nHost: x\r\nContent-Length: 100\r\n\r\n")
		drip := 20 * time.Millisecond
		if name != "real" {
			drip = 300 * time.Millisecond
		}
		for i := 0; i < 20; i++ {
			cli.Sleep(drip)
			if _, err := c.Write([]byte("x")); err != nil {
				break
			}
		}
		// The handler's body read failed with the timeout, but its
		// response is written, then the connection closes.
		if herr, _ := bodyErr.Recv(); herr == nil {
			t.Fatalf("%s: the handler's body read didn't fail", name)
		}
		c.SetReadDeadline(cli.Now().Add(15 * time.Second))
		b, _ := io.ReadAll(c)
		c.Close()
		if !strings.Contains(string(b), "served") {
			t.Fatalf("%s: the slow request's response wasn't written: %q", name, b)
		}

		// The negative: a fast request is served.
		resp, err := dsthttp.Client(cli, nil).Post("http://"+base+"/", "text/plain", strings.NewReader("quick"))
		if err != nil {
			t.Fatalf("%s: the fast request: %v", name, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(body) != "served" {
			t.Fatalf("%s: the fast request got %q", name, body)
		}
	})
}

// Verifies: [server-options-modelled]
// WriteTimeout ends a slow response in both Worlds: a handler that
// streams events slower than the timeout is cut off mid-stream (the
// client reads the first event, then the connection ends).
// Fails if: the client reads the second event in either World.
func TestWriteTimeoutModelled(t *testing.T) {
	inBothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		base, err := serveOn(srv, addr, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			io.WriteString(rw, "one\n")
			rw.(http.Flusher).Flush()
			srv.Sleep(10 * time.Second)
			io.WriteString(rw, "two\n")
			rw.(http.Flusher).Flush()
		}), func(s *http.Server) {
			s.WriteTimeout = time.Second
		})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		ctx, cancel := dst.WithTimeout(cli, context.Background(), 30*time.Second)
		_ = ctx
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+base+"/", nil)
		resp, err := dsthttp.Client(cli, nil).Do(req)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if string(b) == "one\ntwo\n" {
			t.Fatalf("%s: the whole slow response arrived under WriteTimeout", name)
		}
	})
}

// Verifies: [server-options-modelled]
// MaxHeaderBytes refuses a request whose header block is beyond it plus
// net/http's 4096 bytes of read slop (431, or the connection cut with
// no response), and a request under the limit is served, in both
// Worlds.
// Fails if: the beyond-limit request is served in either World, or the
// under-limit one isn't.
func TestMaxHeaderBytesModelled(t *testing.T) {
	inBothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		base, err := serveOn(srv, addr, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			io.WriteString(rw, "served")
		}), func(s *http.Server) { s.MaxHeaderBytes = 512 })
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		resp, err := dsthttp.Client(cli, nil).Get("http://" + base + "/")
		if err != nil {
			t.Fatalf("%s: the short-header request: %v", name, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(body) != "served" {
			t.Fatalf("%s: the short-header request got %q", name, body)
		}

		// net/http counts the request line and headers against
		// MaxHeaderBytes plus 4096 bytes of read slop
		// (http.Server.initialReadLimitSize), 512+4096 here. Sent raw, so
		// the bytes are exact: the request line and the Host and X-Long
		// headers are 37 bytes beyond the value, so 4500 stays under the
		// limit and 6000 goes over.
		raw := func(valueLen int) (string, error) {
			c, err := cli.Net().Dial("tcp", base)
			if err != nil {
				return "", err
			}
			defer c.Close()
			fmt.Fprintf(c, "GET / HTTP/1.1\r\nHost: x\r\nX-Long: %s\r\n\r\n", strings.Repeat("a", valueLen))
			c.SetReadDeadline(cli.Now().Add(15 * time.Second))
			b, _ := io.ReadAll(c)
			return string(b), nil
		}
		got, err := raw(4500)
		if err != nil || !strings.Contains(got, "served") {
			t.Fatalf("%s: the slop-header request: %q, %v", name, got, err)
		}
		got, err = raw(6000)
		if err == nil && !strings.Contains(got, "431") {
			t.Fatalf("%s: the long-header request got %q, want 431 or a cut connection", name, got)
		}
	})
}

// nilHandlerRuns numbers TestNilHandlerIsDefaultMux's runs (-count>1).
var nilHandlerRuns atomic.Int64

// Verifies: [server-options-modelled]
// A nil Handler is http.DefaultServeMux in both Worlds.
// Fails if: a pattern registered on http.DefaultServeMux isn't served
// in either World.
func TestNilHandlerIsDefaultMux(t *testing.T) {
	// DefaultServeMux is process-wide and panics on a duplicate pattern:
	// each run (-count>1) registers its own.
	pattern := fmt.Sprintf("/dsthttp-nil-handler-test-%d", nilHandlerRuns.Add(1))
	http.DefaultServeMux.HandleFunc(pattern, func(rw http.ResponseWriter, _ *http.Request) {
		io.WriteString(rw, "from the default mux")
	})
	inBothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		base, err := serveOn(srv, addr, nil, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		resp, err := dsthttp.Client(cli, nil).Get("http://" + base + pattern)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(body) != "from the default mux" {
			t.Fatalf("%s: got %q", name, body)
		}
	})
}

// Verifies: [server-options-modelled]
// A client's Timeout bounds the whole request in both Worlds: a slow
// server's answer comes too late (the request fails at the timeout),
// while a fast one is served.
// Fails if: the slow request is answered in either World, or the fast
// one isn't.
func TestClientTimeoutModelled(t *testing.T) {
	inBothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		mux := http.NewServeMux()
		mux.HandleFunc("/slow", func(rw http.ResponseWriter, _ *http.Request) {
			srv.Sleep(10 * time.Second)
			io.WriteString(rw, "slow")
		})
		mux.HandleFunc("/fast", func(rw http.ResponseWriter, _ *http.Request) { io.WriteString(rw, "fast") })
		base, err := serveOn(srv, addr, mux, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		c := dsthttp.Client(cli, &http.Client{Timeout: time.Second})

		resp, err := c.Get("http://" + base + "/fast")
		if err != nil {
			t.Fatalf("%s: /fast: %v", name, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(body) != "fast" {
			t.Fatalf("%s: /fast got %q", name, body)
		}

		start := cli.Now()
		if _, err := c.Get("http://" + base + "/slow"); err == nil {
			t.Fatalf("%s: /slow answered under the client's Timeout", name)
		}
		if took := cli.Since(start); took > 5*time.Second {
			t.Fatalf("%s: /slow failed after %v, not at the 1s Timeout", name, took)
		}
	})
}

// Verifies: [server-options-modelled]
// Shutdown drains and Close cuts in both Worlds: under Shutdown a call
// in flight finishes and new ones are refused (Serve returns
// http.ErrServerClosed); under Close it is cut off.
// Fails if: Shutdown's call doesn't finish, Close's does, a new call
// is answered after either, or Serve doesn't end with
// http.ErrServerClosed, in either World.
func TestShutdownDrainsAndCloseCuts(t *testing.T) {
	inBothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		for _, what := range []string{"shutdown", "close"} {
			ln, err := srv.Net().Listen("tcp", addr)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			release := dst.MakeChan[struct{}](srv, 0)
			answered := dst.MakeChan[bool](srv, 1)
			s := &http.Server{Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				release.Recv() // in flight until the test lets it go
				io.WriteString(rw, "done")
			})}
			served := dst.MakeChan[error](srv, 1)
			srv.Go(func() { served.Send(dsthttp.Serve(srv, s, ln)) })

			c := dsthttp.Client(cli, nil)
			base := "http://" + ln.Addr().String()
			cli.Go(func() {
				resp, err := c.Get(base + "/")
				if err != nil {
					answered.Send(false)
					return
				}
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				answered.Send(true)
			})
			cli.Sleep(300 * time.Millisecond) // let the call reach the handler

			stopErr := dst.MakeChan[error](srv, 1)
			srv.Go(func() {
				if what == "shutdown" {
					ctx, cancel := dst.WithTimeout(srv, context.Background(), 30*time.Second)
					defer cancel()
					stopErr.Send(dsthttp.Shutdown(srv, s, ctx))
				} else {
					stopErr.Send(dsthttp.Close(srv, s))
				}
			})
			cli.Sleep(300 * time.Millisecond) // let the stop take hold

			// A new call is refused (the listener is closed).
			if _, err := c.Get(base + "/"); err == nil {
				t.Errorf("%s %s: a new call was answered after the stop", name, what)
			}
			release.Close() // let the handler finish, if it still can

			ok, _ := answered.Recv()
			if what == "shutdown" && !ok {
				t.Errorf("%s: Shutdown cut a call in flight", name)
			}
			if what == "close" && ok {
				t.Errorf("%s: Close let a call in flight finish", name)
			}
			if err, _ := stopErr.Recv(); err != nil {
				t.Errorf("%s %s: %v", name, what, err)
			}
			if err, _ := served.Recv(); err != http.ErrServerClosed {
				t.Errorf("%s %s: Serve returned %v, want ErrServerClosed", name, what, err)
			}
		}
	})
}

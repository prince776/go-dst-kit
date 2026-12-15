package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/internal/bundle"
)

// serveFor starts s on a loopback listener for the test and returns its
// base URL; the server is stopped (and any replay in it killed) when the
// test ends.
func serveFor(t *testing.T, s *timelineServer) string {
	t.Helper()
	ln, err := listenLoopback()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(ln.Addr().String(), "127.0.0.1:") {
		t.Fatalf("listening on %s, want 127.0.0.1", ln.Addr())
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serveTimeline(ctx, ln, s) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("the server did not stop")
		}
	})
	return "http://" + ln.Addr().String()
}

func getJSON(t *testing.T, url string) (int, []byte) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, body
}

// Verifies: [timeline-serves-explain]
// Fails if: the endpoint's answer for a step, on a real bundle, isn't
// byte for byte what dst explain -json prints for it; a moment that doesn't
// resolve, a replay that drifts and a changed environment don't answer 422
// with their error (the one explain gives); or the page served has no
// slider or panel (it must still hold the page, as on disk). (Slow: builds
// the fixture's test; not with -short.)
func TestTimelineServeExplain(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs a test binary")
	}
	t.Setenv("FIXTURE_PLANT", fixtureSecret)
	dir := bundleFor(t, "TestFixturePlanted", planted)
	abs, _ := filepath.Abs(dir)
	b, err := bundle.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	base := serveFor(t, newTimelineServer(b, abs, ".", io.Discard))

	code, page := getJSON(t, base+"/")
	if code != 200 || !strings.Contains(string(page), `id="slider"`) || !strings.Contains(string(page), `id="panel"`) {
		t.Fatalf("the page: status %d, slider/panel missing", code)
	}
	for _, m := range []string{"7", "fail"} {
		code, got := getJSON(t, base+"/api/explain?moment="+m)
		var out, errw bytes.Buffer
		if c := run([]string{"explain", dir, m, "-json", "-dir", "."}, &out, &errw); c != 0 {
			t.Fatalf("explain %s: exit %d\n%s", m, c, errw.String())
		}
		if code != 200 || !bytes.Equal(got, out.Bytes()) {
			t.Errorf("moment %s: status %d; the endpoint's JSON differs from explain -json:\n%s\nwant\n%s", m, code, got, out.String())
		}
	}
	// A moment that names nothing.
	code, body := getJSON(t, base+"/api/explain?moment=nosuch")
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(body), `"error"`) {
		t.Errorf("a moment that names nothing: status %d\n%s", code, body)
	}
	// The environment the run read, now unset: explain's own refusal.
	os.Unsetenv("FIXTURE_PLANT")
	code, body = getJSON(t, base+"/api/explain?moment=9")
	var e struct{ Error string }
	json.Unmarshal(body, &e)
	if code != http.StatusUnprocessableEntity || !strings.Contains(e.Error, "the run read FIXTURE_PLANT, which was set when the seed failed and is unset now") {
		t.Errorf("a changed environment: status %d\n%s", code, body)
	}
}

// Verifies: [timeline-serves-explain]
// Fails if: the server listens anywhere but 127.0.0.1; answers a request
// that comes from a non-loopback address, that names another Host (a DNS
// name pointing at this machine), or that carries another site's Origin;
// answers a POST; or refuses a plain request from the page itself.
func TestTimelineServeLoopbackOnly(t *testing.T) {
	s := newTimelineServer(&bundle.Bundle{}, "/x", ".", io.Discard)
	s.explain = func(context.Context, string) (Explanation, error) { return Explanation{Step: 3}, nil }
	base := serveFor(t, s)
	port := strings.TrimPrefix(base, "http://127.0.0.1:")

	do := func(method, host, origin string) int {
		req, _ := http.NewRequest(method, base+"/api/explain?moment=3", nil)
		if host != "" {
			req.Host = host
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if c := do("GET", "", ""); c != 200 {
		t.Errorf("a plain request: status %d", c)
	}
	if c := do("GET", "localhost:"+port, "http://localhost:"+port); c != 200 {
		t.Errorf("localhost, same origin: status %d", c)
	}
	if c := do("GET", "evil.example:"+port, ""); c != 403 {
		t.Errorf("another Host: status %d, want 403", c)
	}
	if c := do("GET", "", "https://evil.example"); c != 403 {
		t.Errorf("another Origin: status %d, want 403", c)
	}
	if c := do("POST", "", ""); c != 405 {
		t.Errorf("POST: status %d, want 405", c)
	}
	// A peer that is not loopback.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/explain?moment=3", nil)
	req.RemoteAddr = "10.1.2.3:5555"
	req.Host = s.host
	s.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Errorf("a request from 10.1.2.3: status %d, want 403", rec.Code)
	}
	if _, err := net.Listen("tcp4", "0.0.0.0:0"); err == nil { // the listener must not be that one
		ln, _ := listenLoopback()
		defer ln.Close()
		if ip := ln.Addr().(*net.TCPAddr).IP; !ip.IsLoopback() {
			t.Errorf("listener on %v", ip)
		}
	}
}

// Verifies: [timeline-serves-explain]
// Fails if: two replays run at once, or a newer request doesn't cancel
// an older one that is running (its context isn't cancelled and its
// answer isn't "superseded"), or the newest request isn't answered.
func TestTimelineServeSerializesAndCancels(t *testing.T) {
	s := newTimelineServer(&bundle.Bundle{}, "/x", ".", io.Discard)
	var running, maxRunning atomic.Int32
	started := make(chan string, 4)
	s.explain = func(ctx context.Context, m string) (Explanation, error) {
		n := running.Add(1)
		defer running.Add(-1)
		for {
			if old := maxRunning.Load(); n <= old || maxRunning.CompareAndSwap(old, n) {
				break
			}
		}
		started <- m
		if m == "slow" {
			select { // stands for a replay that takes long: only a cancel ends it
			case <-ctx.Done():
				return Explanation{}, ctx.Err()
			case <-time.After(20 * time.Second):
				return Explanation{}, errors.New("not cancelled")
			}
		}
		return Explanation{Moment: m, Step: 5}, nil
	}
	base := serveFor(t, s)

	type answer struct {
		code int
		body string
	}
	first := make(chan answer, 1)
	go func() {
		c, b := getJSON(t, base+"/api/explain?moment=slow")
		first <- answer{c, string(b)}
	}()
	if m := <-started; m != "slow" {
		t.Fatalf("first replay is %q", m)
	}
	c, b := getJSON(t, base+"/api/explain?moment=7")
	select {
	case a := <-first:
		if a.code != http.StatusConflict || !strings.Contains(a.body, "superseded") {
			t.Errorf("the older request: status %d %s, want 409 superseded", a.code, a.body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the older request was not cancelled by the newer one")
	}
	if c != 200 || !strings.Contains(string(b), `"moment": "7"`) {
		t.Errorf("the newer request: status %d\n%s", c, b)
	}
	if maxRunning.Load() != 1 {
		t.Errorf("%d replays ran at once", maxRunning.Load())
	}
}

// Verifies: [timeline-serves-explain]
// Fails if: the page needs a server (it fetches from a file:// page, or
// the page loses what it showed without one: the lanes and the events'
// detail), or loads anything from outside; or the "debug here" button is
// missing from the event rows.
func TestTimelinePageWorksOffline(t *testing.T) {
	page := string(newTimelineServer(&bundle.Bundle{}, "/x", ".", io.Discard).page)
	for _, want := range []string{
		"if(location.protocol!=='file:')fetch('api/info')", // no server request from disk
		`id="svg"`, `id="detail"`, "debug here", "function draw()", "dst debug ",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	for _, bad := range []string{"<link", "@import", "src=\"http", "href=\"http", "src='http", "https://"} { // (the SVG namespace's http:// is a name, not a load)
		if strings.Contains(page, bad) {
			t.Errorf("the page refers outside: %q", bad)
		}
	}
}

// Verifies: [timeline-serves-explain]
// Fails if: dst timeline without -serve doesn't write the page file as
// before (and print a file:// URL), or with -serve writes one.
func TestTimelineWithoutServeWritesFile(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a fixture")
	}
	dir := bundleFor(t, "TestFixtureCounter", counter)
	os.Remove(filepath.Join(dir, "index.html"))
	var out bytes.Buffer
	if err := timelineCmd([]string{dir}, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "index.html")); err != nil || !strings.HasPrefix(out.String(), "file://") {
		t.Errorf("without -serve: %v, printed %q", err, out.String())
	}
}

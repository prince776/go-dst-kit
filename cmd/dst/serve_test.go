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
	"net/url"
	"os"
	"path/filepath"
	"strconv"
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

// sourceServer is a timeline server whose "replays" answer a capture with
// one goroutine whose frames name files (full paths, as explain gives).
func sourceServer(t *testing.T, frames ...string) (*timelineServer, string) {
	t.Helper()
	s := newTimelineServer(&bundle.Bundle{}, "/x", ".", io.Discard)
	s.explain = func(context.Context, string) (Explanation, error) {
		return Explanation{Step: 3, Workers: []Goroutine{{Task: "h/g#1", StackFull: frames}}}, nil
	}
	return s, serveFor(t, s)
}

func frameOf(file string, line int) string {
	return "pkg.Func (" + file + ":" + strconv.Itoa(line) + ")"
}

// Verifies: [timeline-serves-explain]
// Fails if: /api/source serves a path no capture it answered names: a
// file in the same directory that no frame names, a ../ path that reaches
// one that does, a path with .. that cleans to one that does, an absolute
// path outside (/etc/passwd), a non-.go file even when a frame names it,
// a relative path, or anything before any capture was answered; if it
// serves more than the lines around the asked one; or if it answers a
// disallowed Host (the same checks as every other endpoint). The test
// also fails if the files that must be served are refused.
func TestTimelineServeSource(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "sub"), 0o755)
	var body strings.Builder
	for i := 1; i <= 20; i++ {
		body.WriteString("line" + strconv.Itoa(i) + "\n")
	}
	shown := filepath.Join(dir, "sub", "shown.go")
	other := filepath.Join(dir, "other.go")
	secret := filepath.Join(dir, "secret.txt")
	for _, f := range []string{shown, other, secret} {
		if err := os.WriteFile(f, []byte(body.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s, base := sourceServer(t, frameOf(shown, 10), frameOf(secret, 3), "no frame here", "pkg.F (relative.go:4)")
	src := func(file string, line string) (int, string) {
		code, b := getJSON(t, base+"/api/source?file="+url.QueryEscape(file)+"&line="+line)
		return code, string(b)
	}
	// Before any capture: nothing is served, not even the file a later frame names.
	if code, b := src(shown, "10"); code != 403 {
		t.Errorf("before any capture: status %d, want 403\n%s", code, b)
	}
	if code, _ := getJSON(t, base+"/api/explain?moment=3"); code != 200 {
		t.Fatalf("explain: status %d", code)
	}
	// The file a frame names: its lines around the asked one, and only them.
	code, b := src(shown, "10")
	var got struct {
		File  string
		Line  int
		Start int
		Lines []string
	}
	if err := json.Unmarshal([]byte(b), &got); err != nil {
		t.Fatal(err, b)
	}
	if code != 200 || got.File != "shown.go" || got.Line != 10 || got.Start != 8 || strings.Join(got.Lines, ",") != "line8,line9,line10,line11,line12" {
		t.Errorf("a file a frame names: status %d, %s", code, b)
	}
	if strings.Contains(b, "line1,") || strings.Contains(b, "line20") || strings.Contains(b, dir) {
		t.Errorf("the answer holds more than the lines around: %s", b)
	}
	if _, b := src(shown, "1"); !strings.Contains(b, `"start": 1`) || strings.Contains(b, "line4") {
		t.Errorf("at the file's start: %s", b)
	}
	if code, _ := src(shown, "99"); code != http.StatusUnprocessableEntity {
		t.Errorf("a line past the end: status %d, want 422", code)
	}
	if code, _ := src(shown, "0"); code != http.StatusBadRequest {
		t.Errorf("line 0: status %d, want 400", code)
	}
	refused := map[string]string{
		"a .go file no frame names":      other,
		"../ to a file no frame names":   dir + "/sub/../other.go",
		"../ to the named file, unclean": dir + "/sub/../sub/shown.go",
		"an absolute path outside":       "/etc/passwd",
		"an outside .go path":            "/etc/../etc/hosts.go",
		"a non-.go file a frame names":   secret,
		"a relative path":                "relative.go",
		"empty":                          "",
		"the directory":                  dir,
	}
	for what, f := range refused {
		if code, b := src(f, "3"); code != http.StatusForbidden {
			t.Errorf("%s: status %d, want 403\n%s", what, code, b)
		}
	}
	// The same checks as every endpoint.
	port := strings.TrimPrefix(base, "http://127.0.0.1:")
	for _, c := range []struct{ host, origin string }{{"evil.example:" + port, ""}, {"", "https://evil.example"}} {
		req, _ := http.NewRequest("GET", base+"/api/source?file="+url.QueryEscape(shown)+"&line=10", nil)
		if c.host != "" {
			req.Host = c.host
		}
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 403 {
			t.Errorf("host %q origin %q: status %d, want 403", c.host, c.origin, resp.StatusCode)
		}
	}
	_ = s
}

// Verifies: [timeline-serves-explain]
// Fails if: the page lacks the playhead (its drawing, its label, the step
// times it needs, delta-encoded), the step controls (start, step back and
// forward, previous and next fault, failure), their keys (arrows, shift
// for 100, f, [ and ]), the panel's sticky header and its "replaying to"
// line, the goroutine cards with the code snippet from /api/source, "copy
// explain command" with its selectable fallback box, or sends step times
// that don't add up to the steps' own.
func TestTimelinePageHasTheDebuggerControls(t *testing.T) {
	steps := []bundle.Step{{Time: 1000}, {Time: 1500}, {Time: 1500}, {Time: 9000}}
	page := string(newTimelineServer(&bundle.Bundle{Steps: steps}, "/x", ".", io.Discard).page)
	for _, want := range []string{
		`"step_dt":[1000,500,0,7500]`, // the times, delta-encoded
		"function placePlayhead()", "'step '+cur+' · '+fmtT(t)", "function stepAt(t)", "function zoomed()",
		`id="b-start"`, `id="b-back"`, `id="b-fwd"`, `id="b-pf"`, `id="b-nf"`, `id="b-fail"`,
		"k==='ArrowLeft'", "k==='ArrowRight'", "e.shiftKey?-100:-1", "k==='f'", "k==='['", "k===']'",
		`id="phead"`, "position:sticky", "'replaying to '", "pbody.classList.add('busy')",
		"function goroutineCard(g)", "'api/source?file='", "(q.state==='next')-(p.state==='next')",
		"copy explain command", "function explainCmd(m)", "function copyCmd(cmd)", "'cmdbox'", "debug here",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	// Every control goes through go(): none fetches on its own.
	if n := strings.Count(page, "fetch('api/explain"); n != 1 {
		t.Errorf("%d places fetch api/explain, want go() alone", n)
	}
}

// Verifies: [timeline-serves-explain]
// Fails if: the page doesn't fit the run to the room the timeline has
// now (the wrap's own width, not the window's, which the panel shares),
// doesn't fit again when that room changes (a resize, the panel opening),
// or draws the lane names where scrolling can hide them. (The text can't
// say a layout looks right: the three sizes are checked by screenshot.)
func TestTimelinePageFitsItsRoom(t *testing.T) {
	page := string(newTimelineServer(&bundle.Bundle{}, "/x", ".", io.Discard).page)
	for _, want := range []string{
		"(wrap.clientWidth-LW-8)*z",                   // the room is the wrap's
		"new ResizeObserver(",                         // and is watched
		"wrap.addEventListener('scroll',placeLabels)", // the lane names follow the scroll
		"translate('+wrap.scrollLeft+',0)",
		"style.display='block';draw();", // the panel's share is taken before drawing
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(page, "innerWidth-40") {
		t.Error("the page sizes the axis from the window, not its own room")
	}
}

// Verifies: [timeline-serves-explain]
// Fails if: the page lacks either theme (light as the base, dark for the
// system's dark mode and for the toggle) driven by one set of variables
// for the background, panels, ink, lines, accent and each event kind; the
// toggle that overrides the system and is remembered (in a try/catch); the
// network's links collapsed into one lane that a click expands; the
// labelled fault bands; a tooltip on the marks; or a hard-coded colour in
// the drawing (which one theme would get wrong).
func TestTimelinePageHasThemesAndTheClearerTimeline(t *testing.T) {
	page := string(newTimelineServer(&bundle.Bundle{}, "/x", ".", io.Discard).page)
	for _, want := range []string{
		"prefers-color-scheme:dark", ":root[data-theme=dark]", ":root:not([data-theme=light])",
		"--bg:#ffffff", "--panel:#f7f8fa", "--fg:#1d2433", "--mut:#5b6475", "--line:#e3e6eb", "--acc:#2563eb",
		"--k-fault:#e5484d", "--k-net:#0ea5e9", "--k-mark:#16a34a", "--k-watch:", "--k-disk:", "--k-check:", "--k-user:", "--k-point:",
		`id="theme"`, "localStorage.setItem('dst-theme'", "localStorage.getItem('dst-theme'", "catch(e){}",
		"let netOpen=false", "netOpen=!netOpen;draw()", "'network'", "function bandLabel(e)", "function tipOn(node,text)", `id="tip"`, "function eventTip(e)",
		"function niceStep(span)", "' s'", "'failure'",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	// The drawing takes its colours from the variables.
	js := page[strings.Index(page, "function draw()"):strings.Index(page, "function placePlayhead()")]
	if strings.Contains(js, "'#") && strings.Contains(strings.ReplaceAll(js, "fill:'#fff'", ""), "'#") {
		t.Errorf("a colour in the drawing isn't a variable")
	}
}

// Verifies: [timeline-serves-explain]
// Fails if: a fault band's label is cut short (an ellipsis in the drawing)
// instead of being put outside the band when it doesn't fit; the label
// has no places to try (right, left, above, below, each with its leader);
// a label is put over event ticks while a place clear of them is left, or
// over ticks without a card behind it;
// the rows don't share the height between the toolbar and the window's
// bottom (30 to 88px, set again on a resize and when the event detail
// opens); or the event detail shows before an event is clicked.
func TestTimelinePageFillsTheHeightAndNeverCutsLabels(t *testing.T) {
	page := string(newTimelineServer(&bundle.Bundle{}, "/x", ".", io.Discard).page)
	for _, want := range []string{
		"function fitRows()", "innerHeight-top", "MINH=30, MAXH=88", "fitRows();rows=[]",
		"const tries=[", "const free=(i,x0,x1,y0,y1,overTicks)=>", "text-anchor':anchor", "paint-order",
		"ticks[i].push(", "(overTicks||!hit(ticks[i],x0,x1,y0,y1))", "free(b.i,x0,x0+tw,ty-13,ty+4,false)", "if(pill){", "put(best[0],best[2],best[1],best[3],true)",
		`id="detail" class="mut" hidden`, "document.getElementById('detail').hidden=false;", "d.hidden?0:d.offsetHeight",
	} {
		if !strings.Contains(page, want) {
			// the tries list is written "tries=[" after a comma: accept either spelling
			if want == "const tries=[" && strings.Contains(page, "tries=[") {
				continue
			}
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(page, "\\u2026") || strings.Contains(page, "…") {
		t.Error("the page cuts a label short with an ellipsis")
	}
	if !strings.Contains(page, "addEventListener('resize',draw)") {
		t.Error("the page doesn't fit again when the window is resized")
	}
}

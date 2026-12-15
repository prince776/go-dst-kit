package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/bundle/htmlpage"
)

// timelineServer serves a bundle's timeline page and, behind it, dst
// explain at any moment ([timeline-serves-explain]). Replays run one at
// a time; a newer request cancels an older one (the older one's test
// binary is killed), so dragging the slider never queues replays.
type timelineServer struct {
	b       *bundle.Bundle
	dir     string // the bundle's directory, as dst debug names it
	page    []byte
	last    int
	explain func(ctx context.Context, moment string) (Explanation, error)
	host    string // "127.0.0.1:PORT": the only Host a request may name (or localhost:PORT)

	mu     sync.Mutex // guards cancel and sources
	cancel context.CancelFunc
	// sources are the .go files that appear in a frame of a capture this
	// server has answered: the only files /api/source serves.
	sources map[string]bool
	sem     chan struct{} // one replay at a time
}

func newTimelineServer(b *bundle.Bundle, dir, modDir string, note io.Writer) *timelineServer {
	s := &timelineServer{b: b, dir: dir, page: htmlpage.Render(b), last: 5, sem: make(chan struct{}, 1)}
	s.explain = func(ctx context.Context, m string) (Explanation, error) {
		if m == "" || m == "fail" {
			return explain(b, time.Second, s.last), nil
		}
		return explainAtCtx(ctx, b, dir, modDir, m, s.last, note)
	}
	return s
}

// ok reports whether r comes from this machine's loopback and names it:
// a page on another site (or a DNS name that points here) can't use the
// server.
func (s *timelineServer) ok(r *http.Request) bool {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err != nil || !net.ParseIP(host).IsLoopback() {
		return false
	}
	_, port, _ := net.SplitHostPort(s.host)
	allowed := func(h string) bool { return h == s.host || h == net.JoinHostPort("localhost", port) }
	if !allowed(r.Host) {
		return false
	}
	// A page on another site can fire blind GETs (an <img>) that carry no
	// Origin; the browser says they are cross-site.
	if sf := r.Header.Get("Sec-Fetch-Site"); sf == "cross-site" || sf == "same-site" {
		return false
	}
	if o := r.Header.Get("Origin"); o != "" {
		u, err := url.Parse(o)
		if err != nil || !allowed(u.Host) {
			return false
		}
	}
	return true
}

func (s *timelineServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.ok(r) {
		http.Error(w, "dst timeline answers only requests made on this machine to its own address, not ones another site or page started: open http://"+s.host+"/ by typing or pasting it", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	switch r.URL.Path {
	case "/", "/index.html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(s.page)
	case "/api/info":
		writeJSON(w, http.StatusOK, map[string]any{"dir": s.dir, "steps": len(s.b.Steps), "fail_step": s.b.Manifest.Failure.Step})
	case "/api/explain":
		s.serveExplain(w, r)
	case "/api/source":
		s.serveSource(w, r)
	default:
		http.NotFound(w, r)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}

// serveExplain answers /api/explain?moment=M with what dst explain -json
// gives for M, or {"error": text} with status 422 (a moment that doesn't
// resolve, drift, a changed environment) or 409 (superseded by a newer
// request).
func (s *timelineServer) serveExplain(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel() // the older request
	}
	s.cancel = cancel
	s.mu.Unlock()
	superseded := func() {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "superseded by a newer request", "superseded": true})
	}
	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	case <-ctx.Done():
		superseded()
		return
	}
	if ctx.Err() != nil {
		superseded()
		return
	}
	x, err := s.explain(ctx, strings.TrimSpace(r.URL.Query().Get("moment")))
	if ctx.Err() != nil {
		superseded()
		return
	}
	if err != nil {
		var de *DriftError
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error(), "drift": errors.As(err, &de)})
		return
	}
	s.allowSources(x)
	writeJSON(w, http.StatusOK, x)
}

// frameFile splits a stack frame, "pkg.Func (/abs/path/file.go:LINE)",
// into its file and line.
func frameFile(frame string) (file string, line int, ok bool) {
	i := strings.LastIndex(frame, " (")
	if i < 0 || !strings.HasSuffix(frame, ")") {
		return "", 0, false
	}
	loc := frame[i+2 : len(frame)-1]
	j := strings.LastIndex(loc, ":")
	if j < 0 {
		return "", 0, false
	}
	n, err := strconv.Atoi(loc[j+1:])
	if err != nil || n < 1 {
		return "", 0, false
	}
	return loc[:j], n, true
}

// allowSources adds the .go files of x's frames to the files /api/source
// serves: an absolute path, as the capture names it, and nothing else.
func (s *timelineServer) allowSources(x Explanation) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, g := range x.Workers {
		for _, f := range g.StackFull {
			if file, _, ok := frameFile(f); ok && filepath.IsAbs(file) && strings.HasSuffix(file, ".go") {
				if s.sources == nil {
					s.sources = map[string]bool{}
				}
				s.sources[file] = true
			}
		}
	}
}

// sourceContext is how many lines /api/source returns on each side of the
// asked one.
const sourceContext = 2

// serveSource answers /api/source?file=F&line=N with the lines around line
// N of F: {"file", "line", "start", "lines"} (lines[0] is line start). F
// must be, byte for byte, a .go file that a frame of a capture shown by
// this server names (403 otherwise): the page can read the code it is
// showing and nothing else on the machine. Only the lines around N are
// sent, never the file.
func (s *timelineServer) serveSource(w http.ResponseWriter, r *http.Request) {
	file := r.URL.Query().Get("file")
	line, err := strconv.Atoi(r.URL.Query().Get("line"))
	if err != nil || line < 1 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "line must be a number from 1"})
		return
	}
	s.mu.Lock()
	ok := s.sources[file]
	s.mu.Unlock()
	if !ok {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "dst timeline serves only the .go files that appear in a frame of a capture it has shown"})
		return
	}
	data, err := readCapped(file, 8<<20)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "the file can't be read now: " + err.Error()})
		return
	}
	all := strings.Split(string(data), "\n")
	if line > len(all) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "the file has " + strconv.Itoa(len(all)) + " lines now, so it changed since the run"})
		return
	}
	lo, hi := max(1, line-sourceContext), min(len(all), line+sourceContext)
	lines := make([]string, 0, hi-lo+1)
	for _, l := range all[lo-1 : hi] {
		lines = append(lines, strings.TrimSuffix(l, "\r"))
	}
	writeJSON(w, http.StatusOK, map[string]any{"file": filepath.Base(file), "line": line, "start": lo, "lines": lines})
}

// readCapped reads file, refusing one over max bytes or one that is not a
// regular file.
func readCapped(file string, max int64) ([]byte, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > max {
		return nil, errors.New("not a regular file of reasonable size")
	}
	return io.ReadAll(io.LimitReader(f, max))
}

// serveTimeline serves b on ln (a loopback listener) until ctx is done.
func serveTimeline(ctx context.Context, ln net.Listener, s *timelineServer) error {
	s.host = ln.Addr().String()
	srv := &http.Server{Handler: s, BaseContext: func(net.Listener) context.Context { return ctx }, ReadHeaderTimeout: 10 * time.Second}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		srv.Close()
	}
	<-done
	return nil
}

// listenLoopback listens on a free port of 127.0.0.1, and only there.
func listenLoopback() (net.Listener, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listening on 127.0.0.1: %v", err)
	}
	return ln, nil
}

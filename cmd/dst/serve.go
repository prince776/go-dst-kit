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

	mu     sync.Mutex // guards cancel
	cancel context.CancelFunc
	sem    chan struct{} // one replay at a time
}

func newTimelineServer(b *bundle.Bundle, dir, modDir string, note io.Writer) *timelineServer {
	s := &timelineServer{b: b, dir: dir, page: servedPage(htmlpage.Render(b), b), last: 5, sem: make(chan struct{}, 1)}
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
		http.Error(w, "dst timeline serves 127.0.0.1 only", http.StatusForbidden)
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
	writeJSON(w, http.StatusOK, x)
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

// servedPage is the timeline page with call-fault bands made clickable.
// The page's data (the bundle's timeline) numbers a band by its fault
// event; a band a per-call fault made has no such number, so the click did
// nothing and the tooltip said "#undefined". The server knows the call
// fault's number (callFaultNumber, from the events) and gives it to the
// page as a table keyed by the band, which the click then uses
// ("fault cN"). A page that doesn't have the two lines this replaces is
// served as it is.
func servedPage(page []byte, b *bundle.Bundle) []byte {
	const tip = `tt.textContent=e.what+' '+e.target+(e.fault?' ('+e.fault+' #'+e.n+')':'');r.append(tt);if(e.n)r.onclick=()=>go('fault '+e.n);`
	const newTip = `const cn=e.n?0:CALLS[e.from_ns+'|'+e.fault+'|'+e.target]||0;tt.textContent=e.what+' '+e.target+(e.fault?' ('+e.fault+(e.n?' event '+e.n:cn?' call fault '+cn:'')+')':'');r.append(tt);if(e.n)r.onclick=()=>go('fault '+e.n);else if(cn)r.onclick=()=>go('fault c'+cn);`
	s := string(page)
	if !strings.Contains(s, tip) || !strings.Contains(s, "const D=") {
		return page
	}
	calls := map[string]int{}
	for _, e := range b.Timeline {
		if e.N == 0 && e.Fault != "" {
			if n := callFaultNumber(b.Events, e.Fault, e.Target, e.From); n > 0 {
				calls[fmt.Sprintf("%d|%s|%s", e.From, e.Fault, e.Target)] = n
			}
		}
	}
	data, _ := json.Marshal(calls)
	s = strings.Replace(s, "const D=", "const CALLS="+string(data)+";\nconst D=", 1)
	return []byte(strings.Replace(s, tip, newTip, 1))
}

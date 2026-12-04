// Package dstslog is a log/slog handler for simulated code: in a
// simulated World each record carries the simulated time and the host
// and process that logged it, so a failing seed's log reads in the
// simulation's order and clock. In the real World it is the wrapped
// handler, untouched.
//
//	logger := slog.New(dstslog.New(w, slog.NewTextHandler(os.Stderr, nil)))
//
// The host and process attributes are added as the record is handled, so
// they go inside any group WithGroup opened.
//
// Verified:
//   - [stamps-sim-time] In a simulated World a record's time is the
//     World's (not the wall clock's) and it carries host and process
//     (dst.ProcessName: "db1", "db1/sidecar"); WithAttrs and WithGroup
//     keep that. In the real World the output is the wrapped handler's,
//     byte for byte.
//
// Depends on: dst
package dstslog

import (
	"context"
	"log/slog"
	"strings"

	"github.com/prince776/go-dst-kit/dst"
)

// Handler wraps a slog.Handler for a World.
type Handler struct {
	w     *dst.World
	inner slog.Handler
}

// New wraps inner for w. In the real World it returns inner itself.
func New(w *dst.World, inner slog.Handler) slog.Handler {
	if !dst.Simulated(w) {
		return inner
	}
	return &Handler{w: w, inner: inner}
}

// Enabled is the wrapped handler's.
func (h *Handler) Enabled(ctx context.Context, l slog.Level) bool { return h.inner.Enabled(ctx, l) }

// Handle stamps the record with the World's time, host and process.
func (h *Handler) Handle(ctx context.Context, r slog.Record) error {
	r = r.Clone()
	r.Time = h.w.Now()
	p := dst.ProcessName(h.w)
	host, _, _ := strings.Cut(p, "/")
	r.AddAttrs(slog.String("host", host), slog.String("process", p))
	return h.inner.Handle(ctx, r)
}

// WithAttrs and WithGroup wrap the wrapped handler's.
func (h *Handler) WithAttrs(as []slog.Attr) slog.Handler {
	return &Handler{w: h.w, inner: h.inner.WithAttrs(as)}
}
func (h *Handler) WithGroup(name string) slog.Handler {
	return &Handler{w: h.w, inner: h.inner.WithGroup(name)}
}

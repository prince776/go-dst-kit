package dstslog_test

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/integration/x/dstslog"
	"github.com/prince776/go-dst-kit/realworld"
)

// Verifies: [stamps-sim-time]
// Fails if: in a simulation, a record's time isn't the World's, or it
// lacks host and process (for a host's main process and a second one),
// or WithAttrs or WithGroup lose that; or, in the real World, the
// output differs from the wrapped handler's.
func TestStampsSimTime(t *testing.T) {
	dsttest.Run(t, dsttest.Options{Seeds: 5, Faults: fault.Mix{}, FaultPhase: time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
		var want []string // each seed its own (seeds run in parallel)
		var buf bytes.Buffer
		logAt := func(w *dst.World, msg string, with func(*slog.Logger) *slog.Logger) {
			w.Sleep(7 * time.Millisecond)
			l := with(slog.New(dstslog.New(w, slog.NewTextHandler(&buf, nil))))
			l.Info(msg)
			want = append(want, w.Now().Format("2006-01-02T15:04:05.000Z07:00")+" "+dst.ProcessName(w)) // slog's text format
		}
		db1 := h.Host("db1", func(w *dst.World) {
			logAt(w, "main", func(l *slog.Logger) *slog.Logger { return l.With("k", "v") })
			w.Sleep(time.Hour)
		})
		h.Process(db1, "sidecar", func(w *dst.World) {
			w.Sleep(3 * time.Millisecond)
			logAt(w, "side", func(l *slog.Logger) *slog.Logger { return l.WithGroup("g") })
			w.Sleep(time.Hour)
		})
		h.Final("stamped", func(*dst.World) error {
			lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
			if len(lines) != 2 {
				return fmt.Errorf("lines: %q", lines)
			}
			for i, l := range lines {
				ts, proc, _ := strings.Cut(want[i], " ")
				host, _, _ := strings.Cut(proc, "/")
				attrs := "host=" + host + " process=" + proc
				if i == 1 {
					attrs = "g.host=" + host + " g.process=" + proc
				}
				if !strings.HasPrefix(l, "time="+ts+" ") || !strings.Contains(l, attrs) || i == 0 && !strings.Contains(l, "k=v") {
					return fmt.Errorf("line %q: want time %s and %s", l, ts, attrs)
				}
			}
			return nil
		})
	})
	w := realworld.New(realworld.Options{Process: "api-7"})
	noTime := &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return a
	}}
	var a, b bytes.Buffer
	inner := slog.NewTextHandler(&a, noTime)
	if h := dstslog.New(w, inner); h != slog.Handler(inner) {
		t.Errorf("the real World's handler isn't the wrapped one: %T", h)
	}
	slog.New(dstslog.New(w, inner)).With("k", "v").WithGroup("g").Info("hi", "x", 1)
	slog.New(slog.NewTextHandler(&b, noTime)).With("k", "v").WithGroup("g").Info("hi", "x", 1)
	if a.String() != b.String() {
		t.Errorf("real World: %q, want %q", a.String(), b.String())
	}
}

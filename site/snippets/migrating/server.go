// Package migrating holds the migration guide's samples.
//
//dst:simulated
package migrating

import (
	"context"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

type Config struct{}

// #region server
type Server struct {
	w  *dst.World
	mu dst.Mutex
	// ...
}

func NewServer(w *dst.World, cfg Config) *Server { return &Server{w: w} }

// #endregion server

type Msg struct{}

func handle(Msg) {}

func loop(ctx context.Context, w *dst.World, in dst.Chan[Msg]) error {
	// #region select
	done := false
	dst.Select(w,
		dst.OnRecv(in, func(v Msg, ok bool) { handle(v) }),
		dst.OnDone(ctx, func() { done = true }),
		dst.OnRecv(w.After(time.Second), func(time.Time, bool) { dst.Logf(w, "idle") }),
	)
	if done {
		return ctx.Err()
	}
	// #endregion select
	return nil
}

var _ = loop

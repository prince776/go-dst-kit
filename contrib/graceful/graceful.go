// Package graceful serves HTTP until the process is asked to stop
// (SIGTERM, or an interrupt), then shuts down gracefully: no new
// connections, the requests in progress answered, within a grace period.
// It is the wiring of dsthttp.Server's Shutdown to dst.NotifyContext, so
// a simulation's process.terminate exercises it as an orchestrator's
// stop would.
//
//	err := graceful.Serve(w, ln, mux, 10*time.Second)
//
// Verified:
//   - [no-request-dropped] Under process.terminate (and no kills), every
//     request whose handler started is answered in full, when the
//     process's grace period is longer than the handler; a server that
//     Closes on SIGTERM instead drops some (the plant).
//
// Depends on: dst, dsthttp
package graceful

import (
	"context"
	"net"
	"net/http"
	"os"
	"syscall"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsthttp"
)

// Serve serves h on ln until SIGTERM or an interrupt, then shuts down
// within grace: nil once every request in progress is answered, the
// shutdown's error (after closing what is left) if grace runs out, or
// the listener's error if it fails first.
func Serve(w *dst.World, ln net.Listener, h http.Handler, grace time.Duration) error {
	return ServeServer(w, dsthttp.NewServer(w, h), ln, grace)
}

// ServeServer is Serve with a server of the caller's (Real's timeouts set).
func ServeServer(w *dst.World, srv *dsthttp.Server, ln net.Listener, grace time.Duration) error {
	ctx, stop := dst.NotifyContext(w, context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	served := dst.MakeChan[error](w, 1)
	w.Go(func() { served.Send(srv.Serve(ln)) })
	var serveErr error
	failed := false
	dst.Select2(w, dst.OnRecv(served, func(err error, _ bool) { serveErr, failed = err, true }), dst.OnDone(ctx, nil))
	if failed {
		return serveErr
	}
	sctx, cancel := dst.WithTimeout(w, context.Background(), grace)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		srv.Close()
		return err
	}
	served.Recv()
	return nil
}

//dst:simulated
package callopctx

import (
	"context"

	"github.com/prince776/go-dst-kit/dst"
)

var errs = dst.Errors{}

// inner is the fake the operations call. With no World in reach it takes
// its World from the request's context.
type inner struct{}

func (inner) get(ctx context.Context) (int, error) {
	w := dst.FromContext(ctx)
	if err := dst.Step(w, "got"); err != nil {
		return 0, err
	}
	return 1, nil
}

type faulty struct{ in inner }

// A literal that ignores its context parameter but captures the caller's
// ctx, which reaches dst.FromContext inside the body: reported.
func (f faulty) bad(ctx context.Context, w *dst.World) (int, error) {
	return dst.Call(w, ctx, "store.get", errs, func(opCtx context.Context) (int, error) { // want "the operation ignores the context dst.Call hands it and uses the caller's captured one"
		if err := dst.Step(dst.FromContext(ctx), "got"); err != nil { //dst:ok from-context: the capture is the point of the case
			return 0, err
		}
		return 1, nil
	})
}

// A literal that uses its context parameter, passing it to the fake: not
// reported.
func (f faulty) good(ctx context.Context, w *dst.World) (int, error) {
	return dst.Call(w, ctx, "store.get", errs, func(ctx context.Context) (int, error) {
		return f.in.get(ctx)
	})
}

// A literal that needs no context at all: not reported.
func (f faulty) noCtx(ctx context.Context, w *dst.World) (int, error) {
	return dst.Call(w, ctx, "store.get", errs, func(ctx context.Context) (int, error) {
		return 1, nil
	})
}

// An operation passed as a named function: not the rule's business (a
// report is dstupgrade's), and nothing here reaches a captured
// FromContext.
func (f faulty) named(ctx context.Context, w *dst.World) (int, error) {
	return dst.Call(w, ctx, "store.get", errs, f.in.get)
}

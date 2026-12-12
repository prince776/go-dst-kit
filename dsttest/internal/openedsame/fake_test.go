package openedsame

import (
	"context"

	"github.com/prince776/go-dst-kit/dst"
)

// The fake and its fault wrapper: test code in the program's own package.
type fakeReader struct{ track dst.Tracker }

func (r *fakeReader) Read(p []byte) (int, error) {
	r.track.Use("Read")
	return 0, errRead
}

func (r *fakeReader) Close() error { r.track.Close(); return nil }

type fakeStore struct{ w *dst.World }

func (s fakeStore) Open(ctx context.Context, key string) (Reader, error) {
	return dst.Call(s.w, ctx, "blob.open", dst.Errors{}, func(ctx context.Context) (Reader, error) {
		r := &fakeReader{}
		r.track = dst.Opened(dst.FromContext(ctx), "blob reader", key, r)
		return r, nil
	})
}

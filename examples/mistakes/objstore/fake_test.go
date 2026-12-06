package objstore_test

import (
	"bytes"
	"context"
	"strconv"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/examples/mistakes/objstore"
)

// ---- the fake ----

// Latency is the fake store's latency for each request.
const Latency = time.Millisecond

type object struct {
	data []byte
	etag uint64
}

// Service is the store's backend, shared by every caller.
type Service struct {
	mu      dst.Mutex
	objects map[string]*object
	nextTag uint64
}

// NewService returns an empty store.
func NewService() *Service { return &Service{objects: map[string]*object{}} }

// Bucket returns a client of the store for code running in w.
func (s *Service) Bucket(w *dst.World) *Bucket { return &Bucket{w: w, s: s} }

// Peek returns an object's data without going through a client (for
// test checks; call it where no goroutine can run in between).
func (s *Service) Peek(key string) []byte {
	if o := s.objects[key]; o != nil {
		return o.data
	}
	return nil
}

// Bucket is a client of the fake store. It never fails; the wrapper adds
// failures. Like a server that has received a request, it ignores the
// caller's ctx.
type Bucket struct {
	w *dst.World
	s *Service
}

func (b *Bucket) Get(_ context.Context, key string) ([]byte, string, error) {
	b.w.Sleep(Latency)
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	o := b.s.objects[key]
	if o == nil {
		return nil, "0", nil
	}
	return bytes.Clone(o.data), strconv.FormatUint(o.etag, 10), nil
}

func (b *Bucket) Put(_ context.Context, key string, data []byte, ifMatch string) (string, error) {
	b.w.Sleep(Latency)
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	o := b.s.objects[key]
	cur := "0"
	if o != nil {
		cur = strconv.FormatUint(o.etag, 10)
	}
	if ifMatch != "" && ifMatch != cur {
		return "", objstore.ErrPrecondition
	}
	b.s.nextTag++
	b.s.objects[key] = &object{data: bytes.Clone(data), etag: b.s.nextTag}
	return strconv.FormatUint(b.s.nextTag, 10), nil
}

// ---- the fault wrapper ----

// faulty wraps a store with the fault points objstore.get and
// objstore.put. Each method is one dst.Call, mapping the two faults to
// the errors a real client returns. The program never sees it.
type faulty struct{ s objstore.Store }

var (
	unavailable = func() error { return objstore.ErrUnavailable }
	timedOut    = func() error { return objstore.ErrTimeout }
	// A lost reply to a read looks like a refused read: nothing changed.
	readErrs = dst.Errors{Before: unavailable, After: unavailable}
	// A lost reply to a write is ambiguous: it may have happened.
	writeErrs = dst.Errors{Before: unavailable, After: timedOut}
)

func (f faulty) Get(ctx context.Context, key string) ([]byte, string, error) {
	type reply struct {
		data []byte
		etag string
	}
	r, err := dst.Call(dst.FromContext(ctx), ctx, "objstore.get", readErrs, func() (reply, error) {
		data, etag, err := f.s.Get(ctx, key)
		return reply{data, etag}, err
	})
	return r.data, r.etag, err
}

func (f faulty) Put(ctx context.Context, key string, data []byte, ifMatch string) (string, error) {
	return dst.Call(dst.FromContext(ctx), ctx, "objstore.put", writeErrs, func() (string, error) {
		return f.s.Put(ctx, key, data, ifMatch)
	})
}

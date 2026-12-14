package kv_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/dsttest/check"
	"github.com/prince776/go-dst-kit/examples/tutorial/ch6"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
)

const clients = 3

func setup(bugs kv.Bugs) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		var store *kv.Store
		// #region service
		docs := &Docs{byKey: map[string]string{}} // the index's state outlives its outages
		// The endpoint index.* calls cross; its process only stays up.
		h.Service("index", func(w *dst.World) { w.Sleep(time.Hour) })
		// #endregion service
		h.Host("kv", func(w *dst.World) {
			s, err := kv.Open(w, faultyIndex{fakeIndex{docs}}, bugs)
			if err != nil {
				h.Fail(err)
				return
			}
			store = s
			w.Go(func() { s.Replicate("kv2:7000") })
			ln, err := w.Net().Listen("tcp", "kv:7000")
			if err != nil {
				h.Fail(err)
				return
			}
			kv.Serve(w, ln, s)
		})
		h.Host("kv2", func(w *dst.World) {
			ln, err := w.Net().Listen("tcp", "kv2:7000")
			if err != nil {
				h.Fail(err)
				return
			}
			kv.ServeReplica(w, ln, kv.NewReplica())
		})
		var acked []string // the values of acknowledged writes
		// since[c] is when client c's request began (-1: it has none).
		since := [clients]time.Duration{-1, -1, -1}
		// #region history
		hist := check.NewHistory[check.KVInput, check.KVOutput](h.World())
		for c := range clients {
			h.Go(func(w *dst.World) {
				cl := kv.NewClient(w, "kv:7000", "kv2:7000", fmt.Sprint("c", c), bugs)
				for i := 0; h.Phase() == dsttest.Faulty; i++ {
					since[c] = h.Elapsed()
					if w.Rand().IntN(2) == 0 {
						val := fmt.Sprintf("c%d-w%d", c, i) // every write's value is unique
						call := hist.Invoke(c, check.KVInput{Op: check.KVPut, Key: "x", Value: val})
						cl.Put("x", val) // retries until acknowledged
						call.Return(check.KVOutput{})
						acked = append(acked, val)
					} else {
						call := hist.Invoke(c, check.KVInput{Op: check.KVGet, Key: "x"})
						if val, found, err := cl.Get("x"); err != nil {
							call.Abandon() // no answer: the read's outcome is unknown
						} else {
							call.Return(check.KVOutput{Value: val, Found: found})
						}
					}
					since[c] = -1
					w.Sleep(10 * time.Millisecond)
				}
			})
		}
		// #region watch
		// A watch is logged where it changes: here, each time a request
		// has been waiting for more than a second.
		h.Watch("requests waiting over 1s", func() any {
			n := 0
			for _, t0 := range since {
				if t0 >= 0 && h.Elapsed()-t0 > time.Second {
					n++
				}
			}
			return n
		})
		// #endregion watch
		h.Final("every write applied once", func(*dst.World) error {
			if _, v := store.Get("x"); v != len(acked) {
				return fmt.Errorf("%d writes acknowledged, the store applied %d", len(acked), v)
			}
			return nil
		})
		h.Final("the clients' history is linearizable", func(*dst.World) error {
			return check.Linearizable(check.KVModel(), hist.Ops(), check.Options{}).Err()
		})
		// #endregion history
		// #region indexed
		h.Final("every acknowledged write indexed once", func(*dst.World) error {
			for _, val := range acked {
				if n := docs.count(val); n != 1 {
					return fmt.Errorf("%q is in the index %d times", val, n)
				}
			}
			return nil
		})
		// #endregion indexed
	}
}

// #region fake

// Docs is the fake index's state: documents by document key.
type Docs struct {
	mu    dst.Mutex
	byKey map[string]string
}

func (d *Docs) count(val string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	for _, v := range d.byKey {
		if v == val {
			n++
		}
	}
	return n
}

// fakeIndex is the index's side of a request, as kv.Index: it takes the
// request, stores the document unless its key is known, and replies. The
// Steps mark where the index can stop partway.
type fakeIndex struct{ docs *Docs }

func (f fakeIndex) Add(ctx context.Context, docKey, key, val string) error {
	w := dst.FromContext(ctx)
	if err := dst.Step(w, "received"); err != nil {
		return err // stopped before storing
	}
	f.docs.mu.Lock()
	if _, ok := f.docs.byKey[docKey]; !ok {
		f.docs.byKey[docKey] = val
	}
	f.docs.mu.Unlock()
	if err := dst.Step(w, "stored"); err != nil {
		return err // stopped after storing, before replying
	}
	return nil
}

// #endregion fake

// #region wrapper

// faultyIndex adds the faults: each method is one dst.Call around the
// fake's method. The store never sees it; the test passes it as the
// index client.
type faultyIndex struct{ inner fakeIndex }

func (f faultyIndex) Add(ctx context.Context, docKey, key, val string) error {
	_, err := dst.Call(dst.FromContext(ctx), ctx, "index.add", dst.Errors{Before: func() error { return kv.ErrRefused }},
		func(ctx context.Context) (struct{}, error) { return struct{}{}, f.inner.Add(ctx, docKey, key, val) })
	return err
}

// #endregion wrapper

// #region opts
var opts = dsttest.Options{Seeds: 100, Faults: fault.Enable("link.cut", "link.reset", "host.power-loss",
	"service.outage", fault.Points).Enable(faults.PowerLossEffects()...)}

// #endregion opts

func TestStore(t *testing.T) {
	dsttest.Run(t, opts, setup(kv.Bugs{}))
}

// #region caught

// The no-deadline client is caught: some seed leaves a write waiting for
// good.
func TestNoWriteDeadlineIsCaught(t *testing.T) {
	o := opts
	o.DeterminismChecks = -1
	rep := dsttest.Sweep(t, o, setup(kv.Bugs{NoWriteDeadline: true}))
	if len(rep.Failed) == 0 {
		t.Fatalf("%d seeds never caught a write with no deadline", rep.Runs)
	}
	for _, f := range rep.Failed {
		var stuck *dsttest.StuckError
		if !errors.As(f.Err, &stuck) {
			t.Errorf("seed %d failed, but not stuck: %v", f.Seed, f.Err)
		}
	}
}

// #endregion caught

// TestPlanted runs the test with the bug KV_PLANT names planted, to watch
// it fail: KV_PLANT=NoWriteDeadline go test -run TestPlanted -v
func TestPlanted(t *testing.T) {
	name := os.Getenv("KV_PLANT")
	if name == "" {
		t.Skip("KV_PLANT names a bug to plant (a field of kv.Bugs)")
	}
	var bugs kv.Bugs
	f := reflect.ValueOf(&bugs).Elem().FieldByName(name)
	if !f.IsValid() || f.Kind() != reflect.Bool {
		t.Fatalf("kv.Bugs has no bug %q", name)
	}
	f.SetBool(true)
	dsttest.Run(t, opts, setup(bugs))
}

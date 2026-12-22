package kv_test

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/dsttest/check"
	"github.com/prince776/go-dst-kit/examples/tutorial/ch4"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
)

const clients = 3

func setup(bugs kv.Bugs) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		var store *kv.Store
		h.Host("kv", func(w *dst.World) {
			s, err := kv.Open(w, bugs)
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
		acked := 0
		// #region history
		hist := check.NewHistory[check.KVInput, check.KVOutput](h.World())
		for c := range clients {
			h.Go(func(w *dst.World) {
				cl := kv.NewClient(w, "kv:7000", "kv2:7000", fmt.Sprint("c", c), bugs)
				for i := 0; h.Phase() == dsttest.Faulty; i++ {
					if w.Rand().IntN(2) == 0 {
						val := fmt.Sprintf("c%d-w%d", c, i) // every write's value is unique
						call := hist.Invoke(c, check.KVInput{Op: check.KVPut, Key: "x", Value: val})
						cl.Put("x", val) // retries until acknowledged
						call.Return(check.KVOutput{})
						acked++
					} else {
						call := hist.Invoke(c, check.KVInput{Op: check.KVGet, Key: "x"})
						if val, found, err := cl.Get("x"); err != nil {
							call.Abandon() // no answer: the read's outcome is unknown
						} else {
							call.Return(check.KVOutput{Value: val, Found: found})
						}
					}
					w.Sleep(10 * time.Millisecond)
				}
			})
		}
		h.Final("every write applied once", func(*dst.World) error {
			if _, v := store.Get("x"); v != acked {
				return fmt.Errorf("%d writes acknowledged, the store applied %d", acked, v)
			}
			return nil
		})
		h.Final("the clients' history is linearizable", func(*dst.World) error {
			return check.Linearizable(check.KVModel(), hist.Ops(), check.Options{}).Err()
		})
		// #endregion history
	}
}

var opts = dsttest.Options{Seeds: 100, Faults: fault.With(faults.LinkCut(), faults.LinkReset(), faults.HostPowerLoss()).Enable(faults.PowerLossEffects()...)}

func TestStore(t *testing.T) {
	dsttest.Run(t, opts, setup(kv.Bugs{}))
}

func TestReadFromReplicaIsCaught(t *testing.T) {
	o := opts
	o.DeterminismChecks = -1
	rep := dsttest.Sweep(t, o, setup(kv.Bugs{ReadFromReplica: true}))
	if len(rep.Failed) == 0 {
		t.Fatalf("%d seeds never caught a stale read from the replica", rep.Runs)
	}
	for _, f := range rep.Failed {
		var fe *dsttest.FinalError
		if !errors.As(f.Err, &fe) || fe.Name != "the clients' history is linearizable" {
			t.Errorf("seed %d failed, but not by its check: %v", f.Seed, f.Err)
		}
	}
}

// TestPlanted runs the test with the bug KV_PLANT names planted, to watch
// it fail: KV_PLANT=ReadFromReplica go test -run TestPlanted -v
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

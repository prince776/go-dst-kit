// This test fails on purpose (guides/workload shows the bug it finds):
// see ../fails-by-design.txt.

package writing

import (
	"errors"
	"fmt"
	"testing"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/dsttest/check"
	"github.com/prince776/go-dst-kit/site/snippets/writing/kv"
)

var errNotApplied = errors.New("not applied")

func peers(name string) []string { return nil }

func put(w *dst.World, k, v string) error { return nil }

func doOneOperation(w *dst.World) {}

func oneLeader(servers map[string]*kv.Server) error {
	leaders := map[uint64]int{}
	for _, s := range servers {
		if ok, term := s.IsLeader(); ok {
			if leaders[term]++; leaders[term] > 1 {
				return fmt.Errorf("two leaders in term %d", term)
			}
		}
	}
	return nil
}

func clientLoop(w *dst.World, h *dsttest.Harness, hist *check.History[check.KVInput, check.KVOutput], client int) {
	for range 10 {
		k, v := "k", fmt.Sprint(w.Rand().IntN(100))
		// #region record
		call := hist.Invoke(client, check.KVInput{Op: check.KVPut, Key: k, Value: v})
		switch err := put(w, k, v); {
		case err == nil:
			call.Return(check.KVOutput{})
		case errors.Is(err, errNotApplied): // the server said it definitely didn't happen
			call.Fail()
		default: // a timeout: it may or may not have happened
			call.Abandon()
		}
		// #endregion record
	}
}

func phases(w *dst.World, h *dsttest.Harness) {
	// #region phase
	for range 100 {
		if h.Phase() != dsttest.Faulty {
			return // stop starting work once the faults are over
		}
		doOneOperation(w)
	}
	// #endregion phase
}

var _ = phases

// #region test
func TestKV(t *testing.T) {
	dsttest.Run(t, dsttest.Options{Seeds: 300, Faults: dsttest.DefaultFaults()}, func(h *dsttest.Harness) {
		servers := map[string]*kv.Server{}             // the current incarnation of each
		leaderChanged := h.Sometimes("leader changed") // some seed must see one, or the sweep fails
		for _, name := range []string{"kv1", "kv2", "kv3"} {
			h.Host(name, func(w *dst.World) {
				s := kv.Start(w, name, peers(name)) // recovers from w.FS()
				s.OnLeaderChange = leaderChanged
				servers[name] = s
				s.Serve()
			})
		}
		hist := check.NewHistory[check.KVInput, check.KVOutput](h.World())
		for c := range 3 {
			h.Go(func(w *dst.World) { clientLoop(w, h, hist, c) })
		}
		h.Always("at most one leader per term", func() error { return oneLeader(servers) })
		h.Final("linearizable", func(*dst.World) error {
			return check.Linearizable(check.KVModel(), hist.Ops(), check.Options{}).Err()
		})
	})
}

// #endregion test

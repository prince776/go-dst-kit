package ledger_test

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/examples/systems/ledger"
	"github.com/prince776/go-dst-kit/realworld"
)

var opening = map[string]int{"alice": 100, "bob": 100, "carol": 100}

// #region helper
// transferSome is an ordinary test helper, written for a testing.TB: the
// same helper serves a plain unit test and the simulation.
func transferSome(t testing.TB, w *dst.World, l *ledger.Ledger, n int) {
	t.Helper()
	accounts := l.Accounts()
	for range n {
		from, to := accounts[w.Rand().IntN(len(accounts))], accounts[w.Rand().IntN(len(accounts))]
		require.NoError(t, l.Transfer(from, to, 1+w.Rand().IntN(20)))
		w.Sleep(time.Duration(w.Rand().IntN(3)) * time.Millisecond)
	}
}

// #endregion helper

// #region eventually
// waitFor is testify's Eventually in simulated time: Eventually polls on
// a goroutine of its own with real timers, which a simulation reports as
// misuse; this waits on the World's clock and fails through the T.
func waitFor(t testing.TB, w *dst.World, within time.Duration, cond func() bool) {
	t.Helper()
	deadline := w.Now().Add(within)
	for !cond() {
		if w.Now().After(deadline) {
			t.Fatalf("condition not met within %v", within)
		}
		w.Sleep(10 * time.Millisecond)
	}
}

// #endregion eventually

// #region harness
func harness(bugs ledger.Bugs) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		l := ledger.New(h.World(), opening, bugs)
		// One T per check, shared by every goroutine that asserts for it.
		transfers := h.T("transfer")
		conserved := h.T("ledger-invariant")
		done := 0
		for range 3 {
			h.Go(func(w *dst.World) { transferSome(transfers, w, l, 20); done++ })
		}
		h.Go(func(w *dst.World) { waitFor(transfers, w, 5*time.Second, func() bool { return done == 3 }) })
		h.Always("total between steps", func() error {
			assert.Equal(conserved, 300, l.Total(), "money appeared or vanished mid-transfer")
			return nil
		})
		h.Final("total at the end", func(*dst.World) error {
			assert.Equal(conserved, 300, l.Total(), "money appeared or vanished")
			return nil
		})
	}
}

// #endregion harness

var opts = dsttest.Options{Seeds: 100, FaultPhase: 200 * time.Millisecond, RecoveryPhase: 200 * time.Millisecond}

// Verifies: [money-conserved]
// Fails if: a seed sees the total change.
func TestLedger(t *testing.T) {
	dsttest.Run(t, opts, harness(ledger.Bugs{}))
}

// Each planted bug is caught by the ledger-invariant check's assertions.
func TestPlantedBugs(t *testing.T) {
	for name, bugs := range map[string]ledger.Bugs{
		"SplitLock":     {SplitLock: true},
		"ReadThenWrite": {ReadThenWrite: true},
	} {
		t.Run(name, func(t *testing.T) {
			o := opts
			o.DeterminismChecks = -1
			rep := dsttest.Sweep(t, o, harness(bugs))
			if len(rep.Failed) == 0 {
				t.Fatalf("%d seeds never caught %s", rep.Runs, name)
			}
			var ie *dsttest.InvariantError
			if err := rep.Failed[0].Err; !errors.As(err, &ie) || ie.Name != "ledger-invariant" {
				t.Fatalf("%s caught for the wrong reason: %v", name, err)
			}
			t.Logf("caught at seed %d: %v", rep.Failed[0].Seed, rep.Failed[0].Err)
		})
	}
}

// The helper is an ordinary one: in a plain unit test it takes the test's
// own t.
func TestTransferSomeUnit(t *testing.T) {
	w := realworld.New(realworld.Options{})
	l := ledger.New(w, opening, ledger.Bugs{})
	transferSome(t, w, l, 10)
	require.Equal(t, 300, l.Total())
}

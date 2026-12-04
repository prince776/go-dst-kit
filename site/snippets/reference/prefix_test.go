package reference

import (
	"errors"
	"slices"
	"testing"

	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/dsttest/check"
)

// store is the shape of a store with a write-ahead log: a batch of
// writes to a fixed set of keys, synced or not.
type store interface {
	Apply(batch []uint32, sync bool) error
	ReadAll() []uint32
}

var errRefused = errors.New("refused before the log")

func applyBatch(s []uint32, batch []uint32) []uint32 {
	s = slices.Clone(s)
	for i, v := range batch {
		if v != 0 {
			s[i] = v
		}
	}
	return s
}

func prefix(h *dsttest.Harness, db store, keys int, batch []uint32, sync, kill bool) {
	// #region prefix
	m := check.NewPrefix(make([]uint32, keys), applyBatch, slices.Equal[[]uint32])

	// Each write, in the order the store commits it:
	id := m.Invoke("put k07", batch) // the id stays the write's
	switch err := db.Apply(batch, sync); {
	case err == nil:
		m.Ack(id, sync) // a synced write makes every write up to it durable
	case errors.Is(err, errRefused):
		m.Refused(id) // it definitely didn't happen
	}

	// After a crash and a restart: which prefix is the recovered state?
	floor := m.Durable() // what a power loss must keep
	if kill {
		floor = m.Acknowledged() // a kill keeps the page cache too
	}
	s, err := m.Recover(db.ReadAll(), floor)
	if err != nil {
		h.Failf("recovery: %v", err) // *check.LostDurableError or *check.NotPrefixError
		return
	}
	m.Truncate(s, kill) // the model keeps what the crash kept
	// #endregion prefix
}

func TestPrefixCompiles(t *testing.T) { _ = prefix }

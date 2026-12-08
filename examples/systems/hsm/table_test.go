package hsm_test

import (
	"context"

	"github.com/prince776/go-dst-kit/dst"
)

// Table is a fake of Azure Table: rows by key. The service host it runs
// on is a dsttest Service ("azuretable"), so each call crosses the
// network; its rows live outside the host's start, as a real service's
// outlive its outages.
type Table struct{ rows map[string]string }

// NewTable returns an empty table.
func NewTable() *Table { return &Table{rows: map[string]string{}} }

// Put stores val under key (idempotent).
func (t *Table) Put(_ context.Context, key, val string) error { t.rows[key] = val; return nil }

// Get is the row under key.
func (t *Table) Get(key string) (string, bool) { v, ok := t.rows[key]; return v, ok }

// #region wrapper

// faultyTable adds the faults: one dst.Call around the plain table's
// method. The program never sees it; the test passes it as the store.
type faultyTable struct{ inner *Table }

func (f faultyTable) Put(ctx context.Context, key, val string) error {
	_, err := dst.Call(dst.FromContext(ctx), ctx, "azuretable.put", dst.Errors{}, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, f.inner.Put(ctx, key, val)
	})
	return err
}

// #endregion wrapper

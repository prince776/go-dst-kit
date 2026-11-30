package hsm_test

// Table is a fake of Azure Table: rows by key. The service host it runs
// on is a dsttest Service ("azuretable"), so each call crosses the
// network; its rows live outside the host's start, as a real service's
// outlive its outages.
type Table struct{ rows map[string]string }

// NewTable returns an empty table.
func NewTable() *Table { return &Table{rows: map[string]string{}} }

// Put stores val under key (idempotent).
func (t *Table) Put(key, val string) { t.rows[key] = val }

// Get is the row under key.
func (t *Table) Get(key string) (string, bool) { v, ok := t.rows[key]; return v, ok }

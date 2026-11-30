//dst:simulated
package nowsub

import (
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

func compares(w *dst.World, parsed time.Time) {
	start := w.Now()
	deadline := w.Now().Add(time.Second)
	_ = w.Now().Sub(start)                     // want `time.Time.Sub on a World's Now sees a clock step`
	_ = w.Now().Before(deadline)               // want `time.Time.Before on a World's Now`
	_ = deadline.After(w.Now())                // want `time.Time.After on a World's Now`
	_ = start.Compare(deadline)                // want `time.Time.Compare on a World's Now`
	_ = start.Equal(parsed)                    // want `time.Time.Equal on a World's Now`
	_ = (w.Now()).Sub(parsed)                  // want `time.Time.Sub on a World's Now`
	_ = deadline.Sub(parsed)                   // want `time.Time.Sub on a World's Now`
	_ = w.Now().Add(time.Minute).After(parsed) // want `time.Time.After on a World's Now`
	_ = start.Sub(parsed)                      //dst:ok a log line's age, not a timeout
	alias := start
	_ = alias.Sub(w.Now().UTC().Add(0)) // fine: a stripped time
	_ = alias.Before(parsed)            // want `time.Time.Before on a World's Now`
	mixed := time.Unix(0, 0)
	mixed = parsed
	_ = w.Now().Sub(mixed) // want `time.Time.Sub on a World's Now`
	scanned := time.Unix(0, 0)
	scan(&scanned)           // set through its address: anything
	_ = w.Now().Sub(scanned) // want `time.Time.Sub on a World's Now`
	_ = w.Now().Sub(w.Now()) // want `time.Time.Sub on a World's Now`
}

func scan(t *time.Time) {}

// Not reported: Since and Until, times with no World's Now in them, and a
// variable set from something else too.
func fine(w *dst.World, a, b time.Time, stored map[string]time.Time) {
	// Against a time with no monotonic reading Go does wall arithmetic
	// in production too (rosedb's batchid, snowflake's epoch).
	now := w.Now()
	_ = now.Add(time.Unix(1288834974, 657000000).Sub(now))
	_ = w.Now().Sub(time.UnixMilli(5))
	_ = w.Now().After(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))
	p, _ := time.Parse(time.RFC3339, "2020-01-01T00:00:00Z")
	_ = w.Now().Before(p)
	_ = w.Now().Before(p.Add(time.Hour))
	_ = now.Sub(a.UTC())
	_ = now.Equal(w.Now().Round(0))
	_ = now.Compare(a.Truncate(time.Second))
	_ = now.Sub(time.Time{})
	stripped := now.In(time.UTC)
	again := stripped
	_ = w.Now().Sub(again)
	_ = w.Since(a)
	_ = w.Until(b)
	_ = a.Sub(b)
	_ = a.Before(stored["k"])
	t := w.Now()
	t = a
	_ = t.Sub(b)
	_ = w.Now().Round(0)
	_ = w.Now().Unix()
}

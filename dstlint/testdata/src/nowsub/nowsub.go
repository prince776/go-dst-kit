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
}

// Not reported: Since and Until, times with no World's Now in them, and a
// variable set from something else too.
func fine(w *dst.World, a, b time.Time, stored map[string]time.Time) {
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

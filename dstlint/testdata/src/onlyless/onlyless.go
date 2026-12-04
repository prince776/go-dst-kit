//dst:simulated
package onlyless

import (
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

func f(w *dst.World, start time.Time) {
	_ = w.Now().Sub(start)  // one of -only's rules, and -disable takes it away: not reported
	time.Sleep(time.Second) // want `time.Sleep escapes the World`
}

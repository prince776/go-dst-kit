//dst:simulated
package disabled

import (
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

func f(w *dst.World, start time.Time) {
	_ = w.Now().Sub(start)  // now-sub is disabled: not reported
	time.Sleep(time.Second) // want `time.Sleep escapes the World`
}

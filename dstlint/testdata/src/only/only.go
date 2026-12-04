//dst:simulated
package only

import (
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

func f(w *dst.World, start time.Time) {
	_ = w.Now().Sub(start)  // want `\[now-sub\]`
	time.Sleep(time.Second) // escape isn't one of -only's rules: not reported
	//dst:ok // want `//dst:ok needs a reason`
	time.Sleep(time.Second) // (a broken excuse is reported whatever the flags)
}

//dst:simulated
package stepresult

import (
	"errors"

	"github.com/prince776/go-dst-kit/dst"
)

func op(w *dst.World) error {
	dst.Step(w, "debited")                          // want `dst.Step's result is discarded: a stopped call must return at once; use if err := dst.Step\(w, name\); err != nil \{ return ..., err \} \[step-result\]`
	_ = dst.Step(w, "debited")                      // want `dst.Step's result is discarded`
	defer dst.Step(w, "after")                      // want `dst.Step's result is discarded`
	if err := dst.Step(w, "credited"); err != nil { // checked: not reported
		return err
	}
	err := dst.Step(w, "again") // assigned: not reported (reading it is the compiler's business)
	return errors.Join(err, dst.Step(w, "last"))
}

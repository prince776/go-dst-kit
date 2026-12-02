package hsm_test

import (
	"time"

	"github.com/prince776/go-dst-kit/fault"
)

// #region fail
// Fail is a test's own fault: an HSM busy for a while (failing over, a
// firmware hiccup), every second or so.
var Fail = fault.Scheduled("hsm.fail", fault.Every(500*time.Millisecond, 2*time.Second),
	fault.Devices[*Fake](""),
	func(d fault.Device, inj *fault.Injection) fault.Undo {
		f, _ := fault.As[*Fake](d.Value())
		f.busy = true
		return inj.For(func() { f.busy = false })
	}, fault.Lasting(10*time.Millisecond, 500*time.Millisecond))

// #endregion fail

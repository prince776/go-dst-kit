//dst:simulated
package dotimport

import (
	. "time" // want `a dot import of time hides its escapes from dstlint`
)

func f() Duration {
	Sleep(Second) // want `time.Sleep escapes the World`
	_ = Now()     // want `time.Now escapes the World`
	var t Timer   // want `time.Timer escapes the World`
	_ = t
	return Second
}

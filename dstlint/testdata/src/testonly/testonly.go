// Package testonly imports dst only in its tests: it is not simulated
// code, and its escapes aren't reported.
package testonly

import "time"

func f() { time.Sleep(time.Second) }

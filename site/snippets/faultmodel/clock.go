// Package faultmodel holds the fault model page's sample.
package faultmodel

import (
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// Clock is an app-level clock.
type Clock interface {
	Mono() time.Time
	Wall() time.Time
}

// #region testclock
type testClock struct {
	w    *dst.World
	base time.Time // w.Now() at boot
}

func (c testClock) Mono() time.Time { return c.base.Add(c.w.Since(c.base)) }
func (c testClock) Wall() time.Time { return c.w.Now() }

// #endregion testclock

var _ Clock = testClock{}

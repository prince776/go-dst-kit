package dsttest_test

import "github.com/prince776/go-dst-kit/fault"

// alwaysOn is a Mix enabling the named faults, each on in every run.
func alwaysOn(names ...string) fault.Mix {
	m := fault.Enable(names...)
	for _, n := range names {
		m = m.Set(n, fault.OffShare(0))
	}
	return m
}

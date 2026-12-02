package cgoimport // want `cgo in a simulated package: C code isn't simulated.*\[cgo\]`

import "C"

func f() {}

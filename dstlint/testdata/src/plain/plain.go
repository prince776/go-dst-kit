// Wiring for the real World only: out of scope despite importing dst.
//
//dst:real
package plain

import (
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

var counter int // not opted in: package globals aren't reported

func f() {
	counter++
	go f()
	time.Sleep(time.Second)
	_ = dst.Current() // want `dst.Current is a last resort`
	_ = dst.Current() //dst:ok no World reaches this leaf
}

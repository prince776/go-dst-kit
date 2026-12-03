//dst:simulated
package mutglobal

import (
	"sync"
	"sync/atomic"
	"time"
)

var requests int // want `package-level requests is written outside init \(mutglobal.go:42\)`

var cache = map[string]int{} // want `package-level cache is written outside init \(mutglobal.go:43\)`

var (
	seen []string        // want `package-level seen is written outside init \(mutglobal.go:44\)`
	conf struct{ n int } // want `package-level conf is written outside init \(mutglobal.go:45\)`
	//dst:ok atomic: the case here is the global, not its operations
	hits    atomic.Int64     // want `package-level hits is written outside init \(mutglobal.go:46\)`
	byName  sync.Map         // want `package-level byName is written outside init \(mutglobal.go:47\)`
	gone    = map[int]bool{} // want `package-level gone is written outside init \(mutglobal.go:48\)`
	current *server          // want `package-level current is written outside init \(mutglobal.go:49\)`
	inc     int              // want `package-level inc is written outside init \(mutglobal.go:50\)`
)

// Not reported: set only in the declaration or in init, read only, a
// pointer whose pointee is only read, excused, or a local that shadows.
var (
	limit    = 10
	table    map[string]int
	defaults = &server{}
	excused  int //dst:ok a test-only toggle, set before any simulation starts
)

type server struct{ n int }

func init() {
	table = map[string]int{"a": 1}
	limit++
}

func handle(name string) int {
	requests++
	cache[name] = len(name)
	seen = append(seen, name)
	conf.n = 3
	hits.Add(1)
	byName.Store(name, 1)
	delete(gone, 1)
	current = &server{}
	inc += 2
	excused = 1
	time.Local = time.UTC // another package's variable: not this rule's
	n := defaults.n + limit + table[name]
	var requests int // a local: not the package's
	requests++
	return n + requests + int(hits.Load())
}

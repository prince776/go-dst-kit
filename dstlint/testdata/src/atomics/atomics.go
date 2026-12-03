//dst:simulated
package atomics

import (
	"sync/atomic"

	"github.com/prince776/go-dst-kit/dst"
)

type server struct {
	hits  int64
	ready atomic.Bool  // want `sync/atomic.Bool takes no scheduling point, so the simulation never explores a race across its operations; use dst.Bool \[atomic\]`
	n     dst.Int64    // the World's: not reported
	v     atomic.Value //dst:ok atomic: read once at startup, no race to explore
}

func (s *server) hit() {
	atomic.AddInt64(&s.hits, 1) // want `sync/atomic.AddInt64 takes no scheduling point.*use dst.Int64 \(x.Add\(...\)\) \[atomic\]`
	s.n.Add(1)
	_ = atomic.LoadInt64(&s.hits) // want `sync/atomic.LoadInt64 takes no scheduling point`
}

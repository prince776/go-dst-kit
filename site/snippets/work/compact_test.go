package work

import (
	"fmt"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

func TestCompact(t *testing.T) {
	dsttest.Run(t, dsttest.Options{Seeds: 50, FaultPhase: time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
		var s Store
		flushed := 0
		// #region require
		h.Sometimes("work compact") // some seed must get there
		// #endregion require
		h.Go(func(w *dst.World) {
			for range 50 {
				w.Sleep(5 * time.Millisecond)
				s.Flush(make([]string, 100))
				flushed += 100
			}
		})
		h.Go(func(w *dst.World) {
			for range 20 {
				w.Sleep(11300 * time.Microsecond) // seldom due just when a flush is
				s.Compact(w)
			}
		})
		h.Final("no row is lost", func(*dst.World) error {
			if n := s.Rows(); n != flushed {
				return fmt.Errorf("%d rows of %d", n, flushed)
			}
			return nil
		})
	})
}

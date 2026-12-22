package notes_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
	notes "github.com/prince776/go-dst-kit/site/snippets/quickstart/syncdir"
)

// #region test
func TestStore(t *testing.T) {
	opts := dsttest.Options{Seeds: 100, Faults: fault.Enable("host.power-loss").Enable(faults.PowerLossEffects()...).Enable(faults.StrictPOSIX()...)}
	dsttest.Run(t, opts, func(h *dsttest.Harness) {
		var acked []string // lives in the test, so it survives the host's crashes

		h.Host("db", func(w *dst.World) { // runs at boot, and again after every restart
			s, err := notes.Open(w, "notes.log")
			if err != nil {
				h.Failf("open after a restart: %v", err)
				return
			}
			got, _ := s.All(w, "notes.log")
			for i, note := range acked {
				if i >= len(got) {
					h.Failf("after a restart: %d notes acknowledged, only %d on disk", len(acked), len(got))
					return
				}
				if got[i] != note {
					h.Failf("after a restart: note %d should be %q, the file has %q", i, note, got[i])
					return
				}
			}
			acked = got
			for {
				note := fmt.Sprintf("note %d", len(acked))
				if s.Add(note) != nil {
					return
				}
				acked = append(acked, note)
				w.Sleep(time.Millisecond)
			}
		})
	})
}

// #endregion test

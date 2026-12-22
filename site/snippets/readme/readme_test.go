// Package readme is the README's sample: the quickstart's test, shorter,
// on the quickstart's finished store. checksamples keeps the README's
// copy identical to the region below.
package readme

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
	notes "github.com/prince776/go-dst-kit/site/snippets/quickstart/notes"
)

// #region test
func TestNotes(t *testing.T) {
	opts := dsttest.Options{Seeds: 100, Faults: fault.With(faults.HostPowerLoss()).Enable(faults.PowerLossEffects()...)}
	dsttest.Run(t, opts, func(h *dsttest.Harness) {
		var acked []string // the test's record: it survives the host's crashes

		h.Host("db", func(w *dst.World) { // runs at boot and after every restart
			s, err := notes.Open(w, "notes.log")
			if err != nil {
				h.Failf("open after a restart: %v", err)
				return
			}
			got, _ := s.All(w, "notes.log")
			if len(got) < len(acked) || !slices.Equal(got[:len(acked)], acked) {
				h.Failf("after a restart: %d notes acknowledged, %d on disk", len(acked), len(got))
				return
			}
			for acked = got; ; w.Sleep(time.Millisecond) {
				note := fmt.Sprint("note ", len(acked))
				if s.Add(note) != nil {
					return
				}
				acked = append(acked, note)
			}
		})
	})
}

// #endregion test

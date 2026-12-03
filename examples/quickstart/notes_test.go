package notes_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/examples/quickstart"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/faults"
)

// notesTest is the quickstart's test: a host adds notes until it
// crashes; each time it comes back, every acknowledged note must be there.
func notesTest(bugs notes.Bugs) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		var acked []string // lives in the test, so it survives the host's crashes
		h.Host("db", func(w *dst.World) {
			s, err := notes.Open(w, "notes.log", bugs)
			if err != nil {
				return // a crash mid-open; the next boot tries again
			}
			got, err := s.All(w, "notes.log")
			if err != nil {
				h.Failf("reading notes after a restart: %v", err)
				return
			}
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
			acked = got // unacknowledged notes that survived are fine; keep them
			for {
				note := fmt.Sprintf("note %d", len(acked))
				if err := s.Add(note); err != nil {
					return
				}
				acked = append(acked, note)
				w.Sleep(time.Millisecond)
			}
		})
	}
}

var opts = dsttest.Options{Seeds: 100, Faults: fault.Enable("host.power-loss", "points.latency").Enable(faults.Disk()...)}

// Verifies: [acked-survive]
// Fails if: the correct store loses an acknowledged note.
func TestNotes(t *testing.T) {
	dsttest.Run(t, opts, notesTest(notes.Bugs{}))
}

// Fails if: a planted mistake goes unnoticed.
func TestPlantedBugs(t *testing.T) {
	plants := []struct {
		name string
		bugs notes.Bugs
	}{{"no fsync", notes.Bugs{NoSync: true}}, {"no directory fsync", notes.Bugs{NoDirSync: true}}, {"no truncate", notes.Bugs{NoTruncate: true}}}
	// Every sweep first, then the assertions: seeds run in worker
	// processes, which rerun this test up to the sweep they're for.
	reps := make([]dsttest.Report, len(plants))
	for i, c := range plants {
		o := opts
		o.KeepGoing = true
		reps[i] = dsttest.Sweep(t, o, notesTest(c.bugs))
	}
	for i, c := range plants {
		if rep := reps[i]; len(rep.Failed) == 0 {
			t.Errorf("%s: no seed failed in %d", c.name, rep.Runs)
		} else {
			t.Logf("%s: %d of %d seeds fail; first: %v", c.name, len(rep.Failed), rep.Runs, rep.Failed[0])
		}
	}
}

package dsttest

// TrackingStats is a copy of the run's resource-tracking totals, as
// [Harness.ResourceStats] reports them.
type TrackingStats struct {
	// Open and Closed count the handles the run registered and closed;
	// a handle a crash dropped counts as neither ([leak-crash-drops]).
	Open   int
	Closed int
	// Exited counts the handles a cleanly ended process left open,
	// snapshotted at its end (kept whenever any of the tracking flags
	// is on; Options.LeaksAtExit names them).
	Exited int
	// Capped reports the registry reached its entry limit: some handles
	// went unregistered (those totals are then floors), or a clean end
	// did not keep every entry it snapshotted ([leak-cap]).
	Capped bool
}

// ResourceStats reports the run's resource tracking, and whether
// tracking was on for the run at all: ok is false when none of
// Options.Leaks, Options.LeaksAtExit or Options.UseAfterClose was set
// (the -dst flags count too), so a test can tell "no handles" from "no
// registry". Call it on the Harness the run's setup captured, once the
// run has returned; the totals cover the whole run, every incarnation
// of every host.
func (h *Harness) ResourceStats() (TrackingStats, bool) {
	r := h.sim.Resources()
	if r == nil {
		return TrackingStats{}, false
	}
	s := r.Stats()
	return TrackingStats{Open: s.Open, Closed: s.Closed, Exited: s.Exited, Capped: s.Capped}, true
}

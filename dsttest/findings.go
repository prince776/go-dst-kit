package dsttest

import "errors"

// The end-of-seed detectors (leaks, lock order, race detection's verdict)
// share one shape for the
// failure they give a seed: the findings' error type (*LeakError,
// *LockOrderError) wraps the seed's own failure, if it had one, so that
// the seed's own failure decides the Kind and the Signature, errors.As
// finds every finding in-process and after the worker pipe, and the
// message shows the own failure first and each detector's findings after
// it ([leaks-joins-seed-failure], [lockdep-joins-seed-failure],
// [findings-join-in-order]). This file is that shape, once: the join, the
// split, and the table of detectors a record's round trip rebuilds them
// from. A detector joins by adding a row.

// findingPart is one detector's findings in a joined failure.
type findingPart struct {
	Kind    string // "leak", "lockorder" or "race": the Result.Kind the findings alone give
	Message string
}

// findingKinds are the detectors, in the order their findings are joined
// to a seed's failure (the first is innermost): lock order is read at
// the run's end, leaks just before the run is released.
var findingKinds = []struct {
	kind  string
	joins string // the text between the failure and the findings
	wrap  func(msg string, inner error) error
}{
	{"lockorder", lockdepJoins, func(msg string, inner error) error { return &LockOrderError{Message: msg, err: inner} }},
	{"leak", leakJoins, func(msg string, inner error) error { return &LeakError{Message: msg, err: inner} }},
	// Race detection's verdict comes after the whole seed: both passes.
	{"race", raceJoins, func(msg string, inner error) error { return &RaceError{Report: msg, err: inner, filtered: true} }},
}

// joinFinding joins one detector's findings to the seed's failure so far
// (nil when it has none): the findings alone when there is none, the
// failure with the findings after it otherwise.
func joinFinding(own error, kind, msg string) error {
	for _, k := range findingKinds {
		if k.kind == kind {
			return k.wrap(msg, own)
		}
	}
	panic("dsttest: no detector of kind " + kind)
}

// peelFindings splits err into its detectors' findings, outermost
// first, and the seed's own failure beneath them (nil when the seed
// failed by findings alone). With no finding, it returns err itself.
func peelFindings(err error) (parts []findingPart, own error) {
	own = err
	for own != nil {
		switch e := own.(type) {
		case *LeakError:
			parts = append(parts, findingPart{"leak", e.Message})
			own = e.err
			continue
		case *LockOrderError:
			parts = append(parts, findingPart{"lockorder", e.Message})
			own = e.err
			continue
		case *RaceError:
			if e.filtered {
				parts = append(parts, findingPart{"race", e.Report})
				own = e.err
				continue
			}
		}
		break
	}
	if len(parts) == 0 && err != nil {
		// A finding under a wrapper of the program's own: the first one
		// errors.As reaches decides, as a single joined error did before
		// two detectors shared the shape.
		var l *LeakError
		var lo *LockOrderError
		switch {
		case errors.As(err, &l):
			return []findingPart{{"leak", l.Message}}, l.err
		case errors.As(err, &lo):
			return []findingPart{{"lockorder", lo.Message}}, lo.err
		}
	}
	return parts, own
}

// findingsKind is the Kind of a failure by findings alone, the
// innermost detector's: the first one joined.
func findingsKind(parts []findingPart) string { return parts[len(parts)-1].Kind }

// joinsOf is the text a detector puts between a failure and its findings.
func joinsOf(kind string) string {
	for _, k := range findingKinds {
		if k.kind == kind {
			return k.joins
		}
	}
	return ""
}

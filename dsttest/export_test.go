package dsttest

import "fmt"

// For the package's external tests: what a Result keeps unexported.

func ViaOf(r Result) string           { return r.via }
func ForkedOf(r Result) int           { return r.forked }
func CheckpointsOf(r Result) []uint64 { return r.checkpoints }

// ProgressLevelsOf is each of r's progress levels: its String, and the
// String its name and level would give.
func ProgressLevelsOf(r Result) (got, want, names []string) {
	for l := range r.firstProgress {
		got = append(got, l.String())
		want = append(want, fmt.Sprintf("%s at level %d", l.Name, l.Level))
		names = append(names, l.Name)
	}
	return got, want, names
}

func FirstMarksOf(r Result) map[string]uint64 { return r.firstMarks }

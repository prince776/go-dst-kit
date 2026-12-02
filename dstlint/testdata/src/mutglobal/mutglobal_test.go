package mutglobal

import "testing"

var fixtures []string

// A test file's writes aren't reported: tests set up globals before a
// simulation, and the rule is about the simulated code.
func TestX(t *testing.T) { fixtures = append(fixtures, "x"); limit = 3 }

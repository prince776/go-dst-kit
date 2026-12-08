package injector

import (
	"slices"
	"testing"
	"time"
)

// Verifies: [faults-in-phase] (the order turns end in)
// Fails if: turns still lasting when the fault phase ends aren't ordered
// by time, then as planned: a later one (0xFFFFFFFF ns, ~4.3s, after
// another) sorts first where int is 32 bits, or two at one time swap.
func TestTurnsEndInOrder(t *testing.T) {
	turns := []turn{{at: 0xFFFFFFFF, ord: 0}, {at: 0, ord: 2}, {at: 0, ord: 1}, {at: 10 * time.Second, ord: 3}}
	slices.SortStableFunc(turns, planned)
	var got []int
	for _, x := range turns {
		got = append(got, x.ord)
	}
	if want := []int{1, 2, 0, 3}; !slices.Equal(got, want) {
		t.Fatalf("turns ended in the order %v (by ord), want %v", got, want)
	}
}

package shrink

import (
	"testing"

	"github.com/prince776/go-dst-kit/dsttest"
)

// Verifies: [path-clone-keeps-all]
// Fails if shrink's drop candidate of a path with a swap and a call drop
// loses either (it would shrink another run than the failing one), or
// changes the path it was built from.
func TestDroppingKeepsThePath(t *testing.T) {
	p, err := dsttest.ParsePath(`17/@1:5/@40="h/g#3"~2,c1`)
	if err != nil {
		t.Fatal(err)
	}
	q := dropping(p, []int{1})
	if got, want := q.String(), `17/@1:5/@40="h/g#3"~1,2,c1`; got != want {
		t.Errorf("dropping event 1: %s, want %s", got, want)
	}
	if p.String() != `17/@1:5/@40="h/g#3"~2,c1` {
		t.Errorf("the original changed: %s", p)
	}
}

package old

import (
	"testing"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

func mustPositive(t testing.TB, n int) {
	t.Helper()
	if n <= 0 {
		t.Fatalf("not positive: %d", n)
	}
}

func both(a, b testing.TB) { a.Log(b.Name()) }

func subtests(t testing.TB) {
	t.Run("x", func(t *testing.T) {})
}

func untouched(t *testing.T) { t.Log("only ever given the test's t") }

func TestTB(t *testing.T) {
	mustPositive(t, 1)
	untouched(t)
	dsttest.Sweep(t, dsttest.Options{Seeds: 1}, func(h *dsttest.Harness) {
		c := h.T("positive")
		h.Go(func(w *dst.World) {
			mustPositive(c, 1)
			both(t, c)
			subtests(c)
		})
	})
}

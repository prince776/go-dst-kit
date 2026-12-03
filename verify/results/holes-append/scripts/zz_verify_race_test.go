package dsttest_test

import (
	"os"
	"testing"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

// Scratch self-test of the VERIFY-RACE marks: two goroutines writing one
// O_APPEND file, and two writing through one shared handle.
func TestVerifyRaceMarks(t *testing.T) {
	dsttest.Run(t, dsttest.Options{Seeds: 5}, func(h *dsttest.Harness) {
		h.Host("a", func(w *dst.World) {
			fs := w.FS()
			ap, _ := fs.OpenFile("ap", os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
			sh, _ := fs.OpenFile("sh", os.O_CREATE|os.O_RDWR, 0o644)
			for g := 0; g < 2; g++ {
				w.Go(func() {
					for i := 0; i < 20; i++ {
						ap.Write([]byte("0123456789"))
						sh.Write([]byte("0123456789"))
					}
				})
			}
		})
	})
}

// One writer only: the marks must stay silent.
func TestVerifyRaceMarksQuiet(t *testing.T) {
	dsttest.Run(t, dsttest.Options{Seeds: 5}, func(h *dsttest.Harness) {
		h.Host("a", func(w *dst.World) {
			fs := w.FS()
			ap, _ := fs.OpenFile("ap", os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
			w.Go(func() {
				for i := 0; i < 40; i++ {
					ap.Write([]byte("0123456789"))
				}
			})
		})
	})
}

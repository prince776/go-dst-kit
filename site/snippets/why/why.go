// Package why holds the "Why simulate?" page's sample.
//
//dst:simulated
package why

import (
	"os"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

type Msg struct{}

func work() {}

func substitutions(w *dst.World, name string) (dst.File, error) {
	// #region subst
	w.Go(func() { work() })                           // instead of go work()
	c := dst.MakeChan[Msg](w, 16)                     // instead of make(chan Msg, 16)
	w.Sleep(time.Second)                              // instead of time.Sleep(time.Second)
	f, err := w.FS().OpenFile(name, os.O_RDWR, 0o644) // instead of os.OpenFile(name, ...)
	// #endregion subst
	_ = c
	return f, err
}

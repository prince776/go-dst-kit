package home

import (
	"os"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

func replicate(peer string) {}

// migrated is the home page's "after migration" sample.
func migrated(w *dst.World, name, peer string, backoff time.Duration) (dst.File, error) {
	// #region migrate
	// time.Sleep(backoff)
	w.Sleep(backoff)

	// os.OpenFile(name, os.O_RDWR|os.O_CREATE, 0o644)
	f, err := w.FS().OpenFile(name, os.O_RDWR|os.O_CREATE, 0o644)

	// go replicate(peer)
	w.Go(func() { replicate(peer) })
	// #endregion migrate
	return f, err
}

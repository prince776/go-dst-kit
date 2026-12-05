package migrating

import (
	"regexp"

	"github.com/prince776/go-dst-kit/dst"
)

// #region per-instance
// Before: package-level state and the lock that guards it,
//
//	var mu sync.Mutex
//	var cache map[string]string
//
// shared by every simulated process and every seed running at once.
// After: both belong to the instance that owns them.
type Cache struct {
	mu    dst.Mutex
	cache map[string]string
}

func (c *Cache) Get(k string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cache[k]
}

// #endregion per-instance

// #region once-value
// A one-time setup that never waits and that no simulation changes can
// stay package-level, as a dst.OnceValue.
var keyPattern = dst.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^[a-z0-9/]+$`)
})

// #endregion once-value

var _ = keyPattern

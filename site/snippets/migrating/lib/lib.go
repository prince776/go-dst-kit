// Package lib is the migration guide's library pattern.
package lib

import "github.com/prince776/go-dst-kit/dst"

// #region config
type Config struct {
	// World is what the library waits, sleeps, locks and spawns with.
	// Nil means the World the code runs on (dst.Or): in production, the
	// real World of plain goroutines, time and os.
	World *dst.World
}

func (c *Config) world() *dst.World { return dst.Or(c.World) }

// #endregion config

var _ = (*Config).world

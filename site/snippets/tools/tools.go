// Package tools holds the tools reference's sample.
package tools

import "github.com/prince776/go-dst-kit/dst"

type Config struct{ World *dst.World }

func open(conf *Config) {
	// #region or
	w := dst.Or(conf.World)
	// #endregion or
	_ = w
}

var _ = open

// Package realworld is a stub of the production World for the tests.
package realworld

import "github.com/prince776/go-dst-kit/dst"

type Options struct{}

func New(opts Options) *dst.World { return &dst.World{} }

func Default() *dst.World { return &dst.World{} }

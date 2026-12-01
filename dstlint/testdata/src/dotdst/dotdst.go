package dotdst // not opted in: dst.Current is reported in every package

import (
	. "github.com/prince776/go-dst-kit/dst" // want `a dot import of dst hides uses of dst.Current`
)

func f() *World {
	return Current() // want `dst.Current is a last resort`
}

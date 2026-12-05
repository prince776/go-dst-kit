// Package realworlduse is simulated code that falls back to the real World.
package realworlduse

import (
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/realworld"
)

type Config struct{ World *dst.World }

// The fallback the migrating guide warns against.
func (c *Config) world() *dst.World {
	w := c.World
	if w == nil {
		w = realworld.Default() // want `realworld.Default is the real World: .*dst.Or\(w\) or dst.Current\(\), or leave the World nil .*\[real-world\]`
	}
	return w
}

// New makes the real World too.
func open() *dst.World {
	return realworld.New(realworld.Options{}) // want `realworld.New is the real World`
}

// A function value is a use too.
var maker = realworld.Default // want `realworld.Default is the real World`

// The right fallbacks: not reported (dst.Current is its own rule's).
func (c *Config) orWorld() *dst.World { return dst.Or(c.World) }

func (c *Config) currentWorld() *dst.World {
	if c.World == nil {
		return dst.Current() //dst:ok dst-current: leaf code with no World
	}
	return c.World
}

// A //dst:ok naming the rule excuses it, alone on the line above or trailing.
func excused() (*dst.World, *dst.World) {
	//dst:ok real-world: compares with the real network, never runs on it
	a := realworld.Default()
	b := realworld.New(realworld.Options{}) //dst:ok real-world: a device's contract suite on the real World
	return a, b
}

// Another rule's //dst:ok doesn't.
func otherRule() *dst.World {
	return realworld.Default() //dst:ok escape: wrong rule // want `realworld.Default is the real World`
}

// main outside package main is no entry point.
func main() { _ = realworld.Default() } // want `realworld.Default is the real World`

var _, _, _, _, _, _ = (&Config{}).world, open, maker, excused, otherRule, main

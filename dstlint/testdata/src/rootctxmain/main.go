//dst:simulated
package main

import (
	"context"

	"github.com/prince776/go-dst-kit/dst"
)

type App struct{ w *dst.World }

func main() {
	var a App
	_ = context.Background()
	_ = context.TODO()
	_ = a
}

func run(a *App) {
	_ = context.Background() // want `a fresh Background\(\) where a World \(a.w\) is at hand`
}

var _ = run

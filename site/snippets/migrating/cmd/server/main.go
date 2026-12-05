// Command server is the migration guide's main: the one place the real
// World is made.
package main

import (
	"github.com/prince776/go-dst-kit/realworld"
	app "github.com/prince776/go-dst-kit/site/snippets/migrating"
)

func main() {
	var cfg app.Config
	// #region main
	w := realworld.New(realworld.Options{}) // w.FS() is the os package
	srv := app.NewServer(w, cfg)
	// #endregion main
	_ = srv
}

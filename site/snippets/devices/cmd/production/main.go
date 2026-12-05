// Command production is the devices guide's main: the real World with
// a filesystem and network of the program's own.
package main

import (
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/realworld"
)

func main() {
	var companyFS dst.FS
	var myNet dst.Net
	// #region production
	w := realworld.New(realworld.Options{FS: companyFS, Net: myNet})
	// #endregion production
	_ = w
}

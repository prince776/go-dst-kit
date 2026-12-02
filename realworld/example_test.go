package realworld_test

import (
	"fmt"
	"os"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/realworld"
)

// hsm is a production device's client: here, a stand-in.
type hsm struct{ id string }

func (h *hsm) Sign(msg string) string { return h.id + " signed " + msg }

// New is the production World with options: a root for its filesystem,
// and the named devices a simulation gives its hosts as fakes.
func ExampleNew() {
	dir, err := os.MkdirTemp("", "app")
	if err != nil {
		fmt.Println(err)
		return
	}
	defer os.RemoveAll(dir)

	w := realworld.New(realworld.Options{
		Dir:     dir, // w.FS() names are relative to dir
		Devices: realworld.Named{"hsm-a": &hsm{id: "hsm-a"}},
	})
	dst.WriteFile(w.FS(), "config", []byte("ok"), 0o644)
	data, _ := os.ReadFile(dir + "/config")
	fmt.Println(string(data))
	fmt.Println(dst.Device[*hsm](w, "hsm-a").Sign("hello"))
	// Output:
	// ok
	// hsm-a signed hello
}

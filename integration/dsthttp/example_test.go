package dsthttp_test

import (
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/integration/dsthttp"
)

// An HTTP server and client on a World: in a simulation, over the
// simulated network, so cuts and resets reach them.
func ExampleServe() {
	r := dsttest.RunSeed(1, dsttest.Options{}, func(h *dsttest.Harness) {
		h.Host("web", func(w *dst.World) {
			mux := http.NewServeMux()
			mux.HandleFunc("/hello", func(rw http.ResponseWriter, _ *http.Request) { io.WriteString(rw, "hello, world") })
			dsthttp.ListenAndServe(w, &http.Server{Addr: "web:80", Handler: mux})
		})
		h.Go(func(w *dst.World) {
			w.Sleep(10 * time.Millisecond) // let the server start listening
			resp, err := dsthttp.Client(w, nil).Get("http://web:80/hello")
			if err != nil {
				fmt.Println(err)
				return
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			fmt.Println(resp.StatusCode, string(body))
		})
	}, nil)
	if r.Err != nil {
		fmt.Println(r.Err)
	}
	// Output:
	// 200 hello, world
}

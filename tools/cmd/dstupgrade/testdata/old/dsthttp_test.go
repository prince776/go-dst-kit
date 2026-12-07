package old

import (
	"net"
	"net/http"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsthttp"
)

func serve(w *dst.World, ln net.Listener, mux *http.ServeMux) {
	_ = dsthttp.Serve(w, ln, mux)
	_ = dsthttp.ListenAndServe(w, ":8080", mux)
	var rt http.RoundTripper = dsthttp.Transport(w)
	var c *http.Client = dsthttp.Client(w)
	_, _ = rt, c
}

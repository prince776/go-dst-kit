package old

import (
	"net"
	"net/http"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/integration/dsthttp"
)

func serve(w *dst.World, ln net.Listener, mux *http.ServeMux) {
	_ = dsthttp.Serve(w, &http.Server{Handler: mux}, ln)
	_ = dsthttp.ListenAndServe(w, &http.Server{Addr: ":8080", Handler: mux})
	var rt http.RoundTripper = dsthttp.Transport(w, nil)
	var c *http.Client = dsthttp.Client(w, nil)
	_, _ = rt, c
}

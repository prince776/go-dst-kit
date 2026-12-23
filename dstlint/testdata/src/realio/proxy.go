//dst:simulated
package realio

import (
	"net/http"
	"net/http/httputil"
	"net/url"
)

func proxies(u *url.URL, rt http.RoundTripper) {
	_ = &httputil.ReverseProxy{}              // want `httputil.ReverseProxy with no Transport uses the real network`
	_ = new(httputil.ReverseProxy)            // want `httputil.ReverseProxy with no Transport uses the real network`
	_ = &httputil.ReverseProxy{Transport: rt} // a Transport given: fine
	p := httputil.NewSingleHostReverseProxy(u)
	p.Transport = rt                           // given one: fine
	q := httputil.NewSingleHostReverseProxy(u) // want `httputil.NewSingleHostReverseProxy .*use set the proxy's Transport`
	_ = q
	_ = httputil.NewSingleHostReverseProxy(u) // want `httputil.NewSingleHostReverseProxy`
}

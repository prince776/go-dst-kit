//dst:simulated
package netescape

import (
	"context"
	"io/ioutil"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

type svc struct {
	client *http.Client // a declaration of *http.Client is fine
}

func clients(rt http.RoundTripper) {
	_ = &http.Client{}                                    // want `an http.Client with no Transport uses the real network`
	_ = &http.Client{Transport: rt}                       // a Transport given: fine
	_ = &http.Client{Transport: rt, Timeout: time.Second} // want `http.Client's Timeout is a real timer`
	_ = new(http.Client)                                  // want `an http.Client with no Transport uses the real network`
	_ = &http.Transport{}                                 // want `http.Transport dials the real network`
	c := &http.Client{Transport: rt}                      //
	c.Timeout = time.Second                               // want `http.Client's Timeout is a real timer`
	_ = svc{client: c}                                    //
	_ = http.ListenAndServeTLS(":1", "c", "k", nil)       // want `net/http.ListenAndServeTLS escapes the World`
	_ = http.TimeoutHandler(nil, time.Second, "")         // want `net/http.TimeoutHandler escapes the World; use a context from dst.WithTimeout`
	_ = httptest.NewServer(nil)                           // want `net/http/httptest.NewServer escapes the World`
}

func servers(srv *http.Server, ln net.Listener) {
	_ = srv.Serve(ln)                   // want `net/http.Server.Serve serves outside the World .*dsthttp.Serve\(w, srv, ln\)`
	_ = srv.ListenAndServe()            // want `net/http.Server.ListenAndServe serves outside the World .*dsthttp.ListenAndServe\(w, srv\)`
	_ = srv.ServeTLS(ln, "c", "k")      // want `net/http.Server.ServeTLS serves outside the World .*dsthttp.ServeTLS\(w, srv, ln, cert, key\)`
	_ = srv.ListenAndServeTLS("c", "k") // want `net/http.Server.ListenAndServeTLS serves outside the World .*dsthttp.ListenAndServeTLS\(w, srv, cert, key\)`
	_ = srv.Shutdown(nil)               // want `net/http.Server.Shutdown net/http's own goroutines and timers; use dsthttp.Shutdown\(w, srv, ctx\)`
	_ = &http.Server{Addr: ""}          // the type is fine
}

func resolve(ctx context.Context) {
	net.LookupHost("db")                      // want `net.LookupHost escapes the World; use a host name dialed through w.Net\(\)`
	net.DefaultResolver.LookupHost(ctx, "db") // want `net.DefaultResolver escapes the World`
	net.ResolveTCPAddr("tcp", "db:1")         // want `net.ResolveTCPAddr escapes the World`
	var lc net.ListenConfig                   // want `net.ListenConfig escapes the World`
	_ = lc                                    //
	net.ListenUnix("unix", nil)               // want `net.ListenUnix escapes the World; use nothing in the World stands for it`
	os.Symlink("a", "b")                      // want `os.Symlink escapes the World`
	os.Pipe()                                 // want `os.Pipe escapes the World; use dst.Pipe\(w\)`
	os.OpenRoot("/")                          // want `os.OpenRoot escapes the World`
	os.Getwd()                                // want `os.Getwd escapes the World; use dst.Getwd\(w.FS\(\)\)`
	os.Chdir("x")                             // want `os.Chdir escapes the World; use dst.Chdir\(w.FS\(\), ...\)`
	filepath.Abs("x")                         // want `path/filepath.Abs escapes the World; use dst.Abs\(w.FS\(\), ...\)`
	filepath.EvalSymlinks("x")                // want `path/filepath.EvalSymlinks escapes the World`
	os.TempDir()                              // want `os.TempDir escapes the World; use dst.MkdirTemp`
	os.UserHomeDir()                          // want `os.UserHomeDir escapes the World`
	os.UserCacheDir()                         // want `os.UserCacheDir escapes the World`
	os.UserConfigDir()                        // want `os.UserConfigDir escapes the World`
	os.Executable()                           // want `os.Executable escapes the World`
	ioutil.ReadDir(".")                       // want `io/ioutil.ReadDir escapes the World; use w.FS\(\).ReadDir`
	exec.Command("ls")                        // want `os/exec.Command escapes the World`
}

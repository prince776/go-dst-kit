//dst:simulated
package sim

import (
	"context"
	crand "crypto/rand"
	"math/rand/v2"
	"net"
	"os"
	"os/signal"
	"runtime"
	"sync"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

var mu sync.Mutex // want `sync.Mutex escapes the World; use dst.Mutex`

var cond = sync.NewCond(nil) // want `sync.NewCond escapes the World; use dst.NewCond`

var cv sync.Cond // want `sync.Cond escapes the World; use dst.Cond`

var pool = sync.Pool{New: func() any { return new(int) }} // want `sync.Pool escapes the World; use dst.Pool`

func f(ctx context.Context) {
	go f(ctx)              // want `go statement escapes the World; use w.Go`
	c := make(chan int, 1) // want `make\(chan\) escapes the World; use dst.MakeChan`
	c <- 1                 // want `channel send escapes the World`
	<-c                    // want `channel receive escapes the World`
	for range c {          // want `range over a channel escapes the World`
	}
	select {}                                                       // want `select statement escapes the World; use dst.Select`
	_ = time.Now()                                                  // want `time.Now escapes the World; use w.Now\(\)`
	time.Sleep(time.Second)                                         // want `time.Sleep escapes the World; use w.Sleep`
	_ = rand.IntN(3)                                                // want `math/rand/v2.IntN escapes the World; use w.Rand\(\)`
	os.ReadFile("x")                                                // want `os.ReadFile escapes the World`
	crand.Read(nil)                                                 // want `crypto/rand.Read escapes the World; use w.Rand\(\).CryptoRead`
	_, _ = signal.NotifyContext(context.Background(), os.Interrupt) // want `os/signal.NotifyContext escapes the World; use dst.NotifyContext`
	signal.Notify(nil)                                              // want `os/signal.Notify escapes the World; use dst.NotifyContext`
	_ = crand.Reader                                                // want `crypto/rand.Reader escapes the World; use dst.CryptoReader\(w\)`
	net.ListenPacket("udp", ":0")                                   // want `net.ListenPacket escapes the World; use w.Net\(\).ListenPacket`
	context.WithTimeout(ctx, 1)                                     // want `context.WithTimeout escapes the World; use dst.WithTimeout`
	runtime.Gosched()                                               // want `runtime.Gosched escapes the World; use w.Yield`
	_ = runtime.NumCPU()                                            // want `runtime.NumCPU escapes the World; use w.NumCPU`
	_ = runtime.GOMAXPROCS(0)                                       // want `runtime.GOMAXPROCS escapes the World; use w.GOMAXPROCS to read it`
	dst.Current().Yield()                                           // want `dst.Current is a last resort`
	_ = time.Second.String()                                        // methods and constants are fine
	runtime.GOMAXPROCS(4)                                           //dst:ok a hint
	_ = 0
	_ = context.WithValue(ctx, 1, 2)
	mu.Lock() //dst:ok checked by hand
	//dst:ok the line below is fine too
	time.Sleep(0)
}

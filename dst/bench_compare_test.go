package dst_test

// Three-tier performance comparison: each operation done with bare Go
// (Raw), through the real World (Real), and in a simulated World (Sim).
// Results (Apple M1, Go 1.25) are in site/reference/performance.md.

import (
	"bufio"
	"context"
	"io"
	mrand "math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/integration/dsthttp"
	"github.com/prince776/go-dst-kit/internal/simworld"
	"github.com/prince776/go-dst-kit/realworld"
)

func inSim(b *testing.B, fn func(w *dst.World)) {
	b.Helper()
	r := simworld.Run(simworld.Options{Seed: 1, MaxSteps: 1 << 62}, fn)
	if r.Err != nil {
		b.Fatal(r.Err)
	}
}

// ---- spawn ----

func BenchmarkSpawnRaw(b *testing.B) {
	var wg sync.WaitGroup
	for i := 0; i < b.N; i++ {
		wg.Add(1)
		go func() { wg.Done() }()
		wg.Wait()
	}
}

func spawn(w *dst.World, n int) {
	var wg dst.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		w.Go(func() { wg.Done() })
		wg.Wait()
	}
}

func BenchmarkSpawnReal(b *testing.B) { spawn(realworld.New(realworld.Options{}), b.N) }
func BenchmarkSpawnSim(b *testing.B)  { inSim(b, func(w *dst.World) { spawn(w, b.N) }) }

// ---- contended mutex: 4 goroutines ----

// The mutex sits next to the data it guards, as in real code: as separate
// allocations their cache-line placement, not the mutex, dominates (a
// 24-byte dst.Mutex and its counter measured 108ns that way, 66ns side by
// side, the same as sync.Mutex).
func BenchmarkMutexContendedRaw(b *testing.B) {
	var x struct {
		mu sync.Mutex
		n  int
	}
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < b.N/4; i++ {
				x.mu.Lock()
				x.n++
				x.mu.Unlock()
			}
		}()
	}
	wg.Wait()
}

func contended(w *dst.World, total int) {
	var x struct {
		mu dst.Mutex
		n  int
	}
	var wg dst.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		w.Go(func() {
			defer wg.Done()
			for i := 0; i < total/4; i++ {
				x.mu.Lock()
				x.n++
				x.mu.Unlock()
			}
		})
	}
	wg.Wait()
}

func BenchmarkMutexContendedReal(b *testing.B) { contended(realworld.New(realworld.Options{}), b.N) }
func BenchmarkMutexContendedSim(b *testing.B)  { inSim(b, func(w *dst.World) { contended(w, b.N) }) }

// ---- uncontended sync primitives (the real World's passthrough cost) ----

func BenchmarkMutexRaw(b *testing.B) {
	var m sync.Mutex
	for range b.N {
		m.Lock()
		m.Unlock()
	}
}

func BenchmarkMutexReal(b *testing.B) {
	var m dst.Mutex
	for range b.N {
		m.Lock()
		m.Unlock()
	}
}

// The real World's Mutex while a simulation runs in the same process:
// the branch is taken, the registry says "not simulated", and nothing
// else (HeldByCaller, the sharing check) is reached.
func BenchmarkMutexRealAlongsideSim(b *testing.B) {
	stop := simAlongside(b)
	defer stop()
	var m dst.Mutex
	b.ResetTimer()
	for range b.N {
		m.Lock()
		m.Unlock()
	}
}

func BenchmarkRWMutexReadRaw(b *testing.B) {
	var m sync.RWMutex
	for range b.N {
		m.RLock()
		m.RUnlock()
	}
}

func BenchmarkRWMutexReadReal(b *testing.B) {
	var m dst.RWMutex
	for range b.N {
		m.RLock()
		m.RUnlock()
	}
}

func BenchmarkWaitGroupRaw(b *testing.B) {
	var g sync.WaitGroup
	for range b.N {
		g.Add(1)
		g.Done()
		g.Wait()
	}
}

func BenchmarkWaitGroupReal(b *testing.B) {
	var g dst.WaitGroup
	for range b.N {
		g.Add(1)
		g.Done()
		g.Wait()
	}
}

func BenchmarkOnceRaw(b *testing.B) {
	var o sync.Once
	for range b.N {
		o.Do(func() {})
	}
}

func BenchmarkOnceReal(b *testing.B) {
	var o dst.Once
	for range b.N {
		o.Do(func() {})
	}
}

func BenchmarkCondSignalRaw(b *testing.B) {
	c := sync.NewCond(&sync.Mutex{})
	for range b.N {
		c.Signal()
	}
}

func BenchmarkCondSignalReal(b *testing.B) {
	c := dst.NewCond(&dst.Mutex{})
	for range b.N {
		c.Signal()
	}
}

// ---- context ----

func BenchmarkContextRaw(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_, cancel := context.WithTimeout(context.Background(), time.Hour)
		cancel()
	}
}

func ctxs(w *dst.World, n int) {
	for i := 0; i < n; i++ {
		_, cancel := dst.WithTimeout(w, context.Background(), time.Hour)
		cancel()
	}
}

func BenchmarkContextReal(b *testing.B) { ctxs(realworld.New(realworld.Options{}), b.N) }
func BenchmarkContextSim(b *testing.B)  { inSim(b, func(w *dst.World) { ctxs(w, b.N) }) }

// ---- timer arm + stop ----

func BenchmarkTimerRaw(b *testing.B) {
	for i := 0; i < b.N; i++ {
		time.NewTimer(time.Hour).Stop()
	}
}

func timers(w *dst.World, n int) {
	for i := 0; i < n; i++ {
		w.NewTimer(time.Hour).Stop()
	}
}

func BenchmarkTimerReal(b *testing.B) { timers(realworld.New(realworld.Options{}), b.N) }
func BenchmarkTimerSim(b *testing.B)  { inSim(b, func(w *dst.World) { timers(w, b.N) }) }

// ---- file: write 4 KiB then read it back (no fsync) ----

var page = make([]byte, 4096)

func BenchmarkFileRaw(b *testing.B) {
	f, _ := os.Create(filepath.Join(b.TempDir(), "f"))
	defer f.Close()
	buf := make([]byte, 4096)
	for i := 0; i < b.N; i++ {
		f.WriteAt(page, 0)
		f.ReadAt(buf, 0)
	}
}

func files(fsys dst.FS, n int) {
	f, err := dst.Create(fsys, "f")
	if err != nil {
		panic(err)
	}
	defer f.Close()
	buf := make([]byte, 4096)
	for i := 0; i < n; i++ {
		f.WriteAt(page, 0)
		f.ReadAt(buf, 0)
	}
}

func BenchmarkFileReal(b *testing.B) {
	files(realworld.New(realworld.Options{Dir: b.TempDir()}).FS(), b.N)
}
func BenchmarkFileSim(b *testing.B) { inSim(b, func(w *dst.World) { files(w.FS(), b.N) }) }

// ---- open + close (path resolution) ----

func BenchmarkOpenRaw(b *testing.B) {
	dir := b.TempDir()
	os.WriteFile(filepath.Join(dir, "f"), page, 0o644)
	for i := 0; i < b.N; i++ {
		f, _ := os.Open(filepath.Join(dir, "f"))
		f.Close()
	}
}

func opens(fsys dst.FS, name string, n int) {
	dst.WriteFile(fsys, name, page, 0o644)
	for i := 0; i < n; i++ {
		f, _ := dst.Open(fsys, name)
		f.Close()
	}
}

// BenchmarkOpenReal is the production filesystem (no Options.Dir: the os
// package, every name as given), which is what the gate guards, so it
// opens by absolute name, as OpenRaw does.
func BenchmarkOpenReal(b *testing.B) {
	opens(realworld.New(realworld.Options{}).FS(), filepath.Join(b.TempDir(), "f"), b.N)
}

// BenchmarkOpenRootedReal is the filesystem rooted at a Dir (a test
// convenience: names are checked lexically, joined to the root, and
// resolved against the World's working directory), so it costs a little
// more than OpenReal. It is no gate: v0.2.0's rooted filesystem was an
// os.Root, and openat from a directory is cheaper than a full path.
func BenchmarkOpenRootedReal(b *testing.B) {
	opens(realworld.New(realworld.Options{Dir: b.TempDir()}).FS(), "f", b.N)
}
func BenchmarkOpenSim(b *testing.B) { inSim(b, func(w *dst.World) { opens(w.FS(), "f", b.N) }) }

// ---- fsync ----

func BenchmarkSyncRaw(b *testing.B) {
	f, _ := os.Create(filepath.Join(b.TempDir(), "f"))
	defer f.Close()
	for i := 0; i < b.N; i++ {
		f.WriteAt(page, 0)
		f.Sync()
	}
}

func syncs(fsys dst.FS, n int) {
	f, _ := dst.Create(fsys, "f")
	defer f.Close()
	for i := 0; i < n; i++ {
		f.WriteAt(page, 0)
		f.Sync()
	}
}

func BenchmarkSyncReal(b *testing.B) {
	syncs(realworld.New(realworld.Options{Dir: b.TempDir()}).FS(), b.N)
}
func BenchmarkSyncSim(b *testing.B) { inSim(b, func(w *dst.World) { syncs(w.FS(), b.N) }) }

// ---- TCP: 64-byte request/response round trip on one connection ----

func echo(ln net.Listener, spawn func(func())) {
	spawn(func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		buf := make([]byte, 64)
		for {
			if _, err := io.ReadFull(c, buf); err != nil {
				return
			}
			c.Write(buf)
		}
	})
}

func roundTrips(c net.Conn, n int) {
	buf := make([]byte, 64)
	for i := 0; i < n; i++ {
		c.Write(buf)
		io.ReadFull(c, buf)
	}
	c.Close()
}

func BenchmarkTCPRaw(b *testing.B) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	echo(ln, func(f func()) { go f() })
	c, _ := net.Dial("tcp", ln.Addr().String())
	roundTrips(c, b.N)
}

func BenchmarkTCPReal(b *testing.B) {
	w := realworld.New(realworld.Options{})
	ln, _ := w.Net().Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	echo(ln, w.Go)
	c, _ := w.Net().Dial("tcp", ln.Addr().String())
	roundTrips(c, b.N)
}

func BenchmarkTCPSim(b *testing.B) {
	inSim(b, func(w *dst.World) {
		ln, err := w.Net().Listen("tcp", "localhost:9")
		if err != nil {
			b.Fatal(err)
		}
		echo(ln, w.Go)
		c, err := w.Net().Dial("tcp", "localhost:9")
		if err != nil {
			b.Fatal(err)
		}
		roundTrips(c, b.N)
		ln.Close()
	})
}

// ---- HTTP: GET round trip ----

var okHandler = http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { rw.Write([]byte("ok")) })

func get(c *http.Client, url string, n int) {
	for i := 0; i < n; i++ {
		resp, err := c.Get(url)
		if err != nil {
			panic(err)
		}
		io.Copy(io.Discard, bufio.NewReader(resp.Body))
		resp.Body.Close()
	}
}

func BenchmarkHTTPRaw(b *testing.B) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	go http.Serve(ln, okHandler)
	get(http.DefaultClient, "http://"+ln.Addr().String()+"/", b.N)
}

func BenchmarkHTTPReal(b *testing.B) {
	w := realworld.New(realworld.Options{})
	ln, _ := w.Net().Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	w.Go(func() { dsthttp.Serve(w, &http.Server{Handler: okHandler}, ln) })
	get(dsthttp.Client(w, nil), "http://"+ln.Addr().String()+"/", b.N)
}

func BenchmarkHTTPSim(b *testing.B) {
	inSim(b, func(w *dst.World) {
		ln, _ := w.Net().Listen("tcp", "localhost:80")
		w.Go(func() { dsthttp.Serve(w, &http.Server{Handler: okHandler}, ln) })
		get(dsthttp.Client(w, nil), "http://localhost:80/", b.N)
		ln.Close()
	})
}

// simAlongside starts a simulation that stays running (blocked on a raw
// channel, its watchdog far off) until the returned function is called.
func simAlongside(t testing.TB) (stop func()) {
	block := make(chan struct{})
	ended := make(chan struct{})
	var started atomic.Bool
	go func() {
		simworld.Run(simworld.Options{Seed: 1, Watchdog: time.Hour}, func(*dst.World) {
			started.Store(true)
			<-block
		})
		close(ended)
	}()
	for !started.Load() {
		time.Sleep(time.Millisecond)
	}
	return func() { close(block); <-ended }
}

// ---- the World's random numbers ----

func BenchmarkRandRaw(b *testing.B) {
	var x uint64
	for i := 0; i < b.N; i++ {
		x += mrand.Uint64()
	}
	_ = x
}

func rands(w *dst.World, n int) {
	var x uint64
	r := w.Rand()
	for i := 0; i < n; i++ {
		x += r.Uint64()
	}
	_ = x
}

func BenchmarkRandReal(b *testing.B) { rands(realworld.New(realworld.Options{}), b.N) }
func BenchmarkRandSim(b *testing.B)  { inSim(b, func(w *dst.World) { rands(w, b.N) }) }

// ---- a call to a service you don't run (dst.Call around the call) ----

//go:noinline
func serviceOp(context.Context) (int, error) { return 1, nil }

func BenchmarkCallRaw(b *testing.B) {
	ctx := context.Background()
	for i := 0; i < b.N; i++ {
		if ctx.Err() == nil {
			serviceOp(ctx)
		}
	}
}

func BenchmarkCallReal(b *testing.B) {
	w := realworld.New(realworld.Options{})
	ctx := context.Background()
	for i := 0; i < b.N; i++ {
		dst.Call(w, ctx, "svc.op", dst.Errors{}, serviceOp)
	}
}

// ---- typed atomics: sync/atomic (Raw) against dst's (Real), per type and
// operation; the Sim tier is a lone goroutine's (no other runnable: no
// step, [atomic-skip-when-alone]). ----

func BenchmarkAtomicInt32LoadRaw(b *testing.B) {
	var x atomic.Int32
	var s int32
	for i := 0; i < b.N; i++ {
		s += x.Load()
	}
	sinkint32 = s
}

func BenchmarkAtomicInt32StoreRaw(b *testing.B) {
	var x atomic.Int32
	for i := 0; i < b.N; i++ {
		x.Store(int32(i))
	}
}

func BenchmarkAtomicInt32AddRaw(b *testing.B) {
	var x atomic.Int32
	for i := 0; i < b.N; i++ {
		x.Add(1)
	}
}

func BenchmarkAtomicInt32CASRaw(b *testing.B) {
	var x atomic.Int32
	for i := 0; i < b.N; i++ {
		x.CompareAndSwap(int32(i), int32(i+1))
	}
}

func BenchmarkAtomicInt32LoadReal(b *testing.B) {
	var x dst.Int32
	var s int32
	for i := 0; i < b.N; i++ {
		s += x.Load()
	}
	sinkint32 = s
}

func BenchmarkAtomicInt32StoreReal(b *testing.B) {
	var x dst.Int32
	for i := 0; i < b.N; i++ {
		x.Store(int32(i))
	}
}

func BenchmarkAtomicInt32AddReal(b *testing.B) {
	var x dst.Int32
	for i := 0; i < b.N; i++ {
		x.Add(1)
	}
}

func BenchmarkAtomicInt32CASReal(b *testing.B) {
	var x dst.Int32
	for i := 0; i < b.N; i++ {
		x.CompareAndSwap(int32(i), int32(i+1))
	}
}

func BenchmarkAtomicInt64LoadRaw(b *testing.B) {
	var x atomic.Int64
	var s int64
	for i := 0; i < b.N; i++ {
		s += x.Load()
	}
	sinkint64 = s
}

func BenchmarkAtomicInt64StoreRaw(b *testing.B) {
	var x atomic.Int64
	for i := 0; i < b.N; i++ {
		x.Store(int64(i))
	}
}

func BenchmarkAtomicInt64AddRaw(b *testing.B) {
	var x atomic.Int64
	for i := 0; i < b.N; i++ {
		x.Add(1)
	}
}

func BenchmarkAtomicInt64CASRaw(b *testing.B) {
	var x atomic.Int64
	for i := 0; i < b.N; i++ {
		x.CompareAndSwap(int64(i), int64(i+1))
	}
}

func BenchmarkAtomicInt64LoadReal(b *testing.B) {
	var x dst.Int64
	var s int64
	for i := 0; i < b.N; i++ {
		s += x.Load()
	}
	sinkint64 = s
}

func BenchmarkAtomicInt64StoreReal(b *testing.B) {
	var x dst.Int64
	for i := 0; i < b.N; i++ {
		x.Store(int64(i))
	}
}

func BenchmarkAtomicInt64AddReal(b *testing.B) {
	var x dst.Int64
	for i := 0; i < b.N; i++ {
		x.Add(1)
	}
}

func BenchmarkAtomicInt64CASReal(b *testing.B) {
	var x dst.Int64
	for i := 0; i < b.N; i++ {
		x.CompareAndSwap(int64(i), int64(i+1))
	}
}

func BenchmarkAtomicUint32LoadRaw(b *testing.B) {
	var x atomic.Uint32
	var s uint32
	for i := 0; i < b.N; i++ {
		s += x.Load()
	}
	sinkuint32 = s
}

func BenchmarkAtomicUint32StoreRaw(b *testing.B) {
	var x atomic.Uint32
	for i := 0; i < b.N; i++ {
		x.Store(uint32(i))
	}
}

func BenchmarkAtomicUint32AddRaw(b *testing.B) {
	var x atomic.Uint32
	for i := 0; i < b.N; i++ {
		x.Add(1)
	}
}

func BenchmarkAtomicUint32CASRaw(b *testing.B) {
	var x atomic.Uint32
	for i := 0; i < b.N; i++ {
		x.CompareAndSwap(uint32(i), uint32(i+1))
	}
}

func BenchmarkAtomicUint32LoadReal(b *testing.B) {
	var x dst.Uint32
	var s uint32
	for i := 0; i < b.N; i++ {
		s += x.Load()
	}
	sinkuint32 = s
}

func BenchmarkAtomicUint32StoreReal(b *testing.B) {
	var x dst.Uint32
	for i := 0; i < b.N; i++ {
		x.Store(uint32(i))
	}
}

func BenchmarkAtomicUint32AddReal(b *testing.B) {
	var x dst.Uint32
	for i := 0; i < b.N; i++ {
		x.Add(1)
	}
}

func BenchmarkAtomicUint32CASReal(b *testing.B) {
	var x dst.Uint32
	for i := 0; i < b.N; i++ {
		x.CompareAndSwap(uint32(i), uint32(i+1))
	}
}

func BenchmarkAtomicUint64LoadRaw(b *testing.B) {
	var x atomic.Uint64
	var s uint64
	for i := 0; i < b.N; i++ {
		s += x.Load()
	}
	sinkuint64 = s
}

func BenchmarkAtomicUint64StoreRaw(b *testing.B) {
	var x atomic.Uint64
	for i := 0; i < b.N; i++ {
		x.Store(uint64(i))
	}
}

func BenchmarkAtomicUint64AddRaw(b *testing.B) {
	var x atomic.Uint64
	for i := 0; i < b.N; i++ {
		x.Add(1)
	}
}

func BenchmarkAtomicUint64CASRaw(b *testing.B) {
	var x atomic.Uint64
	for i := 0; i < b.N; i++ {
		x.CompareAndSwap(uint64(i), uint64(i+1))
	}
}

func BenchmarkAtomicUint64LoadReal(b *testing.B) {
	var x dst.Uint64
	var s uint64
	for i := 0; i < b.N; i++ {
		s += x.Load()
	}
	sinkuint64 = s
}

func BenchmarkAtomicUint64StoreReal(b *testing.B) {
	var x dst.Uint64
	for i := 0; i < b.N; i++ {
		x.Store(uint64(i))
	}
}

func BenchmarkAtomicUint64AddReal(b *testing.B) {
	var x dst.Uint64
	for i := 0; i < b.N; i++ {
		x.Add(1)
	}
}

func BenchmarkAtomicUint64CASReal(b *testing.B) {
	var x dst.Uint64
	for i := 0; i < b.N; i++ {
		x.CompareAndSwap(uint64(i), uint64(i+1))
	}
}

func BenchmarkAtomicUintptrLoadRaw(b *testing.B) {
	var x atomic.Uintptr
	var s uintptr
	for i := 0; i < b.N; i++ {
		s += x.Load()
	}
	sinkuintptr = s
}

func BenchmarkAtomicUintptrStoreRaw(b *testing.B) {
	var x atomic.Uintptr
	for i := 0; i < b.N; i++ {
		x.Store(uintptr(i))
	}
}

func BenchmarkAtomicUintptrAddRaw(b *testing.B) {
	var x atomic.Uintptr
	for i := 0; i < b.N; i++ {
		x.Add(1)
	}
}

func BenchmarkAtomicUintptrCASRaw(b *testing.B) {
	var x atomic.Uintptr
	for i := 0; i < b.N; i++ {
		x.CompareAndSwap(uintptr(i), uintptr(i+1))
	}
}

func BenchmarkAtomicUintptrLoadReal(b *testing.B) {
	var x dst.Uintptr
	var s uintptr
	for i := 0; i < b.N; i++ {
		s += x.Load()
	}
	sinkuintptr = s
}

func BenchmarkAtomicUintptrStoreReal(b *testing.B) {
	var x dst.Uintptr
	for i := 0; i < b.N; i++ {
		x.Store(uintptr(i))
	}
}

func BenchmarkAtomicUintptrAddReal(b *testing.B) {
	var x dst.Uintptr
	for i := 0; i < b.N; i++ {
		x.Add(1)
	}
}

func BenchmarkAtomicUintptrCASReal(b *testing.B) {
	var x dst.Uintptr
	for i := 0; i < b.N; i++ {
		x.CompareAndSwap(uintptr(i), uintptr(i+1))
	}
}

func BenchmarkAtomicBoolLoadRaw(b *testing.B) {
	var x atomic.Bool
	n := 0
	for i := 0; i < b.N; i++ {
		if x.Load() {
			n++
		}
	}
	sinkint = n
}

func BenchmarkAtomicBoolStoreRaw(b *testing.B) {
	var x atomic.Bool
	for i := 0; i < b.N; i++ {
		x.Store(i&1 == 0)
	}
}

func BenchmarkAtomicBoolCASRaw(b *testing.B) {
	var x atomic.Bool
	for i := 0; i < b.N; i++ {
		x.CompareAndSwap(i&1 == 0, i&1 != 0)
	}
}

func BenchmarkAtomicPointerLoadRaw(b *testing.B) {
	var x atomic.Pointer[int]
	v := new(int)
	x.Store(v)
	n := 0
	for i := 0; i < b.N; i++ {
		n += *x.Load()
	}
	sinkint = n
}

func BenchmarkAtomicPointerStoreRaw(b *testing.B) {
	var x atomic.Pointer[int]
	v := new(int)
	for i := 0; i < b.N; i++ {
		x.Store(v)
	}
}

func BenchmarkAtomicPointerCASRaw(b *testing.B) {
	var x atomic.Pointer[int]
	v, u := new(int), new(int)
	for i := 0; i < b.N; i++ {
		x.CompareAndSwap(v, u)
		v, u = u, v
	}
}

func BenchmarkAtomicValueLoadRaw(b *testing.B) {
	var x atomic.Value
	x.Store(1)
	n := 0
	for i := 0; i < b.N; i++ {
		n += x.Load().(int)
	}
	sinkint = n
}

func BenchmarkAtomicValueStoreRaw(b *testing.B) {
	var x atomic.Value
	for i := 0; i < b.N; i++ {
		x.Store(1)
	}
}

func BenchmarkAtomicValueCASRaw(b *testing.B) {
	var x atomic.Value
	x.Store(1)
	for i := 0; i < b.N; i++ {
		x.CompareAndSwap(1, 1)
	}
}

func BenchmarkAtomicBoolLoadReal(b *testing.B) {
	var x dst.Bool
	n := 0
	for i := 0; i < b.N; i++ {
		if x.Load() {
			n++
		}
	}
	sinkint = n
}

func BenchmarkAtomicBoolStoreReal(b *testing.B) {
	var x dst.Bool
	for i := 0; i < b.N; i++ {
		x.Store(i&1 == 0)
	}
}

func BenchmarkAtomicBoolCASReal(b *testing.B) {
	var x dst.Bool
	for i := 0; i < b.N; i++ {
		x.CompareAndSwap(i&1 == 0, i&1 != 0)
	}
}

func BenchmarkAtomicPointerLoadReal(b *testing.B) {
	var x dst.Pointer[int]
	v := new(int)
	x.Store(v)
	n := 0
	for i := 0; i < b.N; i++ {
		n += *x.Load()
	}
	sinkint = n
}

func BenchmarkAtomicPointerStoreReal(b *testing.B) {
	var x dst.Pointer[int]
	v := new(int)
	for i := 0; i < b.N; i++ {
		x.Store(v)
	}
}

func BenchmarkAtomicPointerCASReal(b *testing.B) {
	var x dst.Pointer[int]
	v, u := new(int), new(int)
	for i := 0; i < b.N; i++ {
		x.CompareAndSwap(v, u)
		v, u = u, v
	}
}

func BenchmarkAtomicValueLoadReal(b *testing.B) {
	var x dst.Value
	x.Store(1)
	n := 0
	for i := 0; i < b.N; i++ {
		n += x.Load().(int)
	}
	sinkint = n
}

func BenchmarkAtomicValueStoreReal(b *testing.B) {
	var x dst.Value
	for i := 0; i < b.N; i++ {
		x.Store(1)
	}
}

func BenchmarkAtomicValueCASReal(b *testing.B) {
	var x dst.Value
	x.Store(1)
	for i := 0; i < b.N; i++ {
		x.CompareAndSwap(1, 1)
	}
}

var (
	sinkint32   int32
	sinkint64   int64
	sinkuint32  uint32
	sinkuint64  uint64
	sinkuintptr uintptr
	sinkint     int
)

func atomicOps(n int) {
	var x dst.Int64
	for i := 0; i < n; i++ {
		x.Add(int64(x.Load()) & 1)
	}
	sinkint64 = x.Load()
}

// One goroutine's Load and Add, alone in a simulation (no steps).
func BenchmarkAtomicInt64Sim(b *testing.B) { inSim(b, func(*dst.World) { atomicOps(b.N) }) }

// ---- the World's clock ----

func nows(w *dst.World, n int) {
	var x int64
	for i := 0; i < n; i++ {
		x += w.Now().UnixNano()
	}
	_ = x
}

func BenchmarkNowSim(b *testing.B) { inSim(b, func(w *dst.World) { nows(w, b.N) }) }

//dst:simulated
package runtimerules

import (
	"expvar"
	"flag"
	"hash/maphash"
	"iter"
	"log"
	"net/http"
	"os"
	"os/signal"
	"reflect"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
	"weak"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/sirupsen/logrus"
	"go.uber.org/zap"
	"k8s.io/klog/v2"
)

func exits(l *log.Logger, z *zap.Logger, s *zap.SugaredLogger, e *logrus.Entry) {
	os.Exit(1)        // want `os.Exit it ends the whole test process .*or use w.Exit\(code\) .*\[exit\]`
	log.Fatal("x")    // want `log.Fatal it ends the whole test process`
	log.Fatalf("x")   // want `log.Fatalf it ends the whole test process`
	l.Fatalln("x")    // want `log.Logger.Fatalln it ends the whole test process`
	log.Panicf("x")   // want `log.Panicf panics: a panic fails the run unless h.OnPanic classifies .*\[exit\]`
	l.Panic("x")      // want `log.Logger.Panic panics`
	klog.Fatal("x")   // want `klog.Fatal it ends the whole test process`
	klog.Exit("x")    // want `klog.Exit it ends the whole test process`
	z.Fatal("x")      // want `zap.Logger.Fatal it ends the whole test process`
	s.Fatalf("x")     // want `zap.SugaredLogger.Fatalf it ends the whole test process`
	logrus.Fatal("x") // want `logrus.Fatal it ends the whole test process`
	e.Fatalf("x")     // want `logrus.Entry.Fatalf it ends the whole test process`
	klog.Info("x")    // logging that doesn't exit is fine
	z.Info("x")
	s.Infof("x")
	logrus.Info("x")
	log.Print("x")
}

func pulls(seq iter.Seq[int], seq2 iter.Seq2[int, int]) {
	next, stop := iter.Pull(seq) // want `iter.Pull runs the sequence on a coroutine .*\[iter-pull\]`
	defer stop()
	next()
	_, stop2 := iter.Pull2(seq2) // want `iter.Pull2 runs the sequence on a coroutine`
	stop2()
	for range seq { // ranging over it is fine
	}
}

type res struct{ n int }

func gc(r *res) {
	runtime.SetFinalizer(r, nil)           // want `runtime.SetFinalizer depends on when the collector runs.*\[gc-timing\]`
	runtime.AddCleanup(r, func(int) {}, 0) // want `runtime.AddCleanup depends on when the collector runs`
	_ = weak.Make(r)                       // want `weak.Make depends on when the collector runs`
	runtime.GC()                           // fine
	_ = runtime.NumCPU                     // want `runtime.NumCPU escapes the World`
}

func identity() {
	_ = os.Getpid()          // want `os.Getpid is the test process's, shared by every simulated host and seed; use the World's: w.Getpid\(\) \[process-state\]`
	_, _ = os.Hostname()     // want `os.Hostname is the test process's`
	_ = os.Getenv("X")       // want `os.Getenv is the test process's`
	_, _ = os.LookupEnv("X") // want `os.LookupEnv is the test process's`
	_ = os.Setenv("X", "")   // want `os.Setenv is the test process's`
	_ = os.Unsetenv("X")     // want `os.Unsetenv is the test process's`
	_ = os.Environ()         // want `os.Environ is the test process's`
	os.Clearenv()            // want `os.Clearenv is the test process's`
	_ = os.Getppid()         // want `os.Getppid is the test process's.*use the World's: w.Getppid\(\)`
	_ = os.ExpandEnv("$X")   // want `os.ExpandEnv is the test process's`
	_ = os.Getuid()          // fine: the same for every host
}

// Registered at package initialization: fine.
var requests = expvar.NewInt("requests")

func init() {
	expvar.Publish("x", nil) // fine in init
	http.HandleFunc("/x", nil)
	flag.Bool("v", false, "")
	prometheus.MustRegister()
}

func start() {
	_ = expvar.NewInt("boots")                  // want `expvar.NewInt registers in a process-global registry outside init.*\[process-state\]`
	expvar.Publish("y", nil)                    // want `expvar.Publish registers in a process-global registry`
	http.HandleFunc("/y", nil)                  // want `http.HandleFunc registers in a process-global registry`
	http.Handle("/z", nil)                      // want `http.Handle registers in a process-global registry`
	flag.Duration("d", 0, "")                   // want `flag.Duration registers in a process-global registry`
	prometheus.MustRegister()                   // want `prometheus.MustRegister registers in a process-global registry`
	prometheus.DefaultRegisterer.MustRegister() // want `prometheus.DefaultRegisterer registers in a process-global registry`
	_ = promauto.NewCounter(nil)                // want `promauto.NewCounter registers in a process-global registry`
	prometheus.NewRegistry().MustRegister()     // a registry of its own is fine
	mux := http.NewServeMux()
	mux.HandleFunc("/y", nil) // a mux of its own is fine
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	fs.Bool("v", false, "") // a flag set of its own is fine
}

func helper(w *dst.World)   { w.Sleep(time.Second) }
func indirect(w *dst.World) { helper(w) }
func pure(n int) int        { return n * 2 }

type node struct{ w *dst.World }

func (n *node) tick() { n.w.Go(func() {}) }

func maps(w *dst.World, m map[string]int, nodes map[string]*node, sm *sync.Map, v reflect.Value) {
	for range m { // want `range over a map makes World operations in map order.*\[map-order\]`
		w.Sleep(time.Second)
	}
	for k := range m { // want `range over a map makes World operations in map order`
		_ = k
		indirect(nil)
	}
	for _, n := range nodes { // want `range over a map makes World operations in map order`
		n.tick()
	}
	for k, v := range m { // a pure body: fine
		_ = pure(v)
		_ = k
	}
	for k := range m { // logging only: fine
		dst.Logf(w, "%s", k)
	}
	for k := range m { // reading the clock only: fine
		_ = w.Now()
		_ = k
	}
	for k := range m { // want `range over a map makes World operations in map order`
		_ = dst.Buggify(w, k)
	}
	for range m { // a draw from the World's randomness, in map order // want `range over a map makes World operations in map order`
		_ = w.Rand().IntN(3)
	}
	sm.Range(func(k, v any) bool { return true }) // want `sync.Map.Range visits a map in an order .*\[map-order\]`
	_ = v.MapRange()                              // want `reflect.Value.MapRange visits a map in an order`
	_ = v.MapKeys()                               // want `reflect.Value.MapKeys visits a map in an order`
}

func hidden(a, b *int) {
	_ = maphash.MakeSeed()                                       // want `maphash.MakeSeed is random per process.*\[hidden-order\]`
	_ = runtime.NumGoroutine()                                   // want `runtime.NumGoroutine counts every parallel seed's goroutines`
	_ = uintptr(unsafe.Pointer(a)) < uintptr(unsafe.Pointer(b))  // want `an ordering by address`
	_ = uintptr(unsafe.Pointer(a)) == uintptr(unsafe.Pointer(b)) // equality is fine
}

func signals() {
	signal.Ignore(syscall.SIGTERM) // want `os/signal.Ignore escapes the World; use dst.NotifyContext \(a simulation sends SIGTERM only.*\[escape\]`
	signal.Reset(syscall.SIGTERM)  // want `os/signal.Reset escapes the World`
	signal.Stop(nil)               // want `os/signal.Stop escapes the World`
}

//go:build race

package dst_test

// The race POC's shared corpus (POC-BRIEF.md step 1): racy programs and
// their safe twins for every race kind the two designs are scored on,
// run three ways in child processes of this test binary, one child per
// case, mode and seed, each with its own GORACE log (the detector reports
// a pair of stacks once per process):
//
//   - real: the program on the real World under plain -race (no
//     simulation): every racy case must report, every safe twin stay
//     quiet. Where the real World can't run the case (a user-style
//     device; the kit's own goroutines), plain is used instead;
//   - plain: a plain-Go analog under plain -race (2b), or the simulation
//     with the switch off (3-conc: the kit's own goroutines);
//   - sim: the simulation under the switch (DST_RACESIM=1), the design
//     under test (this branch's: pocDesign). A report the design keeps
//     (pocKept: A's filter, or B's none) is "caught" when it is the
//     planted race and a false alarm otherwise.
//
// Run: go test -race -run '^TestRacePOC$' -v ./dst   (DST_POC_OUT=file
// writes the table as TSV; DST_POC_CASES=regexp picks cases.)

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/racecorpus"
	"github.com/prince776/go-dst-kit/internal/racecorpus/racedev"
	"github.com/prince776/go-dst-kit/internal/racecorpus/userdev/blobfs"
	"github.com/prince776/go-dst-kit/internal/racecorpus/userdev/hubnet"
	"github.com/prince776/go-dst-kit/internal/racereport"
	"github.com/prince776/go-dst-kit/internal/simworld"
	"github.com/prince776/go-dst-kit/realworld"
)

type pocCase struct {
	name string
	kind string // 1, 2a, 2b, 2c, 3-sim, 3-conc, special
	racy bool
	prog func(w *dst.World)
	// real: the case means the same on the real World (else plain).
	real bool
	// plain is a plain-Go analog under plain -race (2b), run instead of
	// the real World.
	plain func()
	// mo sets up the machine's devices; check is an AfterStep check.
	mo    func(m *simworld.MachineOptions)
	check func() error
	// plant is DST_RACEPLANT (3-conc): the switch-off simulation is the
	// plain run. parallel runs two simulations at once in the process.
	plant    string
	parallel bool
	// userNet: the network is a user-written one (userdev/hubnet, a copy
	// of the examples' hubnet) instead of simnet (Design D's POC).
	userNet bool
	// planted tells the planted race from anything else, given each
	// side's attribution (attribute); nil: both sides in the corpus's
	// program files.
	planted func(a, b racereport.Frame) bool
}

//go:noinline
func use[T any](T) {}

type msgPtr struct{ p *box }
type msgVal struct {
	x   int
	pad [32]int // a large value: copied by the kit as a whole
}

// pocConn is a connected pair over w's network.
func pocConn(w *dst.World) (client, server net.Conn) {
	ln, err := w.Net().Listen("tcp", "localhost:0")
	if err != nil {
		panic(err)
	}
	acc := dst.MakeChan[net.Conn](w, 1)
	w.Go(func() {
		c, err := ln.Accept()
		if err != nil {
			panic(err)
		}
		acc.Send(c)
	})
	c, err := w.Net().Dial("tcp", ln.Addr().String())
	if err != nil {
		panic(err)
	}
	s, _ := acc.Recv()
	ln.Close()
	return c, s
}

func pocFile(w *dst.World, content string) dst.File {
	f, err := w.FS().OpenFile("poc.txt", os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		panic(err)
	}
	if content != "" {
		if _, err := f.Write([]byte(content)); err != nil {
			panic(err)
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			panic(err)
		}
	}
	return f
}

// tBank is a service fake in a test file (special: fake-testfile).
type tBank struct {
	mu     dst.Mutex
	locked bool
	m      map[string]int
}

func (b *tBank) Deposit(acct string, n int) {
	if b.locked {
		b.mu.Lock()
		defer b.mu.Unlock()
	}
	b.m[acct] += n
}

func deposit2(w *dst.World, dep func(string, int)) {
	call := func() {
		dst.Call(w, context.Background(), "bank", dst.Errors{}, func(context.Context) (int, error) {
			dep("a", 1)
			return 0, nil
		})
	}
	wait2(w, call, call)
}

func kvDevice(alias bool) func(m *simworld.MachineOptions) {
	return func(m *simworld.MachineOptions) {
		m.Devices = append(m.Devices, simworld.DeviceSpec{Name: "kv", Make: func(*devenv.Env) any {
			kv := racedev.NewKV(alias)
			kv.Put("k", []byte("hello"))
			return kv
		}})
	}
}

func flushDisk(m *simworld.MachineOptions) { flushDiskOn(builtinDisk)(m) }

func retainDisk(retain bool) func(m *simworld.MachineOptions) {
	return retainDiskOn(builtinDisk, retain)
}

// The base disk a case's devices sit on (Design D's POC runs each disk
// case on both): the built-in simdisk, or a user-written disk
// (userdev/blobfs, a copy of the examples' blobfs).
type baseDisk func(env *devenv.Env) device.Disk

func builtinDisk(env *devenv.Env) device.Disk {
	return simdisk.New(env, env.Defaults.(simdisk.Options))
}
func userDisk(env *devenv.Env) device.Disk { return blobfs.New(env, blobfs.Bugs{}) }

func onDisk(base baseDisk) func(m *simworld.MachineOptions) {
	return func(m *simworld.MachineOptions) {
		m.NewDisk = func(env *devenv.Env, mount string) device.Disk { return base(env) }
	}
}

func flushDiskOn(base baseDisk) func(m *simworld.MachineOptions) {
	return func(m *simworld.MachineOptions) {
		m.NewDisk = func(env *devenv.Env, mount string) device.Disk { return racedev.NewFlushDisk(env, base(env)) }
	}
}

func retainDiskOn(base baseDisk, retain bool) func(m *simworld.MachineOptions) {
	return func(m *simworld.MachineOptions) {
		m.NewDisk = func(env *devenv.Env, mount string) device.Disk {
			return &racedev.RetainDisk{Disk: base(env), Retain: retain}
		}
	}
}

func leakDiskOn(base baseDisk, leak bool) func(m *simworld.MachineOptions) {
	return func(m *simworld.MachineOptions) {
		m.NewDisk = func(env *devenv.Env, mount string) device.Disk { return &racedev.LeakDisk{Disk: base(env), Leak: leak} }
	}
}

// pocTwoGoroutines is wait2 for the plain-Go analogs.
func plain2(a, b func()) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { a(); wg.Done() }()
	go func() { b(); wg.Done() }()
	wg.Wait()
}

func kitPlant(funcs ...string) func(a, b racereport.Frame) bool {
	return func(a, b racereport.Frame) bool {
		in := func(f racereport.Frame) bool {
			for _, fn := range funcs {
				if strings.HasSuffix(f.Func, fn) {
					return true
				}
			}
			return false
		}
		return in(a) && in(b)
	}
}

// deviceVsProgram: one side the device's (racedev), the other the
// program's.
func deviceVsProgram(a, b racereport.Frame) bool {
	return isDev(a) && isProgram(b) || isDev(b) && isProgram(a)
}

// deviceOrHandOff: deviceVsProgram, or both the program's (the inner
// disk's hand-off annotation placed the device's read at the program's
// Sync call).
func deviceOrHandOff(a, b racereport.Frame) bool {
	return deviceVsProgram(a, b) || isProgram(a) && isProgram(b)
}

func isDev(f racereport.Frame) bool {
	return strings.Contains(f.File, "/racecorpus/racedev/") || strings.Contains(f.File, "/racecorpus/userdev/")
}
func isProgram(f racereport.Frame) bool {
	return strings.HasSuffix(f.File, "/dst/racepoc_race_test.go") || strings.HasSuffix(f.File, "/dst/racesim_race_test.go") ||
		strings.Contains(f.File, "/internal/racecorpus/") && !isDev(f)
}

// yieldFor keeps the run going for d of wall time (the stall watcher
// ticks every 50ms).
func yieldFor(w *dst.World, d time.Duration) {
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		w.Sleep(time.Microsecond)
	}
}

var pocCases = []pocCase{
	// ---- 2a: program memory handed to the kit ----
	{name: "2a/net-write-buf-mutated", kind: "2a", racy: true, real: true, prog: func(w *dst.World) {
		c, s := pocConn(w)
		buf := []byte("hello")
		wait2(w, func() { c.Write(buf) }, func() { buf[0] = 'j' })
		io.ReadFull(s, make([]byte, 5))
		c.Close()
		s.Close()
	}},
	{name: "2a/net-write-buf-safe", kind: "2a", real: true, prog: func(w *dst.World) {
		c, s := pocConn(w)
		buf := []byte("hello")
		done := dst.MakeChan[int](w, 0)
		wait2(w, func() { c.Write(buf); done.Send(1) }, func() { done.Recv(); buf[0] = 'j' })
		io.ReadFull(s, make([]byte, 5))
		c.Close()
		s.Close()
	}},
	{name: "2a/net-read-buf-read", kind: "2a", racy: true, real: true, prog: func(w *dst.World) {
		c, s := pocConn(w)
		c.Write([]byte("hello"))
		buf := make([]byte, 5)
		wait2(w, func() { io.ReadFull(s, buf) }, func() { use(buf[0]) })
		c.Close()
		s.Close()
	}},
	{name: "2a/net-read-buf-safe", kind: "2a", real: true, prog: func(w *dst.World) {
		c, s := pocConn(w)
		c.Write([]byte("hello"))
		buf := make([]byte, 5)
		done := dst.MakeChan[int](w, 0)
		wait2(w, func() { io.ReadFull(s, buf); done.Send(1) }, func() { done.Recv(); use(buf[0]) })
		c.Close()
		s.Close()
	}},
	{name: "2a/chan-struct-mutated", kind: "2a", racy: true, real: true, prog: func(w *dst.World) {
		ch := dst.MakeChan[msgPtr](w, 1)
		wait2(w, func() { m := msgPtr{p: &box{}}; ch.Send(m); m.p.x = 1 }, func() { m, _ := ch.Recv(); use(m.p.x) })
	}},
	{name: "2a/chan-struct-safe", kind: "2a", real: true, prog: func(w *dst.World) {
		ch := dst.MakeChan[msgVal](w, 1)
		ch0 := dst.MakeChan[msgVal](w, 0)
		wait2(w, func() {
			m := msgVal{x: 1}
			ch.Send(m)
			m.x = 2 // its own copy
			ch0.Send(m)
			m.pad[3] = 4
			use(m)
		}, func() {
			m, _ := ch.Recv()
			use(m.x)
			m, _ = ch0.Recv()
			use(m.pad[3])
		})
	}},
	{name: "2a/disk-write-buf-mutated", kind: "2a", racy: true, real: true, prog: func(w *dst.World) {
		f := pocFile(w, "")
		buf := []byte("hello")
		wait2(w, func() { f.Write(buf) }, func() { buf[0] = 'j' })
		f.Close()
	}},
	{name: "2a/disk-write-buf-safe", kind: "2a", real: true, prog: func(w *dst.World) {
		f := pocFile(w, "")
		buf := []byte("hello")
		done := dst.MakeChan[int](w, 0)
		wait2(w, func() { f.Write(buf); done.Send(1) }, func() { done.Recv(); buf[0] = 'j' })
		f.Close()
	}},
	{name: "2a/disk-read-buf-read", kind: "2a", racy: true, real: true, prog: func(w *dst.World) {
		f := pocFile(w, "hello")
		buf := make([]byte, 5)
		wait2(w, func() { io.ReadFull(f, buf) }, func() { use(buf[0]) })
		f.Close()
	}},
	{name: "2a/disk-read-buf-safe", kind: "2a", real: true, prog: func(w *dst.World) {
		f := pocFile(w, "hello")
		buf := make([]byte, 5)
		done := dst.MakeChan[int](w, 0)
		wait2(w, func() { io.ReadFull(f, buf); done.Send(1) }, func() { done.Recv(); use(buf[0]) })
		f.Close()
	}},

	{name: "2a/custom-disk-write-buf-mutated", kind: "2a", racy: true, real: true, mo: flushDisk, prog: func(w *dst.World) {
		f := pocFile(w, "")
		buf := []byte("hello")
		wait2(w, func() { f.Write(buf) }, func() { copy(buf, "jello") })
		f.Close()
	}},
	{name: "2a/custom-disk-write-buf-safe", kind: "2a", real: true, mo: flushDisk, prog: func(w *dst.World) {
		f := pocFile(w, "")
		buf := []byte("hello")
		done := dst.MakeChan[int](w, 0)
		wait2(w, func() { f.Write(buf); done.Send(1) }, func() { done.Recv(); copy(buf, "jello") })
		f.Close()
	}},

	// ---- 2b: a device's memory leaked to the program (user-style devices) ----
	{name: "2b/kv-program-writes-device-reads", kind: "2b", racy: true, mo: kvDevice(true), planted: deviceVsProgram,
		prog: func(w *dst.World) {
			kv := dst.Device[*racedev.KV](w, "kv")
			wait2(w, func() { b := kv.Get("k"); copy(b, "jello") }, func() { use(kv.Sum("k")) })
		},
		plain: func() {
			kv := racedev.NewKV(true)
			kv.Put("k", []byte("hello"))
			b := kv.Get("k")
			plain2(func() { copy(b, "jello") }, func() { use(kv.Sum("k")) })
		}},
	{name: "2b/kv-program-writes-safe", kind: "2b", mo: kvDevice(false),
		prog: func(w *dst.World) {
			kv := dst.Device[*racedev.KV](w, "kv")
			wait2(w, func() { b := kv.Get("k"); copy(b, "jello") }, func() { use(kv.Sum("k")) })
		},
		plain: func() {
			kv := racedev.NewKV(false)
			kv.Put("k", []byte("hello"))
			b := kv.Get("k")
			plain2(func() { copy(b, "jello") }, func() { use(kv.Sum("k")) })
		}},
	{name: "2b/kv-device-writes-program-reads", kind: "2b", racy: true, mo: kvDevice(true), planted: deviceVsProgram,
		prog: func(w *dst.World) {
			kv := dst.Device[*racedev.KV](w, "kv")
			b := kv.Get("k")
			wait2(w, func() { use(b[0]) }, func() { kv.Put("k", []byte("jello")) })
		},
		plain: func() {
			kv := racedev.NewKV(true)
			kv.Put("k", []byte("hello"))
			b := kv.Get("k")
			plain2(func() { use(b[0]) }, func() { kv.Put("k", []byte("jello")) })
		}},
	{name: "2b/kv-device-writes-safe", kind: "2b", mo: kvDevice(false),
		prog: func(w *dst.World) {
			kv := dst.Device[*racedev.KV](w, "kv")
			b := kv.Get("k")
			wait2(w, func() { use(b[0]) }, func() { kv.Put("k", []byte("jello")) })
		},
		plain: func() {
			kv := racedev.NewKV(false)
			kv.Put("k", []byte("hello"))
			b := kv.Get("k")
			plain2(func() { use(b[0]) }, func() { kv.Put("k", []byte("jello")) })
		}},
	{name: "2b/disk-retains-write-buf", kind: "2b", racy: true, mo: retainDisk(true), planted: deviceOrHandOff,
		prog: func(w *dst.World) {
			f := pocFile(w, "")
			buf := []byte("hello")
			done := dst.MakeChan[int](w, 0)
			wait2(w, func() { f.Write(buf); done.Send(1); copy(buf, "jello") }, func() { done.Recv(); f.Sync() })
			f.Close()
		},
		plain: func() {
			f := racedev.NewRetainFile(nopFile{}, true)
			buf := []byte("hello")
			done := make(chan int)
			plain2(func() { f.Write(buf); done <- 1; copy(buf, "jello") }, func() { <-done; f.Sync() })
		}},
	{name: "2b/disk-retains-safe", kind: "2b", mo: retainDisk(false),
		prog: func(w *dst.World) {
			f := pocFile(w, "")
			buf := []byte("hello")
			done := dst.MakeChan[int](w, 0)
			wait2(w, func() { f.Write(buf); done.Send(1); copy(buf, "jello") }, func() { done.Recv(); f.Sync() })
			f.Close()
		},
		plain: func() {
			f := racedev.NewRetainFile(nopFile{}, false)
			buf := []byte("hello")
			done := make(chan int)
			plain2(func() { f.Write(buf); done <- 1; copy(buf, "jello") }, func() { <-done; f.Sync() })
		}},

	{name: "2b/kv-two-tasks-device-internal", kind: "2b", mo: kvDevice(false),
		// no program race: two goroutines each Put a key; the device's map
		// is its own, unlocked, as a device relies on the simulation's one
		// goroutine at a time (racy under plain Go: no reference run)
		prog: func(w *dst.World) {
			kv := dst.Device[*racedev.KV](w, "kv")
			wait2(w, func() { kv.Put("a", []byte("1")) }, func() { kv.Put("b", []byte("2")) })
		}},

	// ---- 2c: a check between steps reads the raced word ----
	{name: "2c/check-reads-raced-word", kind: "2c", racy: true, real: true, check: func() error { use(checked.x); return nil },
		prog: func(w *dst.World) {
			b := &box{}
			checked = b
			wait2(w, func() { b.x = 1 }, func() { b.x = 2 })
			checked = &box{}
		}},
	{name: "2c/check-reads-safe", kind: "2c", real: true, check: func() error { use(checked.x); return nil },
		prog: func(w *dst.World) {
			b := &box{}
			checked = b
			var mu dst.Mutex
			wait2(w, func() { mu.Lock(); b.x = 1; mu.Unlock() }, func() { mu.Lock(); b.x = 2; mu.Unlock() })
			checked = &box{}
		}},

	// ---- 3-sim: kit vs kit inside a simulation (must stay quiet) ----
	{name: "3sim/busy-safe", kind: "3-sim", real: true, prog: func(w *dst.World) {
		// no shared program memory; many kit paths at once
		var wg dst.WaitGroup
		c, s := pocConn(w)
		wg.Go(w, func() {
			for i := range 20 {
				c.Write([]byte{byte(i)})
				w.Sleep(time.Millisecond)
			}
			c.Close()
		})
		wg.Go(w, func() {
			buf := make([]byte, 3)
			for {
				if _, err := s.Read(buf); err != nil {
					break
				}
			}
			s.Close()
		})
		wg.Go(w, func() {
			f := pocFile(w, "abc")
			b := make([]byte, 3)
			for range 5 {
				f.ReadAt(b, 0)
				f.WriteAt([]byte("xyz"), 3)
				f.Sync()
			}
			f.Close()
		})
		wg.Go(w, func() {
			ctx, cancel := dst.WithTimeout(w, context.Background(), 3*time.Millisecond)
			defer cancel()
			t := w.NewTimer(time.Millisecond)
			ch := dst.MakeChan[int](w, 2)
			w.Go(func() { ch.Send(1); ch.Send(2) })
			for range 3 {
				dst.Select(w, dst.OnRecv(t.C, func(time.Time, bool) {}), dst.OnRecv(ch, func(int, bool) {}), dst.OnRecv(dst.Done(ctx), func(struct{}, bool) {}))
			}
		})
		wg.Wait()
	}},

	{name: "3sim/custom-disk-busy-safe", kind: "3-sim", real: true, mo: flushDisk, prog: func(w *dst.World) {
		// a user-style device that spawns, sleeps, uses channels and a
		// timer and calls another device, from two goroutines at once
		var wg dst.WaitGroup
		for i := range 2 {
			wg.Go(w, func() {
				f, err := w.FS().OpenFile(fmt.Sprintf("f%d", i), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
				if err != nil {
					panic(err)
				}
				for j := range 3 {
					f.Write([]byte{byte(j)})
				}
				f.Sync()
				b := make([]byte, 3)
				f.ReadAt(b, 0)
				f.Close()
			})
		}
		wg.Wait()
	}},

	// ---- 3-conc: truly concurrent kit code ----
	{name: "3conc/watcher-reads-loop-field", kind: "3-conc", racy: true, plant: "watch",
		planted: kitPlant("plantLoopStep", "plantWatch"),
		prog:    func(w *dst.World) { yieldFor(w, 600*time.Millisecond) }},
	{name: "3conc/watcher-atomic-safe", kind: "3-conc", plant: "watch-atomic",
		prog: func(w *dst.World) { yieldFor(w, 600*time.Millisecond) }},
	{name: "3conc/parallel-runs-global", kind: "3-conc", racy: true, plant: "global", parallel: true,
		planted: kitPlant("sched.plantRun", "plantLoopStep"),
		prog:    func(w *dst.World) { yieldFor(w, 100*time.Millisecond) }},
	{name: "3conc/parallel-runs-locked-safe", kind: "3-conc", plant: "global-locked", parallel: true,
		prog: func(w *dst.World) { yieldFor(w, 100*time.Millisecond) }},

	// ---- special cases ----
	{name: "special/fake-pkg", kind: "special", racy: true, real: true, prog: func(w *dst.World) {
		b := racecorpus.NewBank()
		deposit2(w, b.Deposit)
	}},
	{name: "special/fake-pkg-safe", kind: "special", real: true, prog: func(w *dst.World) {
		b := racecorpus.NewLockedBank()
		deposit2(w, b.Deposit)
	}},
	{name: "special/fake-testfile", kind: "special", racy: true, real: true, prog: func(w *dst.World) {
		b := &tBank{m: map[string]int{}}
		deposit2(w, b.Deposit)
	}},
	{name: "special/fake-testfile-safe", kind: "special", real: true, prog: func(w *dst.World) {
		b := &tBank{m: map[string]int{}, locked: true}
		deposit2(w, b.Deposit)
	}},
	{name: "special/client-vs-prod", kind: "special", racy: true, real: true, prog: func(w *dst.World) {
		st := &racecorpus.Store{}
		wait2(w, func() { st.Add() }, func() { use(st.N) })
	}},
	{name: "special/client-vs-prod-safe", kind: "special", real: true, prog: func(w *dst.World) {
		st := &racecorpus.Store{}
		wait2(w, func() { st.Add() }, func() { use(st.Get()) })
	}},
}

var checked = &box{}

// deviceCases (Design D's POC, kind 1d): program vs program across a
// device. A program reads what a device returned (an address, an error,
// a FileInfo, directory entries: memory the device side allocated); a
// write made before an f.Write is read after an f.ReadAt that saw it
// (Go's ioSync edge orders them: safe under plain -race); the same with a
// Stat in place of the read (no ioSync edge: racy).
var deviceCases = []pocCase{
	{name: "1d/device-results-safe", kind: "1d", real: true, prog: func(w *dst.World) {
		f := pocFile(w, "hello")
		f.Close()
		ln, err := w.Net().Listen("tcp", "localhost:0")
		if err != nil {
			panic(err)
		}
		wait2(w, func() {
			fi, err := w.FS().Stat("poc.txt")
			if err == nil {
				use(fi.Size())
				use(fi.Name())
			}
			_, err = w.FS().OpenFile("missing", os.O_RDONLY, 0)
			use(err.Error())
		}, func() {
			use(ln.Addr().String())
			es, _ := w.FS().ReadDir(".")
			for _, e := range es {
				use(e.Name())
			}
		})
		ln.Close()
	}},
	{name: "1d/write-then-read-iosync-safe", kind: "1d", real: true, prog: func(w *dst.World) {
		f := pocFile(w, "")
		b := &box{}
		wait2(w, func() { b.x = 1; f.WriteAt([]byte("hello"), 0) }, func() {
			buf := make([]byte, 5)
			for {
				if n, err := f.ReadAt(buf, 0); n == 5 && err == nil {
					break
				}
				w.Sleep(time.Millisecond)
			}
			use(b.x)
		})
		f.Close()
	}},
	{name: "1d/write-then-stat-racy", kind: "1d", racy: true, real: true, prog: func(w *dst.World) {
		f := pocFile(w, "")
		b := &box{}
		wait2(w, func() { b.x = 1; f.WriteAt([]byte("hello"), 0) }, func() {
			for {
				if fi, err := w.FS().Stat("poc.txt"); err == nil && fi.Size() == 5 {
					break
				}
				w.Sleep(time.Millisecond)
			}
			use(b.x)
		})
		f.Close()
	}},
}

// nopFile is a dst.File that does nothing (the plain analog's).
type nopFile struct{ dst.File }

func (nopFile) Write(p []byte) (int, error)               { return len(p), nil }
func (nopFile) WriteAt(p []byte, off int64) (int, error)  { use(p[0]); return len(p), nil }
func (nopFile) Seek(off int64, whence int) (int64, error) { return 0, nil }
func (nopFile) Sync() error                               { return nil }

func allPOCCases() []pocCase {
	var out []pocCase
	for _, c := range raceCases { // step 1's table: app vs app (kind 1)
		out = append(out, pocCase{name: "1/" + c.name, kind: "1", racy: c.racy, real: true, prog: c.prog})
	}
	out = append(out, pocCases...)
	out = append(out, deviceCases...)
	out = append(out, leakCases(builtinDisk, "builtin")...)
	out = append(out, leakCases(userDisk, "user")...)
	out = append(out, userVariants()...)
	out = append(out, reviewCases()...)  // REVIEW-AW2's cases (race POC AW3: permanent)
	out = append(out, reviewCases2()...) // (loopscrub)
	out = append(out, reviewCases3()...) // (write-behind)
	out = append(out, aw3Cases()...)     // race POC AW3's own
	if os.Getenv("DST_POC_EXTRAS") != "" {
		out = append(out, awExtras()...)  // race POC AW's extra cases, outside the 94-case comparison
		out = append(out, aw2Extras()...) // race POC AW2's extra cases
	}
	return out
}

// awExtras (race POC AW): races where both sides reach the buffer only
// inside a device call (DESIGN.md's known gap of A: "copy() into the same
// p from two Reads"), with a safe twin, on the built-in disk and on a
// user-written one. Real Go reports it (syscall.Read's WriteRange on each
// goroutine); under AW the device's own copies are device code on both
// sides, so only the caller's recorded range can show it.
func awExtras() []pocCase {
	racy := func(w *dst.World) {
		f := pocFile(w, "hello")
		g := pocFileNamed(w, "poc2.txt", "world")
		buf := make([]byte, 5)
		wait2(w, func() { f.ReadAt(buf, 0) }, func() { g.ReadAt(buf, 0) })
		f.Close()
		g.Close()
	}
	safe := func(w *dst.World) {
		f := pocFile(w, "hello")
		g := pocFileNamed(w, "poc2.txt", "world")
		buf := make([]byte, 5)
		done := dst.MakeChan[int](w, 0)
		wait2(w, func() { f.ReadAt(buf, 0); done.Send(1) }, func() { done.Recv(); g.ReadAt(buf, 0) })
		f.Close()
		g.Close()
	}
	// A dropped report and TSan's own deduplication: two device writes
	// into the device's storage race (device code on both sides: dropped),
	// then the program reads that storage, leaked through MmapRead, with
	// no edge from the second write: a device-vs-program race on an
	// address the detector has already reported once.
	leakAfterPair := func(w *dst.World) {
		f := pocFile(w, "hello")
		data, _, _ := dst.MmapRead(f)
		var wg dst.WaitGroup
		wg.Go(w, func() { f.WriteAt([]byte("jello"), 0) })
		wg.Go(w, func() { f.WriteAt([]byte("yello"), 0) })
		wg.Go(w, func() { w.Sleep(time.Millisecond); use(data[0]) })
		wg.Wait()
		f.Close()
	}
	// Its control: one device write, then the program's read, as above.
	leakAfterOne := func(w *dst.World) {
		f := pocFile(w, "hello")
		data, _, _ := dst.MmapRead(f)
		var wg dst.WaitGroup
		wg.Go(w, func() { f.WriteAt([]byte("jello"), 0) })
		wg.Go(w, func() { w.Sleep(time.Millisecond); use(data[0]) })
		wg.Wait()
		f.Close()
	}
	return []pocCase{
		{name: "awx/leak-after-one-write-on-builtin", kind: "2b", racy: true, mo: leakDiskOn(builtinDisk, true), planted: deviceVsProgram, prog: leakAfterOne},
		{name: "awx/leak-after-device-pair-on-builtin", kind: "2b", racy: true, mo: leakDiskOn(builtinDisk, true), planted: deviceVsProgram, prog: leakAfterPair},
		{name: "awx/leak-after-device-pair-on-user", kind: "2b", racy: true, mo: leakDiskOn(userDisk, true), planted: deviceVsProgram, prog: leakAfterPair},
		{name: "awx/two-reads-one-buf", kind: "2a", racy: true, real: true, prog: racy},
		{name: "awx/two-reads-one-buf-safe", kind: "2a", real: true, prog: safe},
		{name: "awx/two-reads-one-buf+user", kind: "2a", racy: true, real: true, prog: racy, mo: onDisk(userDisk)},
		{name: "awx/two-reads-one-buf-safe+user", kind: "2a", real: true, prog: safe, mo: onDisk(userDisk)},
	}
}

func pocFileNamed(w *dst.World, name, content string) dst.File {
	f, err := w.FS().OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		panic(err)
	}
	if _, err := f.Write([]byte(content)); err != nil {
		panic(err)
	}
	return f
}

// userVariants (Design D's POC): every case whose devices are the
// built-in disk or network, again on user-written ones (userdev's blobfs
// and hubnet: the examples' user-written devices, copied unchanged): the
// results must be the same.
func userVariants() []pocCase {
	var out []pocCase
	for _, c := range append(append([]pocCase{}, pocCases...), deviceCases...) {
		v := c
		v.name = c.name + "+user"
		switch c.name {
		case "2a/net-write-buf-mutated", "2a/net-write-buf-safe", "2a/net-read-buf-read", "2a/net-read-buf-safe":
			v.userNet = true
		case "2a/disk-write-buf-mutated", "2a/disk-write-buf-safe", "2a/disk-read-buf-read", "2a/disk-read-buf-safe":
			v.mo = onDisk(userDisk)
		case "2a/custom-disk-write-buf-mutated", "2a/custom-disk-write-buf-safe", "3sim/custom-disk-busy-safe":
			v.mo = flushDiskOn(userDisk)
		case "2b/disk-retains-write-buf":
			v.mo = retainDiskOn(userDisk, true)
		case "2b/disk-retains-safe":
			v.mo = retainDiskOn(userDisk, false)
		case "3sim/busy-safe", "1d/device-results-safe", "1d/write-then-read-iosync-safe", "1d/write-then-stat-racy":
			v.mo, v.userNet = onDisk(userDisk), true
		default:
			continue
		}
		out = append(out, v)
	}
	return out
}

// leakCases (Design D's POC, kind 2b): a user-written disk (racedev's
// LeakDisk) leaks its own memory to the program through MmapRead, over
// the base disk given; the program writes it while the device reads it,
// or reads it while the device writes it; each with a twin whose disk
// copies.
func leakCases(base baseDisk, on string) []pocCase {
	writes := func(w *dst.World) {
		f := pocFile(w, "hello")
		data, _, _ := dst.MmapRead(f)
		b := make([]byte, 5)
		wait2(w, func() { copy(data, "jello") }, func() { f.ReadAt(b, 0) })
		f.Close()
	}
	writesPlain := func(leak bool) func() {
		return func() {
			f := racedev.NewLeakFile(&racedev.MemFile{B: []byte("hello")}, leak)
			data, _, _ := f.MmapRead()
			b := make([]byte, 5)
			plain2(func() { copy(data, "jello") }, func() { f.ReadAt(b, 0) })
		}
	}
	reads := func(w *dst.World) {
		f := pocFile(w, "hello")
		data, _, _ := dst.MmapRead(f)
		wait2(w, func() { use(data[0]) }, func() { f.WriteAt([]byte("jello"), 0) })
		f.Close()
	}
	readsPlain := func(leak bool) func() {
		return func() {
			f := racedev.NewLeakFile(&racedev.MemFile{B: []byte("hello")}, leak)
			data, _, _ := f.MmapRead()
			plain2(func() { use(data[0]) }, func() { f.WriteAt([]byte("jello"), 0) })
		}
	}
	return []pocCase{
		{name: "2b/disk-leak-program-writes-on-" + on, kind: "2b", racy: true, mo: leakDiskOn(base, true), planted: deviceVsProgram, prog: writes, plain: writesPlain(true)},
		{name: "2b/disk-leak-program-writes-safe-on-" + on, kind: "2b", mo: leakDiskOn(base, false), prog: writes, plain: writesPlain(false)},
		{name: "2b/disk-leak-device-writes-on-" + on, kind: "2b", racy: true, mo: leakDiskOn(base, true), planted: deviceVsProgram, prog: reads, plain: readsPlain(true)},
		{name: "2b/disk-leak-device-writes-safe-on-" + on, kind: "2b", mo: leakDiskOn(base, false), prog: reads, plain: readsPlain(false)},
	}
}

const pocEnv = "DST_POCCASE"

func TestRacePOC(t *testing.T) {
	if spec := os.Getenv(pocEnv); spec != "" {
		runPOCChild(spec)
		return
	}
	pick := regexp.MustCompile(os.Getenv("DST_POC_CASES"))
	dir := t.TempDir()
	type row struct {
		c                  pocCase
		refMode            string
		refCaught, refRuns int
		refOther           int
		caught, seeds      int
		falseAlarms        map[string]int
		reports, dropped   int
		why                map[string]int // dropped reports by reason (A)
	}
	var rows []*row
	bad := 0
	for _, c := range allPOCCases() {
		if !pick.MatchString(c.name) {
			continue
		}
		r := &row{c: c, falseAlarms: map[string]int{}, why: map[string]int{}}
		rows = append(rows, r)
		// The reference: plain -race, the real World or the analog.
		refMode := "real"
		switch {
		case c.plant != "":
			refMode = "plainsim"
		case !c.real:
			refMode = "plain"
		}
		r.refMode = refMode
		if refMode != "plain" || c.plain != nil {
			for _, seed := range []uint64{1} {
				reps, _ := runPOC(t, dir, c, refMode, seed)
				r.refRuns++
				hit := false
				for _, rep := range reps {
					if pocPlanted(c, rep) {
						hit = true
					} else {
						r.refOther++
					}
				}
				if hit {
					r.refCaught++
				}
			}
			if c.racy != (r.refCaught == r.refRuns) || r.refOther > 0 {
				t.Errorf("%s: corpus invalid under plain -race (%s): racy=%v planted reported %d/%d, other reports %d", c.name, refMode, c.racy, r.refCaught, r.refRuns, r.refOther)
				bad++
			}
		}
		// The design under the switch.
		for _, seed := range raceSeeds {
			reps, rules := runPOC(t, dir, c, "sim", seed)
			r.seeds++
			hit := false
			for _, rep := range reps {
				r.reports++
				keep, why := pocKept(rules, rep)
				if !keep {
					r.dropped++
					r.why[why]++
					continue
				}
				if c.racy && pocPlanted(c, rep) {
					if !hit && os.Getenv("DST_POC_KEYS") != "" {
						t.Logf("%s seed %d: caught %s", c.name, seed, pocKey(rules, rep))
					}
					hit = true
					continue
				}
				k := pocKey(rules, rep)
				if r.falseAlarms[k] == 0 && os.Getenv("DST_POC_DUMP") != "" {
					t.Logf("%s seed %d: false alarm %s\n%s", c.name, seed, k, rep.Text)
				}
				r.falseAlarms[k]++
			}
			if hit {
				r.caught++
			}
		}
	}
	var out strings.Builder
	fmt.Fprintf(&out, "design\tcase\tkind\tracy\treference\tcaught\tfalse-alarm-pairs\treports\tdropped\n")
	for _, r := range rows {
		ref := fmt.Sprintf("%s %d/%d", r.refMode, r.refCaught, r.refRuns)
		if r.refRuns == 0 {
			ref = "n/a"
		}
		res := fmt.Sprintf("%d/%d", r.caught, r.seeds)
		if !r.c.racy {
			res = "-"
		}
		fmt.Fprintf(&out, "%s\t%s\t%s\t%v\t%s\t%s\t%d\t%d\t%d\n", pocDesign(), r.c.name, r.c.kind, r.c.racy, ref, res, len(r.falseAlarms), r.reports, r.dropped)
		verdict := "ok"
		switch {
		case r.c.racy && r.caught < r.seeds:
			verdict = "MISSED"
		case len(r.falseAlarms) > 0:
			verdict = "FALSE ALARM"
		}
		t.Logf("%s %-44s racy=%-5v ref=%-12s caught=%-4s false-alarm pairs=%d reports=%d dropped=%d  %s", pocDesign(), r.c.name, r.c.racy, ref, res, len(r.falseAlarms), r.reports, r.dropped, verdict)
		keys := make([]string, 0, len(r.falseAlarms))
		for k := range r.falseAlarms {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			t.Logf("      false alarm x%d: %s", r.falseAlarms[k], k)
		}
		if os.Getenv("DST_POC_WHY") != "" {
			for k, n := range r.why {
				t.Logf("      dropped x%d: %s", n, k)
			}
		}
	}
	if p := os.Getenv("DST_POC_OUT"); p != "" {
		os.WriteFile(p, []byte(out.String()), 0o644)
	}
	if bad > 0 {
		t.Errorf("%d corpus cases invalid under plain -race", bad)
	}
}

// runPOC runs one child and returns its reports, with the rules for its
// devices.
func runPOC(t *testing.T, dir string, c pocCase, mode string, seed uint64) ([]racereport.Report, racereport.Rules) {
	base := filepath.Join(dir, fmt.Sprintf("%s-%s-%d", strings.NewReplacer("/", "_").Replace(c.name), mode, seed))
	cmd := exec.Command(os.Args[0], "-test.run=^TestRacePOC$", "-test.count=1")
	env := []string{}
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "DST_RACESIM=") && !strings.HasPrefix(e, "GORACE=") && !strings.HasPrefix(e, "DST_RACEPLANT=") {
			env = append(env, e)
		}
	}
	env = append(env, pocEnv+"="+c.name+"@"+mode+"@"+fmt.Sprint(seed),
		"GORACE=log_path="+base+" halt_on_error=0 history_size=7 "+os.Getenv("DST_POC_GORACE"))
	if mode == "sim" {
		// One P, as the runner's workers have: with more, a P's runtime
		// timer context can be made from a goroutine whose sync is hidden
		// (STEP2's GOMAXPROCS>1 gap; DST_POC_PROCS overrides, to measure it).
		procs := "1"
		if p := os.Getenv("DST_POC_PROCS"); p != "" {
			procs = p
		}
		env = append(env, "DST_RACESIM=1", "GOMAXPROCS="+procs)
	}
	if c.plant != "" {
		env = append(env, "DST_RACEPLANT="+c.plant)
	}
	cmd.Env = env
	out, _ := cmd.CombinedOutput() // a child that reported a race exits 66
	rules := racereport.Rules{Kit: "github.com/prince776/go-dst-kit", KitUser: []string{"examples", "site", "internal/racecorpus"},
		Devices: map[string]bool{}, DeviceTypes: map[string]bool{}, KeepHarness: true}
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	for sc.Scan() {
		l := sc.Text()
		if p, ok := strings.CutPrefix(l, "POCDEVICE "); ok {
			pkg, typ, _ := strings.Cut(p, " ")
			rules.Devices[pkg] = true
			rules.DeviceTypes[typ] = true
		}
		if strings.HasPrefix(l, "POCERR") {
			t.Errorf("%s %s seed %d: %s", c.name, mode, seed, l)
		}
	}
	files, _ := filepath.Glob(base + ".*")
	var reps []racereport.Report
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		reps = append(reps, racereport.Parse(string(b))...)
		os.Remove(f)
	}
	return reps, rules
}

func runPOCChild(spec string) {
	parts := strings.Split(spec, "@")
	name, mode := parts[0], parts[1]
	var seed uint64
	fmt.Sscan(parts[2], &seed)
	var c *pocCase
	for _, x := range allPOCCases() {
		if x.name == name {
			c = &x
			break
		}
	}
	if c == nil {
		fmt.Printf("POCERR no case %q\n", name)
		return
	}
	switch mode {
	case "real":
		dir, _ := os.MkdirTemp("", "racepoc")
		defer os.RemoveAll(dir)
		c.prog(realworld.New(realworld.Options{Dir: dir}))
	case "plain":
		c.plain()
	case "sim", "plainsim":
		run := func() {
			opts := simworld.Options{Seed: seed}
			if c.userNet {
				opts.NewNet = func(env *devenv.Env) device.Network { return hubnet.New(env, hubnet.Bugs{}) }
			}
			if c.check != nil {
				opts.AfterStep = c.check
			}
			s := simworld.New(opts)
			var mo simworld.MachineOptions
			if c.mo != nil {
				c.mo(&mo)
			}
			s.AddMachine("main", mo)
			r := s.Run(c.prog)
			if r.Err != nil {
				fmt.Printf("POCERR %v\n", strings.ReplaceAll(r.Err.Error(), "\n", " | "))
			}
			for _, v := range s.DeviceValues() {
				t := reflect.TypeOf(v)
				for t != nil && t.Kind() == reflect.Pointer {
					t = t.Elem()
				}
				if t != nil && t.PkgPath() != "" {
					n, _, _ := strings.Cut(t.Name(), "[")
					fmt.Printf("POCDEVICE %s %s.%s\n", t.PkgPath(), t.PkgPath(), n)
				}
			}
		}
		if c.parallel {
			var wg sync.WaitGroup
			for range 2 {
				wg.Add(1)
				go func() { defer wg.Done(); run() }()
			}
			wg.Wait()
		} else {
			run()
		}
	}
}

// attribute is a race side's place for the corpus: its first frame
// outside the standard library; when that is a boundary annotation (a
// hand-off's read or write of the program's buffer, made on the caller's
// goroutine), the first frame past it that is neither the kit's nor a
// device's: the program's call.
func attribute(rules racereport.Rules, a racereport.Access, gs map[int]racereport.Goroutine) racereport.Frame {
	boundary := false
	for i, f := range a.Frames {
		if i == 0 && racereport.HandOff(f) || pocBoundary(f) {
			boundary = true
			continue
		}
		if racereport.Std(f.Pkg()) {
			continue
		}
		if boundary {
			if s := rules.Place(racereport.Access{Frames: []racereport.Frame{f}}); s.Owner == "kit" || s.Owner == "device" {
				continue
			}
		}
		return f
	}
	if boundary {
		// The caller's frame doesn't show (a closure with no instrumented
		// access of its own has none in the race runtime's stack): the
		// goroutine's creation stack places it.
		for _, f := range gs[a.Goroutine].Created {
			if isProgram(f) || isDev(f) {
				return f
			}
		}
	}
	return racereport.Frame{}
}

func pocPlanted(c pocCase, r racereport.Report) bool {
	if r.Err != nil || false {
		return false
	}
	rules := racereport.Rules{Kit: "github.com/prince776/go-dst-kit", KitUser: []string{"examples", "site", "internal/racecorpus"}}
	// Each side's names: its attribution, and (race POC AW) the
	// program's call when the access is device code made inside that
	// call on the caller's goroutine (pocCallSite): the planted race is
	// caught when any pair of names matches.
	sides := func(acc racereport.Access) []racereport.Frame {
		out := []racereport.Frame{attribute(rules, acc, r.Goroutines)}
		if f, ok := pocCallSite(acc); ok {
			out = append(out, f)
		}
		return out
	}
	for _, a := range sides(r.Accesses[0]) {
		for _, b := range sides(r.Accesses[1]) {
			if c.planted != nil && c.planted(a, b) || c.planted == nil && isProgram(a) && isProgram(b) {
				return true
			}
		}
	}
	return false
}

// pocKey names a report by its two sides' attributions.
func pocKey(rules racereport.Rules, r racereport.Report) string {
	if r.Err != nil || false {
		return "unparsed report"
	}
	side := func(a racereport.Access) string {
		f := attribute(rules, a, r.Goroutines)
		top := ""
		for _, x := range a.Frames {
			if !racereport.Std(x.Pkg()) {
				top = x.Func + " " + filepath.Base(x.File) + fmt.Sprintf(":%d", x.Line)
				break
			}
		}
		g := r.Goroutines[a.Goroutine]
		created := ""
		if len(g.Created) > 0 {
			created = " [g created at " + g.Created[0].Func + "]"
		}
		call := ""
		if cs, ok := pocCallSite(a); ok {
			call = " (device code, call " + filepath.Base(cs.File) + fmt.Sprintf(":%d", cs.Line) + ")"
		}
		return top + " (attr " + filepath.Base(f.File) + fmt.Sprintf(":%d", f.Line) + ")" + call + created
	}
	return r.Accesses[0].Op + " " + side(r.Accesses[0]) + "  vs  " + r.Accesses[1].Op + " " + side(r.Accesses[1])
}

// aw2Extras (race POC AW2): program races that only a happens-before edge
// made inside device code (or by the loop on a device's behalf) could
// hide. Real Go reports each: no syscall but read/write has an edge
// ($GOROOT/src/syscall/syscall_unix.go), and the kernel's own locks are
// not seen by the race detector.
func aw2Extras() []pocCase {
	byName := func(n string) pocCase {
		for _, c := range deviceCases {
			if c.name == n {
				return c
			}
		}
		panic(n)
	}
	lockOn := func(base baseDisk) func(m *simworld.MachineOptions) {
		return func(m *simworld.MachineOptions) {
			m.NewDisk = func(env *devenv.Env, mount string) device.Disk { return racedev.NewLockDisk(base(env)) }
		}
	}
	worldLockOn := func(base baseDisk) func(m *simworld.MachineOptions) {
		return func(m *simworld.MachineOptions) {
			m.NewDisk = func(env *devenv.Env, mount string) device.Disk { return racedev.NewWorldLockDisk(base(env)) }
		}
	}
	stat, iosync := byName("1d/write-then-stat-racy"), byName("1d/write-then-read-iosync-safe")
	// A writes b.x, then writes to a conn; B only sleeps, then reads b.x:
	// nothing orders them (B never reads the conn).
	netSleep := func(w *dst.World) {
		c, s := pocConn(w)
		b := &box{}
		wait2(w, func() { b.x = 1; c.Write([]byte("hi")) }, func() { w.Sleep(50 * time.Millisecond); use(b.x) })
		c.Close()
		s.Close()
	}
	netSleepSafe := func(w *dst.World) {
		c, s := pocConn(w)
		b := &box{}
		done := dst.MakeChan[int](w, 1)
		wait2(w, func() { b.x = 1; done.Send(1); c.Write([]byte("hi")) }, func() { w.Sleep(50 * time.Millisecond); done.Recv(); use(b.x) })
		c.Close()
		s.Close()
	}
	// A writes b.x, then dials; B accepts, then reads b.x. connect and
	// accept have no edge in Go.
	dialAccept := func(w *dst.World) {
		ln, err := w.Net().Listen("tcp", "localhost:0")
		if err != nil {
			panic(err)
		}
		b := &box{}
		var c, s net.Conn
		wait2(w, func() { b.x = 1; c, _ = w.Net().Dial("tcp", ln.Addr().String()) }, func() { s, _ = ln.Accept(); use(b.x) })
		c.Close()
		s.Close()
		ln.Close()
	}
	// A writes b.x, then sends a datagram; B receives it, then reads b.x
	// (Sendto and Recvfrom have no ioSync edge).
	udp := func(w *dst.World) {
		p1, err := w.Net().ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			panic(err)
		}
		p2, err := w.Net().ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			panic(err)
		}
		b := &box{}
		wait2(w, func() { b.x = 1; p1.WriteTo([]byte("hi"), p2.LocalAddr()) }, func() { buf := make([]byte, 8); p2.ReadFrom(buf); use(b.x) })
		p1.Close()
		p2.Close()
	}
	// Device-made results read by the program on two tasks: the dialer's
	// and the acceptor's conns and their addresses (made by the device,
	// on whichever goroutine it ran).
	acceptResults := func(w *dst.World) {
		ln, err := w.Net().Listen("tcp", "localhost:0")
		if err != nil {
			panic(err)
		}
		var c, s net.Conn
		wait2(w, func() {
			c, _ = w.Net().Dial("tcp", ln.Addr().String())
			use(c.LocalAddr().String())
			use(c.RemoteAddr().String())
		}, func() {
			s, _ = ln.Accept()
			use(s.LocalAddr().String())
			use(s.RemoteAddr().String())
		})
		c.Close()
		s.Close()
		ln.Close()
	}
	stdLeakOn := func(base baseDisk) func(m *simworld.MachineOptions) {
		return func(m *simworld.MachineOptions) {
			m.NewDisk = func(env *devenv.Env, mount string) device.Disk { return &racedev.StdLeakDisk{Disk: base(env)} }
		}
	}
	// The device writes its leaked word with encoding/binary while the
	// program reads it with encoding/binary, unordered.
	stdLeak := func(w *dst.World) {
		f := pocFile(w, "hello")
		data, _, _ := dst.MmapRead(f)
		wait2(w, func() { use(binary.LittleEndian.Uint32(data)) }, func() { f.WriteAt([]byte("jell"), 0) })
		f.Close()
	}
	return []pocCase{
		{name: "aw2/std-both-sides-leak-on-builtin", kind: "2b", racy: true, mo: stdLeakOn(builtinDisk), planted: deviceVsProgramStd, prog: stdLeak},
		{name: "aw2/std-both-sides-leak-on-user", kind: "2b", racy: true, mo: stdLeakOn(userDisk), planted: deviceVsProgramStd, prog: stdLeak},
		{name: "aw2/lockdisk-write-then-stat-racy", kind: "1d", racy: true, real: true, prog: stat.prog, mo: lockOn(builtinDisk)},
		{name: "aw2/lockdisk-write-then-stat-racy+user", kind: "1d", racy: true, real: true, prog: stat.prog, mo: lockOn(userDisk)},
		{name: "aw2/lockdisk-write-then-read-iosync-safe", kind: "1d", real: true, prog: iosync.prog, mo: lockOn(builtinDisk)},
		{name: "aw2/lockdisk-write-then-read-iosync-safe+user", kind: "1d", real: true, prog: iosync.prog, mo: lockOn(userDisk)},
		{name: "aw2/worldlockdisk-write-then-stat-racy", kind: "1d", racy: true, real: true, prog: stat.prog, mo: worldLockOn(builtinDisk)},
		{name: "aw2/worldlockdisk-write-then-stat-racy+user", kind: "1d", racy: true, real: true, prog: stat.prog, mo: worldLockOn(userDisk)},
		{name: "aw2/worldlockdisk-write-then-read-iosync-safe", kind: "1d", real: true, prog: iosync.prog, mo: worldLockOn(builtinDisk)},
		{name: "aw2/worldlockdisk-write-then-read-iosync-safe+user", kind: "1d", real: true, prog: iosync.prog, mo: worldLockOn(userDisk)},
		{name: "aw2/net-write-then-sleep-racy", kind: "1d", racy: true, real: true, prog: netSleep},
		{name: "aw2/net-write-then-sleep-racy+user", kind: "1d", racy: true, real: true, prog: netSleep, userNet: true},
		{name: "aw2/net-write-then-sleep-safe", kind: "1d", real: true, prog: netSleepSafe},
		{name: "aw2/net-write-then-sleep-safe+user", kind: "1d", real: true, prog: netSleepSafe, userNet: true},
		{name: "aw2/dial-then-accept-racy", kind: "1d", racy: true, real: true, prog: dialAccept},
		{name: "aw2/dial-then-accept-racy+user", kind: "1d", racy: true, real: true, prog: dialAccept, userNet: true},
		{name: "aw2/udp-send-then-recv-racy", kind: "1d", racy: true, real: true, prog: udp},
		{name: "aw2/accept-results-safe", kind: "1d", real: true, prog: acceptResults},
		{name: "aw2/accept-results-safe+user", kind: "1d", real: true, prog: acceptResults, userNet: true},
	}
}

// deviceVsProgramStd (AW2's std-leak case): one side encoding/binary
// called from the device's file, the other the program's; placed by
// call site, so either attribution counts.
func deviceVsProgramStd(a, b racereport.Frame) bool {
	return (isDev(a) || isProgram(a)) && (isDev(b) || isProgram(b))
}

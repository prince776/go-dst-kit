package modelprobe

import (
	"context"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/racecorpus/racedev"
	"github.com/prince776/go-dst-kit/internal/racecorpus/userdev/blobfs"
	"github.com/prince776/go-dst-kit/internal/racecorpus/userdev/hubnet"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// stepsBusy is a device-heavy program: a connection's writes and reads,
// files written, read, synced and listed by three goroutines, a select
// over a timer, a channel and a context's deadline.
func stepsBusy(w *dst.World) {
	var wg dst.WaitGroup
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
	wg.Go(w, func() {
		for i := range 20 {
			c.Write([]byte{byte(i), 1, 2})
			w.Sleep(time.Millisecond)
		}
		c.Close()
	})
	wg.Go(w, func() {
		buf := make([]byte, 2)
		for {
			if _, err := s.Read(buf); err != nil {
				break
			}
		}
		s.Close()
	})
	for i := range 3 {
		wg.Go(w, func() {
			f, err := w.FS().OpenFile(fmt.Sprintf("f%d", i), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
			if err != nil {
				panic(err)
			}
			b := make([]byte, 3)
			for j := range 5 {
				f.WriteAt([]byte("xyz"), int64(j))
				f.ReadAt(b, 0)
				f.Sync()
				dst.Fdatasync(f)
			}
			f.Seek(0, io.SeekStart)
			io.ReadAll(f)
			f.Close()
			w.FS().Stat(fmt.Sprintf("f%d", i))
			w.FS().ReadDir(".")
		})
	}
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
}

// stepSite is a step's site (StepRecord.Resume, Handoff) by its function,
// as normFunc names it, and line (none for the standard library's): a
// site's own number hashes the function's name, which Go spells
// differently by version for a closure, and the line.
func stepSite(site uint64) string {
	n := sched.SiteName(site)
	if f, ok := strings.CutPrefix(n, "go "); ok {
		return "go " + normFunc(f)
	}
	if i := strings.LastIndexByte(n, ':'); i > 0 {
		fn := n[:i]
		if first, _, slash := strings.Cut(fn, "/"); !slash || !strings.Contains(first, ".") {
			return fn // the standard library's: its lines move between Go versions
		}
		return normFunc(fn) + n[i:]
	}
	return n
}

// Verifies: [race-steps-same]
// Fails if: a step of any of the 9 runs differs from main's: another
// goroutine runs it, at another time or site, after other draws or wakes,
// or the run takes another number of steps, ends with another fingerprint
// or meets other interleaving pairs; with race detection off or on.
// (Hand-broken: one extra draw in the scheduler's pick, under race
// detection only, failed the switch-on comparison and left the others
// passing.)
func TestStepProbe(t *testing.T) {
	check(t, "steps", func(t *testing.T) string {
		type prog struct {
			name    string
			mo      func(m *simworld.MachineOptions)
			userNet bool
		}
		progs := []prog{
			{name: "builtin"},
			{name: "user", userNet: true, mo: func(m *simworld.MachineOptions) {
				m.NewDisk = func(env *devenv.Env, mount string) device.Disk { return blobfs.New(env, blobfs.Bugs{}) }
			}},
			{name: "flushdisk", mo: func(m *simworld.MachineOptions) {
				m.NewDisk = func(env *devenv.Env, mount string) device.Disk {
					return racedev.NewFlushDisk(env, simdisk.New(env, env.Defaults.(simdisk.Options)))
				}
			}},
		}
		var out strings.Builder
		for _, p := range progs {
			for seed := uint64(1); seed <= 3; seed++ {
				opts := simworld.Options{Seed: seed, Pairs: true, RecordSteps: true}
				if p.userNet {
					opts.NewNet = func(env *devenv.Env) device.Network { return hubnet.New(env, hubnet.Bugs{}) }
				}
				s := simworld.New(opts)
				var mo simworld.MachineOptions
				if p.mo != nil {
					p.mo(&mo)
				}
				s.AddMachine("main", mo)
				r := s.Run(stepsBusy)
				h := fnv.New64a()
				for _, st := range s.S.StepLog() {
					fmt.Fprintf(h, "%x %v %s %s %s %x %s %s\n", st.Hash, st.Now, st.Task, stepSite(st.Resume), stepSite(st.Handoff), st.Streams, strings.Join(st.Woke, " "), st.On) // the step log's text as when Woke was this string
				}
				fmt.Fprintf(&out, "%s seed=%d err=%v steps=%d fp=%x steplog=%x pairs=%d\n", p.name, seed, r.Err != nil, r.Steps, r.Fingerprint, h.Sum64(), len(s.S.FirstPairs()))
				s.Release()
			}
		}
		return out.String()
	})
}

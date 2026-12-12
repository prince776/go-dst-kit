package dst_test

// Design D's POC, seed stability (not committed): step records and pair
// counts of device-heavy programs, to compare a branch with main.

import (
	"context"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/racecorpus/racedev"
	"github.com/prince776/go-dst-kit/internal/racecorpus/userdev/blobfs"
	"github.com/prince776/go-dst-kit/internal/racecorpus/userdev/hubnet"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

func probeBusy(w *dst.World) {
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

func TestZZStepProbe(t *testing.T) {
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
			r := s.Run(probeBusy)
			h := fnv.New64a()
			for _, st := range s.S.StepLog() {
				fmt.Fprintf(h, "%x %v %s %x %x %x %s %s\n", st.Hash, st.Now, st.Task, st.Resume, st.Handoff, st.Streams, st.Woke, st.On)
			}
			fmt.Printf("PROBE %s seed=%d err=%v steps=%d fp=%x steplog=%x pairs=%d\n", p.name, seed, r.Err != nil, r.Steps, r.Fingerprint, h.Sum64(), len(s.S.FirstPairs()))
		}
	}
}

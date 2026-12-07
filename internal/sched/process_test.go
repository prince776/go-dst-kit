package sched_test

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Verifies: [pid-per-incarnation]
// Fails if: two goroutines of one process incarnation see different
// pids; two processes, or two incarnations of one, share a pid; a replay
// of the seed draws other pids; or, against a constant, another seed
// draws the same ones. And the real World's Getpid and Getppid aren't
// os's.
func TestPidPerIncarnation(t *testing.T) {
	run := func(seed uint64) []int {
		var pids []int
		s := simworld.New(simworld.Options{Seed: seed})
		a, b := s.Machine("a"), s.Machine("b")
		side := a.AddProcess("side", "")
		r := s.Run(func(w *dst.World) {
			for _, pw := range []*dst.World{a.World, a.World, b.World, side.World} {
				done := dst.MakeChan[int](w, 1)
				pw.Go(func() { done.Send(pw.Getpid()) })
				p, _ := done.Recv()
				pids = append(pids, p)
			}
			s.S.Kill(a.M)
			s.S.Restart(a.M)
			done := dst.MakeChan[int](w, 1)
			a.World.Go(func() { done.Send(a.World.Getpid()) })
			p, _ := done.Recv()
			pids = append(pids, p)
		})
		if r.Err != nil {
			t.Fatal(r.Err)
		}
		return pids
	}
	p := run(1)
	if p[0] != p[1] {
		t.Fatalf("one process's goroutines see pids %d and %d", p[0], p[1])
	}
	if distinct := slices.Compact(slices.Sorted(slices.Values([]int{p[0], p[2], p[3], p[4]}))); len(distinct) != 4 {
		t.Fatalf("pids of a, b, a/side and a restarted: %v, want 4 distinct", []int{p[0], p[2], p[3], p[4]})
	}
	if q := run(1); !slices.Equal(p, q) {
		t.Fatalf("a replay drew %v, then %v", p, q)
	}
	if q := run(2); slices.Equal(p, q) {
		t.Fatalf("seeds 1 and 2 drew the same pids %v", p)
	}
	real := dst.Or(nil)
	if real.Getpid() != os.Getpid() || real.Getppid() != os.Getppid() {
		t.Fatal("the real World's Getpid or Getppid isn't os's")
	}
}

// Verifies: [env-per-incarnation]
// Fails if: the same environment operations (Getenv, LookupEnv, Setenv
// with valid and invalid names, Unsetenv, Clearenv, Environ, ExpandEnv)
// give a simulated process other results than they give a real process
// (os's, in this test process, under keys of its own); a process's
// environment isn't its host's setup's at a restart, or one process's
// change shows in another's; or Hostname isn't the process's host's.
func TestEnvPerIncarnation(t *testing.T) {
	prefix := fmt.Sprintf("DSTENVTEST%d_", os.Getpid())
	ops := func(w *dst.World) []string {
		var out []string
		note := func(v ...any) { out = append(out, fmt.Sprint(v...)) }
		k := func(s string) string { return prefix + s }
		note(w.Getenv(k("A")))
		v, ok := w.LookupEnv(k("NONE"))
		note(v, ok)
		note(w.Setenv(k("C"), "3"), w.Getenv(k("C")))
		note(w.Setenv(k("A"), "x"), w.Getenv(k("A")))
		note(w.Setenv("", "v"))
		note(w.Setenv(k("D=E"), "v"))
		note(w.Setenv(k("F"), "a\x00b"))
		note(w.ExpandEnv("$" + k("A") + "-${" + k("C") + "}-$" + k("NONE")))
		note(w.Unsetenv(k("C")))
		v, ok = w.LookupEnv(k("C"))
		note(v, ok)
		var mine []string
		for _, e := range w.Environ() {
			if strings.HasPrefix(e, prefix) {
				mine = append(mine, e)
			}
		}
		note(mine)
		return out
	}
	// The real half: os's environment, under keys only this test uses.
	t.Setenv(prefix+"A", "1")
	t.Setenv(prefix+"B", "2")
	t.Setenv(prefix+"C", "")
	os.Unsetenv(prefix + "C")
	want := ops(dst.Or(nil))
	os.Unsetenv(prefix + "C")

	s := simworld.New(simworld.Options{Seed: 1})
	a, b := s.Machine("a"), s.Machine("b")
	side := a.AddProcess("side", "")
	a.M.EnvInit = []string{prefix + "A=1", prefix + "B=2", prefix + "A=ignored"}
	var got, again []string
	var other, host, sideHost string
	r := s.Run(func(w *dst.World) {
		do := func(pw *dst.World, f func()) {
			done := dst.MakeChan[int](w, 1)
			pw.Go(func() { f(); done.Send(0) })
			done.Recv()
		}
		do(a.World, func() { got = ops(a.World) })
		do(b.World, func() { other = b.World.Getenv(prefix + "C") })
		s.S.Kill(a.M)
		s.S.Restart(a.M)
		do(a.World, func() { again = ops(a.World) })
		do(a.World, func() { host, _ = a.World.Hostname() })
		do(side.World, func() { sideHost, _ = side.World.Hostname() })
	})
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("simulated:\n%q\nreal:\n%q", got, want)
	}
	if !slices.Equal(again, want) {
		t.Fatalf("after a restart:\n%q\nwant the setup's environment again:\n%q", again, want)
	}
	if other != "" {
		t.Fatalf("another process sees a's Setenv: %q", other)
	}
	if host != "a" || sideHost != "a" {
		t.Fatalf("Hostname: %q and %q, want the host's, a", host, sideHost)
	}
}

// Verifies: [exit-is-a-kill]
// Fails if: World.Exit returns to the process's goroutine, a deferred
// function of the process runs, another goroutine of the process runs
// again, Exited doesn't report the code (and the crash hooks don't see a
// kill), or it still reports it after a restart.
func TestExitIsAKill(t *testing.T) {
	s := simworld.New(simworld.Options{Seed: 1})
	a := s.Machine("a")
	var ran []string
	var hookKilled bool
	a.M.OnCrash(func() { hookKilled = a.M.Killed() })
	var code int
	var exited, after bool
	r := s.Run(func(w *dst.World) {
		a.World.Go(func() {
			defer func() { ran = append(ran, "other's defer") }()
			a.World.Sleep(time.Hour)
			ran = append(ran, "other")
		})
		a.World.Go(func() {
			defer func() { ran = append(ran, "exiter's defer") }()
			a.World.Exit(3)
			ran = append(ran, "after Exit")
		})
		w.Sleep(time.Millisecond)
		code, exited = a.M.Exited()
		s.S.Restart(a.M)
		_, after = a.M.Exited()
		w.Sleep(2 * time.Hour)
	})
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	if len(ran) != 0 || !hookKilled {
		t.Fatalf("ran %v (want nothing), crash hooks saw a kill %v", ran, hookKilled)
	}
	if code != 3 || !exited || after {
		t.Fatalf("Exited: %d %v, after a restart %v; want 3 true, then false", code, exited, after)
	}
}

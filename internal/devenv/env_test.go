package devenv_test

import (
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Verifies: [env-after] [caller-is-process]
// Fails if: a host component's After fires before or after d by its
// host's clock (one running twice as fast), or fires after its host lost
// power, even once it is back; or Caller misnames the process making the
// call (the main one, a second one), or a goroutine of another host isn't
// counted as the component's host's main process.
func TestEnvAfterAndCaller(t *testing.T) {
	var disk *devenv.Env
	sim := simworld.New(simworld.Options{Seed: 1})
	a := sim.AddMachine("a", simworld.MachineOptions{Clock: sched.Clock{Rate: 2}, NewDisk: func(env *devenv.Env, mount string) device.Disk {
		disk = env
		return simdisk.New(env, env.Defaults.(simdisk.Options))
	}})
	side := a.AddProcess("side", "")
	var got []string
	res := sim.Run(func(w *dst.World) {
		callers := map[string]string{}
		a.World.Go(func() { callers["a's main"] = disk.Caller() })
		side.World.Go(func() { callers["a/side"] = disk.Caller() })
		callers["another host"] = disk.Caller()
		w.Sleep(time.Millisecond)
		for who, want := range map[string]string{"a's main": "a", "a/side": "a/side", "another host": "a"} {
			if callers[who] != want {
				got = append(got, "Caller from "+who+": "+callers[who]+", want "+want)
			}
		}

		start := sim.S.Now()
		var fired time.Duration = -1
		disk.After(100*time.Millisecond, func() { fired = sim.S.Now() - start })
		w.Sleep(time.Second)
		if fired != 50*time.Millisecond {
			got = append(got, "After(100ms) on a clock twice as fast fired after "+fired.String()+" of true time, want 50ms")
		}

		late := false
		disk.After(100*time.Millisecond, func() { late = true })
		w.Sleep(10 * time.Millisecond)
		a.Crash()
		a.PowerOn()
		w.Sleep(time.Second)
		if late {
			got = append(got, "After fired after its host lost power")
		}
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if len(got) > 0 {
		t.Fatal(strings.Join(got, "\n"))
	}
}

package racereport

import (
	"os"
	"strings"
	"testing"
)

// The recorded pin: reports a Go 1.25 worker wrote (tutorial ch1, the
// race spike's switch on), read field by field, and the filter's verdicts
// on them. The live pin (live_race_test.go) checks the running Go's format.

const kit = "github.com/prince776/go-dst-kit"

func rules() Rules {
	return Rules{Kit: kit, KitUser: []string{"examples", "site"}, Devices: map[string]bool{kit + "/device/simdisk": true, "example.com/hsm_test": true},
		DeviceTypes: map[string]bool{kit + "/device/simdisk.Disk": true, "example.com/hsm_test.Fake": true}}
}

func TestRecordedReports(t *testing.T) {
	b, err := os.ReadFile("testdata/ch1-worker.log")
	if err != nil {
		t.Fatal(err)
	}
	reps := Parse(string(b))
	if len(reps) != 8 {
		t.Fatalf("%d reports, want 8", len(reps))
	}
	for i, r := range reps {
		if r.Err != nil {
			t.Fatalf("report %d: %v\n%s", i, r.Err, r.Text)
		}
	}
	kept := 0
	for i, r := range reps[:7] {
		v := rules().Classify(r)
		user := strings.Count(r.Text, "examples/tutorial/ch1/") >= 2 && v.Sides[0].Owner == "program" && v.Sides[1].Owner == "program"
		if v.Keep != user {
			t.Errorf("report %d: keep=%v (%s), want %v\n%s", i, v.Keep, v.Why, user, r.Text)
		}
		if v.Keep {
			kept++
		}
	}
	if kept != 1 {
		t.Errorf("kept %d of the program's reports, want 1", kept)
	}
	// The last: an access by the main goroutine, a creation stack the
	// detector couldn't restore, no frame outside the standard library.
	last := reps[7]
	if !last.Accesses[1].Main || last.Accesses[0].Goroutine != 18 || last.Accesses[0].Frames[1].Func != "time.sendTime" ||
		last.Accesses[0].Frames[1].Line != 187 || len(last.Goroutines[18].Created) != 0 || last.Goroutines[18].State != "running" {
		t.Errorf("last report: %+v", last)
	}
	if v := rules().Classify(last); !v.Keep || v.Sides[0].Owner != "unattributed" {
		t.Errorf("an unplaceable report must be kept: %+v", v)
	}
}

// Fails if: a frame's package is cut wrongly (type arguments with paths,
// method values), so the kit's frames look like the program's.
func TestPkg(t *testing.T) {
	for fn, want := range map[string]string{
		kit + "/internal/sched.(*Chan[go.shape.*uint8]).Recv":         kit + "/internal/sched",
		kit + "/internal/sched.(*Chan[github.com/a/b.T]).Send":        kit + "/internal/sched",
		kit + "/examples/tutorial/ch1_test.TestStore.setup.func1.1.1": kit + "/examples/tutorial/ch1_test",
		"runtime.mapaccess2_fast64":                                   "runtime",
		"math/rand/v2.(*PCG).next":                                    "math/rand/v2",
		"github.com/hashicorp/raft.(*Raft).runFollower":               "github.com/hashicorp/raft",
		"gopkg.in/yaml%2ev3.(*parser).parse":                          "gopkg.in/yaml%2ev3",
		kit + "/internal/sched.Firer.Fire-fm":                         kit + "/internal/sched",
	} {
		if got := funcPkg(fn); got != want {
			t.Errorf("funcPkg(%q) = %q, want %q", fn, got, want)
		}
	}
	for pkg, want := range map[string]bool{"runtime": true, "internal/runtime/maps": true, "math/rand/v2": true, "github.com/x/y": false, "gopkg.in/yaml%2ev3": false} {
		if Std(pkg) != want {
			t.Errorf("Std(%q) = %v", pkg, !want)
		}
	}
}

// Fails if: the kit rule takes the examples, the site or test code for
// the kit's, or a device's package for the program's.
func TestRules(t *testing.T) {
	ru := rules()
	for _, c := range []struct {
		fn, file, want string
	}{
		{kit + "/internal/sched.(*Scheduler).loop", "sched.go", "kit"},
		{kit + "/dst.Select", "select.go", "kit"},
		{kit + "/dst.TestX.func1", "x_test.go", "program"},
		{kit + "/dst_test.init.func9", "racesim_race_test.go", "program"},
		{kit + "/examples/systems/ledger.(*L).Add", "ledger.go", "program"},
		{kit + "/site/snippets/x.F", "x.go", "program"},
		{kit + "/device/simdisk.(*Disk).Write", "simdisk.go", "device"},
		{kit + "/device/simdisk.TestX.func1", "simdisk_test.go", "program"},
		{"example.com/hsm_test.(*Fake).Open", "fake_test.go", "device"},
		{"example.com/hsm_test.(*Fake).Open.func2", "fake_test.go", "device"},
		{"example.com/hsm_test.(*Table).Put", "table_test.go", "program"},
		{"example.com/hsm_test.TestHSM.harness.func1.2", "hsm_test.go", "program"},
		{"github.com/hashicorp/raft.(*Raft).run", "raft.go", "program"},
	} {
		a := Access{Frames: []Frame{{Func: "runtime.mapassign", File: "map.go", Line: 1}, {Func: c.fn, File: c.file, Line: 2}}}
		if got := ru.Place(a).Owner; got != c.want {
			t.Errorf("%s (%s): %s, want %s", c.fn, c.file, got, c.want)
		}
	}
	for top, want := range map[string]bool{
		kit + "/internal/sched.(*Scheduler).Run":       true,
		kit + "/internal/sched.(*Scheduler).loop":      true,
		kit + "/internal/sched.samplerRegister":        true,
		kit + "/internal/sched.(*Scheduler).spawnSync": false,
		"testing.(*T).Run":                             false,
	} {
		if got := ru.KitGoroutine(Goroutine{Created: []Frame{{Func: top}}}); got != want {
			t.Errorf("KitGoroutine(created at %s) = %v", top, got)
		}
	}
}

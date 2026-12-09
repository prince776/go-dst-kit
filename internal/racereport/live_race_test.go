//go:build race

package racereport_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/internal/racereport"
)

// The live pin: this Go version's race detector writes a report the
// parser reads field by field. A change in the runtime's format fails it.

var shared int

//go:noinline
func writeShared(v int) { shared = v } // racyLine

//go:noinline
func readShared() int { return shared }

const liveEnv = "RACEREPORT_LIVE_CHILD"

func TestLiveReportParses(t *testing.T) {
	if os.Getenv(liveEnv) != "" {
		done := make(chan bool)
		go func() { writeShared(1); done <- true }()
		<-done
		go func() { _ = readShared(); done <- true }()
		go func() { writeShared(2); done <- true }() // races with both
		<-done
		<-done
		return
	}
	base := filepath.Join(t.TempDir(), "log")
	cmd := exec.Command(os.Args[0], "-test.run=^TestLiveReportParses$", "-test.count=1")
	cmd.Env = append(os.Environ(), liveEnv+"=1", "GORACE=log_path="+base+" halt_on_error=0")
	cmd.CombinedOutput() // the race fails the child: expected
	files, _ := filepath.Glob(base + ".*")
	if len(files) != 1 {
		t.Fatalf("want one log file, got %v", files)
	}
	b, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	reps := racereport.Parse(string(b))
	if len(reps) == 0 {
		t.Fatalf("no report parsed from:\n%s", b)
	}
	const self = "github.com/prince776/go-dst-kit/internal/racereport_test"
	for _, r := range reps {
		if r.Err != nil {
			t.Fatalf("unparsed: %v\n%s", r.Err, r.Text)
		}
		for k, a := range r.Accesses {
			if a.Main || a.Goroutine == 0 || !strings.HasPrefix(a.Addr, "0x") {
				t.Errorf("access %d: %+v", k, a)
			}
			top := a.Frames[0]
			if top.Pkg() != self || !strings.HasSuffix(top.File, "live_race_test.go") || top.Line == 0 {
				t.Errorf("access %d's top frame: %+v (pkg %q)", k, top, top.Pkg())
			}
			if top.Func != self+".writeShared" && top.Func != self+".readShared" {
				t.Errorf("access %d's top func: %q", k, top.Func)
			}
			g, ok := r.Goroutines[a.Goroutine]
			if !ok || len(g.Created) == 0 || g.Created[0].Func != self+".TestLiveReportParses" {
				t.Errorf("access %d's goroutine: %+v", k, g)
			}
			if g.State != "running" && g.State != "finished" {
				t.Errorf("goroutine state %q", g.State)
			}
		}
		if !strings.HasPrefix(r.Accesses[1].Op, "Previous ") || strings.HasPrefix(r.Accesses[0].Op, "Previous ") {
			t.Errorf("ops: %q, %q", r.Accesses[0].Op, r.Accesses[1].Op)
		}
		if !r.Accesses[0].Write() && !r.Accesses[1].Write() {
			t.Errorf("neither access writes")
		}
	}
}

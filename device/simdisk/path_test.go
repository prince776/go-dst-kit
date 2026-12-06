package simdisk_test

import (
	"os"
	"testing"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// pathScenario is one of the crash oracle's fresh-directory scenarios
// (tools/oracle/crash, workload nest): directories made and never fsynced, then
// an fsync of a file or a directory inside them. held says whether what
// the fsync covered is there after a crash.
type pathScenario struct {
	name string
	run  func(fsys dst.FS) error
	held func(fsys dst.FS) bool
}

const pathData = "nnnnn"

func pathCreate(fsys dst.FS, name, data string, sync bool) error {
	f, err := fsys.OpenFile(name, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write([]byte(data)); err != nil {
		return err
	}
	if sync {
		return f.Sync()
	}
	return nil
}

func pathHas(fsys dst.FS, name, data string) bool {
	b, err := dst.ReadFile(fsys, name)
	return err == nil && (data == "" || string(b) == data)
}

func firstErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

var pathScenarios = []pathScenario{
	{"a: mkdir a; create a/f; fsync(a); write; fsync(a/f)", func(fsys dst.FS) error {
		return firstErr(fsys.Mkdir("a", 0o755), pathCreate(fsys, "a/f", "", false), dst.SyncDir(fsys, "a"), pathCreate(fsys, "a/f", pathData, true))
	}, func(fsys dst.FS) bool { return pathHas(fsys, "a/f", pathData) }},
	{"b: mkdir b; create b/f; write; fsync(b/f)", func(fsys dst.FS) error {
		return firstErr(fsys.Mkdir("b", 0o755), pathCreate(fsys, "b/f", pathData, true))
	}, func(fsys dst.FS) bool { return pathHas(fsys, "b/f", pathData) }},
	{"c: mkdir c; create c/f; write; fsync(c)", func(fsys dst.FS) error {
		return firstErr(fsys.Mkdir("c", 0o755), pathCreate(fsys, "c/f", pathData, false), dst.SyncDir(fsys, "c"))
	}, func(fsys dst.FS) bool { return pathHas(fsys, "c/f", "") }},
	{"d: mkdir d; mkdir d/e; create d/e/f; write; fsync(d/e/f)", func(fsys dst.FS) error {
		return firstErr(fsys.Mkdir("d", 0o755), fsys.Mkdir("d/e", 0o755), pathCreate(fsys, "d/e/f", pathData, true))
	}, func(fsys dst.FS) bool { return pathHas(fsys, "d/e/f", pathData) }},
	{"e: mkdir e; mkdir e/g; create e/g/f; fsync(e/g)", func(fsys dst.FS) error {
		return firstErr(fsys.Mkdir("e", 0o755), fsys.Mkdir("e/g", 0o755), pathCreate(fsys, "e/g/f", "", false), dst.SyncDir(fsys, "e/g"))
	}, func(fsys dst.FS) bool { return pathHas(fsys, "e/g/f", "") }},
	{"f: mkdir f; rename a durable file to f/dst; fsync(f)", func(fsys dst.FS) error {
		return firstErr(fsys.Mkdir("f", 0o755), fsys.Rename("src-f", "f/dst"), dst.SyncDir(fsys, "f"))
	}, func(fsys dst.FS) bool { return pathHas(fsys, "f/dst", pathData) }},
	{"g: mkdir g; rename a durable file to g/dst; fsync(g/dst)", func(fsys dst.FS) error {
		f := func() error {
			h, err := fsys.OpenFile("g/dst", os.O_WRONLY, 0)
			if err != nil {
				return err
			}
			defer h.Close()
			return h.Sync()
		}
		return firstErr(fsys.Mkdir("g", 0o755), fsys.Rename("src-g", "g/dst"), f())
	}, func(fsys dst.FS) bool { return pathHas(fsys, "g/dst", pathData) }},
}

// lostPaths runs each scenario on a disk of opts for 200 seeds, crashes
// after its fsync returned, and counts the seeds in which what the fsync
// covered was gone.
func lostPaths(t *testing.T, opts testOpts) map[string]int {
	t.Helper()
	lost := map[string]int{}
	for _, sc := range pathScenarios {
		for seed := uint64(1); seed <= 200; seed++ {
			sim := newSim(seed, opts)
			disk := sim.AddMachine("disk", simworld.MachineOptions{Disk: opts.disk()})
			var failure error
			res := sim.Run(func(*dst.World) {
				fsys := disk.World.FS()
				// Two durable files to rename; the top is fsynced once,
				// before the scenario, and never again.
				failure = firstErr(pathCreate(fsys, "src-f", pathData, true), pathCreate(fsys, "src-g", pathData, true), dst.SyncDir(fsys, "."), sc.run(fsys))
				if failure != nil {
					return
				}
				disk.Crash()
				disk.PowerOn()
				if !sc.held(disk.World.FS()) {
					lost[sc.name]++
				}
			})
			if res.Err != nil || failure != nil {
				t.Fatalf("%s, seed %d: %v %v", sc.name, seed, res.Err, failure)
			}
		}
	}
	return lost
}

// Verifies: [fsync-keeps-path]
// Fails if: after any of the crash oracle's seven fresh-directory
// scenarios (an fsync of a file, or of a directory, inside directories
// made just before and never fsynced, a rename into one among them) a
// crash loses what the fsync covered, in any of 200 seeds, on a harsh
// disk, an ordered one, or one with disk.dirs-unordered: no file system
// the oracle ran on did. And with disk.fsync-strict and
// disk.dirs-unordered: fails if any of the seven is never lost in 200
// seeds (the strict fault must do what POSIX allows), or, with
// disk.fsync-strict alone, if the file fsynced alone (b, d) never loses
// its name.
func TestFsyncKeepsPath(t *testing.T) {
	for _, v := range []struct {
		name string
		opts testOpts
	}{
		{"harsh", testOpts{TornWriteProb: 0.5, HoleProb: 0.3}},
		{"ordered", testOpts{Ordered: true, TornWriteProb: 0.5, HoleProb: 0.3}},
		{"dirs-unordered", testOpts{UnorderedDirs: true, TornWriteProb: 0.5, HoleProb: 0.3}},
	} {
		if lost := lostPaths(t, v.opts); len(lost) > 0 {
			t.Errorf("%s: a crash lost what an fsync covered: %v (seeds of 200, by scenario)", v.name, lost)
		}
	}
	strict := lostPaths(t, testOpts{StrictFsync: true, UnorderedDirs: true})
	for _, sc := range pathScenarios {
		if strict[sc.name] == 0 {
			t.Errorf("fsync-strict with dirs-unordered: %q was never lost in 200 seeds", sc.name)
		}
	}
	alone := lostPaths(t, testOpts{StrictFsync: true})
	for _, sc := range pathScenarios {
		if c := sc.name[0]; (c == 'b' || c == 'd') && alone[sc.name] == 0 {
			t.Errorf("fsync-strict: %q never lost the file's name in 200 seeds", sc.name)
		}
	}
	t.Logf("lost with fsync-strict and dirs-unordered, seeds of 200: %v; with fsync-strict alone: %v", strict, alone)
}

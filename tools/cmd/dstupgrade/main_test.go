package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Checks: every rewrite, on a module written against the old API
// (testdata/old), gives testdata/want, which type-checks against the kit
// as it is; the system's own Crash and Restart, and a fault.Process's
// Restart, stay; a second run changes nothing.
// Fails if: a rewrite is lost, renames a name that isn't the kit's, or
// isn't idempotent; or the kit changes a name the fixture uses (update
// both files and the CHANGELOG row).
func TestUpgrade(t *testing.T) {
	here, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(here, "..", "..", "..")
	dir := t.TempDir()
	old, err := os.ReadFile("testdata/old/old_test.go")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "old_test.go"), old, 0o644)
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/old\n\ngo 1.25.0\n\nrequire "+kit+" v0.2.0\n\nreplace "+kit+" => "+root+"\n"), 0o644)
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")

	var out strings.Builder
	changed, problems, err := upgrade(dir, []string{"./..."}, []string{""}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if changed != 1 || problems != 0 {
		t.Errorf("changed %d files, %d problems left, want 1 and 0:\n%s", changed, problems, out.String())
	}
	// faults.Disk's rename drops a fault v0.2's mix had: the note says so.
	const diskNote = `to check: old_test.go:81: v0.2's faults.Disk also enabled disk.dirs-unordered; faults.PowerLossEffects doesn't (v0.3's defaults follow real file systems). To keep it add fault.Enable("disk.dirs-unordered"), or use faults.StrictPOSIX()`
	if !strings.Contains(out.String(), diskNote) {
		t.Errorf("the report lacks the faults.Disk note:\n%s", out.String())
	}
	got, _ := os.ReadFile(filepath.Join(dir, "old_test.go"))
	want, err := os.ReadFile("testdata/want/old_test.go")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		gl, wl := strings.Split(string(got), "\n"), strings.Split(string(want), "\n")
		for i := range max(len(gl), len(wl)) {
			g, w := "", ""
			if i < len(gl) {
				g = gl[i]
			}
			if i < len(wl) {
				w = wl[i]
			}
			if g != w {
				t.Errorf("line %d:\n got %q\nwant %q", i+1, g, w)
			}
		}
	}

	out.Reset()
	changed, problems, err = upgrade(dir, []string{"./..."}, []string{""}, &out)
	if err != nil || changed != 0 || problems != 0 {
		t.Errorf("a second run: changed %d, problems %d, err %v:\n%s", changed, problems, err, out.String())
	}
	if strings.Contains(out.String(), "to check:") {
		t.Errorf("a second run repeats the notes:\n%s", out.String())
	}
}

// Checks: an Expect becomes one Sometimes per name, its marker kept in a
// variable with a TODO — never read, so the file doesn't compile until
// the marker is wired to the behaviour or dropped — and the report names
// the names and what the marker is for. A second run changes nothing.
// Fails if: the rewrite compiles with the markers dropped, the report
// loses a name or its point, or a second run isn't idempotent.
func TestExpectRewrite(t *testing.T) {
	here, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(here, "..", "..", "..")
	dir := t.TempDir()
	old, err := os.ReadFile("testdata/old/expect_test.go")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "expect_test.go"), old, 0o644)
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/old\n\ngo 1.25.0\n\nrequire "+kit+" v0.2.0\n\nreplace "+kit+" => "+root+"\n"), 0o644)
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")

	var out strings.Builder
	changed, problems, err := upgrade(dir, []string{"./..."}, []string{""}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if changed != 1 || problems != 2 {
		t.Errorf("changed %d files, %d problems left, want 1 and 2:\n%s", changed, problems, out.String())
	}
	for _, want := range []string{
		`declared and not used: marker`,
		`declared and not used: marker1`,
		`to check: expect_test.go:8: Expect rewritten to Sometimes("leader elected" (leaderElected), "fault: link.cut" (faultLinkCut)): call each returned marker where the behaviour happens — a name the runner records (a fault, a point, a host's event) is counted by it, so drop that marker — or, where the behaviour is only counted, use h.Mark(name); Sometimes panics called after setup returns`,
		`to check: expect_test.go:9: Expect rewritten to Sometimes(required (a slice, its names unknown at rewrite time)): call each returned marker where the behaviour happens — a name the runner records (a fault, a point, a host's event) is counted by it, so drop that marker — or, where the behaviour is only counted, use h.Mark(name); Sometimes panics called after setup returns`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the report lacks %q:\n%s", want, out.String())
		}
	}
	got, _ := os.ReadFile(filepath.Join(dir, "expect_test.go"))
	want, err := os.ReadFile("testdata/want/expect_test.go")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}

	out.Reset()
	changed, problems, err = upgrade(dir, []string{"./..."}, []string{""}, &out)
	if err != nil || changed != 0 || problems != 2 {
		t.Errorf("a second run: changed %d, problems %d, err %v, want 0, 2, nil:\n%s", changed, problems, err, out.String())
	}
}

// Checks: each moved import path maps to its new one, a subpackage of a
// moved prefix too, and nothing else moves.
// Fails if: a CHANGELOG path row is missing or wrong.
func TestMovePath(t *testing.T) {
	for _, c := range [][2]string{
		{kit + "/faults", kit + "/fault/faults"},
		{kit + "/dstbugs", kit + "/dst/dstbugs"},
		{kit + "/check", kit + "/dsttest/check"},
		{kit + "/dsthttp", kit + "/integration/dsthttp"},
		{kit + "/dstgrpc", kit + "/integration/dstgrpc"},
		{kit + "/contrib/rate", kit + "/integration/x/rate"},
		{kit + "/contrib/dstslog", kit + "/integration/x/dstslog"},
		{kit + "/experimental/shrink", kit + "/dsttest/shrink"},
		{kit + "/fault/faults", kit + "/fault/faults"},
		{kit + "/checkers", kit + "/checkers"},
		{kit + "/dsttest", kit + "/dsttest"},
		{"example.com/faults", "example.com/faults"},
	} {
		if got := movePath(c[0]); got != c[1] {
			t.Errorf("movePath(%s) = %s, want %s", c[0], got, c[1])
		}
	}
}

// Checks: a leftover use of a name gone without a replacement gets its
// hint, and an unrelated error none.
// Fails if: a hint's pattern stops matching the compiler's message.
func TestHint(t *testing.T) {
	for msg, want := range map[string]string{
		"r.Via undefined (type dsttest.Result has no field or method Via, but does have unexported field via)": "unexported in v0.3.0",
		"r.FirstStates undefined (type dsttest.Result has no field or method FirstStates)":                     "unexported in v0.3.0",
		"undefined: dsttest.Faults": "fault.Mix",
		"h.Cut undefined (type *dsttest.Harness has no field or method Cut)": "timeline",
		"undefined: simdisk.NewMux": "dsttest.Mount",
		"undefined: w1Signals":      "",
	} {
		if got := hint(msg); want == "" && got != "" || !strings.Contains(got, want) {
			t.Errorf("hint(%q) = %q, want it to contain %q", msg, got, want)
		}
	}
}

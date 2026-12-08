package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"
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
	// One problem is left: the named-function operation, reported with its
	// fix (a literal's rewrite can't change a named function's signature).
	if changed != 1 || problems != 1 {
		t.Errorf("changed %d files, %d problems left, want 1 and 1:\n%s", changed, problems, out.String())
	}
	// faults.Disk's rename drops a fault v0.2's mix had: the note says so.
	const diskNote = `v0.2's faults.Disk also enabled disk.dirs-unordered; faults.PowerLossEffects doesn't (v0.3's defaults follow real file systems). To keep it add fault.Enable("disk.dirs-unordered"), or use faults.StrictPOSIX()`
	if !strings.Contains(out.String(), diskNote) {
		t.Errorf("the report lacks the faults.Disk note:\n%s", out.String())
	}
	const opNote = `dst.Call's operation is fake{}.del, not a literal: give it a context (func(ctx context.Context) (T, error)), or wrap it in one`
	if !strings.Contains(out.String(), opNote) {
		t.Errorf("the report lacks the named-function operation note:\n%s", out.String())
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
	// The named-function operation still doesn't compile, so its note is
	// repeated (the rewrite isn't done until it is); nothing else changes.
	if err != nil || changed != 0 || problems != 1 {
		t.Errorf("a second run: changed %d, problems %d, err %v:\n%s", changed, problems, err, out.String())
	}
	if strings.Contains(out.String(), "faults.Disk") {
		t.Errorf("a second run repeats the settled notes:\n%s", out.String())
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

// Checks: a behaviour-site h.Sometimes (v0.2's counting call, which
// panics in v0.3 outside setup) becomes h.Mark, each such name not
// declared in the setup func's own body reported with the Sometimes to
// add; one in the setup body stays; and two rewritten statements never
// share a line (the raft fork's glued pair, the second ending inside
// the first's TODO comment). A second run changes nothing.
// Fails if: a behaviour-site call keeps Sometimes, an undeclared name
// loses its note or a declared one gets one, or a statement lands on a
// rewritten statement's line.
func TestSometimesRewrite(t *testing.T) {
	dir := fixtureDir(t, "testdata/old/sometimes_test.go", false)

	var out strings.Builder
	changed, problems, err := upgrade(dir, []string{"./..."}, []string{""}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if changed != 1 || problems != 2 {
		t.Errorf("changed %d files, %d problems left, want 1 and 2:\n%s", changed, problems, out.String())
	}
	for _, want := range []string{
		`to check: sometimes_test.go:12: Expect rewritten to Sometimes("a quorum" (aQuorum))`,
		`to check: sometimes_test.go:16: Sometimes rewritten to Mark("got a reply"): v0.2 only counted it, so it isn't declared; to require a seed to reach it add h.Sometimes("got a reply") in setup`,
		`to check: sometimes_test.go:20: Sometimes rewritten to Mark("in a check"): v0.2 only counted it, so it isn't declared; to require a seed to reach it add h.Sometimes("in a check") in setup`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the report lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), `Mark("leader elected")`) {
		t.Errorf("a name the setup's Expect declares got a note:\n%s", out.String())
	}
	got, _ := os.ReadFile(filepath.Join(dir, "sometimes_test.go"))
	want, err := os.ReadFile("testdata/want/sometimes_test.go")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}

	out.Reset()
	changed, problems, err = upgrade(dir, []string{"./..."}, []string{""}, &out)
	if err != nil || changed != 0 {
		t.Errorf("a second run: changed %d, problems %d, err %v:\n%s", changed, problems, err, out.String())
	}
}

// Checks: the go.mod's requirement of the kit is bumped to the release
// dstupgrade upgrades to and the output points at a go.work replace
// while that release is unpublished (a `go mod tidy` can't fetch it); a
// replace, a requirement already there or newer, and a module that
// doesn't use the kit leave the go.mod and the output alone.
// Fails if: the bump is lost, a replace is overridden, or the note
// prints when the go.mod didn't change.
func TestBumpKit(t *testing.T) {
	for _, c := range []struct {
		name        string
		goMod       string
		wantRequire string
		wantNote    bool
	}{
		{"v0.2.0", "module example.com/m\n\ngo 1.25.0\n\nrequire " + kit + " v0.2.0\n", kitVersion, true},
		{"replaced", "module example.com/m\n\ngo 1.25.0\n\nrequire " + kit + " v0.2.0\n\nreplace " + kit + " => ../kit\n", "v0.2.0", false},
		{"replaced elsewhere", "module example.com/m\n\ngo 1.25.0\n\nrequire " + kit + " v0.2.0\n\nreplace example.com/x => ../x\n", kitVersion, true},
		{"already current", "module example.com/m\n\ngo 1.25.0\n\nrequire " + kit + " " + kitVersion + "\n", kitVersion, false},
		{"newer", "module example.com/m\n\ngo 1.25.0\n\nrequire " + kit + " v0.4.0\n", "v0.4.0", false},
		{"no kit", "module example.com/m\n\ngo 1.25.0\n", "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			os.WriteFile(filepath.Join(dir, "go.mod"), []byte(c.goMod), 0o644)
			var out strings.Builder
			if _, _, err := upgrade(dir, []string{"./..."}, []string{""}, &out); err != nil {
				t.Fatal(err)
			}
			data, _ := os.ReadFile(filepath.Join(dir, "go.mod"))
			f, err := modfile.Parse("go.mod", data, nil)
			if err != nil {
				t.Fatal(err)
			}
			got := ""
			for _, r := range f.Require {
				if r.Mod.Path == kit {
					got = r.Mod.Version
				}
			}
			if got != c.wantRequire {
				t.Errorf("the kit's requirement is %q, want %q (go.mod:\n%s)", got, c.wantRequire, data)
			}
			if note := strings.Contains(out.String(), "go work edit -replace "+kit+"="); note != c.wantNote {
				t.Errorf("the go.work note printed %v, want %v:\n%s", note, c.wantNote, out.String())
			}
		})
	}
}

// Checks: dsthttp's old calls become the new ones: Serve(w, ln, h) is
// Serve(w, &http.Server{Handler: h}, ln), ListenAndServe(w, addr, h) is
// ListenAndServe(w, &http.Server{Addr: addr, Handler: h}), Transport(w)
// and Client(w) take nil, and the import path moves. A second run
// changes nothing.
// Fails if: a rewrite is lost or misordered, or a second run isn't
// idempotent.
func TestDsthttpRewrite(t *testing.T) {
	dir := fixtureDir(t, "testdata/old/dsthttp_test.go", false)

	var out strings.Builder
	changed, problems, err := upgrade(dir, []string{"./..."}, []string{""}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if changed != 1 || problems != 0 {
		t.Errorf("changed %d files, %d problems left, want 1 and 0:\n%s", changed, problems, out.String())
	}
	got, _ := os.ReadFile(filepath.Join(dir, "dsthttp_test.go"))
	want, err := os.ReadFile("testdata/want/dsthttp_test.go")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}

	out.Reset()
	changed, problems, err = upgrade(dir, []string{"./..."}, []string{""}, &out)
	if err != nil || changed != 0 || problems != 0 {
		t.Errorf("a second run: changed %d, problems %d, err %v:\n%s", changed, problems, err, out.String())
	}
}

// Checks: dstgrpc's old calls become the new exact ones: the Exact
// renames, the option constructors' Option suffixes, RealServerOptions
// and RealDialOptions inlined into NewServer/NewClient, and an explicit
// insecure credentials option where v0.2's NewClient defaulted to one —
// with a note saying production now uses whatever credentials the caller
// passes. A RealDialOptions used as a value can't be inlined: it stays,
// with a note, and the compile error reports it. A second run changes
// nothing.
// Fails if: a rename or the credentials default is lost, a note is
// missing, or a second run isn't idempotent.
func TestDstgrpcRewrite(t *testing.T) {
	dir := fixtureDir(t, "testdata/old/dstgrpc_test.go", true)

	var out strings.Builder
	changed, problems, err := upgrade(dir, []string{"./..."}, []string{""}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if changed != 1 || problems != 1 {
		t.Errorf("changed %d files, %d problems left, want 1 and 1:\n%s", changed, problems, out.String())
	}
	for _, want := range []string{
		`undefined: dstgrpc.RealDialOptions`,
		`to check: dstgrpc_test.go:51: dstgrpc.RealDialOptions is gone: pass the grpc options to NewServer/NewClient directly (a simulated World checks them and applies what it models)`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the report lacks %q:\n%s", want, out.String())
		}
	}
	// Every old NewClient call gets the explicit insecure credentials
	// v0.2 defaulted to, and the note, but the Exact one with credentials
	// (line 36) doesn't.
	const credsNote = `v0.2's dstgrpc.NewClient defaulted to insecure transport credentials; kept here as an explicit option: production now uses whatever credentials the caller passes — pass real credentials where production does`
	for _, line := range []string{"31", "41", "46", "52"} {
		if want := "to check: dstgrpc_test.go:" + line + ": " + credsNote; !strings.Contains(out.String(), want) {
			t.Errorf("the report lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "dstgrpc_test.go:36: "+credsNote) {
		t.Errorf("the Exact call with credentials got the note:\n%s", out.String())
	}
	got, _ := os.ReadFile(filepath.Join(dir, "dstgrpc_test.go"))
	want, err := os.ReadFile("testdata/want/dstgrpc_test.go")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}

	out.Reset()
	changed, problems, err = upgrade(dir, []string{"./..."}, []string{""}, &out)
	if err != nil || changed != 0 || problems != 1 {
		t.Errorf("a second run: changed %d, problems %d, err %v, want 0, 1, nil:\n%s", changed, problems, err, out.String())
	}
}

// fixtureDir sets up a temp module holding one fixture file, with the
// kit (and, with grpc, dstgrpc and grpc) required and replaced to the
// repository. grpc's exact versions come from the module cache, fetched
// there first where the cache lacks them (CI starts with an empty one).
func fixtureDir(t *testing.T, fixture string, grpc bool) string {
	t.Helper()
	here, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(here, "..", "..", "..")
	dir := t.TempDir()
	old, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, filepath.Base(fixture)), old, 0o644)
	goMod := "module example.com/old\n\ngo 1.25.0\n\nrequire " + kit + " v0.2.0\n"
	if grpc {
		sum, err := os.ReadFile(filepath.Join(root, "integration", "dstgrpc", "go.sum"))
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, "go.sum"), sum, 0o644)
		goMod = "module example.com/old\n\ngo 1.25.0\n\nrequire (\n\t" + kit + " v0.2.0\n\t" + kit + "/integration/dstgrpc v0.2.1\n\tgoogle.golang.org/grpc v1.84.0\n)\n\nrequire (\n\tgolang.org/x/net v0.57.0 // indirect\n\tgolang.org/x/sys v0.47.0 // indirect\n\tgolang.org/x/text v0.40.0 // indirect\n\tgoogle.golang.org/genproto/googleapis/rpc v0.0.0-20260706201446-f0a921348800 // indirect\n\tgoogle.golang.org/protobuf v1.36.11 // indirect\n)\n"
	}
	goMod += "\nreplace " + kit + " => " + root + "\n\nreplace " + kit + "/integration/dstgrpc => " + filepath.Join(root, "integration", "dstgrpc") + "\n"
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644)
	if grpc {
		fetchModules(t, dir)
	}
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOPROXY", "off")
	return dir
}

// fetchModules makes the fixture module's requirements available to the
// offline load: a no-op where the module cache already holds them (a
// developer's), a fetch of the go.mod's exact versions where it doesn't
// (CI's empty cache). On CI a failed fetch fails the test; elsewhere it
// skips, saying what to run.
func fetchModules(t *testing.T, dir string) {
	t.Helper()
	cmd := exec.Command("go", "mod", "download")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=")
	out, err := cmd.CombinedOutput()
	if err == nil {
		return // downloaded, or the cache already had it all
	}
	if os.Getenv("CI") != "" {
		t.Fatalf("go mod download failed on CI (the fixture's grpc must be fetchable): %v\n%s", err, out)
	}
	t.Skipf("grpc is not in the module cache and can't be fetched here (%v); run it where the proxy is reachable", err)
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

// Checks: a helper of the module's tests that takes a *testing.T, called
// with h.T(check), takes a testing.TB (each such parameter, a field with
// two names whole); a helper only ever given the test's t keeps its
// *testing.T; one that then calls t.Run is the problem left, with the hint
// that says why; a second run changes nothing.
// Fails if: the rewrite is lost, touches a helper no h.T reaches, or the
// Run problem has no hint.
func TestTakeTB(t *testing.T) {
	dir := fixtureDir(t, "testdata/old/tb_test.go", false)
	var out strings.Builder
	changed, problems, err := upgrade(dir, []string{"./..."}, []string{""}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if changed != 1 || problems != 1 {
		t.Errorf("changed %d files, %d problems left, want 1 and 1:\n%s", changed, problems, out.String())
	}
	for _, want := range []string{
		"t.Run undefined (type testing.TB has no field or method Run)",
		"testing.TB has no Run, Parallel or Deadline",
		"to check: tb_test.go:10: mustPositive takes a testing.TB",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the report lacks %q:\n%s", want, out.String())
		}
	}
	got, _ := os.ReadFile(filepath.Join(dir, "tb_test.go"))
	want, err := os.ReadFile("testdata/want/tb_test.go")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	out.Reset()
	if changed, _, err = upgrade(dir, []string{"./..."}, []string{""}, &out); err != nil || changed != 0 {
		t.Errorf("a second run: changed %d, err %v:\n%s", changed, err, out.String())
	}
}

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Verifies: [says-scope]
// Fails if: -scope doesn't name each package with whether it is checked
// and why (imports dst, //dst:simulated, //dst:real, neither), or dstlint
// run on packages none of which is in scope doesn't say it checked
// nothing (or says so when one is).
func TestScope(t *testing.T) {
	_, here, _, _ := runtime.Caller(0)
	kit := filepath.Join(filepath.Dir(here), "..", "..", "..")
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":           "module example.com/scope\n\ngo 1.25.0\n\nrequire github.com/prince776/go-dst-kit v0.0.0\n\nreplace github.com/prince776/go-dst-kit => " + kit + "\n",
		"imp/imp.go":       "package imp\n\nimport \"github.com/prince776/go-dst-kit/dst\"\n\nvar _ *dst.World\n",
		"marked/marked.go": "//dst:simulated\npackage marked\n",
		"wiring/wiring.go": "//dst:real\npackage wiring\n\nimport \"github.com/prince776/go-dst-kit/dst\"\n\nvar _ *dst.World\n",
		"plain/plain.go":   "package plain\n",
		"plain/p_test.go":  "package plain\n\nimport \"github.com/prince776/go-dst-kit/dst\"\n\nvar _ *dst.World\n",
	}
	for name, src := range files {
		os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0o755)
		os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644)
	}
	bin := filepath.Join(dir, "dstlint")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = filepath.Dir(here)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	lint := func(args ...string) string {
		cmd := exec.Command(bin, args...)
		cmd.Dir = dir
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	out := lint("-scope", "-test=false", "./...")
	for _, want := range []string{
		"example.com/scope/imp: checked: a non-test file imports dst",
		"example.com/scope/marked: checked: //dst:simulated",
		"example.com/scope/wiring: not checked: //dst:real",
		"example.com/scope/plain: not checked: no non-test file imports dst",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("-scope doesn't say %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "nothing was checked") {
		t.Errorf("said nothing was checked with two packages in scope:\n%s", out)
	}
	// -only's value isn't a package pattern, written either way, and an
	// unknown rule is an error that lists the rules ([only-rules]).
	for _, args := range [][]string{{"-only", "escape", "./plain", "./wiring"}, {"-only=escape", "./plain", "./wiring"}} {
		if out := lint(args...); !strings.Contains(out, "nothing was checked") || strings.Contains(out, "matched no packages") {
			t.Errorf("dstlint %v read -only's value as a package:\n%s", args, out)
		}
	}
	if out := lint("-only", "no-such-rule", "./imp"); !strings.Contains(out, `-only: unknown rule "no-such-rule" (rules: escape, `) {
		t.Errorf("-only no-such-rule: want an error listing the rules, got:\n%s", out)
	}
	if out := lint("./plain", "./wiring"); !strings.Contains(out, "none of these packages is simulated code, so nothing was checked") {
		t.Errorf("checked nothing without saying so:\n%s", out)
	}
}

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/tools/internal/repo"
)

func kitRoot(t *testing.T) string {
	t.Helper()
	root, err := repo.Root()
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// skillsDir writes skills (name -> file -> content) into a temporary
// "skills" directory.
func skillsDir(t *testing.T, skills map[string]map[string]string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "skills")
	for name, files := range skills {
		os.MkdirAll(filepath.Join(dir, name), 0o755)
		for f, content := range files {
			if err := os.WriteFile(filepath.Join(dir, name, f), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
}

const good = "---\nname: %s\ndescription: a skill.\n---\n\n# A skill\n\n%s\n\n## Read when\n\n- Checks: `$KIT/site/guides/checks.md` (/guides/checks#the-kinds-of-check)\n"

func skill(name, body string) map[string]string {
	return map[string]string{"SKILL.md": strings.Replace(strings.Replace(good, "%s", name, 1), "%s", body, 1)}
}

// Checks: each rule fires on its bad input, and a clean skill passes.
// Fails if: a rule misses the input it is for, or reports a good one.
func TestRules(t *testing.T) {
	root := kitRoot(t)
	for _, tc := range []struct{ name, body, want string }{
		{"clean", "`dst.Call`, `h.Go`, `w.Sleep`, `Options.Points`, `check.Linearizable`, `faults.Gray`, `dstbugs.Bug`, `-dst.seeds`, `dst explain -json B`, skill `clean`, site page `guides/fakes`, \"Choosing the errors\".", ""},
		{"ident", "`dst.NoSuchThing`", "dst.NoSuchThing: go doc ./dst NoSuchThing knows no such name"},
		{"nested-pkg", "`check.Nope`", "go doc ./dsttest/check Nope"},
		{"recv", "`h.NoMethod`", "h.NoMethod: go doc ./dsttest Harness.NoMethod"},
		{"bare", "`Options.NoField`", "Options.NoField: no such field or method"},
		{"dst-flag", "`-dst.nosuchflag`", "-dst.nosuchflag: dsttest registers no such flag"},
		{"subcmd", "`dst frobnicate`", "dst frobnicate: no such subcommand"},
		{"subcmd-flag", "`dst explain -nosuch B`", "dst explain -nosuch: no such flag"},
		{"install", "`go install github.com/prince776/go-dst-kit/dsttest@latest`", "dsttest: not a command of the kit"},
		{"page", "site page `guides/nope`", "site page guides/nope: no such page"},
		{"section", "site page `guides/fakes`, \"No Such Section\"", "has no section \"No Such Section\""},
		{"skill", "skill `no-such-skill`", "skill no-such-skill: no such skill"},
		{"link", "[x](missing.md)", "missing.md: no such file beside it"},
		{"kit-page", "`$KIT/site/guides/nope.md`", "$KIT/site/guides/nope.md: no such page"},
		{"site-path", "(/guides/nope)", "site path /guides/nope: no such page"},
		{"anchor", "(/guides/checks#no-such-anchor)", "/guides/checks#no-such-anchor: no such heading"},
		{"json", "In JSON output, `\"no_such_field\"`.", "\"no_such_field\": no JSON record has this field"},
		{"schema", "The records' `\"schema\"` is 1.", "\"schema\" 1: the records are schema"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := check(root, skillsDir(t, map[string]map[string]string{tc.name: skill(tc.name, tc.body)}), false)
			if tc.want == "" {
				if len(bad) > 0 {
					t.Fatalf("a clean skill is reported: %q", bad)
				}
				return
			}
			if !slices.ContainsFunc(bad, func(b string) bool { return strings.Contains(b, tc.want) }) {
				t.Fatalf("want a report containing %q, got %q", tc.want, bad)
			}
		})
	}
}

// Checks: the front matter and the "Read when" section are required.
// Fails if: a SKILL.md with the wrong name or no Read when passes.
func TestShape(t *testing.T) {
	root := kitRoot(t)
	bad := check(root, skillsDir(t, map[string]map[string]string{
		"a": {"SKILL.md": "---\nname: b\n---\n# no read when\n"},
		"c": {"SKILL.md": strings.Replace(strings.Replace(good, "%s", "c", 1), "%s", "", 1), "ref.md": "a reference file, no front matter: fine"},
	}), false)
	want := []string{
		"skills/a/SKILL.md: front matter needs name: a and a description",
		`skills/a/SKILL.md: no "## Read when" section pointing at the pages for depth`,
	}
	if !slices.Equal(bad, want) {
		t.Fatalf("got %q, want %q", bad, want)
	}
}

// Checks: the API index answers as go doc does, for names it has and
// names it hasn't, top-level, methods (as Name too), fields, interface
// methods.
// Fails if: the index accepts a name go doc rejects, or the reverse.
func TestAPIAgreesWithGoDoc(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go doc per name")
	}
	root := kitRoot(t)
	for _, tc := range []struct{ dir, sym string }{
		{"dst", "Call"}, {"dst", "World.Sleep"}, {"dst", "Sleep"}, {"dst", "Errors.Before"},
		{"dst", "World.Nope"}, {"dst", "Nope"},
		{"dsttest", "Options.Points"}, {"dsttest", "Harness.Go"}, {"dsttest", "Seeds"}, {"dsttest", "Plant.KnownBase"},
		{"device", "Disk.Crash"}, {"device", "HostNet.Dial"}, {"device", "Releaser.Release"}, {"device", "Network.Attach"},
		{"sim", "Pauser.Pause"}, {"sim", "Host.Paused"},
		{"dst/dstbugs", "Bug"}, {"dsttest/check", "Linearizable"}, {"fault/faults", "Gray"},
	} {
		a, err := loadAPI(filepath.Join(root, tc.dir))
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("go", "doc", "./"+tc.dir, tc.sym)
		cmd.Dir = root
		want := cmd.Run() == nil
		if got := a.has(tc.sym); got != want {
			t.Errorf("%s %s: index says %v, go doc %v", tc.dir, tc.sym, got, want)
		}
	}
}

// Checks: every package a skill may name is found by its name.
// Fails if: a moved package (dsttest/check, fault/faults, dst/dstbugs) or
// an integration is missing, or internal or cmd packages are listed.
func TestPublicPackages(t *testing.T) {
	pkgs, err := publicPackages(kitRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{"dst": "dst", "check": "dsttest/check", "faults": "fault/faults", "dstbugs": "dst/dstbugs", "dsthttp": "integration/dsthttp", "devicetest": "device/devicetest"} {
		if pkgs[name] != dir {
			t.Errorf("%s: %q, want %q", name, pkgs[name], dir)
		}
	}
	for name, dir := range pkgs {
		if strings.HasPrefix(dir, "internal") || strings.HasPrefix(dir, "cmd") || strings.Contains(dir, "/internal/") {
			t.Errorf("%s at %s is listed", name, dir)
		}
	}
}

func TestSlug(t *testing.T) {
	for h, want := range map[string]string{
		"7. Keep it fixed":                                        "_7-keep-it-fixed",
		"Half-done operations: `dst.Step`":                        "half-done-operations-dst-step",
		"Fidelity: how close the simulation is to the real thing": "fidelity-how-close-the-simulation-is-to-the-real-thing",
	} {
		if got := slug(h); got != want {
			t.Errorf("slug(%q) = %q, want %q", h, got, want)
		}
	}
}

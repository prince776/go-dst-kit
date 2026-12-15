package dsttest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/bundle/htmlpage"
	"github.com/prince776/go-dst-kit/internal/execution"
)

// The environment a test reads decides its run (chapter 6 plants its bug
// from KV_PLANT), so a replay without it plays another run. A failing
// seed's bundle names the variables its replay read, and whether each was
// set: the names only, never a value, which can be a secret in a bundle
// that gets shared ([bundle-names-env]).
//
// The names come from Go's own test log: the testing package, run with
// -test.testlogfile, writes "getenv NAME" for each os.Getenv and
// os.LookupEnv (os/env.go: Getenv and LookupEnv call testlog.Getenv;
// testing/internal/testdeps: testLog.Getenv), which is how go test
// caches. The log is written as the process's tests end, so the kit
// replays the failing path once in a process of its own
// (execution.EnvReads) and not in a worker.

// envExcluded says a name is not the test's own: Go's runtime and
// toolchain settings, the kit's (DST_*), and the test runner's (Bazel's
// TEST_* and its runfiles). They are read by the kit or the runtime on
// every run, whatever the test does, and a replay command that named them
// would be wrong more often than useful.
func envExcluded(name string) bool {
	if strings.HasPrefix(name, "DST_") || strings.HasPrefix(name, "DSTTEST_") || strings.HasPrefix(name, "TEST_") ||
		strings.HasPrefix(name, "RUNFILES_") || strings.HasPrefix(name, "COVERAGE_") {
		return true
	}
	switch name {
	case "GOMAXPROCS", "GODEBUG", "GORACE", "GOGC", "GOMEMLIMIT", "GOTRACEBACK", "GOCOVERDIR", "GOEXPERIMENT",
		"GOROOT", "GOPATH", "GOFLAGS", "GOENV", "GOOS", "GOARCH", "GOCACHE", "GOTMPDIR", "GOTOOLCHAIN", "GOPROXY",
		"GOPRIVATE", "GONOSUMDB", "GONOPROXY", "GOSUMDB", "GOWORK", "GOMODCACHE", "GO111MODULE", "GOTELEMETRY",
		"GOCACHEPROG", "GOAMD64", "GOARM", "GOMIPS", "GO386", "CGO_ENABLED", "CC", "CXX", "PATH",
		"TMPDIR", "TEMP", "TMP", "JAVA_RUNFILES", "XML_OUTPUT_FILE", "PWD", "HOME", "TERM", "NO_COLOR", "LANG", "LC_ALL", "TZ":
		return true
	}
	return false
}

// envBudgetVar carries the capture's budget to its replay: an environment
// variable, not a flag, as it is the kit's own business between two of
// its processes (DSTTEST_*: never named in a bundle, envExcluded).
const envBudgetVar = "DSTTEST_ENVBUDGET"

// envBudgetAsked is the budget the replay was given, 0 for none.
func envBudgetAsked() time.Duration {
	d, _ := time.ParseDuration(os.Getenv(envBudgetVar))
	return max(d, 0)
}

// errEnvBudget ends the environment capture's replay at its budget.
var errEnvBudget = errors.New("dsttest: the environment capture's budget is spent (DSTTEST_ENVBUDGET): the run was stopped there")

// envBudget is how long the environment capture's replay of r may run:
// twice the seed's own run, at least a second. The capture runs beside the
// bundle's rerun (another replay of the same path), so a seed whose run
// ends adds no wait; one that hangs (a watchdog's failure) or runs long
// stops at the budget, its names then maybe incomplete
// ([env-capture-bounded]).
func envBudget(r Result) time.Duration {
	return max(2*r.Wall, time.Second)
}

// envVars is the names a replay read, less the excluded, each with whether
// it is set in this process's environment.
func envVars(names []string) []bundle.EnvVar {
	var out []bundle.EnvVar
	for _, n := range names {
		if envExcluded(n) {
			continue
		}
		_, set := os.LookupEnv(n)
		out = append(out, bundle.EnvVar{Name: n, Set: set})
	}
	return out
}

// captureEnv replays path in a process of its own with the test log on and
// returns the environment variables it read, and, when the replay stopped
// at its budget before the run's end, what it says. The replay runs in
// that process (-dst.inprocess), never in a worker: the setup and the run
// must run where the test log is kept, race detection's workers included
// ([env-capture-bounded]). A failed capture is a note for the report, not
// a failure: the run has no names then.
func captureEnv(test string, call int, p Path, detection []string, budget time.Duration) ([]bundle.EnvVar, string, error) {
	args := []string{"-dst.path=" + p.String()}
	if p.String() == strconv.FormatUint(p.Seed, 10) {
		args = []string{fmt.Sprintf("-dst.seed=%d", p.Seed)}
	}
	_, detection = raceBuildFlag(detection)
	args = append(args, detection...)
	args = append(args, "-dst.inprocess")
	if call >= 2 {
		args = append(args, runFlag(call))
	}
	dir, err := os.MkdirTemp("", "dst-envset-")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(dir)
	setFile := filepath.Join(dir, "set")
	// The replay starts with this process's environment, as it ran the
	// test: a variable the test set before its Run is in it. At the Run's
	// end it says which variables differ from what it started with: the
	// ones the Run itself set. The ones this process already has other
	// than it started with were set before the Run.
	names, stopped, err := execution.EnvReads(test, args, nil, []string{envBudgetVar + "=" + budget.String(), envSetFileVar + "=" + setFile}, budget+5*time.Minute)
	if err != nil {
		return nil, "", err
	}
	byTest := map[string]bool{} // by name: whether it is set at the Run's end
	for _, n := range changedEnv(initEnv, os.Environ()) {
		_, set := os.LookupEnv(n)
		byTest[n] = set
	}
	if data, err := os.ReadFile(setFile); err == nil {
		for _, l := range strings.Split(string(data), "\n") {
			if state, n, ok := strings.Cut(l, " "); ok {
				byTest[n] = state == "set"
			}
		}
	}
	vars := envVars(names)
	for i := range vars {
		if set, ok := byTest[vars[i].Name]; ok {
			vars[i].SetByTest, vars[i].Set = true, set
		}
	}
	return vars, stopped, nil
}

// initEnv is the environment this process started with, taken before any
// test ran (package init): what the user's shell and the go command gave
// it, and not what a test or a package's init set after.
var initEnv = os.Environ()

// envSetFileVar carries the capture's replay the file it writes, at the
// end of the Run it replays, the names of the variables whose value is
// not the one the process started with: the test set them itself
// (os.Setenv, t.Setenv, in the test, its setup or its processes), so a
// replay needs nothing from the user's environment for them. An
// environment variable, as envBudgetVar is (DSTTEST_*: never named).
const envSetFileVar = "DSTTEST_ENVSET"

// writeEnvSetBy writes the variables that differ from initEnv now, one a
// line ("set NAME" or "unset NAME"), to the file the capture asked for. A value
// that the test set back to its first one, or one it unset before the
// Run's end, isn't seen: the variable then counts as the user's, which is
// what a replay line did before. Names only, never a value.
func writeEnvSetBy() {
	file := os.Getenv(envSetFileVar)
	if file == "" {
		return
	}
	var lines []string
	for _, n := range changedEnv(initEnv, os.Environ()) {
		state := "unset"
		if _, ok := os.LookupEnv(n); ok {
			state = "set"
		}
		lines = append(lines, state+" "+n)
	}
	_ = os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

// changedEnv is the names whose value differs between two environments
// (KEY=VALUE lists), added, removed or changed, sorted.
func changedEnv(before, after []string) []string {
	split := func(env []string) map[string]string {
		m := map[string]string{}
		for _, kv := range env {
			k, v, _ := strings.Cut(kv, "=")
			m[k] = v
		}
		return m
	}
	b, a := split(before), split(after)
	var out []string
	for k, v := range a {
		if old, ok := b[k]; !ok || old != v {
			out = append(out, k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// captureEnvFn is captureEnv (a test replaces it).
var captureEnvFn = captureEnv

// testEnv is a failing seed's environment, as one Run's report and bundle
// name it: per Run, never shared with another test's ([env-per-test]).
type testEnv struct {
	vars       []bundle.EnvVar
	note       string // for the report: why there are none
	incomplete string // the capture stopped before the run's end
}

// recordEnv captures the failing seed's environment reads, for the
// report's replay line and the bundle.
func recordEnv(test string, call int, r Result) testEnv {
	if *flagSeed != 0 || *flagPath != "" {
		return testEnv{}
	}
	env, stopped, err := captureEnvFn(test, call, r.Path, r.detection, envBudget(r))
	if err != nil {
		return testEnv{note: "\nenvironment: not recorded: " + err.Error()}
	}
	te := testEnv{vars: env}
	if stopped != "" {
		te.incomplete = "names may be incomplete: " + stopped + " (the capture's budget, twice the seed's run); a variable read later isn't named"
		te.note = "\nenvironment: " + te.incomplete
	}
	return te
}

// addEnvToBundle writes the variables into the bundle in dir (its page too,
// which shows the manifest), and, when the capture stopped early, says so
// in its manifest's extra "env".
func addEnvToBundle(dir string, env testEnv) error {
	if len(env.vars) == 0 && env.incomplete == "" {
		return nil
	}
	b, err := bundle.Read(dir)
	if err != nil {
		return err
	}
	b.Manifest.Env = env.vars
	if env.incomplete != "" {
		if b.Manifest.Extra == nil {
			b.Manifest.Extra = map[string]string{}
		}
		b.Manifest.Extra["env"] = env.incomplete
	}
	return bundle.Write(dir, b, htmlpage.Render(b))
}

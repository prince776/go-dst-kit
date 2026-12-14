package dsttest

import (
	"fmt"
	"os"
	"strings"
	"sync/atomic"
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

// replayEnv is the variables the failing seed's replay read, for the
// report's replay line (the sweep's coordinator sets it; workers don't).
var replayEnv atomic.Pointer[[]bundle.EnvVar]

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
// returns the environment variables it read. A failed capture is a note
// for the report, not a failure: the run has no names then.
func captureEnv(test string, p Path, detection []string) ([]bundle.EnvVar, error) {
	args := []string{"-dst.path=" + p.String()}
	if len(p.Forks) == 0 && len(p.Drop) == 0 && len(p.DropCalls) == 0 {
		args = []string{fmt.Sprintf("-dst.seed=%d", p.Seed)}
	}
	_, detection = raceBuildFlag(detection)
	args = append(args, detection...)
	names, err := execution.EnvReads(test, args, 5*time.Minute)
	if err != nil {
		return nil, err
	}
	return envVars(names), nil
}

// recordEnv captures the failing seed's environment reads, makes the
// report's replay line name them, and returns them for the bundle.
func recordEnv(test string, r Result) ([]bundle.EnvVar, string) {
	if *flagSeed != 0 || *flagPath != "" {
		return nil, ""
	}
	env, err := captureEnv(test, r.Path, r.detection)
	if err != nil {
		return nil, "\nenvironment: not recorded: " + err.Error()
	}
	replayEnv.Store(&env)
	return env, ""
}

// addEnvToBundle writes the variables into the bundle in dir (its page too,
// which shows the manifest).
func addEnvToBundle(dir string, env []bundle.EnvVar) error {
	if len(env) == 0 {
		return nil
	}
	b, err := bundle.Read(dir)
	if err != nil {
		return err
	}
	b.Manifest.Env = env
	return bundle.Write(dir, b, htmlpage.Render(b))
}

// envPrefix is the replay line's start, "NAME=… " for each variable that
// was set.
func envPrefix() string {
	if p := replayEnv.Load(); p != nil {
		return bundle.EnvPrefix(*p)
	}
	return ""
}

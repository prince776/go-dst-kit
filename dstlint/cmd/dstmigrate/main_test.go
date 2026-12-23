package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
)

// The sample (every construct the tool rewrites) migrates to code that
// compiles and vets, with no raw channel operation, select, go statement
// or time.Now left, a nil channel in a literal compiles, and a nil channel
// argument becomes the zero dst.Chan
// without moving the comment after it; math/rand and math/rand/v2 calls
// (N, NormFloat64) and crypto/rand.Reader become the World's by name,
// and runtime.Gosched becomes w.Yield. Fails if any survives, the result
// doesn't build, the nil argument is kept or moves the comment, or a
// rand call is reported or renamed.
func TestMigrateSample(t *testing.T) {
	_, here, _, _ := runtime.Caller(0)
	kit := filepath.Join(filepath.Dir(here), "..", "..", "..")
	dir := t.TempDir()
	src, err := os.ReadFile(filepath.Join(filepath.Dir(here), "testdata", "sample", "p.go.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// The sample refers to dst already (the World field, dstRecv): give it
	// the import so it type-checks before migration.
	src = []byte(strings.Replace(string(src), "import (", "import (\n\t\"github.com/prince776/go-dst-kit/dst\"", 1))
	must := func(name string, args ...string) string {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return string(out)
	}
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/migr\n\ngo 1.25.0\n\nrequire github.com/prince776/go-dst-kit v0.0.0\n\nreplace github.com/prince776/go-dst-kit => "+kit+"\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "p.go"), src, 0o644)
	bin := filepath.Join(dir, "dstmigrate")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = filepath.Dir(here)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	warnings := must(bin, "-world", "Pool=$.wd", ".")
	must("go", "vet", ".")
	got, _ := os.ReadFile(filepath.Join(dir, "p.go"))
	if strings.Contains(warnings, "rand.") {
		t.Errorf("a rand function was reported: each has its World equivalent:\n%s", warnings)
	}
	if !regexp.MustCompile(`p\.wd\.Rand\(\)\.NormFloat64\(\)`).Match(got) || !regexp.MustCompile(`dst\.N\(p\.wd\.Rand\(\), d\)`).Match(got) || !regexp.MustCompile(`p\.wd\.MathRand\(\)\.Intn\(3\)`).Match(got) {
		t.Errorf("rand calls not rewritten to the World's by name:\n%s", got)
	}
	for _, bad := range []string{`<-`, `select {`, `\bgo [a-z]`, `time\.(Now|Sleep|After)\(`, `make\(chan`, `\bchan\b`, `sync\.`, `rand\.Intn`, `mrand\.N\(`, `crand\.`, `context\.With`, `runtime\.Gosched`} {
		if regexp.MustCompile(bad).Match(got) {
			t.Errorf("%q survived:\n%s", bad, got)
		}
	}
	if !regexp.MustCompile(`notifyAll\(1, dst\.Chan\[struct\{\}\]\{\}\)\s*\}\s*// notifyAll's comment stays above it\.\s*func notifyAll`).Match(got) {
		t.Errorf("a nil channel argument didn't become the zero dst.Chan, or moved a comment:\n%s", got)
	}
	if !regexp.MustCompile(`wg\.Go\(p\.wd, func\(\) \{ p\.worker\(1\) \}\)`).Match(got) {
		t.Errorf("WaitGroup.Go didn't get the World:\n%s", got)
	}
	if !regexp.MustCompile(`for !flag\.Load\(\) \{\s+p\.wd\.Yield\(\)`).Match(got) {
		t.Errorf("runtime.Gosched didn't become the World's Yield:\n%s", got)
	}
	if !regexp.MustCompile(`// a comment inside a case\s+out\.Send`).Match(got) {
		t.Errorf("the comment isn't before its statement any more:\n%s", got)
	}
	t.Logf("\n%s", got)
}

// A go statement's operands are evaluated at the go statement: the
// migrated program prints what the original does when every operand
// changes right after its go statement (a variable, a value receiver,
// a value method through a pointer, a pointer, a func variable, a func
// field), and an operand that never changes isn't bound.
// Fails if any goroutine sees a value from after its go statement, or a
// stable operand gets a binding.
func TestMigrateGoArgsEvaluatedNow(t *testing.T) {
	_, here, _, _ := runtime.Caller(0)
	kit := filepath.Join(filepath.Dir(here), "..", "..", "..")
	dir := t.TempDir()
	src, err := os.ReadFile(filepath.Join(filepath.Dir(here), "testdata", "goargs", "p.go.txt"))
	if err != nil {
		t.Fatal(err)
	}
	must := func(name string, args ...string) string {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return string(out)
	}
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/goargs\n\ngo 1.25.0\n\nrequire github.com/prince776/go-dst-kit v0.0.0\n\nreplace github.com/prince776/go-dst-kit => "+kit+"\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "p.go"), src, 0o644)
	want := must("go", "run", ".")
	bin := filepath.Join(dir, "dstmigrate")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = filepath.Dir(here)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	must(bin, ".")
	migrated, _ := os.ReadFile(filepath.Join(dir, "p.go"))
	if regexp.MustCompile(`(?m)^\s*go [a-z]`).Match(migrated) {
		t.Fatalf("a go statement survived:\n%s", migrated)
	}
	if got := must("go", "run", "."); got != want {
		t.Errorf("the migrated program prints\n%s\nthe original\n%s\nmigrated source:\n%s", got, want, migrated)
	}
	if regexp.MustCompile(`goArg\d+ := (k|r)\b`).Match(migrated) {
		t.Errorf("a variable that never changes (k, or r, changed only through itself as a pointer) was bound:\n%s", migrated)
	}
}

// Verifies: [lstat-keeps-links]
// os.Lstat stays os.Lstat (reported): the real World's Stat follows
// symbolic links, so a migrated Lstat that became w.FS().Stat would
// describe a link's target in production, not the link. The program, on
// a dangling link, prints the same before and after migration.
// Fails if Lstat is rewritten to the World's Stat (the migrated program
// then fails its Lstat), or isn't reported.
func TestMigrateLstatKeepsLinks(t *testing.T) {
	want, got, migrated, warnings := beforeAndAfter(t, "lstat")
	if want != "lstat: symlink true\nstat: dangling\n" {
		t.Fatalf("the original program printed %q: the case doesn't test a dangling link", want)
	}
	if !strings.Contains(warnings, "os.Lstat has no World equivalent") {
		t.Errorf("os.Lstat wasn't reported:\n%s", warnings)
	}
	if got != want {
		t.Errorf("the migrated program prints\n%s\nthe original\n%s\nmigrated source:\n%s", got, want, migrated)
	}
}

// Verifies: [inexact-is-kept]
// The std APIs with an exact World counterpart migrate to it, and the
// program prints the same before and after: context's Cause variants
// (the cause reaches context.Cause; the select on Done is migrated and
// sees it end), context.AfterFunc, time.Tick, sync.OnceValue,
// crypto/rand.Text, math/rand (v1) and v2 calls, and rand.N on an
// unsigned type beyond MaxInt64.
// Fails if any of them is rewritten inexactly (the Cause variants used
// to lose the cause, and WithCancelCause its parent: the result didn't
// build; rand.N on an unsigned type used to become Int64N, which panics
// beyond MaxInt64) or not at all.
func TestMigrateExact(t *testing.T) {
	want, got, migrated, warnings := beforeAndAfter(t, "cause")
	if !strings.Contains(want, "done: boom") || !strings.Contains(want, "unsigned N in range: true") {
		t.Fatalf("the original program printed %q", want)
	}
	for _, re := range []string{`dst\.WithCancelCause\(__w, context\.Background\(\)\)`, `dst\.WithTimeoutCause\(__w, ctx, 0, errBoom\)`, `dst\.Select\(`,
		`dst\.N\(__w\.Rand\(\), big\+5\)`, `dst\.AfterDone\(`, `__w\.Tick\(`, `dst\.OnceValue\(`, `dst\.CryptoText\(__w\)`, `__w\.MathRand\(\)\.Intn\(`, `__w\.Rand\(\)\.Uint64N\(`} {
		if !regexp.MustCompile(re).MatchString(migrated) {
			t.Errorf("want %s in:\n%s", re, migrated)
		}
	}
	if strings.Contains(warnings, "no World equivalent") {
		t.Errorf("a call with an exact equivalent was reported:\n%s", warnings)
	}
	if got != want {
		t.Errorf("the migrated program prints\n%s\nthe original\n%s\nmigrated source:\n%s", got, want, migrated)
	}
}

// Verifies: [inexact-is-kept]
// io.Pipe, net.Pipe, net.Listen, Dial, DialTimeout, http.Serve, http.Get
// and http.DefaultClient migrate to the World's (std's objects in the
// real World: a setting on DefaultClient still applies), and the program
// prints the same before and after; *io.PipeReader becomes dst's.
// Fails if any is left as is or rewritten inexactly (DefaultClient as a
// new client loses its setting).
func TestMigrateNetIO(t *testing.T) {
	want, got, migrated, warnings := beforeAndAfter(t, "netio")
	if !strings.Contains(want, "http hello 200 5s") {
		t.Fatalf("the original program printed %q", want)
	}
	for _, re := range []string{`dst\.Pipe\(__w\)`, `dst\.NetPipe\(__w\)`, `__w\.Net\(\)\.Listen\(`, `__w\.Net\(\)\.Dial\(`, `dst\.DialTimeout\(__w, `,
		`dsthttp\.Serve\(goArg\d+, goArg\d+, hl\)`, `dsthttp\.DefaultClient\(__w\)\.Get\(`, `dsthttp\.DefaultClient\(__w\)\.Timeout = `, `func pipeRead\(r \*dst\.PipeReader\)`} {
		if !regexp.MustCompile(re).MatchString(migrated) {
			t.Errorf("want %s in:\n%s", re, migrated)
		}
	}
	if regexp.MustCompile(`\b(io|net|http)\.(Pipe|Listen|Dial|DialTimeout|Serve|Get)\(`).MatchString(migrated) {
		t.Errorf("a std call survived:\n%s", migrated)
	}
	if strings.Contains(warnings, "no World equivalent") {
		t.Errorf("reported:\n%s", warnings)
	}
	if got != want {
		t.Errorf("the migrated program prints\n%s\nthe original\n%s\nmigrated source:\n%s", got, want, migrated)
	}
}

// Verifies: [inexact-is-kept]
// The rest of os's filesystem API (Chmod, Chtimes, Truncate, MkdirTemp,
// CreateTemp, DirFS, ioutil's TempDir and TempFile), filepath.Walk,
// WalkDir and Glob, and *os.File's Chmod, Readdir and Readdirnames
// migrate to dst's helpers, and the program prints the same before and
// after (including a walk past a symbolic link, which filepath doesn't
// follow).
// Fails if any is left or reported, or behaves differently once migrated.
func TestMigrateFSMore(t *testing.T) {
	want, got, migrated, warnings := beforeAndAfter(t, "fsmore")
	if !strings.Contains(want, "walk: d d/x.txt link") {
		t.Fatalf("the original program printed %q", want)
	}
	if regexp.MustCompile(`\b(os|filepath)\.(Chmod|Chtimes|Truncate|MkdirTemp|CreateTemp|DirFS|Walk|WalkDir|Glob)\(|\bioutil\.|\b(d|f)\.(Chmod|Readdir|Readdirnames)\(`).MatchString(migrated) {
		t.Errorf("a std call survived:\n%s", migrated)
	}
	for _, re := range []string{`dst\.WalkDir\(__w\.FS\(\), `, `dst\.MkdirTemp\(__w\.FS\(\), "", `, `dst\.CreateTemp\(__w\.FS\(\), `, `dst\.FileChmod\(f, `, `dst\.Readdirnames\(d, -1\)`, `dst\.DirFS\(__w\.FS\(\), `} {
		if !regexp.MustCompile(re).MatchString(migrated) {
			t.Errorf("want %s in:\n%s", re, migrated)
		}
	}
	for _, l := range strings.Split(warnings, "\n") {
		// os.Symlink sets the program up (symbolic links are still to
		// come); os.TempDir checks where MkdirTemp put its directory.
		if (strings.Contains(l, "no World equivalent") || strings.Contains(l, "isn't part of dst.File")) && !strings.Contains(l, "os.Symlink") && !strings.Contains(l, "os.TempDir") {
			t.Errorf("reported: %s", l)
		}
	}
	if got != want {
		t.Errorf("the migrated program prints\n%s\nthe original\n%s\nmigrated source:\n%s", got, want, migrated)
	}
}

// Verifies: [inexact-is-kept]
// grpc.NewServer and grpc.NewClient migrate to dstgrpc's exact
// constructors, grpc's interceptor options to dstgrpc's carrying ones,
// *grpc.ClientConn (but in an interceptor's signature, where grpc passes
// its own) and *grpc.Server to dstgrpc's, and the program prints
// the same before and after: a client without credentials still fails
// with grpc's error, interceptors run in grpc's order. Options the tool
// can't see into (a variable, a spread slice) and grpc options that
// don't apply in simulation are reported, naming the call site, and kept.
// Fails if a grpc constructor or interceptor option survives, the
// output changes, or an opaque option goes unreported.
func TestMigrateGRPC(t *testing.T) {
	want, got, migrated, warnings := beforeAndAfter(t, "grpc")
	if !strings.Contains(want, "no transport security set") || !strings.Contains(want, "order: cu cc1 su sc1") {
		t.Fatalf("the original program printed %q", want)
	}
	if regexp.MustCompile(`\bgrpc\.(NewServer|NewClient|UnaryInterceptor|ChainUnaryInterceptor|WithUnaryInterceptor|WithChainUnaryInterceptor)\(|\*grpc\.Server\b|call\(c \*grpc\.ClientConn`).MatchString(migrated) {
		t.Errorf("a grpc constructor, option or type survived:\n%s", migrated)
	}
	for _, re := range []string{`dstgrpc\.NewServer\(__w, dstgrpc\.UnaryInterceptorOption\(`, `dstgrpc\.NewClient\(__w, `, `func call\(c dstgrpc\.ClientConn\)`, `func stop\(s \*dstgrpc\.Server\)`,
		`cc \*grpc\.ClientConn, inv grpc\.UnaryInvoker`} { // an interceptor's connection is grpc's
		if !regexp.MustCompile(re).MatchString(migrated) {
			t.Errorf("want %s in:\n%s", re, migrated)
		}
	}
	for _, w := range []string{"p.go:", "can't see into these options of grpc.NewClient", "can't see into this option of grpc.NewServer", "grpc.MaxRecvMsgSize (an option of grpc.NewServer) has no effect in a simulated World"} {
		if !strings.Contains(warnings, w) {
			t.Errorf("want %q reported:\n%s", w, warnings)
		}
	}
	if got != want {
		t.Errorf("the migrated program prints\n%s\nthe original\n%s\nmigrated source:\n%s", got, want, migrated)
	}
}

// beforeAndAfter runs testdata/<name>/p.go.txt as a program on the real
// World, migrates it (no -world: it defines __w), runs it again, and
// returns both outputs, the migrated source and the tool's warnings.
func beforeAndAfter(t *testing.T, name string, flags ...string) (want, got, migrated, warnings string) {
	t.Helper()
	_, here, _, _ := runtime.Caller(0)
	src, err := os.ReadFile(filepath.Join(filepath.Dir(here), "testdata", name, "p.go.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return migrateSource(t, name, string(src), flags...)
}

// migrateSource is beforeAndAfter for a program given as src.
func migrateSource(t *testing.T, name, src string, flags ...string) (want, got, migrated, warnings string) {
	t.Helper()
	_, here, _, _ := runtime.Caller(0)
	kit := filepath.Join(filepath.Dir(here), "..", "..", "..")
	dir := t.TempDir()
	run := func(name string, args ...string) string {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return string(out)
	}
	gomod := "module example.com/" + name + "\n\ngo 1.25.0\n\nrequire github.com/prince776/go-dst-kit v0.0.0\n\nreplace github.com/prince776/go-dst-kit => " + kit + "\n"
	if strings.Contains(src, `"google.golang.org/grpc"`) {
		// dstgrpc is a module of its own, with grpc's requirements.
		g, err := os.ReadFile(filepath.Join(kit, "integration", "dstgrpc", "go.mod"))
		if err != nil {
			t.Fatal(err)
		}
		reqs := string(g)[strings.Index(string(g), "require ("):strings.Index(string(g), "replace")]
		gomod += "\nrequire github.com/prince776/go-dst-kit/integration/dstgrpc v0.0.0\n\nreplace github.com/prince776/go-dst-kit/integration/dstgrpc => " + filepath.Join(kit, "integration", "dstgrpc") + "\n\n" + reqs
		sum, _ := os.ReadFile(filepath.Join(kit, "integration", "dstgrpc", "go.sum"))
		os.WriteFile(filepath.Join(dir, "go.sum"), sum, 0o644)
	}
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte(gomod), 0o644)
	os.WriteFile(filepath.Join(dir, "p.go"), []byte(src), 0o644)
	tidy := func() {
		if !strings.Contains(gomod, "dstgrpc") {
			return
		}
		// From the module cache when it has grpc's modules (no network
		// in the common case), from the proxy when it doesn't: this
		// module doesn't require grpc, so a fresh cache (CI's) has none.
		// Only a machine with neither skips, and CI is never one: there
		// the test fails, so it can't go unrun unnoticed.
		var out []byte
		var err error
		for _, env := range [][]string{{"GOPROXY=off", "GOFLAGS=-mod=mod"}, {"GOFLAGS=-mod=mod"}} {
			cmd := exec.Command("go", "mod", "tidy")
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), env...)
			if out, err = cmd.CombinedOutput(); err == nil {
				return
			}
		}
		if os.Getenv("CI") != "" {
			t.Fatalf("go mod tidy, from the module cache and then the proxy: %v\n%s", err, out)
		}
		t.Skipf("go mod tidy, from the module cache and then the proxy (no network?): %v\n%s", err, out)
	}
	if strings.Contains(gomod, "dstgrpc") {
		// The migrated program imports it: a module that already requires
		// it, so the tool's compile check can see it.
		os.WriteFile(filepath.Join(dir, "deps.go"), []byte("package main\n\nimport _ \"github.com/prince776/go-dst-kit/integration/dstgrpc\"\n"), 0o644)
	}
	tidy()
	want = run("go", "run", ".")
	bin := filepath.Join(dir, "dstmigrate")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = filepath.Dir(here)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	warnings = run(bin, append(flags, ".")...)
	m, _ := os.ReadFile(filepath.Join(dir, "p.go"))
	migrated = string(m)
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte(gomod), 0o644) // what the migration needs
	tidy()
	cmd := exec.Command("go", "run", ".")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the migrated program failed: %v\n%s\nmigrated source:\n%s", err, out, migrated)
	}
	return want, string(out), migrated, warnings
}

// File I/O through package os (and io/ioutil) migrates to the World's FS:
// the result compiles and vets, no os filesystem call or *os.File is
// left, WriteString becomes io.WriteString, and a call with no World
// equivalent (os.Chown) is reported, not silently kept; comments stay
// where they were.
// Fails if any os filesystem call or *os.File survives, the result
// doesn't build, os.Chown goes unreported, or a rewritten call moves the
// comment after it.
func TestMigrateFiles(t *testing.T) {
	got, stderr := migrateSample(t, "files", "Store=$.w")
	for _, bad := range []string{`os\.(OpenFile|Open|Create|ReadFile|WriteFile|Rename|Remove|RemoveAll|Stat|MkdirAll|Mkdir|ReadDir|Link|Chmod)\(`, `\*os\.File`, `ioutil\.WriteFile`, `\bf\.WriteString\(`} {
		if regexp.MustCompile(bad).MatchString(got) {
			t.Errorf("%q survived:\n%s", bad, got)
		}
	}
	for _, want := range []string{`s\.w\.FS\(\)\.Rename\(`, `dst\.Open\(s\.w\.FS\(\), `, `io\.WriteString\(f, "hello"\)`, `dst\.Link\(s\.w\.FS\(\), tmp, tmp\+"3"\)`, `func size\(f dst\.File\)`, `os\.IsNotExist\(err\)`, `dst\.Chmod\(s\.w\.FS\(\), `,
		`\n// size takes a file: its type becomes dst\.File\.\nfunc size`} {
		if !regexp.MustCompile(want).MatchString(got) {
			t.Errorf("want %q in:\n%s", want, got)
		}
	}
	if !strings.Contains(stderr, "os.Lstat has no World equivalent") || !strings.Contains(got, "os.Lstat(tmp)") {
		t.Errorf("os.Lstat wasn't kept and reported; stderr:\n%s", stderr)
	}
	if !strings.Contains(stderr, "os.Chown has no World equivalent") {
		t.Errorf("os.Chown wasn't reported; stderr:\n%s", stderr)
	}
}

// The same with a World expression that is a call (s.world()): the
// rewritten calls nest deeper, and comments must still stay put, after
// a file call (drop) and a time call (age) alike.
// Fails if the comment before age or size moves.
func TestMigrateFilesWorldCall(t *testing.T) {
	got, _ := migrateSample(t, "files", "Store=$.world()")
	for _, want := range []string{`\n// age is how long ago t was\.\nfunc`, `\n// size takes a file: its type becomes dst\.File\.\nfunc size`} {
		if !regexp.MustCompile(want).MatchString(got) {
			t.Errorf("a comment moved (want %q):\n%s", want, got)
		}
	}
}

// A file named by -real-fs keeps its os file I/O: it uses the real
// filesystem on purpose (a test's temporary directory).
// Fails if any of the sample's os calls or *os.File is rewritten, or
// os.Chown is reported.
func TestMigrateFilesRealFS(t *testing.T) {
	got, stderr := migrateSample(t, "files", "Store=$.w", "-real-fs", "x.go,p.go")
	for _, want := range []string{`os\.Rename\(`, `os\.Open\(`, `\*os\.File`, `f\.WriteString\(`} {
		if !regexp.MustCompile(want).MatchString(got) {
			t.Errorf("want %q kept in:\n%s", want, got)
		}
	}
	if strings.Contains(stderr, "no World equivalent") {
		t.Errorf("a -real-fs file's call was reported; stderr:\n%s", stderr)
	}
}

// migrateSample migrates testdata/<name>/p.go.txt in a scratch module with
// the -world mapping, checks the result vets, and returns it and the
// tool's stderr.
func migrateSample(t *testing.T, name, world string, flags ...string) (string, string) {
	t.Helper()
	_, here, _, _ := runtime.Caller(0)
	kit := filepath.Join(filepath.Dir(here), "..", "..", "..")
	dir := t.TempDir()
	src, err := os.ReadFile(filepath.Join(filepath.Dir(here), "testdata", name, "p.go.txt"))
	if err != nil {
		t.Fatal(err)
	}
	src = []byte(strings.Replace(string(src), "import (", "import (\n\t\"github.com/prince776/go-dst-kit/dst\"", 1))
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/migr\n\ngo 1.25.0\n\nrequire github.com/prince776/go-dst-kit v0.0.0\n\nreplace github.com/prince776/go-dst-kit => "+kit+"\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "p.go"), src, 0o644)
	bin := filepath.Join(dir, "dstmigrate")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = filepath.Dir(here)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	cmd := exec.Command(bin, append(append([]string{"-world", world}, flags...), ".")...)
	cmd.Dir = dir
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("dstmigrate: %v\n%s", err, stderr.String())
	}
	vet := exec.Command("go", "vet", ".")
	vet.Dir = dir
	got, _ := os.ReadFile(filepath.Join(dir, "p.go"))
	if out, err := vet.CombinedOutput(); err != nil {
		t.Fatalf("vet: %v\n%s\n%s", err, out, got)
	}
	return string(got), stderr.String()
}

// -map rewrites calls of a project's own clock wrapper, a function and a
// method, to functions taking the World first (importing their package),
// and -world finds the receiver of a generic type with two type
// parameters.
// Fails if clock.Now or Elapsed survives, the result doesn't build, the
// World isn't passed first (and the receiver next for the method), or
// the generic method gets the placeholder World.
func TestMigrateMap(t *testing.T) {
	_, here, _, _ := runtime.Caller(0)
	kit := filepath.Join(filepath.Dir(here), "..", "..", "..")
	dir := t.TempDir()
	for _, f := range []string{"p.go", "clock/clock.go", "dstclock/dstclock.go"} {
		src, err := os.ReadFile(filepath.Join(filepath.Dir(here), "testdata", "maps", f+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		if f == "p.go" {
			src = []byte(strings.Replace(string(src), "import (", "import (\n\t\"github.com/prince776/go-dst-kit/dst\"", 1))
		}
		os.MkdirAll(filepath.Join(dir, filepath.Dir(f)), 0o755)
		os.WriteFile(filepath.Join(dir, f), src, 0o644)
	}
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/migr\n\ngo 1.25.0\n\nrequire github.com/prince776/go-dst-kit v0.0.0\n\nreplace github.com/prince776/go-dst-kit => "+kit+"\n"), 0o644)
	bin := filepath.Join(dir, "dstmigrate")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = filepath.Dir(here)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	cmd := exec.Command(bin, "-world", "Queue=$.w,shard=$.w",
		"-map", "example.com/migr/clock.Now=example.com/migr/dstclock.Now,(example.com/migr/clock.Mono).Elapsed=example.com/migr/dstclock.Elapsed", ".")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("dstmigrate: %v\n%s", err, out)
	}
	vet := exec.Command("go", "vet", "./...")
	vet.Dir = dir
	got, _ := os.ReadFile(filepath.Join(dir, "p.go"))
	if out, err := vet.CombinedOutput(); err != nil {
		t.Fatalf("vet: %v\n%s\n%s", err, out, got)
	}
	for _, want := range []string{`q\.last = dstclock\.Now\(q\.w\)`, `return dstclock\.Elapsed\(q\.w, q\.last\)`, `s\.ch = dst\.MakeChan\[V\]\(s\.w, 1\)`, `"example\.com/migr/dstclock"`} {
		if !regexp.MustCompile(want).Match(got) {
			t.Errorf("want %q in:\n%s", want, got)
		}
	}
	if regexp.MustCompile(`clock\.Now\(\)|\.Elapsed\(\)|__w`).Match(got) {
		t.Errorf("a mapped call or the placeholder World survived:\n%s", got)
	}
}

// -test-world naming its package by import path imports exactly that
// package into the test files that use it, so the migrated tests build
// without hand edits (pebble's manual.py added the import by hand):
// goimports, which dstmigrate runs after, can't know which of two
// packages of that name is meant. realworld is known by name alone.
// Fails if a migrated test file imports another package of the name (or
// none, and doesn't build), or a file that doesn't use the World gets
// the import.
func TestMigrateTestWorldImports(t *testing.T) {
	_, here, _, _ := runtime.Caller(0)
	kit := filepath.Join(filepath.Dir(here), "..", "..", "..")
	bin := filepath.Join(t.TempDir(), "dstmigrate")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = filepath.Dir(here)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	for _, tw := range []string{"example.com/twi/zz/deep/dstworld.Real()", "realworld.New(realworld.Options{})"} {
		dir := t.TempDir()
		files := map[string]string{
			"go.mod":                       "module example.com/twi\n\ngo 1.25.0\n\nrequire github.com/prince776/go-dst-kit v0.0.0\n\nreplace github.com/prince776/go-dst-kit => " + kit + "\n",
			"zz/deep/dstworld/dstworld.go": "package dstworld\n\nimport (\n\t\"github.com/prince776/go-dst-kit/dst\"\n\t\"github.com/prince776/go-dst-kit/realworld\"\n)\n\nfunc Real() *dst.World { return realworld.New(realworld.Options{}) }\n",
			// A decoy of the same name, where goimports would look first.
			"dstworld/dstworld.go": "package dstworld\n\nimport \"github.com/prince776/go-dst-kit/dst\"\n\nfunc Real() *dst.World { return nil }\n",
			"p.go":                 "package twi\n\nfunc Add(a, b int) int { return a + b }\n",
			"p_test.go":            "package twi\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\nfunc TestAdd(t *testing.T) {\n\ttime.Sleep(time.Millisecond)\n\t_ = Add(1, 2)\n}\n",
			"q_test.go":            "package twi\n\nimport \"testing\"\n\nfunc TestPlain(t *testing.T) {}\n",
		}
		for name, body := range files {
			os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0o755)
			os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644)
		}
		cmd := exec.Command(bin, "-tests", "-test-world", tw, ".")
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: dstmigrate: %v\n%s", tw, err, out)
		}
		vet := exec.Command("go", "vet", "./...")
		vet.Dir = dir
		if out, err := vet.CombinedOutput(); err != nil {
			got, _ := os.ReadFile(filepath.Join(dir, "p_test.go"))
			t.Fatalf("%s: the migrated tests don't build: %v\n%s\n%s", tw, err, out, got)
		}
		if got, _ := os.ReadFile(filepath.Join(dir, "p_test.go")); strings.Contains(tw, "dstworld") && !strings.Contains(string(got), `"example.com/twi/zz/deep/dstworld"`) {
			t.Errorf("%s: p_test.go doesn't import the package the flag names:\n%s", tw, got)
		}
		if q, _ := os.ReadFile(filepath.Join(dir, "q_test.go")); strings.Contains(string(q), "dstworld") || strings.Contains(string(q), "realworld") {
			t.Errorf("%s: a test file that doesn't use the World got the import:\n%s", tw, q)
		}
	}
}

// Verifies: [gosched-advice]
// -gosched keeps a named function's runtime.Gosched as w.Gosched (a
// turn for others in a loop that makes its own progress); every other
// Gosched still becomes w.Yield; a name that matches no function is
// reported.
// Fails if the named method's Gosched becomes Yield, another's becomes
// Gosched, or a typo goes unreported.
func TestMigrateGosched(t *testing.T) {
	got, stderr := migrateSample(t, "gosched", "shard=$.w", "-gosched", "shard.evict,shard.evcit")
	if !regexp.MustCompile(`func \(s \*shard\) evict\(\) \{\n\tfor s\.left\.Add\(-1\) > 0 \{\n\t\ts\.w\.Gosched\(\)`).MatchString(got) {
		t.Errorf("evict's Gosched didn't stay a Gosched:\n%s", got)
	}
	if !regexp.MustCompile(`for !s\.done\.Load\(\) \{\n\t\ts\.w\.Yield\(\)`).MatchString(got) {
		t.Errorf("wait's Gosched didn't become Yield:\n%s", got)
	}
	if !strings.Contains(stderr, "-gosched names shard.evcit, which no migrated package has") {
		t.Errorf("the typo wasn't reported; stderr:\n%s", stderr)
	}
	// [gosched-advice]: each Gosched made a Yield is reported, naming
	// both choices; one kept a Gosched isn't.
	if n := strings.Count(stderr, "runtime.Gosched became w.Yield, right for a spin waiting on another goroutine; in a loop that makes its own progress it should be w.Gosched"); n != 1 {
		t.Errorf("want 1 Yield advice (wait's), got %d:\n%s", n, stderr)
	}
}

// Verifies: [dot-imports-reported]
// A dot import of a package whose names the migration rewrites is
// reported: its unqualified names (Sleep, Now) stay as they are.
// Fails if it isn't reported.
func TestMigrateDotImport(t *testing.T) {
	_, stderr := migrateSample(t, "dotimport", "")
	if !strings.Contains(stderr, "a dot import of time: dstmigrate rewrites its names only when they are qualified") {
		t.Errorf("the dot import wasn't reported:\n%s", stderr)
	}
}

// Verifies: [recv-helper-per-package]
// With -tests, a package and its external test package (p_test) that both
// use a receive as a value each get dstRecv, in a file of their own, and
// the result builds and its test passes.
// Fails if p_test's helper replaces the package's (found packages p_test
// and p), or either package lacks dstRecv.
func TestMigrateRecvHelperPerPackage(t *testing.T) {
	_, here, _, _ := runtime.Caller(0)
	kit := filepath.Join(filepath.Dir(here), "..", "..", "..")
	bin := filepath.Join(t.TempDir(), "dstmigrate")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = filepath.Dir(here)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":    "module example.com/rh\n\ngo 1.25.0\n\nrequire github.com/prince776/go-dst-kit v0.0.0\n\nreplace github.com/prince776/go-dst-kit => " + kit + "\n",
		"p.go":      "package rh\n\nimport \"github.com/prince776/go-dst-kit/dst\"\n\ntype S struct {\n\tw  *dst.World\n\tch chan int\n}\n\nfunc New(w *dst.World) *S { s := &S{w: w}; s.init(); return s }\n\nfunc (s *S) init() { s.ch = make(chan int, 1) }\n\nfunc (s *S) Put(v int) { s.ch <- v }\n\nfunc (s *S) Next() int { return 1 + <-s.ch }\n",
		"p_test.go": "package rh_test\n\nimport (\n\t\"testing\"\n\n\t\"example.com/rh\"\n\t\"github.com/prince776/go-dst-kit/realworld\"\n)\n\nfunc TestNext(t *testing.T) {\n\tch := make(chan int, 1)\n\tch <- 2\n\ts := rh.New(realworld.Default())\n\ts.Put(3)\n\tif got := s.Next() + <-ch; got != 6 {\n\t\tt.Fatal(got)\n\t}\n}\n",
	}
	for name, body := range files {
		os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644)
	}
	cmd := exec.Command(bin, "-tests", "-world", "S=$.w", "-test-world", "realworld.Default()", ".")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("dstmigrate: %v\n%s", err, out)
	}
	for _, f := range []string{"dst_recv.go", "dst_recv_x_test.go"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("no %s: %v", f, err)
		}
	}
	test := exec.Command("go", "test", "-count=1", ".")
	test.Dir = dir
	if out, err := test.CombinedOutput(); err != nil {
		p, _ := os.ReadFile(filepath.Join(dir, "p.go"))
		pt, _ := os.ReadFile(filepath.Join(dir, "p_test.go"))
		t.Fatalf("the migrated package doesn't pass its test: %v\n%s\n%s\n%s", err, out, p, pt)
	}
}

// -world-param gives the named functions the World as w and passes the
// World at hand at every call (uncopied by a go statement); -world-field
// starts a function given the config with the World from its field (through
// dst.Or), and adds the field where it is missing; literals
// of types keeping their World in a field get the World at hand, through
// an embedded struct too, unless the type sets its own or the literal
// is positional. The result builds (go vet).
// Fails if any of these is missing or lands where it shouldn't: a
// fallback in a function that needs no World, a World field filled in a
// self-setting type, a parameter list on its own lines joined onto one, a
// -world type's missing field not added or its literal not filled (or a
// literal with no World at hand not reported), an
// added field broken by the doc comment of the type after the struct.
func TestMigrateWorldThreading(t *testing.T) {
	got, stderr := migrateSample(t, "worldthread", "Server=$.w,metric=$.w,pending=$.w,Client=$.w",
		"-world-param", "jitter,newMetric,startMonitor,logEvery,nowhere", "-world-field", "Config.World,Options.World,Missing.World,Settings.World")
	for _, want := range []string{
		"func jitter(w *dst.World, d time.Duration) time.Duration {",
		"func newMetric(w *dst.World, name string) *metric {",
		"func startMonitor(\n\tw *dst.World,\n\tname string,\n",
		"m := newMetric(w, name)",
		"goArg1 := jitter(w, every)\n\t\tw.Go(func() { report(m, goArg1) })",
		"\tw := dst.Or(conf.World)\n\n\t// Validate the configuration.\n",
		"\t\tstate:   state{w: w},\n\t\ttimeout: jitter(w, conf.Timeout),",
		"\treturn &metric{\n\t\tw:    w,\n\t\tlast: w.Now(),",
		"\tName string\n\n\t// World is the World this runs in (go-dst-kit): its goroutines,\n\t// timers, clock, channels and randomness. Nil is the World the code\n\t// runs on (dst.Or): the real World in production.\n\tWorld *dst.World\n}",
		"w := dst.Or(opts.World)",
		"return startMonitor(w, opts.Name, time.Second)",
		"return jitter(s.w, s.timeout)",
		"s.w.Go(func() { logEvery(s.w, goArg2) })",
		"p := &pending{}",
		"_ = metric{s.w, time.Time{}, \"positional\"}",
		"func Describe(conf *Config) string { return conf.Timeout.String() }",
		"type Settings struct {\n\tRetries int\n\n\t// World is the World this runs in (go-dst-kit): its goroutines,\n\t// timers, clock, channels and randomness. Nil is the World the code\n\t// runs on (dst.Or): the real World in production.\n\tWorld *dst.World\n}\n\n// State is a breaker's state.\ntype State int",
		"\tw := dst.Or(s.World)\n\n\tw.Sleep(",
		"type Client struct {\n\taddr string\n\n\t// w is the World this runs in (go-dst-kit): its goroutines,\n\t// timers, clock, channels and randomness. Nil is the World the code\n\t// runs on (dst.Or): the real World in production.\n\tw *dst.World\n}",
		"func (c *Client) Ping() { dst.Or(c.w).Sleep(time.Millisecond) }",
		// OpenClient never reads through opts: the read is guarded.
		"\tw := dst.Or(nil)\n\tif opts != nil {\n\t\tw = dst.Or(opts.World)\n\t}\n\n\treturn &Client{\n\t\tw:    w,\n\t\taddr: addr,\n\t}",
		"func NewClient(addr string) *Client { return &Client{addr: addr} }",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Count(strings.ReplaceAll(got, "dst.Or(c.w)", ""), "dst.Or(") != 5 || strings.Contains(got, "realworld") {
		t.Errorf("want dst.Or fallbacks in NewServer, Open, Probe and OpenClient (two, guarded) only, and no realworld import:\n%s", got)
	}
	for _, want := range []string{"-world-param names nowhere", "-world-field names Missing", "a Client literal with no World at hand: the migration adds its field w; set it by hand"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
}

// Verifies: [fallback-after-nil-check]
// A program calling functions that take *Options, with nil and with a
// value, prints the same before and after -world-field: each shape of
// nil check (a default, an early return, a check a few statements down,
// a panic, none at all).
// Fails if: the World is read through the pointer above the function's
// nil check (OpenDefault(nil), OpenReturn(nil) and the rest panic with
// a nil dereference where the original returned), below the first use
// of the World, or unguarded where the function shows nothing
// (OpenMaybe, OpenUnproven); or the guarded read isn't reported.
func TestMigrateWorldFieldNilCheck(t *testing.T) {
	want, got, migrated, warnings := beforeAndAfter(t, "nilguard", "-world-field", "Options.World")
	if !strings.Contains(want, "OpenDefault: default\nOpenReturn: none\nOpenLate: late\nOpenPanic: panic: OpenPanic: nil options\nOpenMaybe: maybe\nOpenUnproven: default\nOpenDeref: panic: runtime error") {
		t.Fatalf("the original program printed\n%s", want)
	}
	if got != want {
		t.Errorf("the migrated program prints\n%s\nthe original\n%s\nmigrated source:\n%s", got, want, migrated)
	}
	safe := func(p string) string {
		return "\tw := dst.Or(nil)\n\tif " + p + " != nil {\n\t\tw = dst.Or(" + p + ".World)\n\t}\n"
	}
	for _, want := range []string{
		// After the default, before the first read through the pointer.
		"\t\topts = defaults\n\t}\n\tw := dst.Or(opts.World)\n\tif opts.Wait < 0 {",
		"\t\treturn \"none\"\n\t}\n\tw := dst.Or(opts.World)\n\tw.Sleep(0)",
		// Comments stay with their statements.
		"\t} // the default\n\tw := dst.Or(opts.World)\n\t// Wait before answering.\n\tw.Sleep(0)",
		"\t\tpanic(\"OpenPanic: nil options\")\n\t}\n\tw := dst.Or(opts.World)\n",
		"func OpenMaybe(opts *Options) string {\n" + safe("opts"),
		// Unproven: guarded, after the default, so the default's World is read.
		"\t\topts = defaults\n\t}\n" + safe("opts") + "\n\tw.Sleep(0)\n\tif opts == nil {",
		"func OpenDeref(opts *Options) string {\n\tw := dst.Or(opts.World)\n\n\tname := opts.Name",
		"\t\treturn \"short\"\n\t}\n\tw := dst.Or(opts.World)\n\tw.Sleep(0)",
		"func ByValue(opts Options) string {\n\tw := dst.Or(opts.World)\n\n",
	} {
		if !strings.Contains(migrated, want) {
			t.Errorf("missing %q in:\n%s", want, migrated)
		}
	}
	for _, fn := range []string{"OpenMaybe", "OpenUnproven"} {
		if !strings.Contains(warnings, fn+" reads opts.World only when opts isn't nil") {
			t.Errorf("the guarded read in %s wasn't reported:\n%s", fn, warnings)
		}
	}
	if n := strings.Count(warnings, "only when opts isn't nil"); n != 2 {
		t.Errorf("%d guarded reads reported, want 2:\n%s", n, warnings)
	}
}

// Verifies: [inexact-is-kept]
// os.Getwd and filepath.Abs become dst.Getwd and dst.Abs on the World's
// FS, and the program prints the same before and after on the real
// World; filepath.EvalSymlinks, os.TempDir, os.UserHomeDir and
// os.Executable, which have no exact World form, are kept and reported
// with their remedy.
// Fails if: Getwd or Abs is left (invisible to both tools, it fails in
// every simulated seed with "path escapes from parent"), rewritten
// inexactly (the output differs), or one of the four is rewritten or goes
// unreported.
func TestMigrateCwd(t *testing.T) {
	want, got, migrated, warnings := beforeAndAfter(t, "cwd")
	if !strings.Contains(want, "abs under wd: true") {
		t.Fatalf("the original program printed %q", want)
	}
	for _, re := range []string{`wd, err := dst\.Getwd\(__w\.FS\(\)\)`, `abs, err := dst\.Abs\(__w\.FS\(\), dir\)`,
		`dst\.Chdir\(__w\.FS\(\), dir\)`,
		`filepath\.EvalSymlinks\(dir\)`, `os\.TempDir\(\)`, `os\.UserHomeDir\(\)`, `os\.Executable\(\)`} {
		if !regexp.MustCompile(re).MatchString(migrated) {
			t.Errorf("want %s in:\n%s", re, migrated)
		}
	}
	for _, w := range []string{"filepath.EvalSymlinks has no World equivalent; kept", "os.TempDir has no World equivalent; kept, it still uses the real process's: dst.MkdirTemp",
		"os.UserHomeDir has no World equivalent", "os.Executable has no World equivalent"} {
		if !strings.Contains(warnings, w) {
			t.Errorf("not reported: %q in\n%s", w, warnings)
		}
	}
	if got != want {
		t.Errorf("the migrated program prints\n%s\nthe original\n%s\nmigrated source:\n%s", got, want, migrated)
	}
}

// Verifies: [flags-checked-first]
// A -test-world that isn't a Go expression is an error before anything
// is rewritten, not a panic halfway through the package.
// Fails if: dstmigrate panics or rewrites the file (it panicked in the
// test file before the check).
func TestMigrateBadTestWorld(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/bad\n\ngo 1.25.0\n"), 0o644)
	src := "package p\n\nimport \"time\"\n\nfunc F() { time.Sleep(0) }\n"
	os.WriteFile(filepath.Join(dir, "p.go"), []byte(src), 0o644)
	// A test file, where the -test-world expression is written.
	os.WriteFile(filepath.Join(dir, "p_test.go"), []byte("package p\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\nfunc TestF(t *testing.T) { time.Sleep(0) }\n"), 0o644)
	_, here, _, _ := runtime.Caller(0)
	bin := filepath.Join(dir, "dstmigrate")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = filepath.Dir(here)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	cmd := exec.Command(bin, "-tests", "-test-world", "realworld.New(realworld.Options{)", ".")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err == nil || strings.Contains(string(out), "panic") || !strings.Contains(string(out), "isn't a Go expression") {
		t.Errorf("want a plain error naming the expression, got %v:\n%s", err, out)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "p.go")); string(got) != src {
		t.Errorf("the file was rewritten:\n%s", got)
	}
}

// Verifies: [loads-or-says-why]
// Fails if: a run whose patterns load nothing (a directory outside any
// module), or whose module is newer than the tool (GOTOOLCHAIN=local,
// a go 1.99 module), exits 0, or exits without saying why and naming
// the fix; or dstlint, either case, does not say it too; or (negative)
// either tool on an ordinary module reports a load failure.
func TestLoadsOrSaysWhy(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	here := filepath.Dir(file)
	dir := t.TempDir()
	build := func(cmd string) string {
		t.Helper()
		bin := filepath.Join(dir, cmd)
		b := exec.Command("go", "build", "-o", bin, ".")
		b.Dir = filepath.Join(here, "..", cmd)
		if out, err := b.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", cmd, err, out)
		}
		return bin
	}
	migrate, lint := build("dstmigrate"), build("dstlint")

	// A module whose go directive no toolchain here is new enough for,
	// pinned so the go command cannot switch.
	mod := filepath.Join(dir, "mod")
	os.MkdirAll(mod, 0o755)
	os.WriteFile(filepath.Join(mod, "go.mod"), []byte("module example.com/future\n\ngo 1.99.0\n"), 0o644)
	src := "package main\n\nfunc main() {}\n"
	os.WriteFile(filepath.Join(mod, "main.go"), []byte(src), 0o644)

	run := func(bin, cwd string, env []string, args ...string) (string, error) {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Dir = cwd
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	// Outside any module: go list answers the pattern with nothing and no
	// error; without the check the run exits 0 having changed nothing.
	for _, bin := range []string{migrate, lint} {
		out, err := run(bin, dir, nil, mod)
		if err == nil {
			t.Errorf("%s on a directory outside any module: exit 0:\n%s", filepath.Base(bin), out)
		}
		if !strings.Contains(out, "matched no packages") {
			t.Errorf("%s outside a module does not say nothing was loaded:\n%s", filepath.Base(bin), out)
		}
	}
	// A module newer than the tool: the run fails naming the cause and
	// the fix, not with go list raw error alone.
	for _, bin := range []string{migrate, lint} {
		out, err := run(bin, mod, []string{"GOTOOLCHAIN=local"}, ".")
		if err == nil {
			t.Errorf("%s on a module newer than its Go: exit 0:\n%s", filepath.Base(bin), out)
		}
		for _, want := range []string{"older than the module", "build the tool with the project"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: output lacks %q:\n%s", filepath.Base(bin), want, out)
			}
		}
	}
	if got, _ := os.ReadFile(filepath.Join(mod, "main.go")); string(got) != src {
		t.Errorf("the failing run changed the file:\n%s", got)
	}

	// An ordinary module: no load failure is reported.
	plain := filepath.Join(dir, "plain")
	os.MkdirAll(plain, 0o755)
	os.WriteFile(filepath.Join(plain, "go.mod"), []byte("module example.com/plain\n\ngo 1.25.0\n"), 0o644)
	os.WriteFile(filepath.Join(plain, "p.go"), []byte("package plain\n\nfunc F() {}\n"), 0o644)
	for _, bin := range []string{migrate, lint} {
		out, err := run(bin, plain, nil, ".")
		if err != nil || strings.Contains(out, "matched no packages") || strings.Contains(out, "older than the module") {
			t.Errorf("%s on an ordinary module: %v:\n%s", filepath.Base(bin), err, out)
		}
	}
}

// runtime.GOMAXPROCS(0) and runtime.NumCPU() become the World's; a
// GOMAXPROCS(n) that sets the count stays, with a warning.
// Fails if a read isn't mapped, or a set is.
func TestMigrateProcs(t *testing.T) {
	got, stderr := migrateSample(t, "procs", "cache=$.w")
	for _, want := range []string{"c.shards = 4 * c.w.GOMAXPROCS()", "cpus := c.w.NumCPU()", "runtime.GOMAXPROCS(n)"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if !strings.Contains(stderr, "runtime.GOMAXPROCS(n) sets the process's count: left as a hint") {
		t.Errorf("no warning for the set:\n%s", stderr)
	}
}

// A function without a receiver given a -world type takes that
// parameter's World; a select of one send or receive and a default
// becomes TrySend or TryRecv (no World needed), but not when a break
// would change meaning or the case is ctx.Done. The result builds.
// Fails if newStream's channels don't use session.world, a simple
// select stays a dst.Select (or wants a World), or the break and
// ctx.Done selects are rewritten, or a sent value's calls come out with
// an Ellipsis ("..."; memberlist's probeNode, a call in the value).
func TestMigrateTrySelect(t *testing.T) {
	got, _ := migrateSample(t, "tryselect", "Session=$.world,Stream=$.session.world")
	for _, want := range []string{
		"notify: dst.MakeChan[struct{}](session.world, 1)",
		"func asyncSendErr(ch dst.Chan[error], err error) {\n\tch.TrySend(err)\n}",
		"\tch.TrySend(time.Unix(0, 0).Add(time.Duration(len(fmt.Sprint(1)))))\n",
		"\tif s.notify.TrySend(struct{}{}) {\n\t\treturn true\n\t} else {\n\t\treturn false\n\t}",
		"func (s *Stream) drain() {\n\ts.notify.TryRecv()\n}",
		"\tif v, ok, got := s.data.TryRecv(); got {\n\t\treturn v, ok\n\t}",
		"dst.OnDone(ctx,",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Count(got, "dst.Select(") != 2 {
		t.Errorf("want dst.Select only for the select with a break and the ctx.Done one:\n%s", got)
	}
	if strings.Contains(got, "__w") {
		t.Errorf("a World left unknown:\n%s", got)
	}
}

// A positional literal of a -world type whose field the migration adds
// won't build any more (it lacks a value for the new field): it is
// reported, as the result can't be vetted. Fails if it isn't.
func TestMigrateWorldPositionalReported(t *testing.T) {
	_, here, _, _ := runtime.Caller(0)
	kit := filepath.Join(filepath.Dir(here), "..", "..", "..")
	dir := t.TempDir()
	src, err := os.ReadFile(filepath.Join(filepath.Dir(here), "testdata", "worldpositional", "p.go.txt"))
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/migr\n\ngo 1.25.0\n\nrequire github.com/prince776/go-dst-kit v0.0.0\n\nreplace github.com/prince776/go-dst-kit => "+kit+"\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "p.go"), src, 0o644)
	bin := filepath.Join(dir, "dstmigrate")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = filepath.Dir(here)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	cmd := exec.Command(bin, "-world", "Client=$.w", ".")
	cmd.Dir = dir
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); cmd.ProcessState.ExitCode() != 1 {
		t.Fatalf("dstmigrate: want exit 1 for a result that doesn't build, got %v\n%s", err, stderr.String())
	}
	got, _ := os.ReadFile(filepath.Join(dir, "p.go"))
	if !strings.Contains(stderr.String(), "too few values in struct literal of type Client") {
		t.Errorf("the compile check doesn't name the literal:\n%s", stderr.String())
	}
	if !strings.Contains(stderr.String(), "a positional Client literal: the migration adds its field w; add the World by hand") {
		t.Errorf("the positional literal isn't reported:\n%s\n%s", stderr.String(), got)
	}
	if !strings.Contains(string(got), "\tw *dst.World\n}") {
		t.Errorf("the field isn't added:\n%s", got)
	}
}

// Verifies: [try-select-keeps-names], [recv-in-any-assignment],
// [labeled-select], [foreign-select], [foreign-by-type], [ctx-done-recv],
// [renamed-imports]
// The program prints the same before and after migration, and the
// migrated source builds: a one-case select whose body sets an outer
// got, and one whose default returns an outer variable the case
// redeclares; a receive in x += <-c and in a, b := <-c, 2; a break out
// of a labeled select; a select on another package's channel (a
// request's Cancel) and on a local holding ctx.Done(); a plain
// <-ctx.Done(); a channel handed to signal.Notify; a gosync.Mutex.
// Fails if the shortcut's flag or case variables hide the outer ones
// (got returned false, the default returned 0), a receive in either
// assignment stays raw or becomes `x, _ +=` (doesn't build), the label
// stays on a block (`invalid break label`), another package's channel
// goes to dst.OnRecv unadapted or is taken for the package's own (doesn't
// build), <-ctx.Done() isn't dst.Done(ctx).Recv(), the signal channel
// becomes a dst.Chan, or the renamed sync import's Mutex is left.
func TestMigrateRegressions(t *testing.T) {
	want, got, migrated, warnings := beforeAndAfter(t, "regress")
	if !strings.Contains(want, "gotFlag: true") || !strings.Contains(want, "shadow: 5") || !strings.Contains(want, "labeled: 0") {
		t.Fatalf("the original program printed %q", want)
	}
	for _, re := range []string{
		`if _, _, got1 := s\.ch\.TryRecv\(\); got1 \{`, // fresh flag name, not got
		`x \+= dstRecv\(s\.ch\)`,
		`a, b := dstRecv\(s\.ch\), 2`,
		`(?m)^\s*Sel:\s*\n\s*switch sel\d+ \{`,
		`dst\.OnRecv\(dst\.RecvOnly\[struct\{\}\]\(req\.Cancel\)`,
		`dst\.OnRecv\(dst\.RecvOnly\[struct\{\}\]\(done\)`,
		`dst\.Done\(ctx\)\.Recv\(\)`,
		`c := make\(chan os\.Signal, 1\)`,
		`mu\s+dst\.Mutex`,
	} {
		if !regexp.MustCompile(re).MatchString(migrated) {
			t.Errorf("want %s in:\n%s", re, migrated)
		}
	}
	if strings.Contains(migrated, "if v, _, got := s.ch.TryRecv()") {
		t.Errorf("the select whose default uses the outer v took the shortcut:\n%s", migrated)
	}
	if !strings.Contains(warnings, "c is handed to signal.Notify, which takes a raw channel") {
		t.Errorf("the signal channel wasn't reported:\n%s", warnings)
	}
	if got != want {
		t.Errorf("the migrated program prints\n%s\nthe original\n%s\nmigrated source:\n%s", got, want, migrated)
	}
}

// Verifies: [named-chan-types], [own-world-param], [func-values]
// Fails if: a named channel type, plain or generic, isn't an alias of
// dst.Chan made by dst.MakeChan, or one with methods doesn't stay a raw
// channel (reported); a function or literal taking a *dst.World doesn't
// use it (the migration writes __w there); a function value with a World
// equivalent (time.Now, time.Sleep, rand.Intn, net.Dial) isn't bound to
// the World's, or one without (os.ReadFile, context.WithCancel) isn't
// reported; or the migrated program doesn't build or prints otherwise.
func TestMigrateLeftovers(t *testing.T) {
	want, got, migrated, warnings := beforeAndAfter(t, "leftovers")
	for _, re := range []string{
		`type Events = dst\.Chan\[int\]`,
		`type Pipe\[T any\] = dst\.Chan\[T\]`,
		`type Stream chan int`,
		`e := dst\.MakeChan\[int\]\(__w, 2\)`,
		`p := dst\.MakeChan\[string\]\(__w, 1\)`,
		`s := make\(Stream, 1\)`,
		`start := w\.Now\(\)`,
		`w\.Sleep\(d\)`,
		`t := w2\.Now\(\)`,
		`w\.Since\(start\)`,
		`clock\{now: w\.Now, sleep: w\.Sleep\}`,
		`intn := w\.MathRand\(\)\.Intn`,
		`dial := w\.Net\(\)\.Dial`,
		`read := os\.ReadFile`,
	} {
		if !regexp.MustCompile(re).MatchString(migrated) {
			t.Errorf("want %s in:\n%s", re, migrated)
		}
	}
	if regexp.MustCompile(`__w\.(Now|Sleep|Since)`).MatchString(migrated) {
		t.Errorf("a function taking a World got __w:\n%s", migrated)
	}
	for _, w := range []string{"named channel type Stream stays a raw channel: it has methods", "os.ReadFile used as a value", "context.WithCancel used as a value"} {
		if !strings.Contains(warnings, w) {
			t.Errorf("not reported: %q in\n%s", w, warnings)
		}
	}
	if got != want {
		t.Errorf("the migrated program prints\n%s\nthe original\n%s\nmigrated source:\n%s", got, want, migrated)
	}
}

// Verifies: [process-calls]
// Fails if: an os process identity, environment or exit call (Getpid,
// Getppid, Hostname, Getenv, LookupEnv, Setenv, Unsetenv, Clearenv,
// Environ, ExpandEnv, Exit), or one used as a value, stays os's or
// becomes something other than the World's method of the same name; or
// the migrated program prints differently (Exit's skipped defer
// included).
func TestMigrateProcess(t *testing.T) {
	want, got, migrated, _ := beforeAndAfter(t, "process")
	if !strings.Contains(want, "cleared 0") || strings.Contains(want, "deferred") {
		t.Fatalf("the original program printed %q", want)
	}
	for _, re := range []string{`__w\.Setenv\("DSTMIG_X", "1"\)`, `__w\.Getpid\(\) > 0, "ppid", __w\.Getppid\(\)`, `__w\.Hostname\(\)`,
		`__w\.Getenv\("DSTMIG_X"\)`, `__w\.LookupEnv\(`, `__w\.ExpandEnv\(`, `__w\.Unsetenv\(`, `range __w\.Environ\(\)`, `__w\.Clearenv\(\)`,
		`__w\.Exit\(3\)`, `env\{get: __w\.Getenv, lookup: __w\.LookupEnv\}`, `pid := __w\.Getpid\n`, `exit := __w\.Exit\n`} {
		if !regexp.MustCompile(re).MatchString(migrated) {
			t.Errorf("want %s in:\n%s", re, migrated)
		}
	}
	if regexp.MustCompile(`\bos\.(Getpid|Getppid|Hostname|Getenv|LookupEnv|Setenv|Unsetenv|Clearenv|Environ|ExpandEnv|Exit)\b`).MatchString(migrated) {
		t.Errorf("an os process call survived:\n%s", migrated)
	}
	if got != want {
		t.Errorf("the migrated program prints\n%s\nthe original\n%s\nmigrated source:\n%s", got, want, migrated)
	}
}

// Verifies: [added-field-nil-safe]
// Fails if: a program that uses a type as a zero value, from new, or from
// a literal with no World at hand panics, or prints otherwise, once the
// migration has given the type a World field; a method with a parameter
// named dst reads it through that instead of the package, or isn't
// reported (or one that needs no World is); or a second run, after new
// code was added to the type, reads the field bare.
func TestMigrateAddedFieldNilSafe(t *testing.T) {
	want, got, migrated, _ := beforeAndAfter(t, "zerovalue", "-world", "Group=$.w")
	if got != want || !strings.Contains(want, "ran 3") {
		t.Errorf("the migrated program prints\n%s\nthe original\n%s\nmigrated source:\n%s", got, want, migrated)
	}
	if !strings.Contains(migrated, "dst.Or(g.w).Go(") || strings.Contains(migrated, "__w") {
		t.Errorf("the methods don't read the added field through dst.Or:\n%s", migrated)
	}

	// A parameter named dst would hide the package: renamed.
	dir := t.TempDir()
	_, here, _, _ := runtime.Caller(0)
	kit := filepath.Join(filepath.Dir(here), "..", "..", "..")
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/shadow\n\ngo 1.25.0\n\nrequire github.com/prince776/go-dst-kit v0.0.0\n\nreplace github.com/prince776/go-dst-kit => "+kit+"\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "p.go"), []byte("package p\n\nimport \"time\"\n\ntype C struct{ n int }\n\nfunc (c *C) Move(dst string) { time.Sleep(1) }\n\nfunc (c *C) Nap(d time.Duration) { time.Sleep(d) }\n\nfunc (c *C) Name(dst string) string { return dst }\n"), 0o644)
	bin := filepath.Join(dir, "dstmigrate")
	cmd := exec.Command("go", "build", "-o", bin, ".")
	cmd.Dir = filepath.Dir(here)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	cmd = exec.Command(bin, "-world", "C=$.w", ".")
	cmd.Dir = dir
	report, err := cmd.CombinedOutput()
	src, _ := os.ReadFile(filepath.Join(dir, "p.go"))
	if err != nil || !strings.Contains(string(src), "Move(dest string) { dst.Or(c.w).Sleep(1) }") || !strings.Contains(string(src), "Name(dest string) string { return dest }") ||
		!strings.Contains(string(src), "dst.Or(c.w).Sleep(d)") || !strings.Contains(string(report), "renamed the variable dst to dest") {
		t.Errorf("a parameter named dst: %v\n%s\n%s", err, report, src)
	}

	// The migrated source, with a new raw call, migrated again.
	again := strings.Replace(migrated, "func (g *Group) Wait() {", "func (g *Group) Wait() {\n\ttime.Sleep(0)", 1)
	again = strings.Replace(again, "import (", "import (\n\t\"time\"", 1)
	_, _, twice, _ := migrateSource(t, "zerovalue", again, "-world", "Group=$.w")
	if !strings.Contains(twice, "dst.Or(g.w).Sleep(0)") {
		t.Errorf("a second run reads the added field bare:\n%s", twice)
	}
}

// Verifies: [marks-simulated], [counts-placeholders], [second-run-no-op]
// Fails if: a rewritten package isn't marked //dst:simulated (as a
// directive before its package clause, keeping its doc), the __w left
// for a person isn't counted with its position, or a second run on the
// wired result rewrites anything or marks the package again.
func TestMigrateMarksCountsAndIsIdempotent(t *testing.T) {
	_, here, _, _ := runtime.Caller(0)
	kit := filepath.Join(filepath.Dir(here), "..", "..", "..")
	dir := t.TempDir()
	run := func(name string, args ...string) string {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return string(out)
	}
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/marks\n\ngo 1.25.0\n\nrequire github.com/prince776/go-dst-kit v0.0.0\n\nreplace github.com/prince776/go-dst-kit => "+kit+"\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "p.go"), []byte(`// Package p naps.
package p

import "time"

type S struct{ n int }

func (s *S) Nap() { time.Sleep(time.Millisecond) }

func Loose() {
	time.Sleep(time.Millisecond)
}
`), 0o644)
	bin := filepath.Join(dir, "dstmigrate")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = filepath.Dir(here)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	first := exec.Command(bin, "-world", "S=$.w", ".")
	first.Dir = dir
	out, _ := first.CombinedOutput()
	report := string(out)
	if code := first.ProcessState.ExitCode(); code != 3 {
		t.Errorf("a result with only __w left: exit %d, want 3\n%s", code, report)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "p.go"))
	if !strings.HasPrefix(string(got), "// Package p naps.\n//dst:simulated\npackage p\n") || !strings.Contains(report, "marked p simulated") {
		t.Errorf("not marked simulated:\n%s\n%s", report, got)
	}
	if !strings.Contains(report, "1 place needs a World (__w): 23:2") || !strings.Contains(report, "1 place needs a World (__w), in 1 files") {
		t.Errorf("the placeholder isn't counted with its position:\n%s\n%s", report, got)
	}
	wired := strings.Replace(string(got), "__w", "dst.Current()", 1) //dst:ok a test wires it by hand
	os.WriteFile(filepath.Join(dir, "p.go"), []byte(wired), 0o644)
	run("go", "vet", ".")
	again := run(bin, "-world", "S=$.w", ".")
	after, _ := os.ReadFile(filepath.Join(dir, "p.go"))
	if string(after) != wired || strings.Contains(again, "rewrote") || strings.Contains(again, "marked") {
		t.Errorf("a second run changed the wired package:\n%s\n%s", again, after)
	}
}

// Verifies: [atomic-retype], [table-rewrites-tested]
// The table's sample (testdata/table: everything the substitution table
// says dstmigrate rewrites that no other test uses, and every sync/atomic
// case) migrates to exactly p.go.golden, which vets, with the report in
// report.golden: a variable or field every use of which is an atomic
// call becomes dst's typed atomic and its calls its methods; one read
// plainly, sharing a declaration with one that stays, exported, or given
// a value stays and is reported; a local given a constant zero (n :=
// int32(0), var n int64 = 0) becomes a var of dst's type, and one given
// another value, or declared by a := of several names, stays with its
// calls; sync/atomic's types become dst's.
// Fails if: the output or the report differs from its golden, or the
// output doesn't vet (a := whose calls became methods while it stayed an
// int32 doesn't: finished.Add undefined).
func TestMigrateTable(t *testing.T) {
	_, here, _, _ := runtime.Caller(0)
	kit := filepath.Join(filepath.Dir(here), "..", "..", "..")
	dir := t.TempDir()
	td := filepath.Join(filepath.Dir(here), "testdata", "table")
	src, err := os.ReadFile(filepath.Join(td, "p.go.txt"))
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/table\n\ngo 1.25.0\n\nrequire github.com/prince776/go-dst-kit v0.0.0\n\nreplace github.com/prince776/go-dst-kit => "+kit+"\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "p.go"), src, 0o644)
	bin := filepath.Join(dir, "dstmigrate")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = filepath.Dir(here)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	cmd := exec.Command(bin, "-world", "T=$.w", ".")
	cmd.Dir = dir
	report, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("dstmigrate: %v\n%s", err, report)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "p.go"))
	want, _ := os.ReadFile(filepath.Join(td, "p.go.golden"))
	if string(got) != string(want) {
		t.Errorf("the migrated sample isn't p.go.golden:\n%s", got)
	}
	wantReport, _ := os.ReadFile(filepath.Join(td, "report.golden"))
	if r := strings.ReplaceAll(string(report), dir+string(filepath.Separator), ""); r != string(wantReport) {
		t.Errorf("the report isn't report.golden:\n%s", r)
	}
	vet := exec.Command("go", "vet", ".")
	vet.Dir = dir
	if out, err := vet.CombinedOutput(); err != nil {
		t.Errorf("the migrated sample doesn't vet: %v\n%s", err, out)
	}
}

// Verifies: [migrated-lints-and-simulates]
// The whole road a user takes, on testdata/pipeline's batcher (ordinary
// Go on the standard library: goroutines, channels, select, a timer, a
// Mutex and WaitGroup, a file with fsync, a World field added by hand):
// dstlint reports its escapes; dstmigrate -world rewrites it; the result
// vets and dstlint has nothing left to report, in the package or in the
// simulated test written for it; and that test passes: a sweep under
// power losses, pauses and disk faults in which every acknowledged line
// survives and batches form, and a second sweep in which the same check
// catches the fsync left out.
// Fails if dstlint misses the unmigrated code, the migration leaves
// anything dstlint reports or the compiler refuses, or the migrated code
// doesn't run, or doesn't behave, under a simulation.
func TestPipelineMigrateLintSimulate(t *testing.T) {
	if testing.Short() {
		t.Skip("builds two tools and runs a module's tests")
	}
	_, here, _, _ := runtime.Caller(0)
	kit := filepath.Join(filepath.Dir(here), "..", "..", "..")
	dir := t.TempDir()
	pkg := filepath.Join(dir, "batcher")
	if err := os.Mkdir(pkg, 0o755); err != nil {
		t.Fatal(err)
	}
	copyIn := func(from, to string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(filepath.Dir(here), "testdata", "pipeline", from))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pkg, to), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// run gives a command's output and exit status (-1: it didn't run).
	run := func(in, name string, args ...string) (string, int) {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = in
		out, err := cmd.CombinedOutput()
		var ee *exec.ExitError
		switch {
		case err == nil:
			return string(out), 0
		case errors.As(err, &ee):
			return string(out), ee.ExitCode()
		}
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		return "", -1
	}
	must := func(in, name string, args ...string) string {
		t.Helper()
		out, code := run(in, name, args...)
		if code != 0 {
			t.Fatalf("%s %v: exit %d\n%s", name, args, code, out)
		}
		return out
	}
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/pipe\n\ngo 1.25.0\n\nrequire github.com/prince776/go-dst-kit v0.0.0\n\nreplace github.com/prince776/go-dst-kit => "+kit+"\n"), 0o644)
	copyIn("batcher.go.txt", "batcher.go")
	migrate, lint := filepath.Join(dir, "dstmigrate"), filepath.Join(dir, "dstlint")
	must(filepath.Dir(here), "go", "build", "-o", migrate, ".")
	must(filepath.Join(filepath.Dir(here), "..", "dstlint"), "go", "build", "-o", lint, ".")

	// Before: it builds, and dstlint reports what escapes the World.
	must(dir, "go", "vet", "./...")
	before, code := run(dir, lint, "./...")
	for _, want := range []string{"go statement escapes the World", "select statement escapes the World", "time.NewTimer escapes the World", "sync.Mutex escapes the World", "os.OpenFile escapes the World"} {
		if !strings.Contains(before, want) {
			t.Errorf("dstlint on the unmigrated package doesn't report %q", want)
		}
	}
	if code != 3 {
		t.Fatalf("dstlint on the unmigrated package: exit %d, want 3 (reports)\n%s", code, before)
	}

	// Migrate. Nothing is left for a person: no report from the tool
	// but what it did.
	out := must(dir, migrate, "-world", "Batcher=$.w", "./batcher")
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if !strings.HasPrefix(line, "rewrote ") && !strings.HasPrefix(line, "marked ") {
			t.Errorf("dstmigrate left something to do: %s", line)
		}
	}
	must(dir, "go", "vet", "./...")
	migrated, _ := os.ReadFile(filepath.Join(pkg, "batcher.go"))
	if after, code := run(dir, lint, "./..."); code != 0 || strings.TrimSpace(after) != "" {
		t.Fatalf("dstlint on the migrated package: exit %d\n%s\nmigrated source:\n%s", code, after, migrated)
	}

	// The simulated test written for it: clean too, and it passes (the
	// sweep, and the planted bug caught for its reason).
	copyIn("batcher_test.go.txt", "batcher_test.go")
	if after, code := run(dir, lint, "./..."); code != 0 || strings.TrimSpace(after) != "" {
		t.Fatalf("dstlint on the migrated package and its test: exit %d\n%s", code, after)
	}
	res, code := run(dir, "go", "test", "-count=1", "-v", "./batcher")
	if code != 0 || !strings.Contains(res, "--- PASS: TestBatcher") || !strings.Contains(res, "--- PASS: TestSkipSyncIsCaught") {
		t.Fatalf("the migrated package's simulated tests: exit %d\n%s\nmigrated source:\n%s", code, res, migrated)
	}
}

// Verifies: [world-from-context]
// Fails if: a function with a context.Context parameter and no World in
// reach (in either package) does not get w := dst.FromContext(ctx) once
// at its top and use it for its World operations (w.Sleep, w.Go, the
// select with dst.Select, the os file calls), or gets it twice; or the
// run adds a World parameter anywhere; or a second run changes
// anything; or the result does not vet; or a function without a
// context parameter gets the line.
func TestMigrateWorldCtx(t *testing.T) {
	_, here, _, _ := runtime.Caller(0)
	kit := filepath.Join(filepath.Dir(here), "..", "..", "..")
	dir := t.TempDir()
	run := func(name string, args ...string) string {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return string(out)
	}
	copy := func(dst, src string) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(filepath.Dir(here), "testdata", "worldctx", src))
		if err != nil {
			t.Fatal(err)
		}
		os.MkdirAll(filepath.Join(dir, filepath.Dir(dst)), 0o755)
		os.WriteFile(filepath.Join(dir, dst), b, 0o644)
	}
	copy("cli/cli.go", "p.go.txt")
	copy("store/store.go", "store/store.go.txt")
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/worldctx\n\ngo 1.25.0\n\nrequire github.com/prince776/go-dst-kit v0.0.0\n\nreplace github.com/prince776/go-dst-kit => "+kit+"\n"), 0o644)
	bin := filepath.Join(dir, "dstmigrate")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = filepath.Dir(here)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	report := run(bin, "-world-ctx", "./...")
	cli, _ := os.ReadFile(filepath.Join(dir, "cli", "cli.go"))
	store, _ := os.ReadFile(filepath.Join(dir, "store", "store.go"))
	both := string(cli) + string(store)
	// Every ctx-first function takes its World from the context, once.
	for _, fn := range []string{"Run", "process", "watch", "Put", "flush"} {
		if !strings.Contains(both, "func "+fn+"(") {
			t.Errorf("%s not found:\n%s", fn, both)
		}
	}
	if n := strings.Count(both, "w := dst.FromContext(ctx)"); n != 5 {
		t.Errorf("%d FromContext insertions, want 5:\n%s", n, both)
	}
	wants := []string{"dst.ReadFile(w.FS(), args[0])",
		"w.Go(func() { watch(ctx, done) })",
		"w.Sleep(time.Millisecond)",
		"store.Put(ctx, len(data))",
		"dst.WriteFile(w.FS(), filepath.Join",
		"dst.OnDone(ctx, func() { sel1 = 1 })",
		"dst.OnRecv(w.After(time.Millisecond), func(_ time.Time, _ bool) { sel1 = 2 })"}
	for _, want := range wants {
		if !strings.Contains(both, want) {
			t.Errorf("missing %q in:\n%s", want, both)
		}
	}
	if strings.Contains(both, "__w") || strings.Contains(both, "w *dst.World,") {
		t.Errorf("a placeholder or a new World parameter survived:\n%s", both)
	}
	if strings.Contains(report, "needs a World") {
		t.Errorf("the run reports unwired places:\n%s", report)
	}
	run("go", "vet", "./...")
	// A second run changes nothing.
	again := run(bin, "-world-ctx", "./...")
	cli2, _ := os.ReadFile(filepath.Join(dir, "cli", "cli.go"))
	store2, _ := os.ReadFile(filepath.Join(dir, "store", "store.go"))
	if string(cli2) != string(cli) || string(store2) != string(store) {
		t.Errorf("a second run changed the packages:\n%s\n%s", cli2, store2)
	}
	if strings.Contains(again, "rewrote") {
		t.Errorf("a second run rewrote files:\n%s", again)
	}
	t.Logf("\n%s\n%s", cli, store)
}

// Verifies: [world-from-context]
// A function with no context parameter beside ctx-first ones keeps the
// placeholder and is reported, instead of crashing the run.
func TestMigrateWorldCtxNoContext(t *testing.T) {
	_, here, _, _ := runtime.Caller(0)
	kit := filepath.Join(filepath.Dir(here), "..", "..", "..")
	dir := t.TempDir()
	src, err := os.ReadFile(filepath.Join(filepath.Dir(here), "testdata", "worldctx", "noctx.go.txt"))
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(dir, "pool"), 0o755)
	os.WriteFile(filepath.Join(dir, "pool", "pool.go"), src, 0o644)
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/noctx\n\ngo 1.25.0\n\nrequire github.com/prince776/go-dst-kit v0.0.0\n\nreplace github.com/prince776/go-dst-kit => "+kit+"\n"), 0o644)
	bin := filepath.Join(dir, "dstmigrate")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = filepath.Dir(here)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	cmd := exec.Command(bin, "-world-ctx", "./...")
	cmd.Dir = dir
	out, _ := cmd.CombinedOutput()
	if strings.Contains(string(out), "panic") || strings.Contains(string(out), "bad generated expression") {
		t.Fatalf("dstmigrate crashed:\n%s", out)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "pool", "pool.go"))
	if !strings.Contains(string(got), "__w") {
		t.Errorf("NewPool's placeholder is gone:\n%s", got)
	}
	if !strings.Contains(string(got), "w := dst.FromContext(ctx)") {
		t.Errorf("Get didn't take its World from the context:\n%s", got)
	}
	if !strings.Contains(string(out), "places need a World (__w)") {
		t.Errorf("the report doesn't list NewPool's placeholders:\n%s", out)
	}
}

// Verifies: [checks-output], [ignored-files-reported]
// The files left out are never the host's (windows, freebsd, plan9, a
// custom tag), so the test means the same on every host it runs on.
// Fails if: a file this platform's build leaves out goes unnamed, by its
// name's GOOS suffix or its build line; the rewritten code breaking it (a
// receive from a channel now a dst.Chan) on those systems or under a custom
// tag isn't reported with its place and platform; the run exits 0 then; -n
// says nothing of it; a file that didn't compile before is blamed on the
// migration; or a result that compiles everywhere exits non-zero.
func TestMigrateChecksOutput(t *testing.T) {
	_, here, _, _ := runtime.Caller(0)
	kit := filepath.Join(filepath.Dir(here), "..", "..", "..")
	bin := filepath.Join(t.TempDir(), "dstmigrate")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = filepath.Dir(here)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	// migrate runs the tool on a module of files, returning its report
	// and exit status.
	migrate := func(files map[string]string, args ...string) (string, int) {
		t.Helper()
		dir := t.TempDir()
		files["go.mod"] = "module example.com/chk\n\ngo 1.25.0\n\nrequire github.com/prince776/go-dst-kit v0.0.0\n\nreplace github.com/prince776/go-dst-kit => " + kit + "\n"
		for name, src := range files {
			os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644)
		}
		cmd := exec.Command(bin, append(args, ".")...)
		cmd.Dir = dir
		out, _ := cmd.CombinedOutput()
		return string(out), cmd.ProcessState.ExitCode()
	}
	const shared = "package p\n\nimport \"github.com/prince776/go-dst-kit/dst\"\n\ntype S struct {\n\tw  *dst.World\n\tev chan int\n}\n\nfunc (s *S) Put() { s.ev <- 1 }\n"
	const get = "package p\n\nfunc (s *S) Get() int { return <-s.ev }\n"
	broken := func() map[string]string {
		return map[string]string{
			"a.go":         shared,
			"b_windows.go": get,
			"c.go":         "//go:build freebsd\n\n" + get,
			"d.go":         "//go:build integration && !windows && !freebsd && !plan9\n\n" + get,
			"f_plan9.go":   "package p\n\nvar _ int = \"already broken\"\n",
			"gen.go":       "//go:build ignore\n\npackage main\n",
		}
	}
	for _, dry := range []bool{false, true} {
		args := []string{"-world", "S=$.w"}
		if dry {
			args = append(args, "-n")
		}
		report, code := migrate(broken(), args...)
		if code != 1 {
			t.Errorf("dry run %v: exit %d, want 1\n%s", dry, code, report)
		}
		for _, want := range []string{
			"does NOT compile",
			`b_windows\.go:3:\d+: invalid operation: cannot receive from non-channel.*\[windows/`,
			`c\.go:5:\d+: invalid operation.*\[freebsd/`,
			`d\.go:5:\d+: invalid operation.*-tags=integration\]`,
			`b_windows\.go: NOT migrated`, `c\.go: NOT migrated`, `d\.go: NOT migrated`, `f_plan9\.go: NOT migrated`, `gen\.go: NOT migrated`,
			`did not compile for plan9/\S+ before the migration either`,
		} {
			if !regexp.MustCompile(want).MatchString(report) {
				t.Errorf("dry run %v: want %q in:\n%s", dry, want, report)
			}
		}
		if strings.Contains(report, "already broken [") {
			t.Errorf("an error that was there before is blamed on the migration:\n%s", report)
		}
	}
	report, _ := migrate(map[string]string{"a.go": shared, "a_test.go": "package p\n\nfunc use(s *S) { <-s.ev }\n"}, "-world", "S=$.w")
	if !strings.Contains(report, "-tests rewrites them") || !strings.Contains(report, "a_test.go:3:") {
		t.Errorf("a test file the migration breaks:\n%s", report)
	}
	if report, code := migrate(map[string]string{"a.go": shared}, "-world", "S=$.w"); code != 0 || strings.Contains(report, "NOT") {
		t.Errorf("a result that compiles: exit %d\n%s", code, report)
	}
}

// Verifies: [renamed-imports], [added-field-nil-safe],
// [names-dont-collide], [raw-with-its-select]
// The program builds after migration (the tool's own check passes: exit
// 0) and prints what it did: selects receiving values of types imported
// under other names, two packages of one name, and a type the file
// doesn't import; variables and parameters named dst, and a type switch's;
// a select sending on a named channel type with methods, beside another
// channel; -world-param naming Open, which os.Open and dst.Open share,
// and a function that declares w already.
// Fails if any of those leaves code that doesn't build (undefined: msg,
// dst.Open undefined, cannot send to non-channel, too many arguments), the
// shared channel isn't kept raw with the reason, or the output changes.
func TestMigrateNames(t *testing.T) {
	_, here, _, _ := runtime.Caller(0)
	kit := filepath.Join(filepath.Dir(here), "..", "..", "..")
	dir := t.TempDir()
	for _, f := range []string{"p.go", "urls.go"} {
		src, err := os.ReadFile(filepath.Join(filepath.Dir(here), "testdata", "names", f+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, f), src, 0o644)
	}
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/names\n\ngo 1.25.0\n\nrequire github.com/prince776/go-dst-kit v0.0.0\n\nreplace github.com/prince776/go-dst-kit => "+kit+"\n"), 0o644)
	run := func(name string, args ...string) string {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			p, _ := os.ReadFile(filepath.Join(dir, "p.go"))
			t.Fatalf("%s %v: %v\n%s\n%s", name, args, err, out, p)
		}
		return string(out)
	}
	want := run("go", "run", ".")
	bin := filepath.Join(dir, "dstmigrate")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = filepath.Dir(here)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	report := run(bin, "-world-param", "Open,render", ".")
	if got := run("go", "run", "."); got != want {
		t.Errorf("the migrated program prints\n%s\nthe original\n%s", got, want)
	}
	p, _ := os.ReadFile(filepath.Join(dir, "p.go"))
	for _, re := range []string{`var sel\d+v1 \*htmpl\.Template`, `var sel\d+v2 \*ttmpl\.Template`, `\*url\.URL`, `func copyTo\(dest io\.Writer`,
		`dst\.Open\(w\.FS\(\), name\)`, `Open\(__w, "does-not-exist"\)`, `render\(&b, compress`, `tasks\s+chan func\(\)`, `p\.tasks = make\(chan func\(\)\)`,
		`case p\.limiter <- struct\{\}\{\}:`, `results\s+dst\.Chan\[int\]`} {
		if !regexp.MustCompile(re).Match(p) {
			t.Errorf("want %s in:\n%s", re, p)
		}
	}
	for _, w := range []string{
		"p.tasks stays a raw channel: it is in a select that sends on p.limiter, whose type limiter stays a raw channel: it has methods",
		"this select stays a select statement: it sends on p.limiter",
		"time.After stays the real clock's",
		"render already declares w",
		"renamed the variable dst to dest",
	} {
		if !strings.Contains(report, w) {
			t.Errorf("want %q reported:\n%s", w, report)
		}
	}
}

// Verifies: [reports-no-world-form]
// Fails if: tls.Dial, sql.Open, os.Stdin, (*template.Template).ParseFiles
// or os.StartProcess is kept without a word.
func TestMigrateReportsNoWorldForm(t *testing.T) {
	_, stderr := migrateSample(t, "noworld", "")
	for _, want := range []string{"tls.Dial has no rewrite", "sql.Open has no rewrite", "os.Stdin has no rewrite",
		"template.Template.ParseFiles has no rewrite", "os.StartProcess has no World equivalent"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("want %q reported:\n%s", want, stderr)
		}
	}
}

// Verifies: [takes-chan-params], [world-field-methods],
// [warns-exported-channels], [keeps-select-comment], [foreign-by-type]
// Fails if: a channel handed to log.Println or list.PushBack stays raw, or
// one handed to signal.Notify doesn't; a -world-field type's method gets
// __w; an exported result, field or Done method retyped goes unreported,
// or an unexported one is reported; the comment before a select's first
// case is lost; or a package-level time.Now becomes __w.Now without the
// reason.
func TestMigrateSmall(t *testing.T) {
	_, stderr, got := migrateSmall(t)
	for _, re := range []string{`c := dst\.MakeChan\[int\]`, `sig := make\(chan os\.Signal, 1\)`, `func \(l \*Logger\) Nap\(\) \{\s+dst\.Or\(l\.World\)\.Sleep`,
		`(?s)// why: the fast path.*dst\.Select\(`} {
		if !regexp.MustCompile(re).MatchString(got) {
			t.Errorf("want %s in:\n%s", re, got)
		}
	}
	for _, w := range []string{"exported Events: its <-chan int becomes a dst.Chan, losing its direction", "exported field Logger.Done: its chan struct{}",
		"the package-level variable now needs a World, and no flag can give one"} {
		if !strings.Contains(stderr, w) {
			t.Errorf("want %q reported:\n%s", w, stderr)
		}
	}
	if strings.Contains(stderr, "exported field Logger.in") || strings.Contains(stderr, "handed to log.Println") || strings.Contains(stderr, "handed to list.") {
		t.Errorf("reported:\n%s", stderr)
	}
}

// migrateSmall migrates testdata/small with -world-field Logger.World and
// returns the exit status, stderr and source. Its package-level
// time.Now is left as __w, so it exits 3.
func migrateSmall(t *testing.T) (int, string, string) {
	t.Helper()
	_, here, _, _ := runtime.Caller(0)
	kit := filepath.Join(filepath.Dir(here), "..", "..", "..")
	dir := t.TempDir()
	src, err := os.ReadFile(filepath.Join(filepath.Dir(here), "testdata", "small", "p.go.txt"))
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/small\n\ngo 1.25.0\n\nrequire github.com/prince776/go-dst-kit v0.0.0\n\nreplace github.com/prince776/go-dst-kit => "+kit+"\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "p.go"), src, 0o644)
	bin := filepath.Join(dir, "dstmigrate")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = filepath.Dir(here)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	cmd := exec.Command(bin, "-world-field", "Logger.World", ".")
	cmd.Dir = dir
	var stderr strings.Builder
	cmd.Stderr = &stderr
	cmd.Run()
	got, _ := os.ReadFile(filepath.Join(dir, "p.go"))
	if code := cmd.ProcessState.ExitCode(); code != 3 {
		t.Errorf("exit %d, want 3 (the package-level __w)\n%s", code, stderr.String())
	}
	return cmd.ProcessState.ExitCode(), stderr.String(), string(got)
}

// Verifies: [done-into-retyped]
// A context's Done() returned, assigned, put in a literal, sent, appended
// or passed where the channel is retyped builds and runs as before.
// Fails if any of those keeps the raw channel (cannot use ctx.Done()), or a
// variable holding only a context's Done is retyped.
func TestMigrateContextDone(t *testing.T) {
	want, got, migrated, _ := beforeAndAfter(t, "done")
	if got != want || want != "ok\n" {
		t.Errorf("the migrated program prints %q, the original %q\n%s", got, want, migrated)
	}
	for _, re := range []string{`return dst\.Done\(s\.ctx\)`, `done: dst\.Done\(ctx\)`, `var stop <-chan struct\{\} = ctx\.Done\(\)`, `stop2 := ctx\.Done\(\)`} {
		if !regexp.MustCompile(re).MatchString(migrated) {
			t.Errorf("want %s in:\n%s", re, migrated)
		}
	}
}

// Verifies: [outside-chan-types]
// Send, receive, range, close, len, cap, select and nil on a channel type
// another module declares by name (dot-imported) stay raw, are reported,
// and the program builds and prints what it did.
// Fails if any is rewritten to a dst.Chan's (done.Send undefined), or
// nothing names it.
func TestMigrateOutsideChanType(t *testing.T) {
	_, here, _, _ := runtime.Caller(0)
	kit := filepath.Join(filepath.Dir(here), "..", "..", "..")
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "ext"), 0o755)
	for _, f := range []string{"p.go", "ext/e.go"} {
		src, err := os.ReadFile(filepath.Join(filepath.Dir(here), "testdata", "outside", f+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, f), src, 0o644)
	}
	os.WriteFile(filepath.Join(dir, "ext", "go.mod"), []byte("module example.com/outside/ext\n\ngo 1.25.0\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/outside\n\ngo 1.25.0\n\nrequire (\n\texample.com/outside/ext v0.0.0\n\tgithub.com/prince776/go-dst-kit v0.0.0\n)\n\nreplace (\n\texample.com/outside/ext => ./ext\n\tgithub.com/prince776/go-dst-kit => "+kit+"\n)\n"), 0o644)
	run := func(name string, args ...string) string {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return string(out)
	}
	want := run("go", "run", ".")
	bin := filepath.Join(dir, "dstmigrate")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = filepath.Dir(here)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	report := run(bin, ".")
	if got := run("go", "run", "."); got != want {
		t.Errorf("the migrated program prints\n%s\nthe original\n%s", got, want)
	}
	for _, w := range []string{"done is a ext.Done, a channel type example.com/outside/ext declares", "b is a ext.Both",
		"this select stays a select statement: it sends on done"} {
		if !strings.Contains(report, w) {
			t.Errorf("want %q reported:\n%s", w, report)
		}
	}
}

// Verifies: [cgo-unchecked]
// Fails if: the C compiler's own output, which only some hosts give, is
// kept as an error of the package beside its "NOT checked"; or an error of
// the package's Go code, or of what it imports, is dropped with it.
func TestWithoutCgoKeepsOtherErrors(t *testing.T) {
	own := []packages.Error{
		{Kind: packages.TypeError, Msg: "undefined: x"},
		{Kind: packages.ListError, Msg: "import cycle not allowed"},
	}
	got := withoutCgo(append([]packages.Error{
		{Kind: packages.ListError, Msg: "# example.com/cg/cmd\ncmd/main.go:5:3: error: #error no C for this platform"},
		{Kind: packages.TypeError, Msg: noCgo},
	}, own...))
	if !slices.Equal(got, own) {
		t.Errorf("left %v, want %v", got, own)
	}
}

// Verifies: [cgo-unchecked]
// Fails if: a cgo package that cgo couldn't run on (it imports a package
// the migration left broken, or there is no C compiler for the platform)
// is reported as an error the migration made ("could not import C"), or as
// broken before, or goes unmentioned; or a result that otherwise compiles
// exits non-zero for it.
func TestMigrateCgoUnchecked(t *testing.T) {
	out, err := exec.Command("go", "env", "CGO_ENABLED").Output()
	if err != nil || strings.TrimSpace(string(out)) != "1" {
		t.Skip("no cgo here")
	}
	_, here, _, _ := runtime.Caller(0)
	kit := filepath.Join(filepath.Dir(here), "..", "..", "..")
	bin := filepath.Join(t.TempDir(), "dstmigrate")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = filepath.Dir(here)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	migrate := func(lib map[string]string) (string, int) {
		t.Helper()
		dir := t.TempDir()
		files := map[string]string{
			"go.mod": "module example.com/cg\n\ngo 1.25.0\n\nrequire github.com/prince776/go-dst-kit v0.0.0\n\nreplace github.com/prince776/go-dst-kit => " + kit + "\n",
			// No C compiles for plan9, whatever the host's compiler can do.
			"cmd/main.go": "package main\n\n// #cgo plan9 CFLAGS: -DNO_C_HERE\n// #ifdef NO_C_HERE\n// #error no C for this platform\n// #endif\n// #include <stdlib.h>\nimport \"C\"\n\nimport \"example.com/cg/lib\"\n\nfunc main() {\n\tC.free(C.malloc(1))\n\tlib.New(nil).Nap()\n}\n",
		}
		for name, src := range lib {
			files["lib/"+name] = src
		}
		for name, src := range files {
			os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0o755)
			os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644)
		}
		cmd := exec.Command(bin, "-world", "S=$.w", "./lib")
		cmd.Dir = dir
		out, _ := cmd.CombinedOutput()
		return string(out), cmd.ProcessState.ExitCode()
	}
	const s = "package lib\n\nimport (\n\t\"time\"\n\n\t\"github.com/prince776/go-dst-kit/dst\"\n)\n\ntype S struct{ w *dst.World }\n\nfunc New(w *dst.World) *S { return &S{w: w} }\n\nfunc (s *S) Nap() { time.Sleep(1) }\n"

	// Compiles: only plan9's cgo, which there is none of, can't be checked.
	report, code := migrate(map[string]string{"s.go": s, "a_plan9.go": "package lib\n"})
	if code != 0 || !strings.Contains(report, "NOT checked: example.com/cg/cmd uses cgo") {
		t.Errorf("exit %d, want 0 and cmd named as unchecked:\n%s", code, report)
	}
	for _, bad := range []string{"could not import C", "before the migration", "does NOT compile"} {
		if strings.Contains(report, bad) {
			t.Errorf("%q reported:\n%s", bad, report)
		}
	}
	// lib is left broken (a positional literal of a type that gets a
	// field): cgo can't run on cmd, which imports it.
	report, code = migrate(map[string]string{"s.go": "package lib\n\nimport \"time\"\n\ntype S struct{ n int }\n\nfunc New(any) *S { return &S{1} }\n\nfunc (s *S) Nap() { time.Sleep(1) }\n"})
	if code != 1 || !strings.Contains(report, "NOT checked: example.com/cg/cmd uses cgo") || strings.Contains(report, "could not import C") {
		t.Errorf("exit %d, want 1, cmd unchecked and no error of its own:\n%s", code, report)
	}
}

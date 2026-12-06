---
name: migrate-package
description: Move one Go package onto a go-dst-kit World - dstmigrate for the mechanical rewrite, review of what it couldn't do, dstlint until clean or every excuse is written down, the escapes it can't see, and a check that production behaviour didn't change.
---

# Migrate one package

This skill is for a package's first move onto a World. Code already on
the kit that needs to go from v0.2.x to v0.3.0 is an upgrade instead:
the site page `guides/upgrading` gives the order and the renames.

Everything in the package that waits or is nondeterministic (goroutines,
channels, select, time, locks someone waits on, files, the network,
randomness) moves onto a `*dst.World`; its logic stays. In production the
World is an exact passthrough to std, so behaviour must not change.
Pages named below are under `$KIT/site/`, where
`KIT=$(go list -m -f '{{.Dir}}' github.com/prince776/go-dst-kit)`.
Install the tools once:
`go install github.com/prince776/go-dst-kit/dstlint/cmd/dstmigrate@latest` and
`go install github.com/prince776/go-dst-kit/dstlint/cmd/dstlint@latest`.
They live in the kit's separate `dstlint` module and need Go 1.26 or
later. `@latest` installs the newest tag; to match a local checkout or
an untagged or `replace`d kit, install from the kit's directory instead:
`(cd "$KIT/dstlint" && GOTOOLCHAIN=auto go install ./cmd/dstlint ./cmd/dstmigrate)`.
The tools must be built with a Go at least as new as the module they
run on: if your module's `go` line is newer than the `go` on your PATH
(say the project is on go1.27.4), build them with the project's
toolchain, `GOTOOLCHAIN=go1.27.4 go install github.com/prince776/go-dst-kit/dstlint/cmd/dstmigrate@latest`
(same for cmd/dstlint). A tool older than the module fails the run
("go.mod requires go >= ...") and says so; a tool that loaded nothing
exits non-zero instead of changing nothing.

Two `go.mod` surprises before you start:
- `go mod tidy` run before the migration removes the kit's require:
  nothing imports the kit yet. Run dstmigrate first (its rewrite imports
  `dst`), then `go mod tidy`; or `go get github.com/prince776/go-dst-kit`
  again after tidying.
- Requiring the kit raises your module's `go` line to the kit's (1.25)
  if it was older: a library's users then need that Go release too. Say
  so in the change.

1. **Start green.** The package's existing tests pass, and the working
   tree is committed, so the rewrite is one reviewable diff.

2. **Decide where the World lives.** Pass it like a logger: into
   constructors, kept in a field. For each type that holds state, name
   the field: `-world 'Server=$.w'` (`$` is the receiver; the field is
   added if missing). A library whose signatures can't change gets a
   field in its options instead: `-world-field 'Config.World'`, read
   with `dst.Or(conf.World)` once, in the constructor. Owner-less
   helpers get the World as a first parameter: `-world-param 'helper'`.
   A package that is free functions handed a `context.Context` first
   (most command-line tools) keeps its signatures: `-world-ctx` inserts
   `w := dst.FromContext(ctx)` once at the top of each such function.
   See `guides/migrating` on code that passes a context everywhere.
   Never write `if w == nil { w = realworld.Default() }`: in a
   simulation that silently runs the real World.

3. **Run dstmigrate**, first with `-n` to print instead of writing:
   `dstmigrate -world 'Server=$.w' -n ./pkg`. Then for real, adding
   `-tests` to rewrite the package's tests too, with `-test-world
   'realworld.Default()'` (they usually run on the real World; the
   expression is written at every use, so keep it short). Add
   `-real-fs '*_test.go'` when the tests use files only to set up and
   clean up, and `-real-fs 'tools.go'` for files that must stay real
   (operator tools). dstlint doesn't check test files that import
   `realworld` without `dsttest`: they are the real-World tests. Don't
   run `go mod tidy` between adding the kit's require and the
   migration: until a file imports the kit, tidy drops the require.
   Tidy after.

4. **Review what it couldn't do.** Its summary lists each by line:
   - `__w` where no World was at hand: it won't compile until you pass
     one. Don't paper over it with `dst.Current()`; thread a World.
   - Literals of a type that gained a World field, positional or with no
     World at hand: set the field by hand.
   - Channels another package hands out (`ctx.Done()`, a library's
     `<-chan`) stay raw; a select on one receives through
     `dst.RecvOnly`, which a simulated World can't wait on. Fake the
     library in a simulation.
   - `runtime.Gosched` became `w.Yield()` (right for a spin waiting on
     another goroutine). A loop that makes its own progress wants
     `w.Gosched()`: name it with `-gosched`.
   - Dot imports of std packages it rewrites aren't rewritten.
   - `filepath.EvalSymlinks`, `os.TempDir`, `os.UserHomeDir`,
     `os.Executable`, `os.Chdir`: kept, each reported with its remedy.
     A simulated disk's names are relative to its root: a path built
     from the test process's directory fails in every seed with "path
     escapes from parent". dstmigrate rewrites `os.Getwd` and
     `filepath.Abs` to `dst.Getwd(w.FS())` and `dst.Abs(w.FS(), p)`.
   - "F reads opts.World only when opts isn't nil": `-world-field`
     couldn't see that the config pointer is non-nil before the World's
     first use, so it guarded the read (a nil config gets the World the
     code runs on). Check that's what a nil config should mean.
   - "x stays a plain integer under sync/atomic calls": the variable
     and its calls stay as they were; dstlint's `[atomic]` reports them.
     Retype it to `dst.Int64` (etc.) by hand if the reason allows.
   - Every regeneration with a newer dstmigrate may renumber seeds.

5. **Lint until clean.** `dstlint ./pkg` (`-scope` says which packages
   it checked and why). Each report names its rule in brackets. Fix it,
   or excuse one line with a reason: `//dst:ok rule: why`. A reason is
   for the reader: "guards a cache no goroutine waits on", not "ok".
   What it reports, and the fix:
   - `[escape]`: a std call with a World substitute.
   - `[context-watcher]`: a `go` statement waiting on a context, like a
     database driver's cancel watcher: use `dst.AfterDone`.
   - `[real-clock]`: a library method that reads the real clock
     (`x/time/rate`): use `integration/x/rate` or the `...At(w.Now())` form.
   - `[root-context]`: a `context.Background()`/`TODO()` where the context
     the code was given (or a World) is in reach: derive it, or
     `dst.WithWorld(context.Background(), w)`.
   - `[from-context]`: a `dst.FromContext` where a World is already in
     reach: use that World.
   - `[global-primitive]`, `[global-mutable]`: package-level locks and
     state, shared by every simulated process and kept across restarts:
     move them into an instance.
   - `[pooled-world-value]`, `[atomic]`, `[exit]`, `[iter-pull]`,
     `[gc-timing]`, `[process-state]`, `[map-order]`, `[hidden-order]`:
     the remedies are in site page `guides/escapes`, "Remedies dstlint
     points to".

6. **Know what it can't see.** A short real wait (a 10ms `time.Sleep`) in
   a library; a Done channel captured before a `go`; a goroutine with its
   own profiler labels; anything a dependency does inside. Libraries that
   start goroutines or do I/O need an adapter
   (`integration/dsthttp`, `integration/dstgrpc`, `integration/x/...`) or
   a fake (skill `fake-service`). The runner catches some at run time:
   blocking outside the World warns (fails with `-dst.strict`), and runs
   that differ fail the determinism check.

7. **Check production didn't change.** Run the package's existing tests,
   unchanged, on the real World: `go test ./pkg`. A failure is a
   migration bug. Then `go test -race ./pkg` for the races a simulation
   can't see. Don't add logic to the real World's path.

8. **Commit**, and move to the next package. Simulated code may call
   unmigrated code that neither blocks nor does I/O, so the migration can
   merge as it goes.

## Read when

- Upgrading code already on the kit from v0.2.x: `$KIT/site/guides/upgrading.md` (/guides/upgrading)
- Levels of difficulty, threading the World, libraries: `$KIT/site/guides/migrating.md` (/guides/migrating)
- Every substitution and its notes: `$KIT/site/reference/substitutions.md` (/reference/substitutions)
- dstmigrate's flags and rewrites, dstlint's rules: `$KIT/site/reference/tools.md` (/reference/tools#dstmigrate)
- Escapes, warnings, remedies: `$KIT/site/guides/escapes.md` (/guides/escapes)
- What is and isn't simulated: `$KIT/site/reference/compatibility.md` (/reference/compatibility#fidelity-how-close-the-simulation-is-to-the-real-thing)
- A real adoption step by step: `$KIT/site/case-studies/yamux.md` (/case-studies/yamux)

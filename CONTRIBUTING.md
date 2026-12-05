# Contributing

## The test loop

Three tiers, each a step up from the last. The repository's tools are a
Go module of their own, `tools/`; install the ones you run by hand once,
and again when they change:

    (cd tools && go install ./cmd/...)    # testfast, checklaws, ... into $(go env GOPATH)/bin

1. **After every edit**, run `testfast`. It tests the packages
   your change touches, without `-race` and with `-short` (the reduced
   forms, below): those with a changed file (since the merge base with
   `origin/main`, uncommitted changes included) and every package of the
   same module that depends on one, tests included. A change in `dst/`,
   `dsttest/` or `internal/sched/` takes 41 to 49 seconds on a loaded
   8-core Mac (73 to 80 with `--full`). Pass `-- -run X` for one test,
   and `--list` to see the packages.
2. **Before pushing**, run `testfast --race`: the same packages
   under the race detector.
3. **The hand-in check is the branch's CI run.** Push the branch; CI runs
   on every push (about 5 minutes once its caches are warm). The CI run is
   what a change merges on. You don't need to run the full gate on your
   machine first.

`tools/ci-gate.sh` runs CI's jobs locally, one lane per job. Use it when
you want a job's exact steps before pushing, or when CI can't be reached:

    tools/ci-gate.sh                  every lane but the nightly ones (about 25 minutes)
    tools/ci-gate.sh library docs     some lanes
    tools/ci-gate.sh --check          every ci.yml job has a lane

When you add or rename a job in `.github/workflows/ci.yml`, give it a
lane. The docs job runs `--check` and fails on a job without one.

## What CI runs

- **Push and pull request:**
  - The core module runs without `-race` on Go 1.25.x (every test, full).
  - It runs with `-race -short` on the latest Go.
  - The other modules run with `-race` (integration/dstgrpc, integration/x, dstlint).
  - The examples run without it, except `escapes` and `workerpool`.
- **Nightly**, and by hand from the Actions tab (Run workflow):
  - The core module runs on macOS arm64, without `-race`, on the latest Go. It is not on push because GitHub's macOS runners are often unavailable; on a Mac, `tools/ci-gate.sh macos` runs the same lane.
  - every core test in full under `-race`;
  - every example under `-race`;
  - the long example sweeps from random seeds.

  A failed nightly lists its failures and replay lines in the job's
  summary.

## -short

Under `-short`, the slow law tests run a reduced form: fewer seeds,
sequences or roots. Each reduced form still fails on the law's hand-break.
Hand-break the law to check: the `-short` form must fail as the full one
does. If no reduced form can fail, the test stays full under `-short`.

The full forms run on every push without `-race`, and nightly with it. To
give a test a `-short` form, use the package's `shortOr(short, full)` and
record the hand-break in the commit.

## Laws and tests

Each law in a package's documentation has a test marked `// Verifies:
[law]` with a `// Fails if:` line. `checklaws` (from `tools/`) checks
this bookkeeping, and CI runs it.

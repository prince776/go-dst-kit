# Using go-dst-kit with Bazel

go-dst-kit runs under Bazel's `go_test` (rules_go) like any Go test.
This guide covers what is different: the lint, planted-bug switches,
test shards, the test timeout, and where failure bundles go. It cites
the contract each setting follows: Bazel's
[test encyclopedia](https://bazel.build/reference/test-encyclopedia),
rules_go's [nogo](https://github.com/bazel-contrib/rules_go/blob/master/go/nogo.rst)
and [bzlmod](https://github.com/bazel-contrib/rules_go/blob/master/docs/go/core/bzlmod.md)
pages, and Gazelle's
[reference](https://github.com/bazel-contrib/bazel-gazelle/blob/master/gazelle-reference.md).

## dstlint as a nogo analyzer

`dstlint` is a module of its own (`github.com/prince776/go-dst-kit/dstlint`).
Its package exports `dstlint.Analyzer`, a single `*analysis.Analyzer`
named `dstlint`, which is what nogo wants: "a Go package that declares a
variable named `Analyzer`". `cmd/dstlint` is only a `main` around it and
is not involved.

With Bzlmod, declare the module and register nogo:

```python
# MODULE.bazel
go_deps = use_extension("@gazelle//:extensions.bzl", "go_deps")
go_deps.from_file(go_mod = "//:go.mod")
use_repo(
    go_deps,
    "com_github_prince776_go_dst_kit_dstlint",
)

go_sdk = use_extension("@rules_go//go:extensions.bzl", "go_sdk")
go_sdk.nogo(
    nogo = "//:nogo",
    includes = ["//:__subpackages__"],
    excludes = ["//third_party:__subpackages__"],
)
```

```python
# BUILD.bazel
load("@rules_go//go:def.bzl", "nogo")

nogo(
    name = "nogo",
    config = "nogo_config.json",
    visibility = ["//visibility:public"],
    deps = ["@com_github_prince776_go_dst_kit_dstlint//:dstlint"],
)
```

The target is named after the package (`:dstlint`); if your Gazelle uses
`go_naming_convention go_default_library`, it is `:go_default_library`.
With a `WORKSPACE`, put the same label in `go_register_nogo(nogo =
"@//:nogo")`.

nogo runs every analyzer on every package. dstlint decides for itself
which packages are simulated code (a non-test file imports `dst`, or says
`//dst:simulated`) and reports nothing in the others, so listing it
costs nothing in a package that has no simulation. A finding fails the
build, as every nogo finding does.

### Choosing rules and files

dstlint is one analyzer with a dozen rules, reported with a bracketed
tag (`[map-order]`). nogo's `analyzer_flags` pass flags to it, and
dstlint has `-disable` and `-only` (a comma-separated list of rules), so
a rule can be turned off without changing code:

```json
{
  "dstlint": {
    "analyzer_flags": { "disable": "map-order" },
    "exclude_files": { "/generated/": "generated code" }
  }
}
```

nogo "exits with an error upon receiving flags not recognized by the
analyzer", so a mistyped rule name fails loudly. To excuse one line, use
`//dst:ok` and a reason, as everywhere else.

### Which x/tools

nogo analyzers are compiled against the `golang.org/x/tools` in your
`go.mod`. `dstlint` requires v0.51.0 (with `go 1.26.0`), the oldest
version its tests pass against; your own `go.mod` may be newer. What the
analyzer package uses is `go/analysis` and `go/types/typeutil`. Its
tests, and those of `dstmigrate`, pass against v0.51.0. The Go 1.27
tool runs (the `dstlint` command on a newer Go) want a newer x/tools, so
build the command with `go install` against your own `go.mod`'s version.

## Planted-bug switches (`dst/dstbugs`)

`dstbugs.Bug` and `dstbugs.Fix` are compiled in only with the build tag
`dstbugs`: the package has `on.go` (`//go:build dstbugs`) and `off.go`
(`//go:build !dstbugs`).

Gazelle evaluates build constraints itself, "considers other tags to be
false", and so generates a `go_library` for `dst/dstbugs` whose `srcs`
list `off.go` only: `on.go` is not in the target, so the tag can never be
switched on from the Bazel command line. Tell Gazelle to defer the tag to
Bazel (`build_tags`: "List of Go build tags Gazelle will defer to Bazel
for evaluation"). Without it a build with the tag fails to compile, with
`undefined: dstbugs.Bug` (we saw it). For go-dst-kit as an external
module:

```python
# MODULE.bazel
go_deps.gazelle_override(
    path = "github.com/prince776/go-dst-kit",
    directives = ["gazelle:build_tags dstbugs"],
)
```

and in your own repository, which calls `dstbugs.Bug` from its code, add
`# gazelle:build_tags dstbugs` to the root `BUILD.bazel`. Gazelle then
lists both files and the dependency `on.go` imports (checked with Gazelle
v0.54 under Bzlmod, as generated for the external module):

```python
go_library(
    name = "dstbugs",
    srcs = ["dstbugs.go", "off.go", "on.go"],
    importpath = "github.com/prince776/go-dst-kit/dst/dstbugs",
    deps = ["//internal/plantcount"],
)
```

Turn the tag on for a build with rules_go's `tags` setting (a
`string_list_flag` in `go/config`; under Bzlmod rules_go is `@rules_go`,
with a `WORKSPACE` it is `@io_bazel_rules_go`), and run with the switch in
the environment:

```sh
bazel test //store:store_test \
    --@rules_go//go/config:tags=dstbugs \
    --test_env=DSTBUG=lost-update
```

A `go_test` can also set `gotags = ["dstbugs"]` for its own binary, which
is the better fit when only one test target plants bugs.

## Test shards

Bazel starts the test once per shard and sets `TEST_TOTAL_SHARDS` and
`TEST_SHARD_INDEX`; "the runner uses the index and total to pick which
tests to run", and must create or touch `TEST_SHARD_STATUS_FILE` or Bazel
fails the sharded test.

rules_go's generated test main does both, by test function: function
number *i* of the package runs in shard *i* mod *total*, and nothing
else is split. So a `dsttest.Run` is whole, inside one shard, and the
other shards don't run it. That is why dsttest does **not** slice seeds
by default when it sees that the status file already exists
(`-dst.shard=auto`): slicing it too would run a fraction of its seeds
with no other shard to run the rest.

What this means for sizing: shards spread your test *functions*, not one
function's seeds. To spread one big sweep, split it into test targets or
functions of their own seed ranges (`-dst.first=` and `-dst.seeds=` in
the target's `args`), each failing with a replay line for its seed.
Generated per-shard test functions, so that each shard runs its own slice of
one sweep under rules_go, are a possible future helper.

When the test runner does not shard by function (a runner that gives
every shard every test, a wrapper script around the test binary), `Run`
takes the seeds whose offset from the first is the shard index modulo the
total (seed `FirstSeed + n` with `n % total == index`), and touches the
status file. Over all shards every seed runs once, whatever the cost of
each; a failing seed's replay line (`-dst.seed=N`) ignores shards. An
exploring `Run` (`-dst.explore`) gives each shard its share of the runs,
from fresh seeds of its own residue class, explored independently: guided
search can't be cut into disjoint pieces, but it can be run as several.
`-dst.shard=seeds` slices even when the status file exists, `off` never.
Under rules_go's own function sharding, `seeds` is a mistake: we ran
four test functions with `shard_count = 2` and
`--test_arg=-dst.shard=seeds`, and each ran half its seeds (1, 3, 5, 7)
in the one shard that has the function; in `auto`, each ran all of its
eight, in exactly one shard.
`Sweep`, `Explore` and `Plants` are never sliced, as they run the
options they were given.

Under a sliced sweep each shard judges its own report, so a `Sometimes`
marker that only another shard's seeds reach fails this one with
"no seed ever reached": give each shard enough seeds for the rare markers.

## The test timeout

Bazel gives the whole target `TEST_TIMEOUT` seconds. Past it the test
gets SIGTERM, and a SIGKILL 15 seconds later; a Go test binary ends at
the SIGTERM with no report. The `go test` default, `-test.timeout=10m`,
ends it the same way, with a panic.

A dsttest sweep reads both deadlines: `t.Deadline()` (from
`-test.timeout`), and `TEST_TIMEOUT` seconds from the process's start.
It stops starting seeds a margin before the earlier one (a tenth of the
time, between 1s and 30s), lets the seeds in flight finish, and then
**fails the test** with how many seeds ran and the first one that did
not. A cut sweep is a failure because the seeds not run were not tested:
passing would claim coverage the run never had. The report's
`NotRun` says how many. Failures found before the cut are reported as
usual, with their bundles. Fix it by lowering `Seeds` (or `-dst.seeds`) or
raising `timeout` or `size` of the target.

## Failure bundles

Bazel keeps only files under `TEST_UNDECLARED_OUTPUTS_DIR`; the sandbox's
temp dir is gone. Without `-dst.bundle`, dsttest writes bundles to
`$TEST_UNDECLARED_OUTPUTS_DIR/dst-bundles/...` when that is set. The
path in the failure message is a sandbox path, and says where the bundle
is kept: in `bazel-testlogs/<package>/<target>/test.outputs/`, or, with
`--zip_undeclared_test_outputs`, in `outputs.zip` there (the files are
then no longer loose). Without that flag:

```sh
dst explain bazel-testlogs/store/store_test/test.outputs/dst-bundles/<package>/<test>/<path>
```

and with it, unzip first (`unzip .../test.outputs/outputs.zip -d /tmp/out`).

The failure's `replay:` line, under Bazel, is a `bazel test` command (the
target comes from `TEST_TARGET`), as `go test` can't run a Bazel target's
package:

```sh
bazel test //store:store_test --test_filter='^TestStore$' --test_arg=-dst.seed=7 \
    --test_arg=-dst.v --test_output=streamed --cache_test_results=no
```

Add the same `--@rules_go//go/config:tags=` as the failing build, if any.

`-dst.bundle=DIR` still decides when set.

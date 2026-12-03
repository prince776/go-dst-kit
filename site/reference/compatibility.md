# Compatibility

What go-dst-kit promises before v1, what it will promise from v1.0.0,
and what it doesn't.

## Before v1: the 0.x policy

v0.3.0 is the first public release; v0.1.0 and v0.2.x were pre-release,
and v0.3.0 retracts them. Until v1.0.0, every module (the root,
`dstgrpc`, `dstlint`, `contrib`) follows the same policy:

- A minor release (v0.4.0) may break the API. A patch release (v0.3.1)
  doesn't.
- The CHANGELOG lists every breaking change, each removed or renamed
  name with what replaces it.
- The laws hold as described below, except that a minor release may
  retire or weaken one; the release notes say so.

## The bar for v1

v1.0.0 comes when both of these hold:

- at least three adoptions by people outside the project;
- a full minor release cycle has passed with no breaking change.

## Packages

From v1.0.0, each package promises this:

| Package | Status | Promise |
|---|---|---|
| `dst` | stable | no breaking change before v2 |
| `dsttest` | stable | no breaking change before v2 |
| `fault`, `faults` | stable | no breaking change before v2 |
| `sim` | stable | no breaking change before v2 |
| `device`, `device/simdisk`, `device/simnet`, `device/devicetest` | stable | no breaking change before v2 |
| `realworld` | stable | no breaking change before v2 |
| `dsthttp` | stable | no breaking change before v2 |
| `dstbugs` | stable | no breaking change before v2 |
| `check` | stable | no breaking change before v2 |
| `dstgrpc` (module `.../dstgrpc`) | stable from its v1.0.0 | no breaking change before its v2 |
| `dstlint` (module `.../dstlint`) | stable from its v1.0.0 | its rules' names and the analyzer API; a new rule may flag code an older release passed |
| `contrib/...` (module `.../contrib`) | experimental | v0: may change in any minor release |
| `dsttest.ExploreOptions`' tuning (`Fresh`, `Strike`, `Budget`, `RootBudget`, `Batch`) | experimental | may change in any release (`Runs` and `By` are stable) |
| `experimental/shrink` | experimental | may change or go away in any release |
| `cmd/dstbench` | experimental | its flags and output may change |
| `dstmigrate`'s flags | experimental | may change; the rewrites it makes are checked by its tests |
| `internal/...` | none | not importable |

"No breaking change" is in the Go 1 sense: code that builds against v1.x
builds against any later v1.y, unless it relied on a bug, on something
documented as unspecified, or on unkeyed literals of the kit's structs.

## Behaviour: the laws

The package docs list each package's laws: the `Verified:` statements,
each with a test that fails if it stops holding. They are the behavioural
contract. From v1, a release can add laws; it doesn't retire or weaken
one except to fix a bug in the law itself, and the release notes say so.

Anything no law states can change in any release: step counts, which
seed finds a bug, log line order, error message text.

## Determinism and replay

A seed replays exactly (same schedule, faults, fingerprint and result)
only with the same:

- code under test and test;
- go-dst-kit version;
- Go release: the random streams are `math/rand/v2`'s PCG, whose derived
  methods Go may change, and map iteration and the standard library are
  Go's;
- GOARCH: the compiler fuses floating-point multiply-adds on arm64, not
  amd64, so float code can branch differently on a Mac and on Linux CI.

Across these, replay is not promised: a seed that found a bug is a
starting point, not a regression test. Run the sweep again.

The corpus (`testdata/dst`) records each entry's Go release and kit
version. When an entry drifts and either differs, the report says so
(`drifted: Go go1.25.0 -> go1.26.1 since it was saved ...`), so an
upgrade isn't mistaken for a code change. `-dst.save` refreshes the
entries.

## Go releases

The current and previous stable Go releases, with a floor of Go 1.25.
CI tests 1.25.x and the latest stable. When Go drops a version, the kit's
next minor release may raise the floor.

`dstlint` and `dstmigrate` need Go 1.26 or later: the x/tools versions
that read Go 1.27's export data need Go 1.26 to build. CI tests them on
1.26.x and the latest stable. They lint and migrate code whose go.mod
says 1.25.

Goroutine identity comes from the runtime's internals (the g pointer by
assembly on amd64 and arm64, `runtime.Stack` elsewhere). CI tests the
amd64 assembly and the portable path on every supported release, and the
arm64 assembly on macOS on the latest, so a breaking Go release is caught
before the kit claims support.

Where CI tests the core: Linux amd64 on 1.25.x and the latest stable
(under `-race` on the latest), with the portable goroutine-identity path
and 386 too; macOS arm64 on the latest stable, without `-race`. Windows
is vetted (`GOOS=windows go vet`), not tested.

## Modules and tags

The repository holds four modules: the root, `dstgrpc`, `dstlint` and
`contrib`. Each is versioned on its own (tags `v0.3.0`, `dstgrpc/v…`,
`dstlint/v…`, `contrib/v…`), and all four start at v0.3.0; [`RELEASING.md`](https://github.com/prince776/go-dst-kit/blob/main/RELEASING.md) gives the order.

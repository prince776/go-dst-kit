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
| `experimental/shrink` | experimental | may change or go away in any release |
| `cmd/dstbench` | experimental | its flags and output may change |
| `dstmigrate`'s flags | experimental | may change; the rewrites it makes are checked by its tests |
| `internal/...` | none | not importable |

"No breaking change" is the Go 1 sense: code that builds against v1.x
builds against v1.y for y > x, except where it relied on a bug, on
something documented as unspecified, or on unkeyed struct literals of
the kit's types.

## Behaviour: the laws

The package docs list each package's laws: the `Verified:` statements,
each with a test that fails if it stops holding. They are the behavioural
contract. From v1, a release can add laws; it doesn't retire or weaken
one except to fix a bug in the law itself, and the release notes say so.

Behaviour no law states (how many steps a scenario takes, which seed
finds a given bug, the order of log lines, the text of error messages)
can change in any release.

## Determinism and replay

A seed replays exactly — the same schedule, faults, fingerprint and
result — when everything below is the same:

- the code under test and the test;
- the go-dst-kit version;
- the Go release (the scheduler is the kit's, but its random streams are
  `math/rand/v2`'s PCG, whose derived methods Go may change, and map
  iteration and the standard library's behaviour are Go's);
- GOARCH (the compiler fuses floating-point multiply-adds on arm64 and
  not on amd64, so code that computes in floats can take another branch:
  a seed found on a Mac may play differently on Linux CI).

Replay across kit versions, Go releases or architectures is not
promised. A seed that found a bug is a starting point there, not a
regression test: run the sweep again.

The corpus (`testdata/dst`) records the Go release and kit version each
entry was saved with. When an entry drifts and either differs, the
report names it (`drifted: Go go1.25.0 -> go1.26.1 since it was saved
...`), so an upgrade isn't mistaken for a code change. `-dst.save`
refreshes the entries.

## Go releases

The current and the previous stable Go release, with Go 1.25 as the
floor: CI tests 1.25.x and the latest stable. When a Go release ends a
version's support, the next minor release of the kit may raise the floor.

The kit reads goroutine identity from the runtime's internals (the g
pointer by assembly on amd64 and arm64, `runtime.Stack` elsewhere). Both
paths are tested in CI on every supported release, so a Go release that
breaks either is known before the kit claims support for it.

## Modules and tags

The repository holds four modules: the root, `dstgrpc`, `dstlint` and
`contrib`. Each is versioned on its own (tags `v0.3.0`, `dstgrpc/v…`,
`dstlint/v…`, `contrib/v…`), and all four start at v0.3.0; [`RELEASING.md`](https://github.com/prince776/go-dst-kit/blob/main/RELEASING.md) gives the order.

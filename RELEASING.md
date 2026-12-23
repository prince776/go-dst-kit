# Releasing

The repository holds four modules, each tagged on its own:

| Module | Tag | Requires the root at |
|---|---|---|
| `github.com/prince776/go-dst-kit` | `vX.Y.Z` | — |
| `.../integration/dstgrpc` | `integration/dstgrpc/vX.Y.Z` | its go.mod's require |
| `.../integration/x` | `integration/x/vX.Y.Z` | its go.mod's require |
| `.../dstlint` | `dstlint/vX.Y.Z` | (no dependency on the root) |

`integration/dstgrpc` and `integration/x` are nested in the root's
directory tree but are modules of their own: the root's `./...` and its
module zip leave them out. In the tree they build against the root they
sit in (`replace github.com/prince776/go-dst-kit => ../../`). A module's
tag must not depend on the replace: its `require` names a root version
that is already tagged.

Every go.mod in the tree that requires the root says `v0.0.0`, a
placeholder the replace stands in for, until a release sets it:

| go.mod | Requires the root at | At a release |
|---|---|---|
| `integration/dstgrpc/go.mod` | `v0.0.0` | set to the new root version in its release commit (step 2), and kept: from then on it names the root it was last released with |
| `integration/x/go.mod` | `v0.0.0` | the same (step 4) |
| `examples/go.mod` | `v0.0.0` | left at `v0.0.0`: the examples aren't a published module |
| `site/snippets/go.mod` | `v0.0.0` | left at `v0.0.0`: not published either |
| `dstlint/go.mod`, the root | (none) | |

`git grep -n 'prince776/go-dst-kit v' -- '*go.mod'` lists them.

## Versions

v0.3.0 is the first public release, and every module takes it:
`v0.3.0`, `integration/dstgrpc/v0.3.0`, `dstlint/v0.3.0`,
`integration/x/v0.3.0`. The
earlier tags (`v0.1.0`, `v0.2.0`, `dstgrpc/v0.1.0`, `dstgrpc/v0.2.0`,
`dstlint/v0.1.0`) were pre-release, and v0.3.0 retracts them. The
`dstgrpc/` tags belong to the module's old path,
`github.com/prince776/go-dst-kit/dstgrpc`, which v0.3.0 doesn't continue:
see "The old dstgrpc path" below.

From v0.3.0, tag each module only when it has changes.

After v0.3.0 the 0.x policy holds ([the compatibility
page](site/reference/compatibility.md)): a minor release may break the API, a
patch release doesn't, and the CHANGELOG lists every breaking change.

## Before tagging

1. CI is green on the commit to tag (every module, both Go releases, the
   lint-examples job).
2. `tools/perf.sh -ref <previous root tag>` passes its gate: no op of
   the real World more than 5% slower at p<0.05, and no more
   allocations. Put its numbers in `site/reference/performance.md`, labelled with the
   machine, Go release and commit. (For the first release, `-ref v0.2.0`,
   the last pre-release tag, stood in as the baseline of the unreleased
   code; from the next release the baseline is the previous release's
   tag.)
3. The release notes list every law added, reworded or retired
   (`Verified:` lines; `git diff <previous tag> -- '*.go' | grep -A3 Verified`).
4. The release has its own format fixtures: a directory
   `internal/compat/testdata/vX.Y.Z/` holding a failure bundle, a
   `-dst.json` stream and a corpus entry written by that release (copy
   the layout and README of `v0.3.0` and generate them the same way,
   with the release's code, never by hand) and an `expect.json` written
   with them: the fingerprint, step count, failure and format the tests
   expect of that directory (histories move between releases on purpose,
   so the tests hard-code none of it), and the older directories stay. The readers'
   tests (`TestCorpusEntriesOfEveryRelease`, `TestJSONRecordsOfEveryRelease`,
   `TestReleasedBundlesOpen`) read every directory there.
5. The CHANGELOG's "Unreleased" heading becomes the version and date, and
   lists every breaking change with what replaces it.

## Retracting the pre-release tags

The v0.3.0 commit of each module adds a `retract` directive to its
go.mod, so `go get` skips the pre-release versions and `go list -m -u`
flags them. A `v0.2.N` below is the last `v0.2.x` tag of that module
when v0.3.0 is made (`v0.2.0` if there were no interim tags):

```
// Pre-release versions, before the first public release (v0.3.0).
retract [v0.1.0, v0.2.N]
```

| Module | Directive |
|---|---|
| root | `retract [v0.1.0, v0.2.N]` |
| `integration/dstgrpc` | none: its first version is v0.3.0 |
| `dstlint` | `retract [v0.1.0, v0.2.N]` (`retract v0.1.0` if no `dstlint/v0.2.x` was tagged) |
| `integration/x` | none: its first version is v0.3.0 (the module was `.../contrib` before, never tagged) |

The directives are added at release, not before. The go command reads
retractions from a module's newest version, so an interim `v0.2.x`
tagged with them would retract itself.

## The old dstgrpc path

The gRPC adapter was the module `.../dstgrpc` (tags `dstgrpc/v0.1.0`,
`dstgrpc/v0.2.0`); it is now `.../integration/dstgrpc`. The go command
treats them as two modules, so nothing retracts the old one unless a
last version of it says so. After `integration/dstgrpc/v0.3.0` is
tagged, make one commit off the release commit (a branch of its own; it
needn't reach main) that puts back only `dstgrpc/go.mod`, with the old
module path and:

```
// Deprecated: moved to github.com/prince776/go-dst-kit/integration/dstgrpc.
module github.com/prince776/go-dst-kit/dstgrpc

go 1.25.0

retract [v0.1.0, v0.2.1]
```

Tag it `dstgrpc/v0.2.1` and push the tag. `go get` then skips every
old version (v0.2.1 retracts itself too), and `go list -m -u` points
users at the new path.

## Order for v0.3.0

1. **Root `v0.3.0`.** Add its retract directive, commit, tag `v0.3.0`,
   push the tag, and check `go list -m github.com/prince776/go-dst-kit@v0.3.0`
   resolves.
2. **`integration/dstgrpc/v0.3.0`.** Set its require to
   `github.com/prince776/go-dst-kit v0.3.0` (no retract directive: its
   first version is this one). Run `go mod tidy` with `GOFLAGS=-mod=mod` and no replace
   in effect (`GOWORK=off`, the replace commented out) to check it
   resolves from the proxy, put the replace back, commit, tag
   `integration/dstgrpc/v0.3.0`. Then retire the old path: tag
   `dstgrpc/v0.2.1` as "The old dstgrpc path" says.
3. **`dstlint/v0.3.0`.** It doesn't depend on the root: add its retract
   directive, commit, tag. The README and docs run `dstlint` and
   `dstmigrate` as `go run .../dstlint/cmd/...@latest`, which resolves
   to the newest dstlint tag. Until one holds `cmd/dstmigrate`
   (`dstlint/v0.1.0` predates it) and today's rules, those commands
   fail, or lint by old rules, for anyone outside the repository. Tag
   before announcing, and after pushing the tag check, from an empty
   temporary module and with Go 1.26 or later, that
   `go install github.com/prince776/go-dst-kit/dstlint/cmd/dstlint@latest`
   and `.../cmd/dstmigrate@latest` install this version.
4. **`integration/x/v0.3.0`.** Set its require to
   `github.com/prince776/go-dst-kit v0.3.0`, run `go mod tidy` with the
   replace commented out (it fetches root v0.3.0 from the proxy), put
   the replace back, commit, tag `integration/x/v0.3.0`.

Push each tag as it's made (`git push origin <tag>`) and check
`go list -m github.com/prince776/go-dst-kit/<module>@<version>` resolves
before the next step, since each later step fetches the earlier ones.

5. **Smoke.** After the last tag, run `tools/release-smoke.sh v0.3.0`
   with Go 1.26 or later. In an empty temporary module, with no replace
   and no workspace, it requires the four modules at that version from
   the proxy, installs `dst`, `dstlint` and `dstmigrate` with
   `go install …@v0.3.0`, and builds, tests and lints the quickstart's
   store. It must print `release smoke v0.3.0: ok`.

## Later releases

Pushing the root's tag (`v*`) also builds the site from it and deploys it
(`.github/workflows/pages.yml`).

Same order: the root first, then each module that requires a newer root
(bump its require, tag), then the rest. A module that didn't change
isn't re-tagged.

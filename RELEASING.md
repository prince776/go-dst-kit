# Releasing

The repository holds four modules, each tagged on its own:

| Module | Tag | Requires the root at |
|---|---|---|
| `github.com/prince776/go-dst-kit` | `vX.Y.Z` | — |
| `.../dstgrpc` | `dstgrpc/vX.Y.Z` | its go.mod's require |
| `.../dstlint` | `dstlint/vX.Y.Z` | (no dependency on the root) |
| `.../contrib` | `contrib/vX.Y.Z` | its go.mod's require |

In the tree, `dstgrpc` and `contrib` build against the root beside them
(a `replace => ../`). A module's tag must not depend on the replace: its
`require` names a root version that is already tagged.

## Before tagging

1. CI is green on the commit to tag (every module, both Go releases, the
   lint-examples job).
2. `scripts/perf.sh -ref <previous root tag>` passes its gate: no op of
   the real World more than 5% slower at p<0.05, and no more
   allocations. Put its numbers in `docs/perf.md`, labelled with the
   machine, Go release and commit.
3. The release notes list every law added, reworded or retired
   (`Verified:` lines; `git diff <previous tag> -- '*.go' | grep -A3 Verified`).

## Order for v1.0.0

1. **Root `v1.0.0`.** `contrib/go.mod` already requires it (the replace
   makes that work before the tag exists).
2. **`dstgrpc` at its next version.** Set its require to
   `github.com/prince776/go-dst-kit v1.0.0`, run `go mod tidy` with
   `GOFLAGS=-mod=mod` and no replace in effect (`GOWORK=off`, replace
   commented out) to check it resolves from the proxy, commit, tag
   `dstgrpc/vX.Y.Z`.
3. **`dstlint` at its next version.** Tag `dstlint/vX.Y.Z` (it doesn't
   depend on the root). The README and docs run `dstlint` and `dstmigrate` as
   `go run .../dstlint/cmd/...@latest`, which resolves to the newest
   dstlint tag: until one holds `cmd/dstmigrate` (`dstlint/v0.1.0`
   predates it) and today's rules, those commands fail or lint by old
   rules for anyone outside the repository. Tag before announcing.
4. **`contrib/v0.1.0`.** Drop the replace from `contrib/go.mod`, run
   `go mod tidy` (it now fetches root v1.0.0 from the proxy), commit, tag
   `contrib/v0.1.0`. Put the replace back on main after the tag if
   in-tree work needs it again.

Push each tag as it's made (`git push origin <tag>`) and check
`go list -m github.com/prince776/go-dst-kit/<module>@<version>` resolves
before the next step, since each later step fetches the earlier ones.

## Later releases

Same order: the root first, then each module that requires a newer root
(bump its require, tag), then the rest. A module that didn't change
isn't re-tagged.

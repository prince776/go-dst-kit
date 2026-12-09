#!/usr/bin/env bash
# release-smoke.sh VERSION: after the release's tags are pushed, what a
# user outside the repository gets at VERSION (RELEASING.md's last step).
# In a fresh module with no replace and no workspace, it requires the four
# modules at VERSION from the proxy, installs dst, dstlint and dstmigrate
# with go install ...@VERSION, and builds, tests and lints the quickstart's
# store (taken from site/snippets/quickstart/notes). Needs Go 1.26 or later
# (dstlint's floor). Not run in CI: it needs the tags.
#
#   tools/release-smoke.sh v0.3.0
set -euo pipefail
v=${1:?usage: tools/release-smoke.sh VERSION}
repo=$(cd "$(dirname "$0")/.." && pwd)
kit=github.com/prince776/go-dst-kit
export GOWORK=off GOFLAGS=-mod=mod
unset GOPRIVATE GONOPROXY GONOSUMDB

dir=$(mktemp -d)
trap 'rm -rf "${dir:?}"' EXIT
export GOBIN="$dir/bin"
cd "$dir"
go mod init example.com/smoke >/dev/null 2>&1
mkdir notes
for f in "$repo"/site/snippets/quickstart/notes/*.go; do
	sed "s#$kit/site/snippets/quickstart/#example.com/smoke/#" "$f" >"notes/$(basename "$f")"
done
# Every module's packages build at VERSION (blank imports: nothing runs).
mkdir all
cat >all/all.go <<EOF
// Package all imports a package of each module at the version under test.
package all

import (
	_ "$kit/integration/x/errgroup"
	_ "$kit/dst"
	_ "$kit/integration/dstgrpc"
	_ "$kit/dstlint"
)
EOF

go get "$kit@$v" "$kit/integration/dstgrpc@$v" "$kit/dstlint@$v" "$kit/integration/x@$v"
for tool in cmd/dst dstlint/cmd/dstlint dstlint/cmd/dstmigrate; do
	go install "$kit/$tool@$v"
done
go mod tidy
echo "go.mod:"
sed 's/^/  /' go.mod
# Every module resolved to VERSION, none through a replace.
for m in "$kit" "$kit/integration/dstgrpc" "$kit/dstlint" "$kit/integration/x"; do
	got=$(go list -m -f '{{.Version}}{{with .Replace}} replaced by {{.Path}}{{end}}' "$m")
	[ "$got" = "$v" ] || { echo "$m resolved to $got, want $v" >&2; exit 1; }
done
go vet ./...
go test -count=1 ./notes
"$GOBIN/dstlint" ./notes
{ "$GOBIN/dst" 2>&1 || true; } | grep -q 'dst explain' # the binary runs (with no arguments it prints its usage and exits 2)
echo "release smoke $v: ok"

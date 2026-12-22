#!/usr/bin/env bash
# build-targets.sh: what a production binary links (dst, realworld,
# dsthttp) builds for every kind of target Go has: a library that imports
# the kit builds where it built before. The targets CI runs or vets
# elsewhere (linux, darwin, windows) are left out.
set -u
cd "$(dirname "$0")/.." || exit 2
bad=0
for t in js/wasm wasip1/wasm freebsd/amd64 netbsd/amd64 openbsd/amd64 dragonfly/amd64 solaris/amd64 illumos/amd64 aix/ppc64 plan9/amd64; do
	GOOS=${t%/*} GOARCH=${t#*/} CGO_ENABLED=0 go build ./dst ./realworld ./integration/dsthttp || { echo "FAIL $t"; bad=1; }
done
exit $bad

#!/usr/bin/env bash
# ci-gate.sh: the jobs of .github/workflows/ci.yml, run locally, one lane
# per job. The check a change merges on is its branch's CI run; this is
# for running a job's steps before pushing, or when CI can't be reached.
#
#   tools/ci-gate.sh                    every lane but the nightly ones
#   tools/ci-gate.sh library docs       those lanes
#   tools/ci-gate.sh --check            every ci.yml job has a lane (CI runs this)
#
# Go releases, as toolchain names (GOTOOLCHAIN downloads them):
#   GATE_GO     the floor, CI's 1.25.x        (default go1.25.0)
#   GATE_GO26   dstlint's floor, CI's 1.26.x  (default go1.26.11)
#   GATE_GOSTABLE  CI's stable                (default go1.27.4)
# Prints one line per step with its time, and "GATE GREEN" or
# "GATE RED: <steps>" last.
set -u
cd "$(dirname "$0")/.." || exit 2

LANES="library platforms macos modules lint-examples docs"
NIGHTLY="nightly-race nightly-sweep nightly-explore"
CI_ONLY="install" # needs the commit on GitHub (go get @sha)

if [ "${1:-}" = --check ]; then
	jobs=$(awk '/^jobs:/{on=1; next} on && /^  [a-z][a-z0-9-]*:$/{sub(/:$/,""); print $1}' .github/workflows/ci.yml)
	bad=0
	for j in $jobs; do
		case " $LANES $NIGHTLY $CI_ONLY " in *" $j "*) ;; *) echo "ci.yml job $j has no lane in tools/ci-gate.sh"; bad=1 ;; esac
	done
	for l in $LANES $NIGHTLY $CI_ONLY; do
		echo "$jobs" | grep -qx "$l" || { echo "tools/ci-gate.sh lane $l is no ci.yml job"; bad=1; }
	done
	exit $bad
fi

G=${GATE_GO:-go1.25.0}
G26=${GATE_GO26:-go1.26.11}
GS=${GATE_GOSTABLE:-go1.27.4}
export GOMAXPROCS=${GOMAXPROCS:-4}
T=$(mktemp -d)
trap 'rm -rf "${T:?}"' EXIT
red=()
step() { # name, command...
	local name=$1 t0=$SECONDS out
	shift
	if out=$("$@" 2>&1); then
		echo "ok   $name ($((SECONDS - t0))s)"
	else
		echo "FAIL $name ($((SECONDS - t0))s)"
		echo "$out" | grep -E "FAIL|panic|error|undefined|---" | head -15 | sed 's/^/     /'
		red+=("$name")
	fi
}
library() {
	for v in $G $GS; do
		export GOTOOLCHAIN=$v
		step "library $v: gofmt" bash -c 'test -z "$(gofmt -l $(git ls-files "*.go" | grep -v testdata))"'
		step "library $v: vet" go vet ./...
		if [ "$v" = "$GS" ]; then
			# CI splits this over three jobs (device/devicetest, dsttest,
			# the rest by exclusion); here the three shard commands run in
			# turn, the same packages in all.
			step "library $v: test -race -short (devicetest)" go test -race -short -count=1 ./device/devicetest
			step "library $v: test -race -short (dsttest)" go test -race -short -count=1 ./dsttest
			step "library $v: test -race -short (rest)" bash -c 'go test -race -short -count=1 $(go list ./... | grep -vE "go-dst-kit/(device/devicetest|dsttest)$")'
			step "library $v: determinism golden (full)" go test -count=1 ./internal/determinism
			step "library $v: determinism golden (lockdep on)" go test -count=1 ./internal/determinism -args -dst.lockdep
			step "library $v: determinism golden (leaks on)" go test -count=1 ./internal/determinism -args -dst.leaks -dst.leaksatexit -dst.useafterclose
			step "library $v: !race files" bash -c 'go test -count=1 $(grep -rl --include="*_test.go" "^//go:build !race" . | xargs -n1 dirname | sort -u)'
		else
			step "library $v: test" go test -count=1 ./...
		fi
		step "library $v: vet dstbugs" go vet -tags dstbugs ./...
		step "library $v: vet darwin" env GOOS=darwin go vet ./...
		step "library $v: vet windows" env GOOS=windows go vet ./...
	done
	unset GOTOOLCHAIN
}

platforms() {
	for v in $G $GS; do
		export GOTOOLCHAIN=$v
		step "platforms $v: purego" go test -count=1 -tags purego ./internal/goid ./internal/sched
		if [ "$(uname)" = Darwin ]; then # darwin can't run 386: compile and vet for linux/386
			step "platforms $v: 386" bash -c 'for p in ./internal/goid ./internal/sched; do CGO_ENABLED=0 GOOS=linux GOARCH=386 go test -c -o /dev/null $p || exit 1; done && CGO_ENABLED=0 GOOS=linux GOARCH=386 go vet ./internal/goid ./internal/sched'
		else
			step "platforms $v: 386" env CGO_ENABLED=0 GOARCH=386 go test -count=1 ./internal/goid ./internal/sched
		fi
		step "platforms $v: build targets" tools/build-targets.sh
	done
	unset GOTOOLCHAIN
}

modules() {
	local m v vs
	for m in integration/dstgrpc integration/x dstlint examples tools; do
		case $m in
		dstlint) vs="$G26 $GS" ;;
		examples) vs="$G" ;;
		*) vs="$G $GS" ;;
		esac
		for v in $vs; do
			if [ "$m" = examples ]; then
				step "modules $m $v" env GOTOOLCHAIN=$v bash -c "cd $m && go vet ./... && go test -count=1 ./... && go test -race -count=1 ./mistakes/escapes ./mistakes/workerpool"
			else
				step "modules $m $v" env GOTOOLCHAIN=$v bash -c "cd $m && go vet ./... && go test -race -count=1 ./..."
			fi
			step "modules $m $v: no internal" env GOTOOLCHAIN=$v bash -c "cd $m && ! go list -f '{{join .Imports \" \"}}' ./... | tr ' ' '\\n' | grep -q 'go-dst-kit/internal'"
		done
	done
}

lint_examples() {
	local v
	for v in $G26 $GS; do
		step "lint-examples $v" env GOTOOLCHAIN=$v bash -c "
			cd dstlint && go build -o $T/dstlint-$v ./cmd/dstlint && cd ../examples &&
			$T/dstlint-$v \$(go list ./... | grep -v '/escapes\$') &&
			{ $T/dstlint-$v ./mistakes/escapes > $T/esc-$v.txt 2>&1; test \$? -eq 3; } &&
			sed 's#^.*/escapes/#escapes/#' $T/esc-$v.txt | diff -u mistakes/escapes/dstlint.golden -"
		step "lint-examples $v: kit tests' shape" env GOTOOLCHAIN=$v bash -c "
			for m in . integration/dstgrpc integration/x; do
				out=\$(cd \$m && $T/dstlint-$v ./... 2>&1 || true)
				if echo \"\$out\" | grep -E '\\[(setup-state|run-order)\\]'; then exit 1; fi
			done"
	done
}

docs() {
	export GOTOOLCHAIN=$G
	step "docs: tools" bash -c "cd tools && go build -o $T/bin/ ./cmd/..."
	step "docs: samples" $T/bin/checksamples --recorded
	step "docs: skills" $T/bin/checkskills
	step "docs: lanes match ci.yml" "$0" --check
	step "docs: laws" $T/bin/checklaws
	step "docs: llms" $T/bin/genllms --check
	step "docs: snippets" bash -c 'cd site/snippets && test -z "$(gofmt -l .)" && go vet ./... && go vet -tags dstbugs ./...'
	step "docs: snippets' tests" bash -c 'cd site/snippets && go test -count=1 $(go list ./... | grep -vxF "$(sed -n "s#^\([a-z][^ ]*\).*#github.com/prince776/go-dst-kit/site/snippets/\1#p" fails-by-design.txt)")'
	step "docs: build" bash -c 'cd site && npm ci --no-audit --no-fund >/dev/null && npx vitepress build >/dev/null'
	unset GOTOOLCHAIN
}

macos() {
	if [ "$(uname)" != Darwin ]; then echo "skip macos: not on a Mac"; return; fi
	export GOTOOLCHAIN=$GS
	step "macos: vet" go vet ./...
	step "macos: test" go test -count=1 ./...
	unset GOTOOLCHAIN
}

nightly_race() {
	step "nightly-race" env GOTOOLCHAIN=$GS go test -race -count=1 -timeout 40m ./...
	step "nightly-race: stress" env GOTOOLCHAIN=$GS DST_STRESS=50 go test -race -count=1 -timeout 40m -run Stress ./internal/worldtest
}
nightly_sweep() {
	step "nightly-sweep" env GOTOOLCHAIN=$G tools/nightly.sh
	step "nightly-sweep: examples -race" env GOTOOLCHAIN=$G bash -c 'cd examples && go test -race -count=1 -timeout 30m ./...'
}
nightly_explore() {
	step "nightly-explore" env GOTOOLCHAIN=$G tools/explore.sh
}

lanes=("$@")
[ ${#lanes[@]} -eq 0 ] && read -ra lanes <<<"$LANES"
for l in "${lanes[@]}"; do
	case $l in
	library | platforms | macos | modules | docs) $l ;;
	lint-examples) lint_examples ;;
	nightly-race) nightly_race ;;
	nightly-sweep) nightly_sweep ;;
	nightly-explore) nightly_explore ;;
	install) echo "skip install: CI only (it needs the commit on GitHub)" ;;
	*) echo "no lane $l (lanes: $LANES $NIGHTLY)"; exit 2 ;;
	esac
done

if [ ${#red[@]} -eq 0 ]; then echo "GATE GREEN"; else echo "GATE RED: ${red[*]}"; exit 1; fi

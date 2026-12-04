#!/bin/bash
# perf.sh [-ref OLD] [-count N] [-benchtime T]: the kit's performance numbers.
#
#  1. The real World against std: dst's Raw and Real benchmarks
#     (dst/bench_compare_test.go), each pair compared by benchstat.
#  2. With -ref, the gate "production didn't get slower": the Real
#     benchmarks at OLD (a commit, tag or branch, checked out in a
#     temporary worktree) against the working tree. It fails if any op is
#     slower by more than 5% at p<0.05, or allocates more.
#  3. The simulation's speed: the Sim benchmarks, as ns per operation.
#
# CPU, not wall time: every benchmark runs with -cpu 1 (one P: an op's
# ns/op is the CPU it takes), and the total user+sys is printed. With
# -ref the two builds run alternately, one -count at a time, so a noisy
# minute on the machine lands on both sides, not on one. Run it on a
# quiet machine all the same.
# Needs benchstat (golang.org/x/perf/cmd/benchstat) on PATH or $BENCHSTAT.
set -euo pipefail
ref="" count=10 benchtime=200ms
while [ $# -gt 0 ]; do
  case "$1" in
    -ref) ref="$2"; shift 2 ;;
    -count) count="$2"; shift 2 ;;
    -benchtime) benchtime="$2"; shift 2 ;;
    *) echo "usage: perf.sh [-ref OLD] [-count N] [-benchtime T]" >&2; exit 2 ;;
  esac
done
bs="${BENCHSTAT:-benchstat}"
root="$(cd "$(dirname "$0")/.." && pwd)"
out="$(mktemp -d)"
trap 'rm -rf "${out:?}"; [ -n "${wt:-}" ] && git -C "$root" worktree remove --force "$wt" >/dev/null 2>&1 || true' EXIT

# build DIR BIN: compile DIR/dst's tests to BIN.
build() { (cd "$1" && go test -c -o "$2" ./dst); }
# once BIN PATTERN FILE: one run (-count 1) of BIN's benchmarks matching
# PATTERN, appended to FILE, from dst/ (the tests' testdata).
once() {
  (cd "$root/dst" && /usr/bin/time -p "$1" -test.run '^$' -test.bench "$2" -test.cpu 1 -test.count 1 -test.benchtime "$benchtime" -test.benchmem >>"$3" 2>>"$out/time")
}
# keep FILE SUFFIX: the FILE's results for benchmarks ending in SUFFIX, renamed without it.
keep() { grep -E "^(Benchmark[A-Za-z0-9]+$2(-[0-9]+)?\s|goos|goarch|pkg|cpu)" "$1" | sed -E "s/^(Benchmark[A-Za-z0-9]+)$2/\1/"; }

build "$root" "$out/now.test"
if [ -n "$ref" ]; then
  wt="$out/ref"
  git -C "$root" worktree add -q --detach "$wt" "$ref"
  build "$wt" "$out/ref.test"
fi
# Each tier runs in a process of its own (on both sides, for the gate):
# after the Sim benchmarks a process's heap is bigger, and an allocating
# op (Select) measures 25% slower for it.
for i in $(seq "$count"); do
  once "$out/now.test" 'Real$' "$out/now-real.txt"
  [ -z "$ref" ] || once "$out/ref.test" 'Real$' "$out/old-all.txt"
  once "$out/now.test" 'Raw$' "$out/now.txt"
  once "$out/now.test" 'Sim$' "$out/now.txt"
done
echo "CPU (user+sys) of every run: $(awk '/^user/{u+=$2}/^sys/{s+=$2}END{printf "%.1fs", u+s}' "$out/time")"
go version
echo "commit $(git -C "$root" rev-parse --short HEAD)$(git -C "$root" diff --quiet HEAD -- . || echo ' (with uncommitted changes)')"

echo; echo "== the real World against std (per op, -cpu 1)"
keep "$out/now.txt" Raw >"$out/std"
keep "$out/now-real.txt" Real >"$out/real-world"
(cd "$out" && "$bs" std real-world)

echo; echo "== the simulation (per op, -cpu 1)"
keep "$out/now.txt" Sim >"$out/simulated"
(cd "$out" && "$bs" simulated)

if [ -n "$ref" ]; then
  echo; echo "== the gate: the real World at $ref against now"
  keep "$out/old-all.txt" Real >"$out/before"
  cp "$out/real-world" "$out/now"
  (cd "$out" && "$bs" -format csv before now >gate.csv 2>/dev/null && "$bs" before now)
  # The csv has a table per unit: sec/op, B/op, allocs/op. A row: name,
  # old, ±, new, ±, vs base, P. Fail on sec/op over +5% at p<0.05, or any
  # allocs/op growth.
  awk -F, '
    /sec\/op/ { unit = "time"; next } /allocs\/op/ { unit = "allocs"; next } /B\/op/ { unit = "bytes"; next }
    unit != "" && $1 != "" && $1 != "geomean" && $6 ~ /%/ {
      pct = $6; gsub(/[+%]/, "", pct); p = $7; sub(/P=/, "", p)
      if (unit == "time" && pct + 0 > 5 && p + 0 < 0.05) { print "SLOWER: " $1 " " $6 " (" $7 ")"; bad = 1 }
      if (unit == "allocs" && pct + 0 > 0 && p + 0 < 0.05) { print "MORE ALLOCATIONS: " $1 " " $6; bad = 1 }
    }
    END { if (bad) { print "GATE FAILED"; exit 1 } print "GATE OK: no op more than 5% slower (p<0.05), no more allocations" }
  ' "$out/gate.csv"
fi

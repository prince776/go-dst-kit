#!/usr/bin/env bash
# demo.sh: a two-minute terminal demo of the quickstart. The simulation
# finds a lost-data bug, dst explains it, the seed replays, and a one-line
# fix moves the sweep on to the next bug.
#
# Record it (asciinema 2.x):
#
#   asciinema rec --cols 110 --rows 32 -c scripts/demo.sh demo.cast
#
# Check it without recording or pauses (every step's output is checked
# against what the narration says; a mismatch stops the script):
#
#   DEMO_FAST=1 scripts/demo.sh
#
# By default the demo module uses this checkout of the kit (a replace
# directive), so it runs before a release. DEMO_VERSION=v0.3.0 fetches
# that release from the module proxy instead, as a newcomer would.
#
# The store and test are the quickstart page's own snippets
# (site/snippets/quickstart/nosync and sync), so the demo shows what the
# page shows.
set -euo pipefail

repo=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "${work:?}"' EXIT
fast=${DEMO_FAST:-}

# ---- setup, before the first frame ----

mkdir -p "$work/notes" "$work/fix" "$work/bin"
strip() { # a snippet, its import path moved to the demo module, region markers dropped
  sed 's#github.com/prince776/go-dst-kit/site/snippets/quickstart/[a-z]*#example.com/notes#' "$1" |
    grep -v '// #\(end\)\{0,1\}region'
}
for f in notes.go notes_test.go; do
  strip "$repo/site/snippets/quickstart/nosync/$f" > "$work/notes/$f"
done
strip "$repo/site/snippets/quickstart/sync/notes.go" > "$work/fix/notes.go"
(
  cd "$work/notes"
  go mod init example.com/notes > /dev/null 2>&1
  if [ -n "${DEMO_VERSION:-}" ]; then
    go get "github.com/prince776/go-dst-kit@$DEMO_VERSION" > /dev/null 2>&1
    GOBIN="$work/bin" go install "github.com/prince776/go-dst-kit/cmd/dst@$DEMO_VERSION"
  else
    go mod edit -require=github.com/prince776/go-dst-kit@v0.0.0 -replace="github.com/prince776/go-dst-kit=$repo"
    (cd "$repo" && go build -o "$work/bin/dst" ./cmd/dst)
  fi
  go mod tidy > /dev/null 2>&1
  go test -count=1 -run XXX . > /dev/null # build once, so the first run isn't a compile
)
export PATH="$work/bin:$PATH"
cd "$work/notes"

# ---- helpers ----

pause() { [ -n "$fast" ] || sleep "$1"; }

say() { # narration, as a shell comment
  printf '\033[2m# %s\033[0m\n' "$1"
  pause 2.5
}

type_out() { # a command typed at a prompt
  printf '\033[1m$\033[0m '
  if [ -n "$fast" ]; then
    printf '%s\n' "$1"
  else
    local i
    for ((i = 0; i < ${#1}; i++)); do printf '%s' "${1:i:1}"; sleep 0.03; done
    sleep 0.4
    printf '\n'
  fi
}

run() { # run CMD EXPECT...: type it, show its output, and check each EXPECT (an ERE) is in it
  local cmd=$1 out
  shift
  type_out "$cmd"
  out=$(bash -c "$cmd" 2>&1) || true
  printf '%s\n' "$out"
  for want in "$@"; do
    if ! grep -Eq -- "$want" <<< "$out"; then
      printf '\ndemo.sh: %q printed nothing matching %q\n' "$cmd" "$want" >&2
      exit 1
    fi
  done
  pause 5
}

# ---- the demo ----

clear
say "A store that appends notes to a file. When Add returns nil, the note must survive a crash."
run "grep -A4 'func (s \*Store) Add' notes.go" \
  'func \(s \*Store\) Add' 's\.f\.Write'

say "The test: add notes until the host loses power; after each restart, check every acknowledged note is there."
run "grep -A3 'dsttest.Options' notes_test.go" \
  'Seeds: 100' 'host\.power-loss'

say "Run 100 seeds. Each one decides when power fails and which unsynced writes survive."
run "go test -dst.bundle=bundles | grep -A7 'seed 1 failed'" \
  'seed 1 failed: after a restart: [0-9]+ notes acknowledged, only 0 on disk' \
  "replay: go test -run '\^TestStore\\$'" \
  'bundle: bundles/example.com_notes/TestStore/1'

say "Every note is gone. Ask the failing seed's bundle what happened."
run "dst explain bundles/example.com_notes/TestStore/1" \
  'after a restart: [0-9]+ notes acknowledged' \
  'faults active around it' \
  'disk db/root lost: notes.log \([0-9]+ writes\)'
pause 8 # the longest output: time to read it

say "Nothing was synced. The same seed replays the same run, step for step:"
run "dst replay bundles/example.com_notes/TestStore/1 | grep -E 'seed 1:|replayed'" \
  'seed 1: after a restart: [0-9]+ notes acknowledged, only 0 on disk' \
  "replayed: fingerprint [0-9a-f]+, as the bundle's"

say "The fix: Sync before Add returns."
cp ../fix/notes.go notes.go
run "grep -A6 'func (s \*Store) Add' notes.go" \
  'return s\.f\.Sync\(\)'

say "Run again."
run "go test | grep 'seed 1 failed'" \
  'seed 1 failed: after a restart: [0-9]+ notes acknowledged, only 0 on disk'

say "Still lost: the file's name lives in its directory, which was never synced. The quickstart fixes that and one more."
pause 2

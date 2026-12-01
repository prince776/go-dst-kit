# Shared helpers for the redesign verification scripts (sourced, not run).
#
# Every script measures one adopter against one go-dst-kit commit:
#
#   verify/<adopter>.sh <go-dst-kit commit> <label> [part]
#
# It checks the commit out in a worktree of its own, checks the adopter out
# (at the ref pinned below, or $REF_<ADOPTER>) in a worktree of its own,
# points the adopter at the kit with a go.work file that lives in the run
# directory (GOWORK=...: nothing is written into the adopter's checkout),
# and writes verify/results/<label>/<adopter>/: raw outputs and summary.tsv,
# the normalized rows compare.py reads.

set -eu

VERIFY=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
KIT_REPO=${KIT_REPO:-$HOME/projects/go-dst-kit}
SCRATCH=${VERIFY_SCRATCH:-/private/tmp/claude-501/-Users-prince-projects/28e7dd8e-5f73-4020-992e-e1ad7c0aa47a/scratchpad}
WT=$SCRATCH/wt
mkdir -p "$WT"

export GOTOOLCHAIN=go1.25.0 GOMAXPROCS=4
export GOFLAGS=${GOFLAGS:-}

# The adopters' commits the baseline was measured on. A later stage that had
# to update an adopter's harness sets REF_<NAME> (e.g. REF_RAFT=abc123).
PIN_RAFT=b571aa0e3f29c5a36bef18a6248839bdfa3866e5            # ~/projects/raft dst
PIN_ROSEDB=6c0c006d982e8514cb1e8749cbd6c07e7979bdfb          # ~/projects/rosedb dst
PIN_ROSEDB_GUIDED=af0210d82dc95b1c37d9e90b7aab99cab6d69893   # ~/projects/rosedb guided
PIN_WAL=19636112b26ccaf3dc3e3611cbac25bb70a74a9c             # ~/projects/wal dst
PIN_WAL_GUIDED=1ae601773f4ce916e78caa2140bb2e871475de21      # ~/projects/wal guided
PIN_MEMBERLIST=243971ae36b32b4b6ada7c52e15b05c36de869b5      # ~/projects/memberlist dst (TestDSTShrink ported to experimental/shrink)
PIN_PEBBLE=74eafdae017e85d48914d254bc448b6a0f4cf195          # ~/projects/pebble dst
PIN_DISKQUEUE=406ebccf4270493030678f12f59e275a2de33ec6       # ~/projects/go-diskqueue master
PIN_LLMTOR=89f509d3099e52868b00a2cb9697b833e61f6bd8          # ~/projects/LLM-Tor dst (never main)

log() { printf '%s %s\n' "$(date '+%H:%M:%S')" "$*" >&2; }

# worktree REPO REF NAME: a detached worktree of REPO at REF under $WT,
# made once and reused; prints its path.
worktree() {
	local repo=$1 ref=$2 name=$3 sha dir
	sha=$(git -C "$repo" rev-parse "$ref^{commit}")
	dir=$WT/$name-${sha:0:12}
	# one creator at a time: two streams asking for the same worktree at
	# once saw a half-checked-out tree
	until mkdir "$dir.lock" 2>/dev/null; do sleep 1; done
	if [ ! -d "$dir" ]; then
		git -C "$repo" worktree add --detach "$dir" "$sha" >/dev/null 2>&1
	fi
	rmdir "$dir.lock"
	echo "$dir"
}

# kit_at COMMIT: the go-dst-kit worktree at COMMIT.
kit_at() { worktree "$KIT_REPO" "$1" kit; }

# gowork FILE DIR...: a go.work at FILE using the module directories DIR...
gowork() {
	local file=$1 d
	shift
	mkdir -p "$(dirname "$file")"
	{
		echo "go 1.25.0"
		echo
		echo "use ("
		for d in "$@"; do echo "	$d"; done
		echo ")"
	} >"$file"
}

# throttle: wait while two heavy test processes run on the machine (any
# agent's), then let the caller start one.
throttle() {
	# test binaries by executable name (pgrep -lf printed a multi-line
	# command a line per line, so a queued script's text counted as a job)
	while [ "$(ps -axo comm= | grep -c '[.]test$' || true)" -ge 2 ]; do sleep 20; done
	# a yield file holds new verification jobs back (another queue has the
	# next slot); remove it to go on
	while [ -e "$WT/YIELD" ]; do sleep 20; done
	while [ "$(ps -axo comm= | grep -c '[.]test$' || true)" -ge 2 ]; do sleep 20; done
	local avail
	avail=$(df -g / | awk 'NR==2 {print $4}')
	if [ "$avail" -lt 3 ]; then
		log "disk: only ${avail}G free; stopping"
		exit 1
	fi
}

# dstbench_bin: dstbench built from this verification branch (the same
# tool for every stage, whatever the commit under test).
dstbench_bin() {
	# keyed by dstbench's own tree (and go.mod), not HEAD: a commit of
	# results doesn't rebuild it under jobs running at once
	local bin=$WT/bin/dstbench-$(git -C "$VERIFY" rev-parse --short=12 HEAD:cmd/dstbench)-$(git -C "$VERIFY" rev-parse --short=8 HEAD:go.mod)
	if [ ! -x "$bin" ]; then
		mkdir -p "$WT/bin"
		(cd "$VERIFY/.." && GOWORK=off GOFLAGS= go build -o "$bin" ./cmd/dstbench)
	fi
	echo "$bin"
}

# run_dir LABEL ADOPTER: the results directory, made fresh for the parts run.
run_dir() {
	local d=$VERIFY/results/$1/$2
	mkdir -p "$d/raw"
	echo "$d"
}

# meta DIR KEY VALUE: one line of run metadata.
meta() { printf '%s\t%s\n' "$2" "$3" >>"$1/meta.tsv"; }


# bench DIR CONFIG SEEDS OUT PREFIX [dstbench flags...]: dstbench with
# CONFIG (copied into DIR, the adopter's worktree, as dstbench runs go test
# in its config's directory), rows to OUT.rows, cells to OUT.json.
bench() {
	local dir=$1 cfg=$2 seeds=$3 out=$4 prefix=$5
	shift 5
	# CHUNK=i/n runs every n-th bug from the i-th (the baseline with chunk 1),
	# so a long config splits into jobs under 15 minutes; ONLY=a,b runs those
	# (into OUT-only-a), EXCEPT=a,b leaves those out.
	# The trimmed config is named for this job's output: two jobs on one
	# adopter at once must not share it.
	local run_cfg
	run_cfg=$dir/.verify-$(printf '%s' "$out${CHUNK:+-$CHUNK}${ONLY:+-$ONLY}" | cksum | cut -d' ' -f1).dstbench.json
	python3 -I - "$cfg" "$run_cfg" "${CHUNK:-1/1}" "${ONLY:-}" "${EXCEPT:-}" <<-'PY'
		import json, sys
		cfg = json.load(open(sys.argv[1]))
		i, n = map(int, sys.argv[3].split("/"))
		only = [b for b in sys.argv[4].split(",") if b]
		ex = [b for b in sys.argv[5].split(",") if b]
		cfg["bugs"] = [b for k, b in enumerate(cfg["bugs"]) if k % n == i - 1 and (not only or b["name"] in only) and b["name"] not in ex]
		if i != 1 or only:
		    cfg["baseline"] = []
		json.dump(cfg, open(sys.argv[2], "w"), indent=1)
	PY
	if [ -n "${CHUNK:-}" ]; then out=$out-${CHUNK%/*}; fi
	if [ -n "${ONLY:-}" ]; then out=$out-only-${ONLY%%,*}; fi
	throttle
	log "dstbench $(basename "$cfg") -seeds $seeds $*"
	"$(dstbench_bin)" -config "$run_cfg" -seeds "$seeds" -first "${FIRST:-1}" -held-out -out "$out.json" "$@" >"$out.txt" 2>&1 || {
		log "dstbench failed: $(tail -3 "$out.txt")"
		return 1
	}
	python3 -I "$VERIFY/rows.py" dstbench "$out.json" "$prefix" >"$out.rows"
}

# explore DIR PKG TAGS TEST BUDGET ROOT OUT FIND...: guided exploration of
# one sweep from first seed ROOT, up to BUDGET runs; a guided row per FIND
# appended to OUT.rows. A FIND is ID (the first failure: the exploration
# stops after its generation) or ID=RE (the first failure whose error
# matches RE, or with RE "cov:MARKER" the first run reaching MARKER: the
# exploration keeps going through its budget). The caller sets the switch
# environment.
explore() {
	local dir=$1 pkg=$2 tags=$3 test=$4 budget=$5 root=$6 out=$7
	shift 7
	local j=$out-$root.jsonl keep= f
	for f in "$@"; do case $f in *=*) keep=-dst.keepgoing ;; esac; done
	rm -f "$j"
	throttle
	log "explore $test from $root, up to $budget runs: $*"
	(cd "$dir" && go test -count=1 -timeout 30m ${tags:+-tags $tags} -run "^$test\$" "$pkg" \
		-dst.explore="$budget" -dst.first="$root" -dst.json="$j" -dst.corpus=false -dst.xprocess=false \
		$keep >"$out-$root.txt" 2>&1 || true)
	for f in "$@"; do
		case $f in
		*=*) python3 -I "$VERIFY/rows.py" explore "${f%%=*}" "$budget" "$root" "$j" "${f#*=}" >>"$out.rows" ;;
		*) python3 -I "$VERIFY/rows.py" explore "$f" "$budget" "$root" "$j" >>"$out.rows" ;;
		esac
	done
}

# sweep DIR PKG TAGS TEST SEEDS OUT KIND ID [EXCLUDE]: a plain sweep of
# SEEDS seeds from $FIRST (1) with every seed recorded (-dst.json), a row of
# KIND (plant or baseline) to OUT.rows, the seeds EXCLUDE left out of the
# count. For a suite with known noisy seeds, where dstbench can't skip them.
# The caller sets the switch environment.
sweep() {
	local dir=$1 pkg=$2 tags=$3 test=$4 seeds=$5 out=$6 kind=$7 id=$8 ex=${9:-}
	local j=$out.jsonl
	rm -f "$j"
	throttle
	log "sweep $id: $test, $seeds seeds from ${FIRST:-1}"
	(cd "$dir" && go test -count=1 -timeout 60m ${tags:+-tags $tags} -run "^$test\$" "$pkg" \
		-dst.seeds="$seeds" -dst.first="${FIRST:-1}" -dst.keepgoing -dst.json="$j" -dst.corpus=false -dst.xprocess=false >"$out.txt" 2>&1 || true)
	python3 -I "$VERIFY/rows.py" sweep "$kind" "$id" "$j" "$ex" >"$out.rows"
}

# finish OUT: summary.tsv from every part's rows.
finish() {
	cat "$1"/raw/*.rows 2>/dev/null | sort -u >"$1/summary.tsv"
	log "$(basename "$1"): $(wc -l <"$1/summary.tsv" | tr -d ' ') rows in $1/summary.tsv"
}

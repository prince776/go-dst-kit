#!/usr/bin/env bash
# rosedb (fork, branch dst, with the wal fork's branch dst) and rosedb's
# guided-exploration testbed (rosedb and wal branches guided), at their
# pinned commits, against the go-dst-kit commit under test. All in the
# dstbugs build.
#
#   verify/rosedb.sh COMMIT LABEL [plants] [rates] [guided] [regress]
#
# plants   dst: TestDSTChecksCatchBugs (DST.md 15), every check against its
#          plant, every other fix on, $SEEDS seeds (100) a plant, and the
#          three sweeps with every fix on (TestDST{Contract,Crashes,Kills}Fixed)
#          as baselines; CHUNK=i/n runs a share of the plants.
# rates    guided: the combined sweep's plain rates (TestDSTGuidedRates) for
#          its five chained plants and finding 12 with its fix off, $RSEEDS
#          seeds (1000), and the no-plant control.
# guided   guided: runs to the first failure (TestDSTGuidedCompare, guided
#          arm, defaults), per plant from 3 first seeds, $BUDGET runs (2000).
# regress  dst: one test per finding (each checks upstream fails and the fix
#          passes); guided: the scripted chains (each passes without its plant
#          and fails with it). pass/fail.
source "$(dirname "$0")/lib.sh"
COMMIT=$1 LABEL=$2
shift 2
PARTS=" ${*:-plants rates guided regress} "
want() { [[ $PARTS == *" $1 "* ]]; }

KIT=$(kit_at "$COMMIT")
A=$(worktree "$HOME/projects/rosedb" "${REF_ROSEDB:-$PIN_ROSEDB}" rosedb)
W=$(worktree "$HOME/projects/wal" "${REF_WAL:-$PIN_WAL}" wal)
G=$(worktree "$HOME/projects/rosedb" "${REF_ROSEDB_GUIDED:-$PIN_ROSEDB_GUIDED}" rosedb-guided)
GW=$(worktree "$HOME/projects/wal" "${REF_WAL_GUIDED:-$PIN_WAL_GUIDED}" wal-guided)
OUT=$(run_dir "$LABEL" rosedb)
gowork "$OUT/raw/dst.work" "$A" "$W" "$KIT"
gowork "$OUT/raw/guided.work" "$G" "$GW" "$KIT"
meta "$OUT" kit "$(git -C "$KIT" rev-parse HEAD)"
meta "$OUT" adopter "rosedb $(git -C "$A" rev-parse HEAD) wal $(git -C "$W" rev-parse HEAD) guided $(git -C "$G" rev-parse HEAD) wal-guided $(git -C "$GW" rev-parse HEAD)"

PLANTS="skip-commit-sync/crashes index-without-batch-end/crashes no-sync-on-rotate/crashes buffer-until-sync/kills db-sync-noop/no_faults stale-index-update/no_faults get-truncates/no_faults scan-skips-first/no_faults merge-copies-stale/no_faults reopen-skips-active-segment/no_faults no-dir-lock/no_faults without-truncate-torn-tail/crashes"
GUIDED_PLANTS="install-last-not-idempotent rotate-sync-deferred merged-next-segment-skipped torn-first-chunk-kept merge-hint-unsynced-multiseg unfix:merge-syncs-newer-writes"

if want plants; then
	export GOWORK=$OUT/raw/dst.work
	i=${CHUNK:-1/1}
	k=0 pick=""
	for p in $PLANTS; do
		[ $((k % ${i#*/})) -eq $((${i%/*} - 1)) ] && pick="$pick|${p%/*}"
		k=$((k + 1))
	done
	pick=${pick#|}
	t=$OUT/raw/plants-${i%/*}.txt
	throttle
	log "rosedb plants ($i): $pick, ${SEEDS:-100} seeds each"
	(cd "$A" && go test -tags dstbugs -count=1 -v -timeout 30m -run "^TestDSTChecksCatchBugs\$/^($pick)\$/" . -dst.seeds=${SEEDS:-100} >"$t" 2>&1 || true)
	# "<name>: caught on K of N seeds", "K of N seeds failed, none by", "missed in N seeds"
	python3 -I - "$t" >"$OUT/raw/plants-${i%/*}.rows" <<-'EOF'
		import re, sys
		for line in open(sys.argv[1]):
		    m = (re.search(r"\s(\S+): caught on (?P<k>\d+) of (?P<n>\d+) seeds", line)
		         or re.search(r"\s(\S+): (?P<k>\d+) of (?P<n>\d+) seeds failed, none by", line))
		    if m:
		        print(f"plant\trosedb.{m.group(1)}\t{m.group('n')}\t{m.group('k')}\t\t\t")
		        continue
		    m = re.search(r"\s(\S+): missed in (\d+) seeds", line)
		    if m:
		        print(f"plant\trosedb.{m.group(1)}\t{m.group(2)}\t0\t\t\t")
	EOF
	if [ "${i%/*}" = 1 ]; then
		cat >"$OUT/raw/baseline.dstbench.json" <<-'EOF'
			{"package": ".", "tags": "dstbugs", "env": "DSTBUG", "baseline": ["TestDSTContractFixed", "TestDSTCrashesFixed", "TestDSTKillsFixed"], "bugs": []}
		EOF
		bench "$A" "$OUT/raw/baseline.dstbench.json" "${SEEDS:-100}" "$OUT/raw/baseline" "rosedb."
	fi
fi

if want rates; then
	export GOWORK=$OUT/raw/guided.work
	t=$OUT/raw/rates.txt
	throttle
	log "rosedb guided testbed: plain rates, ${RSEEDS:-1000} seeds per plant"
	(cd "$G" && GUIDED_RATES=1 GUIDED_SEEDS=${RSEEDS:-1000} GUIDED_PLANT=$(echo $GUIDED_PLANTS | tr ' ' ,) \
		go test -tags dstbugs -count=1 -v -timeout 60m -run '^TestDSTGuidedRates$' . >"$t" 2>&1 || true)
	python3 -I - "$t" >"$OUT/raw/rates.rows" <<-'EOF'
		import re, sys
		for line in open(sys.argv[1]):
		    m = re.search(r"\s(\S+): (\d+) of (\d+) failed \(first seed", line)
		    if m:
		        print(f"plant\trosedb-guided.{m.group(1)}\t{m.group(3)}\t{m.group(2)}\t\t\t")
	EOF
	cat >"$OUT/raw/control.dstbench.json" <<-'EOF'
		{"package": ".", "tags": "dstbugs", "env": "DSTBUG", "baseline": ["TestDSTGuidedBaseline"], "bugs": []}
	EOF
	bench "$G" "$OUT/raw/control.dstbench.json" "${RSEEDS:-1000}" "$OUT/raw/control" "rosedb-guided."
fi

if want guided; then
	export GOWORK=$OUT/raw/guided.work
	for p in ${GPLANTS:-$GUIDED_PLANTS}; do
		rows=$OUT/raw/guided-${p//:/_}.rows
		rm -f "$rows"
		for root in 1 4001 8001; do
			t=$OUT/raw/guided-${p//:/_}-$root.txt
			throttle
			log "rosedb guided $p from $root, up to ${BUDGET:-2000} runs"
			(cd "$G" && GUIDED_ARM=guided GUIDED_PLANT=$p GUIDED_FIRST=$root GUIDED_BUDGET=${BUDGET:-2000} \
				go test -tags dstbugs -count=1 -v -timeout 30m -run '^TestDSTGuidedCompare$' . >"$t" 2>&1 || true)
			python3 -I - "$p" "$root" "${BUDGET:-2000}" "$t" >>"$rows" <<-'EOF'
				import re, sys
				p, root, budget, path = sys.argv[1:]
				found, note = "-", "no RESULT line"
				for line in open(path):
				    m = re.search(r"RESULT .*first failure at run (-?\d+) \(via (\"[^\"]*\")\).*; (\d+) runs in", line)
				    if m:
				        found = m.group(1) if int(m.group(1)) > 0 else "-"
				        note = f"ran={m.group(3)} via={m.group(2)}"
				print(f"guided\trosedb-guided.{p}\t{budget}\t\t\t{root}:{found}\t{note}")
			EOF
		done
	done
fi

if want regress; then
	export GOWORK=$OUT/raw/dst.work
	throttle
	log "rosedb: one test per finding"
	(cd "$A" && go test -tags dstbugs -count=1 -json -timeout 15m -run '^(TestNewSegmentDirSync|TestMergeOutputDurable|TestTornTailOpens|TestIteratorDuringMerge|TestCloseDuringMerge|TestBytesPerSync|TestUnfinishedMergeHint|TestKeyBufferAliasing)$' . >"$OUT/raw/regress.json" 2>&1 || true)
	python3 -I "$VERIFY/rows.py" gotest "rosedb." "$OUT/raw/regress.json" | grep -v '/' >"$OUT/raw/regress.rows" || true
	export GOWORK=$OUT/raw/guided.work
	throttle
	log "rosedb guided testbed: scripted chains"
	(cd "$G" && go test -tags dstbugs -count=1 -json -timeout 15m -run '^TestScripted' . >"$OUT/raw/regress-guided.json" 2>&1 || true)
	python3 -I "$VERIFY/rows.py" gotest "rosedb-guided." "$OUT/raw/regress-guided.json" | grep -v '/' >"$OUT/raw/regress-guided.rows" || true
fi
finish "$OUT"

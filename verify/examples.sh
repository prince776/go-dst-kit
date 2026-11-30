#!/usr/bin/env bash
# go-dst-kit's own examples/ module, at the commit under test.
#
#   verify/examples.sh COMMIT LABEL [plants] [guided] [regress]
#
# plants   every Bugs switch of every example, 3000 seeds each, through
#          dstbench and an overlay test (overlay/examples: the example's own
#          options and harness, with the switch named by VERIFY_BUG on)
# guided   the plants under 2% at the baseline ($GUIDED): guided runs to
#          the first failure, 3 first seeds, $BUDGET runs (1000)
# regress  the module's whole suite (go test -json ./...): TestPlantedBugs
#          and the other negative tests (TestAmbiguityBugsNeedFaultPoints,
#          TestClockBugsNeedSkew, TestFSContract's NoDelimiter, TestHonoursFaults'
#          IgnoreFaults, TestWALDiskErrors' NoRepairAfterError) and
#          TestMarksSteer (guided exploration finds SwallowUploadError sooner
#          than sweeps), each pass/fail; and TestMarksSteer's runs to find.
source "$(dirname "$0")/lib.sh"
COMMIT=$1 LABEL=$2
shift 2
PARTS=" ${*:-plants guided regress} "
want() { [[ $PARTS == *" $1 "* ]]; }

KIT=$(kit_at "$COMMIT")
OUT=$(run_dir "$LABEL" examples)
meta "$OUT" kit "$(git -C "$KIT" rev-parse HEAD)"
SEEDS=${SEEDS:-3000}

# The switches, per package (each an exported field of the package's Bugs).
BUGS="
wal:NoFsync,NoDirSync,NoTruncateTornTail,ChecksumDataOnly,NoRepairAfterError
dedupe:InMemorySeen,SeparateSeenFile
gcounter:MergeSum,NoFsyncBeforeRename
twophase:DecideAlone,SendBeforeLog,NoPrepareLog
heartbeat:NoSeq,NoIncarnation,LearnsMembers
objstore:BlindRetry,TimeoutAsFailure,NoConditional
lease:ClockFromReply,NoStepDown,ServerForgets,NoDriftMargin,AbsoluteExpiry,NoFencing
workerpool:AddInWorker,ReturnOnError,CloseEarly
blobfs:SwallowUploadError
"
PKGS=$(for l in $BUGS; do echo "${l%%:*}"; done)

if want plants; then
	ov=$OUT/raw/overlay.json
	python3 -I - "$KIT" "$VERIFY/overlay/examples" "$ov" $PKGS <<-'EOF'
		import json, sys
		kit, src, out, pkgs = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4:]
		json.dump({"Replace": {f"{kit}/examples/{p}/zz_verify_{p}_test.go": f"{src}/zz_verify_{p}_test.go.in" for p in pkgs}}, open(out, "w"))
	EOF
	bench=$(dstbench_bin)
	: >"$OUT/raw/plants.rows"
	for l in $BUGS; do
		pkg=${l%%:*} bugs=${l#*:}
		cfg=$KIT/examples/.verify-$pkg.dstbench.json
		python3 -I - "$pkg" "$bugs" "$cfg" <<-'EOF'
			import json, sys
			pkg, bugs, out = sys.argv[1], sys.argv[2].split(","), sys.argv[3]
			json.dump({"package": "./" + pkg, "env": "VERIFY_BUG", "baseline": ["TestVerifyPlant"],
			           "bugs": [{"name": b, "tests": ["TestVerifyPlant"]} for b in bugs]}, open(out, "w"), indent=1)
		EOF
		throttle
		log "examples/$pkg: $bugs ($SEEDS seeds each, and the baseline)"
		GOFLAGS="-overlay=$ov" "$bench" -config "$cfg" -seeds "$SEEDS" -held-out -out "$OUT/raw/plants-$pkg.json" >"$OUT/raw/plants-$pkg.txt" 2>&1
		python3 -I "$VERIFY/rows.py" dstbench "$OUT/raw/plants-$pkg.json" "$pkg." >>"$OUT/raw/plants.rows"
	done
fi

# guided: the plants under 2% of seeds at the baseline, guided runs to
# the first failure (TestVerifyPlant with -dst.explore) from 3 first seeds.
GUIDED="lease:ClockFromReply lease:NoDriftMargin twophase:SendBeforeLog"
if want guided; then
	ov=$OUT/raw/overlay-guided.json
	python3 -I - "$KIT" "$VERIFY/overlay/examples" "$ov" $PKGS <<-'EOF'
		import json, sys
		kit, src, out, pkgs = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4:]
		json.dump({"Replace": {f"{kit}/examples/{p}/zz_verify_{p}_test.go": f"{src}/zz_verify_{p}_test.go.in" for p in pkgs}}, open(out, "w"))
	EOF
	for g in $GUIDED; do
		pkg=${g%%:*} bug=${g#*:}
		rm -f "$OUT/raw/guided-$pkg-$bug.rows"
		for root in 1 1001 2001; do
			VERIFY_BUG=$bug GOFLAGS="-overlay=$ov" explore "$KIT/examples" "./$pkg" "" TestVerifyPlant "${BUDGET:-1000}" $root "$OUT/raw/guided-$pkg-$bug" "examples.$pkg.$bug"
		done
	done
fi

if want regress; then
	throttle
	log "examples: the whole suite"
	(cd "$KIT/examples" && go test -count=1 -json -timeout 15m ./... >"$OUT/raw/regress.json" 2>&1 || true)
	python3 -I "$VERIFY/rows.py" gotest "examples." "$OUT/raw/regress.json" | grep -v '/' >"$OUT/raw/regress.rows" || true
	# TestMarksSteer's guided runs to the first failure, per first seed.
	python3 -I - "$OUT/raw/regress.json" >>"$OUT/raw/regress.rows" <<-'EOF'
		import json, re, sys
		rx = re.compile(r"from seed (\d+): exploration's first failure at run (\d+)")
		for line in open(sys.argv[1]):
		    try:
		        e = json.loads(line)
		    except ValueError:
		        continue
		    m = rx.search(e.get("Output") or "")
		    if m and e.get("Test") == "TestMarksSteer":
		        print("\t".join(["guided", "examples.blobfs.SwallowUploadError(TestMarksSteer)", "400", "", "", f"{m.group(1)}:{m.group(2)}", ""]))
	EOF
fi

cat "$OUT"/raw/*.rows | sort -u >"$OUT/summary.tsv"
log "examples: $(wc -l <"$OUT/summary.tsv") rows in $OUT/summary.tsv"

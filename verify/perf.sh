#!/usr/bin/env bash
# Performance at the go-dst-kit commit under test.
#
#   verify/perf.sh COMMIT LABEL [micro] [sim]
#
# micro  production cost per World call against plain std: the overlay
#        benchmarks (overlay/perf: Now, Sleep(0), FS().OpenFile, a buffered
#        Chan send+recv, Mutex), and the library's own PingPong (unbuffered
#        round trip, two goroutines), -count 6, medians; rows are Real's
#        ns/op and Real minus Raw.
# sim    simulated steps per second (and seeds per second) of three
#        representative suites with one seed at a time (-dst.parallel=1):
#        raft's combined sweep (every fix on), pebble's W1 and rosedb's
#        guided-testbed baseline; from -dst.json's steps and wall time.
#
# Timing is noisy on a shared machine: compare runs made under similar load
# (meta.tsv records the load average at the start).
source "$(dirname "$0")/lib.sh"
COMMIT=$1 LABEL=$2
shift 2
PARTS=" ${*:-micro sim} "
want() { [[ $PARTS == *" $1 "* ]]; }

KIT=$(kit_at "$COMMIT")
OUT=$(run_dir "$LABEL" perf)
meta "$OUT" kit "$(git -C "$KIT" rev-parse HEAD)"
meta "$OUT" load "$(sysctl -n vm.loadavg)"

if want micro; then
	printf '{"Replace":{"%s/dst/zz_verify_bench_test.go":"%s/overlay/perf/zz_verify_bench_test.go.in"}}' "$KIT" "$VERIFY" >"$OUT/raw/overlay.json"
	throttle
	log "perf: micro benchmarks"
	(cd "$KIT" && GOWORK=off go test -overlay="$OUT/raw/overlay.json" -run '^$' -bench '^Benchmark(Verify.*|PingPong(Raw|Real))$' -benchtime=200ms -count=6 ./dst >"$OUT/raw/micro.txt" 2>&1 || true)
	python3 -I - "$OUT/raw/micro.txt" >"$OUT/raw/micro.rows" <<-'EOF'
		import re, statistics, sys
		ns = {}
		for line in open(sys.argv[1]):
		    m = re.match(r"Benchmark(\S+?)(?:-\d+)?\s+\d+\s+([\d.]+) ns/op", line)
		    if m:
		        ns.setdefault(m.group(1), []).append(float(m.group(2)))
		med = {k: statistics.median(v) for k, v in ns.items()}
		for k in sorted(med):
		    if k.endswith("Real"):
		        op = k[:-4]
		        raw = med.get(op + "Raw")
		        print(f"perf\tmicro.{op}.real\t\t\t{med[k]:.2f}\t\tns/op")
		        if raw is not None:
		            print(f"perf\tmicro.{op}.overhead\t\t\t{max(med[k] - raw, 0.01):.2f}\t\tns/op over std ({raw:.2f})")
	EOF
fi

if want sim; then
	rm -f "$OUT"/raw/sim*.rows
	sim() { # name dir gowork tags test seeds [env...]
		local name=$1 dir=$2 work=$3 tags=$4 test=$5 seeds=$6
		shift 6
		local j=$OUT/raw/sim-$name.jsonl
		rm -f "$j"
		throttle
		log "perf: $name, $seeds seeds one at a time"
		(cd "$dir" && env GOWORK="$work" "$@" go test -count=1 -timeout 30m ${tags:+-tags $tags} -run "^$test\$" . \
			-dst.seeds="$seeds" -dst.parallel=1 -dst.keepgoing -dst.corpus=false -dst.xprocess=false -dst.json="$j" >"$OUT/raw/sim-$name.txt" 2>&1 || true)
		python3 -I - "$name" "$j" >>"$OUT/raw/sim.rows" <<-'EOF'
			import json, sys
			name, path = sys.argv[1:]
			steps = wall = n = 0
			for line in open(path):
			    r = json.loads(line)
			    steps += r.get("steps", 0); wall += r["wall_ns"]; n += 1
			print(f"perf\tsim.{name}.steps_per_s\t{n}\t\t{steps / (wall / 1e9):.0f}\t\tsimulated steps per second of wall, one seed at a time")
			print(f"perf\tsim.{name}.ms_per_seed\t{n}\t\t{wall / 1e6 / n:.1f}\t\tms of wall per seed")
		EOF
	}
	R=$(worktree "$HOME/projects/raft" "${REF_RAFT:-$PIN_RAFT}" raft)
	gowork "$OUT/raw/raft.work" "$R" "$KIT"
	sim raft "$R" "$OUT/raw/raft.work" dstbugs TestDSTPhase3Sweep 40
	P=$(worktree "$HOME/projects/pebble" "${REF_PEBBLE:-$PIN_PEBBLE}" pebble)
	gowork "$OUT/raw/pebble.work" "$P" "$KIT"
	sim pebble "$P" "$OUT/raw/pebble.work" dstbugs TestDSTW1 20 DSTFIX=
	G=$(worktree "$HOME/projects/rosedb" "${REF_ROSEDB_GUIDED:-$PIN_ROSEDB_GUIDED}" rosedb-guided)
	GW=$(worktree "$HOME/projects/wal" "${REF_WAL_GUIDED:-$PIN_WAL_GUIDED}" wal-guided)
	gowork "$OUT/raw/rosedb.work" "$G" "$GW" "$KIT"
	sim rosedb-guided "$G" "$OUT/raw/rosedb.work" dstbugs TestDSTGuidedBaseline 100
fi
finish "$OUT"

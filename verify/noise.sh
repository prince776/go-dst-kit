#!/usr/bin/env bash
# The noise floor: three representative cells measured again on a disjoint
# seed range (from seed 100001), into results/<LABEL>-alt, so
#   python3 verify/compare.py verify/results/<LABEL> verify/results/<LABEL>-alt
# shows how far two baselines of the same commit differ.
#
#   verify/noise.sh COMMIT LABEL
source "$(dirname "$0")/lib.sh"
COMMIT=$1 LABEL=$2
export FIRST=100001
ONLY=vote-ignores-log "$VERIFY/raft.sh" "$COMMIT" "$LABEL-alt" plants
ONLY=confirm-stops-timer "$VERIFY/memberlist.sh" "$COMMIT" "$LABEL-alt" plants
ONLY=checkpoint-no-dir-sync "$VERIFY/pebble.sh" "$COMMIT" "$LABEL-alt" plants

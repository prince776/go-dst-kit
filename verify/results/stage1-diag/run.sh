#!/bin/bash
S=/private/tmp/claude-501/-Users-prince-projects/28e7dd8e-5f73-4020-992e-e1ad7c0aa47a/scratchpad; G=$S/vt/gray
export GOTOOLCHAIN=go1.25.0 GOMAXPROCS=4
one() { # side raftdir kitdir src
  printf 'go 1.25.0\n\nuse (\n\t%s\n\t%s\n)\n' "$2" "$3" >$G/$1.work
  printf '{"Replace":{"%s/zz_verify_gray_test.go":"%s"}}' "$2" "$4" >$G/$1.json
  (cd $2 && VERIFY_OUT=$G/$1.tsv GOWORK=$G/$1.work go test -tags dstbugs -overlay=$G/$1.json -count=1 -timeout 30m -run '^TestVerifyGray$' -v . 2>&1 | grep -E "GRAY|FAIL|ok |error|undefined|cannot" | head)
}
echo old; one old $S/wt/raft-b571aa0e3f29 $S/wt/kit-ae764e5b7cb0 $G/old.go
echo new; one new $S/wt/raft-f22d39284fac $S/wt/kit-9b7dbcd90998 $G/new.go

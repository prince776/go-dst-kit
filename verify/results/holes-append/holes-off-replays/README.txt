Replays on the marked kit (e81a77f + VERIFY marks + VERIFY_NOHOLES gate + a per-hole page log), single seeds:
pebble W1 F3 (VERIFY_FIXES=known-minus:blob-rewrite-abort) seed 155; raft phase-3 fix-off:snapshot-fallback-needs-log seed 647.
nh0 = holes as drawn (trace equals the sweep's), nh1 = VERIFY_NOHOLES=1 (holes never applied), fixon = all fixes, holes on.
pebble 155: fails both ways, same error (C10 "Release called on a BufferPool with in-use buffers"); the one hole: a never-synced 150819-byte file lost whole (all pages appended range, durable 0). Passes with all fixes.
raft 647: fails both ways, same panic ("log not found" in NewRaft); the one hole: one page at 61440 in an overwritten range of a 65023-byte file. Passes with all fixes.

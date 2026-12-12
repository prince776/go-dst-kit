// Package corpus is race detection's corpus as a gate (DESIGN-RACE §6,
// §10): racy programs and their safe twins for every race kind (the
// program against itself, program memory handed to a device, a device's
// memory leaked to the program, checks, the kit against itself), each on
// a built-in device and on a user-written one, each with a reference
// under plain -race, and the same device logic as a service fake behind
// dst.Call. Its tests run only in a -race build (corpus_race_test.go).
//
// Its programs sit in this package's non-test files and in
// internal/racecorpus: production code of a user's own, as an adopter's
// would be, never the kit's own code nor test files (the race filter
// drops a race between two test-file accesses: test code may rely on the
// simulation running one goroutine at a time). The filter judges them as
// an adopter's. The runner and the pinned outcomes are the tests.
//
// Verified:
//   - [race-corpus] Every case's outcome under race detection is pinned
//     (internal/racecorpus/corpus's expect table): a racy case caught in
//     every seed or missed in every seed, a case's false alarms present
//     or absent, as recorded, misses and false alarms included, so a
//     change that fixes or breaks one fails until the table is updated;
//     every reference holds under plain -race (racy reported, safe
//     quiet, retried once for the race detector's own noise); a case on
//     a built-in device and its twin on a user-written one get the same
//     verdict, and so do a device case and its fake twin, except the
//     pairs the table lists with the reason.
package corpus

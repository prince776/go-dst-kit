package resourcetrack_test

import (
	"testing"

	"github.com/prince776/go-dst-kit/internal/resourcetrack"
)

// mkEntry is one entry of machine m at incarnation inc.
func mkEntry(m any, inc int, kind, name string) *resourcetrack.Entry {
	return &resourcetrack.Entry{Kind: kind, Name: name, M: m, Inc: inc}
}

// openNames lists the open entries' names in ID order.
func openNames(r *resourcetrack.Registry) []string {
	var out []string
	for _, e := range r.OpenEntries() {
		out = append(out, e.Name)
	}
	return out
}

// Verifies: [leak-cap]
// The registry refuses past its cap and records that it did, and the cap
// bounds the handles held open at once, not the run's total.
// Fails if: a third handle registers past a cap of two, or a refused
// entry gets an ID, or Stats.Capped stays false; or, the negative case,
// a fresh registry at the default cap refuses three ordinary entries, or
// closing one under the cap does not make room for the next.
func TestRegistryCap(t *testing.T) {
	// The negative case first, at the default cap: ordinary runs are not
	// refused.
	big := resourcetrack.New()
	m := new(int)
	for range 3 {
		if !big.Register(mkEntry(m, 1, resourcetrack.KindFile, "f")) {
			t.Fatal("the default cap refused an ordinary entry")
		}
	}
	if st := big.Stats(); st.Open != 3 || st.Capped {
		t.Errorf("a fresh registry's stats: %+v, want 3 open and no cap", st)
	}

	old := resourcetrack.SetMaxOpenForTest(2)
	defer resourcetrack.SetMaxOpenForTest(old)
	r := resourcetrack.New()
	e1, e2 := mkEntry(m, 1, resourcetrack.KindFile, "one"), mkEntry(m, 1, resourcetrack.KindFile, "two")
	e3 := mkEntry(m, 1, resourcetrack.KindFile, "three")
	if !r.Register(e1) || !r.Register(e2) {
		t.Fatal("the first two entries under a cap of 2 were refused")
	}
	if r.Register(e3) {
		t.Error("a third handle registered past the cap of 2")
	}
	if e3.ID != 0 {
		t.Errorf("the refused entry got ID %d, want 0", e3.ID)
	}
	if st := r.Stats(); st.Open != 2 || st.Closed != 0 || !st.Capped {
		t.Errorf("stats past the cap: %+v, want 2 open and Capped", st)
	}
	// A refused handle's Close changes nothing (it was never registered).
	r.Closed(e3)
	if st := r.Stats(); st.Closed != 0 {
		t.Errorf("the refused entry's Close counted: %+v", st)
	}
	// The cap is on what is held open at once: closing makes room.
	r.Closed(e1)
	r.Closed(e1) // a second Close of the same handle counts once
	if st := r.Stats(); st.Open != 1 || st.Closed != 1 {
		t.Errorf("stats after one Close: %+v, want 1 open and 1 closed", st)
	}
	if !r.Register(mkEntry(m, 1, resourcetrack.KindFile, "three")) {
		t.Error("a handle was refused with room under the cap")
	}
}

// Verifies: [leak-cap]
// The exited set is capped like the open set: every entry a clean end
// snapshots counts in Stats.Exited, but at most the cap's worth is kept
// for the report -- the lowest IDs, so which entries survive never
// depends on map order -- and the run records that the cap was hit.
// Fails if: Stats.Exited is not the true total of the snapshotted
// entries; the kept set grows past the cap, or keeps the wrong entries
// (not the lowest IDs); or the run does not record the cap. The
// negative case: a fresh registry at the default cap keeps a snapshot
// whole and records no cap.
func TestRegistryExitedCap(t *testing.T) {
	// The negative case first, at the default cap: an ordinary run's
	// snapshot is kept whole.
	big := resourcetrack.New()
	m := new(int)
	for range 3 {
		if !big.Register(mkEntry(m, 0, resourcetrack.KindFile, "f")) {
			t.Fatal("the default cap refused an ordinary entry")
		}
	}
	big.SnapshotExited(m, 0, 2)
	if st := big.Stats(); st.Open != 0 || st.Exited != 3 || st.Capped {
		t.Errorf("a fresh registry's snapshot stats: %+v, want 3 exited, nothing open and no cap", st)
	}

	old := resourcetrack.SetMaxOpenForTest(2)
	defer resourcetrack.SetMaxOpenForTest(old)
	r := resourcetrack.New()
	e1 := mkEntry(m, 0, resourcetrack.KindFile, "one")
	e2 := mkEntry(m, 1, resourcetrack.KindFile, "two")
	e3 := mkEntry(m, 1, resourcetrack.KindFile, "three")
	if !r.Register(e1) {
		t.Fatal("the first entry under a cap of 2 was refused")
	}
	// One entry kept: the first incarnation's clean end.
	r.SnapshotExited(m, 0, 7)
	if st := r.Stats(); st.Exited != 1 || st.Capped {
		t.Errorf("stats after the first end: %+v, want 1 exited and no cap", st)
	}
	// Two more, then the next incarnation's clean end: the cap lets one
	// of them into the report and records that the other could not.
	if !r.Register(e2) || !r.Register(e3) {
		t.Fatal("the next incarnation's entries were refused under the cap")
	}
	r.SnapshotExited(m, 1, 5)
	if st := r.Stats(); st.Open != 0 || st.Exited != 3 || !st.Capped {
		t.Errorf("stats past the exited cap: %+v, want 3 exited, nothing open and Capped", st)
	}
	ex := r.ExitedEntries()
	if len(ex) != 2 {
		t.Fatalf("the exited set has %d entries, want the 2 the cap keeps", len(ex))
	}
	if ex[0] != e1 || ex[1] != e2 || e1.Code != 7 || e2.Code != 5 {
		t.Errorf("the exited set is %v with codes %d and %d, want e1 (7) then e2 (5): the cap keeps the lowest IDs", ex, e1.Code, e2.Code)
	}
	// A later end still counts its entry, and keeps nothing new.
	e4 := mkEntry(m, 2, resourcetrack.KindConn, "four")
	if !r.Register(e4) {
		t.Fatal("the later entry was refused under the cap")
	}
	r.SnapshotExited(m, 2, 9)
	if st := r.Stats(); st.Exited != 4 || !st.Capped {
		t.Errorf("stats after the later end: %+v, want 4 exited and Capped", st)
	}
	if ex := r.ExitedEntries(); len(ex) != 2 {
		t.Errorf("the exited set grew to %d past the cap of 2", len(ex))
	}
}

// Verifies: [leak-at-exit] [leak-crash-drops]
// A clean end snapshots an incarnation's own open entries with its exit
// code -- every entry gets its own incarnation's end's verdict; an
// unclean end drops them; the first end-handling of an incarnation
// wins; other machines' and other incarnations' entries are untouched;
// and a first incarnation's end (incarnation 0, the commonest) is
// handled like any other's.
// Fails if: SnapshotExited leaves an entry open, loses its code, takes
// another machine's, or gives one incarnation's entries another
// incarnation's end's verdict; Discard keeps an entry, moves it to the
// exited set, or drops another incarnation's; a second end-handling of
// the same incarnation (a terminate's snapshot followed by its kill's
// crash hook, a repeat Exit) changes what the first one did; a first
// incarnation's end goes unhandled; or entries of an incarnation nobody
// ended go missing.
func TestRegistryEnds(t *testing.T) {
	r := resourcetrack.New()
	m0, m1, m2, m3 := new(int), new(int), new(int), new(int)
	e0 := mkEntry(m0, 0, resourcetrack.KindFile, "z") // first incarnations
	e6 := mkEntry(m3, 0, resourcetrack.KindConn, "y")
	e1 := mkEntry(m1, 1, resourcetrack.KindFile, "a")
	e2 := mkEntry(m1, 2, resourcetrack.KindFile, "b")
	e4 := mkEntry(m1, 3, resourcetrack.KindFile, "d")
	e3 := mkEntry(m2, 1, resourcetrack.KindFile, "c")
	for _, e := range []*resourcetrack.Entry{e0, e6, e1, e2, e4, e3} {
		if !r.Register(e) {
			t.Fatal("an ordinary entry was refused")
		}
	}

	// A first incarnation's clean end: e0 is snapshotted with its code,
	// and a second end-handling of the same incarnation changes nothing.
	r.SnapshotExited(m0, 0, 7)
	if got := openNames(r); len(got) != 5 || got[0] != "y" || got[1] != "a" || got[2] != "b" || got[3] != "d" || got[4] != "c" {
		t.Errorf("after the first incarnation's snapshot the open set is %v, want y, a, b, d, c", got)
	}
	r.SnapshotExited(m0, 0, 8)
	r.Discard(m0, 0)
	if st := r.Stats(); st.Exited != 1 || st.Open != 5 {
		t.Errorf("stats after the repeat end-handling: %+v, want 1 exited and 5 open", st)
	}

	// A first incarnation's unclean end: e6 is dropped, not snapshotted,
	// and a later snapshot of it is a no-op.
	r.Discard(m3, 0)
	if got := openNames(r); len(got) != 4 || got[0] != "a" {
		t.Errorf("after the first incarnation's discard the open set is %v, want a, b, d, c", got)
	}
	r.SnapshotExited(m3, 0, 0)
	if st := r.Stats(); st.Exited != 1 || st.Open != 4 {
		t.Errorf("stats after the snapshot of a discarded first incarnation: %+v", st)
	}

	// A clean end of m1's incarnation 1 with code 3: e1 is snapshotted
	// with the code; e2 (a later incarnation) and e3 (another machine)
	// are untouched.
	r.SnapshotExited(m1, 1, 3)
	if got := openNames(r); len(got) != 3 || got[0] != "b" || got[1] != "d" || got[2] != "c" {
		t.Errorf("after the snapshot the open set is %v, want b, d, c", got)
	}
	ex := r.ExitedEntries()
	if len(ex) != 2 || ex[0] != e0 || ex[1] != e1 || e1.Code != 3 {
		t.Fatalf("the exited set is %v (e1.Code %d), want e0 then e1 with code 3", ex, e1.Code)
	}

	// The first end-handling wins: a second snapshot and a discard for
	// the same incarnation change nothing.
	r.SnapshotExited(m1, 1, 9)
	r.Discard(m1, 1)
	if st := r.Stats(); st.Exited != 2 || st.Open != 3 {
		t.Errorf("stats after the repeat end-handling: %+v, want 2 exited and 3 open", st)
	}
	if e1.Code != 3 {
		t.Errorf("e1's code became %d, want the first end's 3", e1.Code)
	}

	// An unclean end of m1's incarnation 2: e2 is dropped, not
	// snapshotted; e4 (a later incarnation) and m2's entries stay.
	r.Discard(m1, 2)
	if got := openNames(r); len(got) != 2 || got[0] != "d" || got[1] != "c" {
		t.Errorf("after the discard the open set is %v, want d, c", got)
	}
	if st := r.Stats(); st.Exited != 2 {
		t.Errorf("the discard moved an entry to the exited set: %+v", st)
	}
	// A snapshot for an incarnation whose end was already handled (the
	// discard above) is a no-op.
	r.SnapshotExited(m1, 2, 0)
	if st := r.Stats(); st.Exited != 2 || st.Open != 2 {
		t.Errorf("stats after the snapshot of a discarded incarnation: %+v", st)
	}

	// A clean end of m1's incarnation 3 stands on its own: e4 is
	// snapshotted with its code.
	r.SnapshotExited(m1, 3, 4)
	if e4.Code != 4 {
		t.Errorf("e4's code is %d, want 4", e4.Code)
	}
	// m2's incarnations end one at a time: each end takes its own
	// incarnation's entries only, never an earlier one's.
	r.SnapshotExited(m2, 1, 6)
	if e3.Code != 6 {
		t.Errorf("e3's code is %d, want the verdict of its own incarnation's end, 6", e3.Code)
	}
	e5 := mkEntry(m2, 2, resourcetrack.KindConn, "e")
	r.Register(e5)
	r.SnapshotExited(m2, 2, 1)
	if got := openNames(r); len(got) != 0 {
		t.Errorf("the open set is %v after all the machines ended, want empty", got)
	}
	ex = r.ExitedEntries()
	if len(ex) != 5 {
		t.Fatalf("the exited set has %d entries, want 5", len(ex))
	}
	for i := 1; i < len(ex); i++ {
		if ex[i-1].ID >= ex[i].ID {
			t.Errorf("the exited set is not in ID order: %d then %d", ex[i-1].ID, ex[i].ID)
		}
	}
	if st := r.Stats(); st.Open != 0 || st.Exited != 5 || st.Closed != 0 {
		t.Errorf("final stats: %+v, want 5 exited and nothing else", st)
	}
}

// Verifies: [leak-at-exit] [leak-crash-drops]
// At the registry's straggler semantics: an end-handling gives a verdict
// only to its own incarnation's entries. An entry that appeared after
// its incarnation's end was handled -- a straggler -- stays open: a
// later incarnation's clean end does not sweep it into the exited set,
// and a later unclean end does not drop it.
// Fails if: a later end takes the straggler (the exited set grows past
// the incarnation's own entries, or the open set loses it); or the
// straggler's incarnation shows on the wrong side of the report.
func TestRegistryStragglers(t *testing.T) {
	r := resourcetrack.New()
	m := new(int)

	// A clean end takes its own incarnation's entry...
	t0 := mkEntry(m, 0, resourcetrack.KindFile, "t0")
	if !r.Register(t0) {
		t.Fatal("t0 was refused")
	}
	r.SnapshotExited(m, 0, 5)

	// ...and a straggler of that ended incarnation, registered after
	// the end was handled, stays out of every later end's verdict: a
	// later clean end takes its own entries only.
	stray := mkEntry(m, 0, resourcetrack.KindConn, "stray")
	late := mkEntry(m, 2, resourcetrack.KindFile, "late")
	if !r.Register(stray) || !r.Register(late) {
		t.Fatal("the straggler's or the later entry was refused")
	}
	r.SnapshotExited(m, 2, 6)
	if got := openNames(r); len(got) != 1 || got[0] != "stray" {
		t.Errorf("after the later end the open set is %v, want just the straggler", got)
	}
	if st := r.Stats(); st.Open != 1 || st.Exited != 2 {
		t.Errorf("stats after the later end: %+v, want 1 open and 2 exited", st)
	}
	ex := r.ExitedEntries()
	if len(ex) != 2 || ex[0] != t0 || ex[0].Code != 5 || ex[1] != late || ex[1].Code != 6 {
		t.Errorf("the exited set is %v, want t0 (code 5) then late (code 6): a later end must not verdict the straggler", ex)
	}

	// A later unclean end likewise drops its own incarnation's entries
	// only: the straggler stays open.
	d3 := mkEntry(m, 3, resourcetrack.KindFile, "d3")
	if !r.Register(d3) {
		t.Fatal("d3 was refused")
	}
	r.Discard(m, 3)
	if got := openNames(r); len(got) != 1 || got[0] != "stray" {
		t.Errorf("after the discard the open set is %v, want just the straggler", got)
	}
}

// Verifies: [leak-unreachable-while-open]
// At the registry's end of that law: a handle's Close removes its entry
// from the open set once and counts it, and an entry that was never
// registered (the cap refused it) has no effect.
// Fails if: Closed keeps the entry, counts a Close twice, or touches an
// unregistered entry; or OpenEntries is not in registration order. (The
// law's liveness half -- the weak pointer flipping once the wrapper is
// collected -- is dst's tracking layer's, tested there.)
func TestRegistryClosed(t *testing.T) {
	r := resourcetrack.New()
	m := new(int)
	e1 := mkEntry(m, 1, resourcetrack.KindFile, "one")
	e2 := mkEntry(m, 1, resourcetrack.KindFile, "two")
	e3 := mkEntry(m, 1, resourcetrack.KindFile, "three")
	for _, e := range []*resourcetrack.Entry{e1, e2, e3} {
		if !r.Register(e) {
			t.Fatal("an ordinary entry was refused")
		}
	}
	r.Closed(e2)
	if got := openNames(r); len(got) != 2 || got[0] != "one" || got[1] != "three" {
		t.Errorf("after the Close the open set is %v, want one, three", got)
	}
	r.Closed(e2) // a double Close of one handle counts once
	if st := r.Stats(); st.Closed != 1 {
		t.Errorf("stats after a double Close: %+v, want 1 closed", st)
	}
	// A refused entry (the cap's) is not in the open set: closing it
	// changes nothing. The cap test's e3 shape, without touching the cap:
	// an entry the registry never took keeps ID 0 and Closed ignores it.
	never := mkEntry(m, 1, resourcetrack.KindFile, "never")
	r.Closed(never)
	if st := r.Stats(); st.Closed != 1 || st.Open != 2 {
		t.Errorf("stats after closing an unregistered entry: %+v", st)
	}
}

package clustersim

import "testing"

func TestLaw_ElectionSafety(t *testing.T) {
	inv := newInvariants()
	if first, err := inv.leader(3, 1); !first || err != nil {
		t.Fatalf("first leader of term 3: first=%v err=%v", first, err)
	}
	if first, err := inv.leader(3, 1); first || err != nil {
		t.Fatalf("same leader again: first=%v err=%v", first, err)
	}
	if _, err := inv.leader(4, 2); err != nil {
		t.Fatalf("a different leader of another term: %v", err)
	}
	if _, err := inv.leader(3, 2); err == nil {
		t.Fatal("two leaders of term 3 were not reported")
	}
}

func TestLaw_StateMachineSafety(t *testing.T) {
	inv := newInvariants()
	if err := inv.applied(1, 5, 2, 0xabc); err != nil {
		t.Fatal(err)
	}
	if err := inv.applied(2, 5, 2, 0xabc); err != nil {
		t.Fatalf("the same entry on another node: %v", err)
	}
	if err := inv.applied(3, 5, 2, 0xdef); err == nil {
		t.Fatal("different data at index 5 was not reported")
	}
	if err := inv.applied(3, 5, 3, 0xabc); err == nil {
		t.Fatal("a different term at index 5 was not reported")
	}
}

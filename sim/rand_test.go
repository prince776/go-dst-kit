package sim

import (
	"testing"
	"time"
)

// draw makes a mixed sequence of calls and returns what they produced.
func draw(r *Rand, n int) []uint64 {
	var out []uint64
	for i := range n {
		switch i % 6 {
		case 0:
			out = append(out, r.Uint64())
		case 1:
			out = append(out, uint64(r.Intn(1000)))
		case 2:
			out = append(out, uint64(r.Range(-5, 5)+5))
		case 3:
			out = append(out, uint64(r.Duration(0, time.Second)))
		case 4:
			out = append(out, uint64(r.Exp(time.Millisecond, 10*time.Millisecond)))
		case 5:
			if r.Chance(0.5) {
				out = append(out, 1)
			} else {
				out = append(out, 0)
			}
		}
	}
	return out
}

func equal(a, b []uint64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestLaw_SameSeedSameStream(t *testing.T) {
	for seed := range uint64(200) {
		if a, b := draw(NewRand(seed), 300), draw(NewRand(seed), 300); !equal(a, b) {
			t.Fatalf("seed %d: two generators diverged", seed)
		}
	}
}

func TestLaw_SeedsDiffer(t *testing.T) {
	seen := map[[4]uint64]uint64{}
	seeds := []uint64{}
	for s := range uint64(5000) {
		seeds = append(seeds, s, s<<32, s<<56, ^s)
	}
	for _, s := range seeds {
		r := NewRand(s)
		k := [4]uint64{r.Uint64(), r.Uint64(), r.Uint64(), r.Uint64()}
		if prev, ok := seen[k]; ok && prev != s {
			t.Fatalf("seeds %d and %d start with the same stream", prev, s)
		}
		seen[k] = s
	}
}

func TestLaw_ForkIsolates(t *testing.T) {
	for seed := range uint64(100) {
		// The parent's sequence after Fork must not depend on how much the
		// fork is used.
		p1 := NewRand(seed)
		f1 := p1.Fork()
		_ = draw(f1, 0)
		after1 := draw(p1, 50)

		p2 := NewRand(seed)
		f2 := p2.Fork()
		_ = draw(f2, 500)
		after2 := draw(p2, 50)
		if !equal(after1, after2) {
			t.Fatalf("seed %d: drawing from a fork changed the parent", seed)
		}
		// And the fork's stream depends only on the parent's state at Fork.
		p3 := NewRand(seed)
		if !equal(draw(p3.Fork(), 50), draw(NewRand(seed).Fork(), 50)) {
			t.Fatalf("seed %d: forks of identical parents differ", seed)
		}
		if equal(draw(NewRand(seed).Fork(), 50), draw(NewRand(seed), 50)) {
			t.Fatalf("seed %d: a fork repeats its parent's stream", seed)
		}
	}
}

func TestLaw_ChanceZeroIsFree(t *testing.T) {
	for seed := range uint64(50) {
		a, b := NewRand(seed), NewRand(seed)
		for range 100 {
			if a.Chance(0) || a.Chance(-1) {
				t.Fatal("Chance(<=0) returned true")
			}
		}
		if !equal(draw(a, 50), draw(b, 50)) {
			t.Fatalf("seed %d: Chance(0) consumed randomness", seed)
		}
	}
}

func TestLaw_Bounds(t *testing.T) {
	r := NewRand(7)
	for range 20000 {
		n := 1 + r.Intn(50)
		if v := r.Intn(n); v < 0 || v >= n {
			t.Fatalf("Intn(%d) = %d", n, v)
		}
		lo := r.Intn(20) - 10
		hi := lo + r.Intn(5)
		if v := r.Range(lo, hi); v < lo || v > hi {
			t.Fatalf("Range(%d, %d) = %d", lo, hi, v)
		}
		dlo := time.Duration(r.Intn(1000))
		dhi := dlo + time.Duration(r.Intn(1000))
		if v := r.Duration(dlo, dhi); v < dlo || v > dhi {
			t.Fatalf("Duration(%v, %v) = %v", dlo, dhi, v)
		}
		mean := dlo + time.Duration(r.Intn(1000))
		if v := r.Exp(dlo, mean); v < dlo || (mean > dlo && v > dlo+100*(mean-dlo)) {
			t.Fatalf("Exp(%v, %v) = %v", dlo, mean, v)
		}
	}
	// The edges are reachable.
	seenLo, seenHi := false, false
	for range 1000 {
		switch r.Range(3, 5) {
		case 3:
			seenLo = true
		case 5:
			seenHi = true
		}
	}
	if !seenLo || !seenHi {
		t.Fatal("Range(3, 5) never returned an endpoint")
	}
	if r.Duration(5, 5) != 5 || r.Duration(5, 1) != 5 || r.Exp(5, 5) != 5 {
		t.Fatal("degenerate Duration/Exp bounds don't return lo/min")
	}
}

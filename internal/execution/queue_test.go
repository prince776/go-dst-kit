package execution

import (
	"math/rand/v2"
	"runtime"
	"slices"
	"testing"
	"time"
)

// Verifies: [dispatch-is-constant]
// Fails if: handing out n jobs, with follow-ups that are Fresh or have a
// NotAfter among them, examines more than a few jobs per job, or copies the
// waiting jobs (in-process: allocating per dispatch in proportion to them).
func TestDispatchIsConstant(t *testing.T) {
	const n = 20000
	jobs := make([]Job, n)
	for i := range jobs {
		jobs[i] = Job{ID: uint64(i)}
	}
	later := time.Now().Add(time.Hour)
	follow := func() func(Outcome) ([]Job, bool) {
		next := uint64(n)
		return func(o Outcome) ([]Job, bool) {
			if o.ID >= n || o.ID%10 != 0 {
				return nil, false
			}
			next++
			return []Job{{ID: next, Fresh: o.ID%20 == 0, NotAfter: later}}, false
		}
	}
	check := func(name string, e Executor, n int) {
		looked := 0
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		out := follow()
		ran := 0
		if err := e.Do(jobs[:n], func(o Outcome) ([]Job, bool) { ran++; return out(o) }); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		runtime.ReadMemStats(&after)
		switch x := e.(type) {
		case *inProcess:
			looked = x.looked
		case *workers:
			looked = x.looked
		}
		if ran < n || looked < n || looked > 6*ran {
			t.Errorf("%s: %d jobs examined %d", name, ran, looked)
		}
		// In-process only: a worker's messages allocate more than the bound.
		if got := after.TotalAlloc - before.TotalAlloc; name == "in-process" && got > uint64(ran)*4096 {
			t.Errorf("%s: %d bytes allocated for %d jobs", name, got, ran)
		}
	}
	check("in-process", InProcess(4, func(b []byte) []byte { return b }), n)
	if Supported() {
		t.Setenv(fakeEnv, "serve")
		e := Workers(Spawn{Test: "TestFakeWorker", Tag: "tag"}, 2, Budget{})
		defer e.Close()
		check("workers", e, 4000)
	}
}

// Verifies: [dispatch-is-constant] (the order), [fresh-first]
// Fails if: the queue hands out another job than a plain list would (the
// first ok one, follow-ups first), keeps one whose NotAfter has passed, or
// miscounts its Fresh ones.
func TestQueueOrder(t *testing.T) {
	now := time.Now()
	preds := []func(Job) bool{
		func(Job) bool { return true },
		func(j Job) bool { return j.Fresh },
		func(j Job) bool { return !j.Fresh && j.Avoid != 1 },
	}
	for seed := range uint64(500) {
		r := rand.New(rand.NewPCG(seed, 1))
		id := uint64(0)
		jobs := func() []Job {
			out := make([]Job, r.IntN(4))
			for i := range out {
				id++
				out[i] = Job{ID: id, Avoid: r.IntN(3), Fresh: r.IntN(4) == 0}
				if r.IntN(4) == 0 {
					out[i].NotAfter = now.Add(time.Duration(r.IntN(100)))
				}
			}
			return out
		}
		urgent, pending := []Job(nil), jobs()
		q := newQueue(pending)
		at := now
		for step := range 100 {
			switch r.IntN(4) {
			case 0:
				more, stop := jobs(), r.IntN(20) == 0
				q.add(more, stop)
				urgent = append(urgent, more...)
				if stop {
					pending = nil
				}
			case 1:
				at = at.Add(time.Duration(r.IntN(5)))
				q.expire(at)
				old := func(j Job) bool { return !j.NotAfter.IsZero() && !at.Before(j.NotAfter) }
				urgent, pending = slices.DeleteFunc(urgent, old), slices.DeleteFunc(pending, old)
			default:
				ok := preds[r.IntN(len(preds))]
				var want Job
				for _, l := range []*[]Job{&urgent, &pending} {
					if i := slices.IndexFunc(*l, ok); i >= 0 {
						want = (*l)[i]
						*l = slices.Delete(*l, i, i+1)
						break
					}
				}
				if got := q.next(ok); got.ID != want.ID {
					t.Fatalf("seed %d step %d: took job %d, want %d", seed, step, got.ID, want.ID)
				}
			}
			fresh := slices.ContainsFunc(urgent, preds[1]) || slices.ContainsFunc(pending, preds[1])
			if q.hasFresh() != fresh || q.empty() != (len(urgent)+len(pending) == 0) {
				t.Fatalf("seed %d step %d: hasFresh %v want %v, empty %v", seed, step, q.hasFresh(), fresh, q.empty())
			}
		}
	}
}

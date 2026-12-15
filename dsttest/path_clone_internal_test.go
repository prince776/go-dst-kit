package dsttest

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fullPath is a path with every field set (each list one entry long), so
// a copy that leaves a field out is seen. It fails the test if Path has a
// field it can't fill.
func fullPath(t *testing.T) Path {
	t.Helper()
	var p Path
	v := reflect.ValueOf(&p).Elem()
	for i := range v.NumField() {
		f := v.Field(i)
		switch f.Kind() {
		case reflect.Uint64:
			f.SetUint(17)
		case reflect.Slice:
			s := reflect.MakeSlice(f.Type(), 1, 1)
			e := s.Index(0)
			switch e.Kind() {
			case reflect.Int:
				e.SetInt(3)
			case reflect.Struct:
				for j := range e.NumField() {
					switch g := e.Field(j); g.Kind() {
					case reflect.Uint64:
						g.SetUint(40)
					case reflect.Int:
						g.SetInt(2)
					case reflect.String:
						g.SetString("h/g#3")
					case reflect.Bool:
						g.SetBool(true)
					}
				}
			default:
				t.Fatalf("Path.%s: a list of %s: fill it here", v.Type().Field(i).Name, e.Kind())
			}
			f.Set(s)
		default:
			t.Fatalf("Path.%s: a %s: fill it here", v.Type().Field(i).Name, f.Kind())
		}
	}
	return p
}

// whyFake is a whyRunner that keeps the paths it is asked to run and
// passes them all (so "what it needs" tries every drop and keeps none).
type whyFake struct {
	mu   sync.Mutex
	runs []string
}

func (f *whyFake) Run(paths []Path, v variant) []Result {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Result, len(paths))
	for i, p := range paths {
		f.runs = append(f.runs, p.String())
		out[i] = Result{Path: p}
	}
	return out
}

func (f *whyFake) RunSteps(paths []Path, v variant) []Result { return f.Run(paths, v) }

// Verifies: [path-clone-keeps-all]
// Fails if: clone or Then of a path with every field set leaves a field
// out (each list one entry long, filled by reflection, so a field added to
// Path later is checked too), or a change to the copy's lists shows in the
// original; or dst why's "what it needs", for a path with a swap and a
// fork (the review's 17/@40="h/g#3"), runs a trial, or reports a path,
// without them (its trials must keep the swap that makes the failure).
func TestPathCloneKeepsAll(t *testing.T) {
	p := fullPath(t)
	q := p.clone()
	if !reflect.DeepEqual(p, q) {
		t.Fatalf("clone: %+v, want %+v", q, p)
	}
	q.Drop[0], q.DropCalls[0], q.Forks[0].Seed, q.Swaps[0].Goroutine = 9, 9, 9, "x#9"
	if !reflect.DeepEqual(p, fullPath(t)) {
		t.Errorf("a change to the clone's lists changed the original: %+v", p)
	}
	th := p.Then(Fork{Step: 99, Seed: 5})
	th.Forks = th.Forks[:1]
	if !reflect.DeepEqual(th, p) {
		t.Errorf("Then lost a part of the path: %+v, want %+v plus a fork", th, p)
	}

	sw, err := ParsePath(`17/@1:5/@40="h/g#3"`)
	if err != nil {
		t.Fatal(err)
	}
	o := Result{Err: errors.New("boom"), Path: sw,
		FaultLog: []FaultEvent{{N: 1, Class: "host.pause", At: time.Millisecond}},
		CallLog:  []FaultEvent{{N: 1, Class: "fixture.poison", At: 2 * time.Millisecond}}}
	f := &whyFake{}
	n := whyNeeds(f, sw, o, false, 100)
	if len(f.runs) < 3 {
		t.Fatalf("what it needs ran %q: too few to tell", f.runs)
	}
	for _, r := range append(slices.Clone(f.runs), n.Path) {
		if !strings.Contains(r, `/@40="h/g#3"`) || !strings.Contains(r, "/@1:5") {
			t.Errorf("a path of what it needs lost the seed's swap or fork: %q (all: %q, reported %q)", r, f.runs, n.Path)
		}
	}
}

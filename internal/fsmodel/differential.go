package fsmodel

import (
	"fmt"
	"sort"
	"strings"

	"github.com/prince776/go-dst-kit/dst"
)

// Tree is fsys's names and contents, as Sequential.Tree prints them.
func Tree(fsys dst.FS) (string, error) {
	var b strings.Builder
	var walk func(dir string) error
	walk = func(dir string) error {
		at := dir
		if at == "" {
			at = "."
		}
		es, err := fsys.ReadDir(at)
		if err != nil {
			return err
		}
		sort.Slice(es, func(i, j int) bool { return es[i].Name() < es[j].Name() })
		for _, e := range es {
			name := e.Name()
			if dir != "" {
				name = dir + "/" + name
			}
			if e.IsDir() {
				fmt.Fprintf(&b, "%s/\n", name)
				if err := walk(name); err != nil {
					return err
				}
				continue
			}
			data, err := dst.ReadFile(fsys, name)
			if err != nil {
				return err
			}
			fmt.Fprintf(&b, "%s %q\n", name, data)
		}
		return nil
	}
	if err := walk(""); err != nil {
		return "", err
	}
	// Sequential.Tree sorts whole paths; a walk gives "d/", "d/x", "e/":
	// the same order for these names, but sort to be sure.
	lines := strings.SplitAfter(b.String(), "\n")
	sort.Strings(lines)
	return strings.Join(lines, ""), nil
}

// Differential runs steps random operations (two clients' worth of
// handles, each using the other's too in the later part; the directories
// made first unless bare) on the empty file system fsys and on the model,
// one at a time, and returns an error saying where fsys's result, or its
// tree at the end, isn't the model's. seen, if not nil, counts each kind
// of operation that succeeded ("write ok") or failed ("write failed").
func Differential(fsys dst.FS, platform Platform, intN func(n int) int, steps int, bare bool, seen map[string]int) error {
	model, hs := NewSequential(platform), NewHandles()
	defer hs.Close()
	dirs := map[string]bool{}
	gens := []*Gen{{IntN: intN, Client: "A", DirHandles: dirs}, {IntN: intN, Client: "B", DirHandles: dirs}}
	var trace []string
	do := func(in In) (Out, error) {
		got, want := Run(fsys, hs, in), model.Step(in)
		trace = append(trace, in.String()+" -> "+got.String())
		if got != want {
			return got, fmt.Errorf("%s returned %q, the model says %q, after:\n  %s", in, got, want, strings.Join(trace[max(0, len(trace)-25):], "\n  "))
		}
		if seen != nil {
			ok := " ok"
			if got.Err != "" {
				ok = " failed"
			}
			seen[string(in.Kind)+ok]++
		}
		return got, nil
	}
	if !bare {
		for _, d := range Dirs {
			if _, err := do(In{Kind: Mkdir, Path: d}); err != nil {
				return err
			}
		}
	}
	for i := range steps {
		g, other := gens[0], gens[1]
		if intN(2) == 1 {
			g, other = other, g
		}
		g.Shared = nil
		if i > steps/3 {
			g.Shared = other.Own()
		}
		in := g.Next()
		got, err := do(in)
		if err != nil {
			return err
		}
		g.Did(in, got)
	}
	hs.Close()
	got, err := Tree(fsys)
	if err != nil {
		return err
	}
	if want := model.Tree(); got != want {
		return fmt.Errorf("the tree is\n%s\nthe model's\n%s\nafter:\n  %s", got, want, strings.Join(trace, "\n  "))
	}
	return nil
}

// Bytes is a random source read from data, for fuzzing: each IntN takes
// a byte (two for n over 256), and zeros once data runs out. Left
// reports how many bytes remain.
type Bytes struct{ Data []byte }

func (b *Bytes) IntN(n int) int {
	v := 0
	for range 1 + n/257 {
		if len(b.Data) > 0 {
			v = v<<8 | int(b.Data[0])
			b.Data = b.Data[1:]
		}
	}
	return v % n
}

package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/internal/bundle"
)

// inlinedSpawn is counter with its goroutines started in closures of a
// helper the compiler inlines (tickers): in an optimised build they are
// named inlinedSpawn.tickers.func2.N, in one without inlining
// tickers.func1.N (the number changes too).
func inlinedSpawn(h *dsttest.Harness) {
	n := 0
	tickers(h, &n)
	h.Always("count under 30", func() error {
		if n >= 30 {
			return fmt.Errorf("count is %d", n)
		}
		return nil
	})
}

func tickers(h *dsttest.Harness, n *int) {
	h.Host("a", func(w *dst.World) {
		w.Go(func() {
			for {
				w.Sleep(10 * time.Millisecond)
				*n++
			}
		})
		w.Go(func() {
			for {
				w.Sleep(10 * time.Millisecond)
			}
		})
		w.Sleep(time.Hour)
	})
}

func TestFixtureInlined(t *testing.T) { fixture(t, inlinedSpawn) }

// Verifies: [debug-binary-keeps-names]
// Fails if the debug binary dst debug builds names a goroutine started in
// a closure of an inlined helper otherwise than the bundle does (the
// optimised build's name, which a swap path of dst why carries): a path
// whose swap names it, at a step the bundle says it took, must replay the
// bundle's failure on the debug binary, not stop with "isn't runnable
// there". Skipped when this test binary itself was built without
// inlining (then the bundle has the plain names and nothing can differ).
func TestDebugBinaryKeepsNames(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a debug test binary")
	}
	dir := bundleFor(t, "TestFixtureInlined", inlinedSpawn)
	t.Setenv("DST_FIXTURE", "1")
	b, err := bundle.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	step, name := 0, ""
	for i, s := range b.Steps {
		if strings.Contains(s.Goroutine, ".tickers.func") {
			step, name = i+1, s.Goroutine
			break
		}
	}
	if name == "" {
		var some []string
		for i := 0; i < len(b.Steps) && i < 20; i++ {
			some = append(some, b.Steps[i].Goroutine)
		}
		t.Fatalf("no step of a tickers goroutine in the bundle's %d steps: %q", len(b.Steps), some)
	}
	if !strings.Contains(name, "inlinedSpawn.tickers.func") {
		t.Skipf("this test binary wasn't built with inlining (the bundle names %q)", name)
	}
	s, err := prepareDebug(b, dir, ".", "fail", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("%d/@%d=%q", b.Manifest.Seed, step, name)
	cmd := exec.Command(s.bin, "-test.run", "^TestFixtureInlined$", "-dst.path="+path, "-dst.bundle=off", "-dst.corpus=false")
	cmd.Dir = s.pkgDir
	cmd.Env = append(os.Environ(), "DST_FIXTURE=1")
	out, _ := cmd.CombinedOutput()
	text := string(out)
	if strings.Contains(text, "isn't runnable") || !strings.Contains(text, "count is 30") {
		t.Fatalf("the swap path %s on the debug binary didn't replay the bundle's failure:\n%s", path, tail(text))
	}
}

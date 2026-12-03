package main

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/internal/bundle"
)

// Fails if: explain, its printed form, a trace line, the replay command's
// split or the debug command panics, or doesn't end, on a bundle whose
// manifest, events and stacks are any JSON and text that decode: a
// bundle from another kit version, or one cut short, is something to
// report on, never to crash on.
func FuzzExplain(f *testing.F) {
	stacks := "== the failing goroutine (Go stack) ==\ngoroutine 9 [running]:\n\n== every goroutine (Go stacks) ==\n" +
		"goroutine 20 [select]:\nexample.com/store.(*Store).wait(0x1)\n\t/src/store/store.go:40 +0x10\nexample.com/store.(*Store).Serve.func1()\n\t/src/store/store.go:30 +0x10\n"
	f.Add([]byte(`{"failure":{"kind":"always","check":"c","site":"/src/x_test.go:9","task":"store/store.(*Store).Serve.func1#33","step":9,"resumed":"example.com/store.(*Store).handle:60","resumed_at":"/src/store/handle.go:60"},"replay":"go test -run '^TestX$' example.com/p -dst.seed=17","package":"example.com/p"}`),
		[]byte(`{"step":3,"host":"store","goroutine":"store.main","kind":"sched","msg":"spawn store/store.(*Store).Serve.func1#33"}`+"\n"+`{"step":9,"kind":"check","msg":"failed"}`), stacks)
	f.Add([]byte(`{"failure":{"kind":"stuck","stuck":[{"task":"test/workload1#4","on":"WaitGroup.Wait"}]},"replay":"go test 'unbalanced"}`), []byte(`{"step":1,"time_ns":5,"kind":"user","msg":"x"}`), "goroutine 4 [chan receive]:\nmain.f()\n\t/a.go:1 +0x1\n")
	f.Add([]byte(`{"failure":{"kind":"panic","task":"#","resumed":":","resumed_at":":"}}`), []byte(``), "goroutine \n\t\n== goroutines by host ==\ntest (the test's own host: the workload):\n  workload1: \n")
	f.Add([]byte(`{}`), []byte(`{}`), "")
	f.Fuzz(func(t *testing.T, manifest, events []byte, stacks string) {
		b := &bundle.Bundle{Stacks: stacks}
		if json.Unmarshal(manifest, &b.Manifest) != nil {
			return
		}
		for _, l := range bytes.Split(events, []byte("\n")) {
			var e bundle.Event
			if len(l) > 0 && json.Unmarshal(l, &e) == nil {
				b.Events = append(b.Events, e)
			}
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			for _, last := range []int{0, 5} {
				writeExplanation(io.Discard, explain(b, time.Second, last))
			}
			for _, e := range b.Events {
				_ = line(e)
			}
			_ = failureIndex(b.Events)
			_, _ = splitCommand(b.Manifest.Replay)
			_ = debugCommand(b.Manifest, b.Manifest.Failure.Step)
			_ = mismatches(b.Manifest)
			_ = section(b.Stacks, "== goroutines by host")
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("explaining the bundle didn't end:\n%s\n%s\n%s", manifest, events, strings.ToValidUTF8(stacks, "?"))
		}
	})
}

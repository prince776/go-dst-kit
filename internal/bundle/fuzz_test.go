package bundle

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const seedManifest = `{"format":"dst-bundle/2.0","kit":"(devel)","go":"go1.25.0","goos":"linux","goarch":"amd64","package":"example.com/p","test":"TestX","path":"17","seed":17,"fingerprint":"00000000000000aa","replay":"go test -run '^TestX$' example.com/p -dst.seed=17","failure":{"message":"count is 30","kind":"always","check":"count under 30","task":"a/a.main#1","step":9},"steps":12,"sim_ns":1000,"settings":"s","faults":[{"name":"host.pause","on":true}],"hosts":["test","a"]}`
const seedEvents = `{"step":3,"host":"a","goroutine":"a.main","kind":"sched","msg":"spawn a/a.main#1"}
{"step":9,"kind":"check","msg":"failed"}
`

// Verifies: [bundle-format]
// Fails if: Read panics on a bundle directory holding any bytes; or
// accepts a manifest of another format major; or a bundle it read doesn't
// write and read back as itself (a reader and a writer that disagree).
func FuzzRead(f *testing.F) {
	f.Add([]byte(seedManifest), []byte(seedEvents), []byte(`[]`), []byte("goroutine 1 [running]:\n"))
	f.Add([]byte(strings.Replace(seedManifest, "dst-bundle/2.0", "dst-bundle/2.7", 1)), []byte(seedEvents), []byte(`null`), []byte(""))
	f.Add([]byte(strings.Replace(seedManifest, "dst-bundle/2.0", "dst-bundle/3.0", 1)), []byte(seedEvents), []byte(`[]`), []byte(""))
	f.Add([]byte(`{"format":"dst-bundle/2.0","unknown":{"a":[1,2]}}`), []byte("\n\n{}\n"), []byte(`{`), []byte(""))
	f.Add([]byte(`{`), []byte(`{"step":"x"}`), []byte(``), []byte(""))
	f.Fuzz(func(t *testing.T, manifest, events, timeline, stacks []byte) {
		dir := t.TempDir()
		for name, data := range map[string][]byte{"manifest.json": manifest, "events.jsonl": events, "timeline.json": timeline, "stacks.txt": stacks} {
			if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		b, err := Read(dir)
		if err != nil {
			if b != nil {
				t.Fatalf("Read failed (%v) and returned a bundle", err)
			}
			return
		}
		if !strings.HasPrefix(b.Manifest.Format, "dst-bundle/2.") {
			t.Fatalf("Read accepted format %q", b.Manifest.Format)
		}
		again := filepath.Join(dir, "again")
		if err := Write(again, b, nil); err != nil {
			t.Fatalf("a bundle that was read can't be written: %v", err)
		}
		b2, err := Read(again)
		if err != nil {
			t.Fatalf("a bundle that was read and written can't be read: %v", err)
		}
		b.Manifest.Format = Format // Write's
		if !reflect.DeepEqual(norm(b), norm(b2)) {
			t.Fatalf("a bundle changed on the way through Write and Read:\n was %+v\n now %+v", b, b2)
		}
	})
}

// norm is b with nil and empty slices and maps alike (JSON doesn't keep
// the difference where a field is omitempty).
func norm(b *Bundle) *Bundle {
	c := *b
	if len(c.Events) == 0 {
		c.Events = nil
	}
	if len(c.Timeline) == 0 {
		c.Timeline = nil
	}
	return &c
}

// Verifies: [bundle-format]
// The seeds above are what they say: one bundle that reads, one of a
// later minor that reads, one of another major that doesn't.
func TestFuzzSeedsAreBundles(t *testing.T) {
	for format, want := range map[string]error{"dst-bundle/2.0": nil, "dst-bundle/2.7": nil, "dst-bundle/1.0": ErrFormat, "dst-bundle/3.0": ErrFormat} {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(strings.Replace(seedManifest, "dst-bundle/2.0", format, 1)), 0o644)
		os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(seedEvents), 0o644)
		b, err := Read(dir)
		if !errors.Is(err, want) || want == nil && (err != nil || len(b.Events) != 2 || b.Manifest.Seed != 17) {
			t.Errorf("%s: %v, %+v", format, err, b)
		}
	}
}

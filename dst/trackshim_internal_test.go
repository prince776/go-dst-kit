package dst

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/internal/sched"
)

type onlyReader struct{ r io.Reader }

func (o onlyReader) Read(b []byte) (int, error) { return o.r.Read(b) }

type onlyWriter struct{ w io.Writer }

func (o onlyWriter) Write(b []byte) (int, error) { return o.w.Write(b) }

// Verifies: [race-shim-method-set]
// Fails if: the shim race detection hands a device's ReadFrom or WriteTo
// in place of the program's reader or writer hides a method set the
// device may look for: a *io.LimitedReader isn't one (or its N doesn't
// follow the reads), an io.WriterTo reader or an io.ReaderFrom or
// io.StringWriter writer loses it; or (negative) a plain reader or writer
// gains one. (Before the fix, a plain *progReader and *progWriter: every
// one of them lost.)
func TestRaceShimMethodSet(t *testing.T) {
	s := sched.New(sched.Options{Seed: 1, Watchdog: time.Hour})
	lr := &io.LimitedReader{R: strings.NewReader("hello world"), N: 5}
	got, ok := newProgReader(s, lr).(*io.LimitedReader)
	if !ok {
		t.Fatalf("a *io.LimitedReader's shim is a %T", newProgReader(s, lr))
	}
	if b, _ := io.ReadAll(got); string(b) != "hello" || lr.N != 0 || got.N != 0 {
		t.Errorf("the LimitedReader shim read %q, the program's N %d, the shim's %d; want hello, 0, 0", b, lr.N, got.N)
	}
	if _, ok := newProgReader(s, strings.NewReader("x")).(io.WriterTo); !ok {
		t.Error("an io.WriterTo reader's shim isn't one")
	}
	var out bytes.Buffer
	if n, err := newProgReader(s, strings.NewReader("abc")).(io.WriterTo).WriteTo(&out); n != 3 || err != nil || out.String() != "abc" {
		t.Errorf("the WriterTo shim wrote %d %v %q", n, err, out.String())
	}
	plain := newProgReader(s, onlyReader{strings.NewReader("x")})
	if _, ok := plain.(io.WriterTo); ok {
		t.Error("a plain reader's shim is an io.WriterTo")
	}
	w := newProgWriter(s, &bytes.Buffer{})
	_, rf := w.(io.ReaderFrom)
	_, sw := w.(io.StringWriter)
	if !rf || !sw {
		t.Errorf("a bytes.Buffer's shim: ReaderFrom %v, StringWriter %v; want both", rf, sw)
	}
	var buf bytes.Buffer
	pw := newProgWriter(s, &buf)
	pw.(io.StringWriter).WriteString("ab")
	pw.(io.ReaderFrom).ReadFrom(strings.NewReader("cd"))
	if buf.String() != "abcd" {
		t.Errorf("the writer shim wrote %q, want abcd", buf.String())
	}
	pw = newProgWriter(s, onlyWriter{&buf})
	_, rf = pw.(io.ReaderFrom)
	_, sw = pw.(io.StringWriter)
	if rf || sw {
		t.Errorf("a plain writer's shim: ReaderFrom %v, StringWriter %v; want neither", rf, sw)
	}
	s.Release()
}

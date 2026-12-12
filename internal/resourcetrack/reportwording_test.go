package resourcetrack

import (
	"strings"
	"testing"
)

// Verifies: [leak-report-plain]
// The report's first line is a plain sentence with the count's own
// grammar: "1 handle dropped while open (nothing can close it)", "2
// handles dropped while open (nothing can close them)", the exit kind
// "N handle(s) still open at a clean exit", both joined by a comma, and
// the first finding's kind and open function after "first:".
// Fails if: a singular reads "1 handles" or "close them", a plural reads
// "1 handle"-style, a section's count is missing or wrong, or the first
// line is not the one the test pins.
func TestReportWording(t *testing.T) {
	f := func(kind, site string, n int) Finding {
		return Finding{Kind: kind, Name: "wal.log", Host: "db", Site: site + " (/src/x.go:1)", Count: n}
	}
	cases := []struct {
		name         string
		unreach, atx []Finding
		want         string
	}{
		{"one dropped", []Finding{f("file", "example.com/store.appendEntry", 1)}, nil,
			"leak: 1 handle dropped while open (nothing can close it); first: file opened in example.com/store.appendEntry"},
		{"two dropped (one finding, x2)", []Finding{f("file", "example.com/store.appendEntry", 2)}, nil,
			"leak: 2 handles dropped while open (nothing can close them); first: file opened in example.com/store.appendEntry"},
		{"three dropped (two findings)", []Finding{f("conn", "a.f", 1), f("file", "a.g", 2)}, nil,
			"leak: 3 handles dropped while open (nothing can close them); first: conn opened in a.f"},
		{"one at exit", nil, []Finding{f("lock", "a.f", 1)},
			"leak: 1 handle still open at a clean exit; first: lock opened in a.f"},
		{"both", []Finding{f("file", "a.f", 1)}, []Finding{f("lock", "a.g", 2)},
			"leak: 1 handle dropped while open (nothing can close it), 2 handles still open at a clean exit; first: file opened in a.f"},
	}
	for _, c := range cases {
		got, _, _ := strings.Cut(Report(c.unreach, c.atx, ""), "\n")
		if got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
	if Report(nil, nil, "") != "" {
		t.Error("no findings: a report")
	}
}

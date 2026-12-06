package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// parseTables reads a results file's tables: for each, its "Workload X:"
// line, its column header, and its shape rows in order.
type mdTable struct {
	workload string
	header   string
	shapes   []string
}

func parseTables(t *testing.T, path string) []mdTable {
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(b), "\n")
	var tables []mdTable
	for i := 0; i < len(lines); i++ {
		wl, ok := strings.CutPrefix(lines[i], "Workload ")
		if !ok {
			continue
		}
		wl = strings.TrimSuffix(wl, ":")
		// The table starts after the blank line.
		if i+2 >= len(lines) || lines[i+1] != "" || !strings.HasPrefix(lines[i+2], "| shape | ") {
			t.Fatalf("%s: Workload %s not followed by a table", path, wl)
		}
		tab := mdTable{workload: wl, header: lines[i+2]}
		for j := i + 4; j < len(lines) && strings.HasPrefix(lines[j], "| "); j++ {
			row := strings.TrimPrefix(lines[j], "| ")
			shape, _, _ := strings.Cut(row, " |")
			if shape != "crash points checked" {
				tab.shapes = append(tab.shapes, shape)
			}
		}
		tables = append(tables, tab)
	}
	return tables
}

// Checks: the table generator's shape rows, in order, are exactly the
// committed results' shape rows for the workload, mount-failed last —
// so a new run's tables can be diffed against them line by line.
// Fails if: a workload's shape order changes, or the results' format
// (which the test re-parses) drifts from what table() writes.
func TestTableMatchesCommittedResults(t *testing.T) {
	files, err := filepath.Glob("results/*/*.md")
	if err != nil || len(files) == 0 {
		t.Fatal("no committed results found")
	}
	seen := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "README.md") {
			continue
		}
		for _, tab := range parseTables(t, f) {
			seen[tab.workload] = true
			want := append(append([]string{}, shapeOrder[tab.workload]...), "mount-failed")
			if shapeOrder[tab.workload] == nil {
				t.Errorf("%s: %s has a table but no shape order in the generator", f, tab.workload)
				continue
			}
			if strings.Join(tab.shapes, ",") != strings.Join(want, ",") {
				t.Errorf("%s: shape rows of %s\n got %v\nwant %v", f, tab.workload, tab.shapes, want)
			}
			if !strings.HasPrefix(tab.header, "| shape | ") {
				t.Errorf("%s: header of %s: %q", f, tab.workload, tab.header)
			}
		}
	}
	for _, wl := range workloadOrder {
		if !seen[wl] {
			t.Errorf("no committed results table for workload %s", wl)
		}
	}
}

// Checks: a table written by table() has the results' format — the
// "Workload X:" header, the pipe header, the separator, the counts row
// and one row per shape — when re-parsed the same way.
// Fails if: the generator's format drifts from the parser the committed
// files pass.
func TestTableOutputParsesLikeResults(t *testing.T) {
	p := filepath.Join(t.TempDir(), "points.tsv")
	var sb strings.Builder
	for i, cfg := range []string{"ext4-ordered", "xfs"} {
		for _, mode := range []string{"natural", "range"} {
			fmt.Fprintf(&sb, "%s\ttorn\t%s\t%d\ttorn-overwrite\tbig=W*512t*512 frag=f*16 grow=g huge=h\n", cfg, mode, 40+i)
		}
	}
	os.WriteFile(p, []byte(sb.String()), 0o644)
	var out strings.Builder
	if err := table(p, &out); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(t.TempDir(), "table.md")
	os.WriteFile(tmp, []byte(out.String()), 0o644)
	tables := parseTables(t, tmp)
	if len(tables) != 1 || tables[0].workload != "torn" {
		t.Fatalf("parsed %v", tables)
	}
	want := append(append([]string{}, shapeOrder["torn"]...), "mount-failed")
	if strings.Join(tables[0].shapes, ",") != strings.Join(want, ",") {
		t.Errorf("shape rows\n got %v\nwant %v", tables[0].shapes, want)
	}
	headerRe := regexp.MustCompile(`^\| shape \| ext4-ordered \(natural\) \| ext4-ordered \(range\) \| xfs \(natural\) \| xfs \(range\) \|$`)
	if !headerRe.MatchString(tables[0].header) {
		t.Errorf("header %q", tables[0].header)
	}
	sep := "|---|" + strings.Repeat("---|", 4)
	if !strings.Contains(out.String(), "\n"+sep+"\n") {
		t.Errorf("no separator %q in\n%s", sep, out.String())
	}
	if !strings.Contains(out.String(), "| crash points checked | 1 | 1 | 1 | 1 |\n") {
		t.Errorf("no counts row in\n%s", out.String())
	}
	if !strings.HasSuffix(out.String(), "| mount-failed | - | - | - | - |\n\n") {
		t.Errorf("ending in\n%s", out.String())
	}
}

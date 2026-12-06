package main

// The compare command: run.sh's per-case results as the Markdown table
// of the result.md, simnet's lines against the kernel's:
//
//	netcase compare OUTDIR CASE...
//
// A case's lines are "seconds\twhat" ("what" alone for a line with no
// time); the two sides agree when they have the same events, each within
// 1.5s or 3% of the other's time (a kernel timer fires up to a step of
// its timer wheel late).

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
)

// event is one line of a case's output: when (negative: no time) and
// what.
type event struct {
	at   float64
	what string
}

func readEvents(path string) ([]event, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(b) == 0 {
		return nil, nil
	}
	var rows []event
	for _, l := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		t, what, _ := strings.Cut(l, "\t")
		if at, err := strconv.ParseFloat(t, 64); err == nil {
			rows = append(rows, event{at, what})
		} else {
			rows = append(rows, event{-1, l})
		}
	}
	return rows, nil
}

// agree: the same events, each within 1.5s or 3% of the other's time.
func agree(s, k []event) bool {
	if len(s) != len(k) {
		return false
	}
	for i := range s {
		a, b := s[i], k[i]
		if a.what != b.what || (a.at < 0) != (b.at < 0) {
			return false
		}
		if a.at >= 0 && math.Abs(a.at-b.at) > math.Max(1.5, 0.03*math.Max(a.at, b.at)) {
			return false
		}
	}
	return true
}

func formatEvents(rows []event) string {
	var parts []string
	for _, r := range rows {
		s := ""
		if r.at >= 0 {
			s = fmt.Sprintf("%.1fs ", r.at)
		}
		parts = append(parts, s+r.what)
	}
	if len(parts) == 0 {
		return "(nothing)"
	}
	return strings.Join(parts, "<br>")
}

func compare(outdir string, cases []string) error {
	fmt.Println("| case | simnet | kernel | agree |")
	fmt.Println("|---|---|---|---|")
	for _, c := range cases {
		s, err := readEvents(outdir + "/" + c + ".sim")
		if err != nil {
			return err
		}
		k, err := readEvents(outdir + "/" + c + ".kernel")
		if err != nil {
			return err
		}
		same := "yes"
		if !agree(s, k) {
			same = "**no**"
		}
		fmt.Printf("| %s | %s | %s | %s |\n", c, formatEvents(s), formatEvents(k), same)
	}
	return nil
}

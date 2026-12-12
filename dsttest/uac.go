package dsttest

import (
	"fmt"
	"slices"
	"strings"

	"github.com/prince776/go-dst-kit/internal/resourcetrack"
)

// uacStats is one seed's use-after-close record (Options.UseAfterClose;
// -dst.useafterclose): reporting only. A seed with events still passes,
// and its Kind and Signature are untouched. It crosses the worker pipe in
// a resultRecord.
type uacStats struct {
	On     bool
	Report resourcetrack.UACReport
}

// uacShown is how many distinct sites the sweep's summary lists.
const uacShown = 5

// uacLines is Run's use-after-close lines for a sweep when recording was
// on: the counts per kind over every seed (and how many seeds had any),
// then the first uacShown distinct sites (kind, operation, handle kind,
// closing site, using site), with their counts, in the order the kinds
// and sites sort ([uac-reports-not-fails]). nil when recording was off or
// nothing was recorded.
func uacLines(rep Report) []string {
	counts := map[string]int{}
	type site struct{ kind, op, hk, close, use string }
	groups := map[site]*resourcetrack.UACGroup{}
	seeds, on, dropped := 0, 0, 0
	for _, r := range rep.Results {
		if !r.uac.On {
			continue
		}
		on++
		if r.uac.Report.Total() > 0 {
			seeds++
		}
		dropped += r.uac.Report.Dropped
		for k, n := range r.uac.Report.Counts {
			counts[k] += n
		}
		for _, g := range r.uac.Report.Groups {
			k := site{g.Kind, g.Op, g.HandleKind, g.CloseSite, g.UseSite}
			if x, ok := groups[k]; ok {
				x.Count += g.Count
				continue
			}
			c := g
			groups[k] = &c
		}
	}
	if on == 0 || len(counts) == 0 {
		return nil
	}
	var parts []string
	for _, k := range resourcetrack.Kinds() {
		if n := counts[k]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, k))
		}
	}
	lines := []string{fmt.Sprintf("use-after-close (reporting only, fails nothing): %d of %d seeds: %s", seeds, on, strings.Join(parts, "; "))}
	var gs []resourcetrack.UACGroup
	for _, g := range groups {
		gs = append(gs, *g)
	}
	slices.SortFunc(gs, func(a, b resourcetrack.UACGroup) int {
		if c := slices.Index(resourcetrack.Kinds(), a.Kind) - slices.Index(resourcetrack.Kinds(), b.Kind); c != 0 {
			return c
		}
		for _, c := range []int{strings.Compare(a.UseSite, b.UseSite), strings.Compare(a.CloseSite, b.CloseSite), strings.Compare(a.Op, b.Op), strings.Compare(a.HandleKind, b.HandleKind)} {
			if c != 0 {
				return c
			}
		}
		return 0
	})
	for i, g := range gs {
		if i == uacShown {
			lines = append(lines, fmt.Sprintf("use-after-close: ... and %d more sites", len(gs)-uacShown))
			break
		}
		lines = append(lines, "use-after-close: "+g.Line())
	}
	if dropped > 0 {
		lines = append(lines, fmt.Sprintf("use-after-close: %d events fell outside the per-seed cap of sites (their counts are in the totals)", dropped))
	}
	return lines
}

// JSONUseAfterClose is one use-after-close group of a seed, in -dst.json
// (reporting only: the seed's outcome is unchanged).
type JSONUseAfterClose struct {
	Kind       string `json:"kind"`
	Op         string `json:"op"`
	HandleKind string `json:"handle_kind"`
	Name       string `json:"name"`
	Host       string `json:"host,omitempty"`
	Inc        int    `json:"incarnation,omitempty"`
	CloseSite  string `json:"close_site"`
	UseSite    string `json:"use_site"`
	Count      int    `json:"count"`
}

func jsonUAC(r Result) []JSONUseAfterClose {
	var out []JSONUseAfterClose
	for _, g := range r.uac.Report.Groups {
		out = append(out, JSONUseAfterClose{g.Kind, g.Op, g.HandleKind, g.Name, g.Host, g.Inc, g.CloseSite, g.UseSite, g.Count})
	}
	return out
}

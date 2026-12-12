package racereport

// The race POC's log classifier (measurement): DST_POC_LOGS=glob reads
// race logs and prints how the rules classify their reports, by owner
// pair and top frames. Not a test of the package.

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestPOCClassifyLogs(t *testing.T) {
	glob := os.Getenv("DST_POC_LOGS")
	if glob == "" {
		t.Skip("DST_POC_LOGS not set")
	}
	files, _ := filepath.Glob(glob)
	ru := Rules{Kit: "github.com/prince776/go-dst-kit", KitUser: []string{"examples", "site", "internal/racecorpus"}, Marked: true, Beside: os.Getenv("DST_AW_BESIDE") == "1", Loops: os.Getenv("DST_AW_LOOPSEEN") == "1", StdShared: os.Getenv("DST_AW_STDRULE") == "1"}
	why := map[string]int{}
	kept := map[string]int{}
	n, unrestored := 0, 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range Parse(string(b)) {
			n++
			for _, a := range r.Accesses {
				if a.Unrestored {
					unrestored++
				}
			}
			v := ru.Classify(r)
			if !v.Keep && os.Getenv("DST_POC_DEVPAIRS") != "" && strings.HasPrefix(v.Why, "both") {
				key := ""
				for k, a := range r.Accesses {
					top := "?"
					for _, fr := range a.Frames {
						if !Std(fr.Pkg()) {
							top = fr.Func + " " + filepath.Base(fr.File)
							break
						}
					}
					cr := "main"
					if g, ok := r.Goroutines[a.Goroutine]; ok && len(g.Created) > 0 {
						cr = g.Created[0].Func
					}
					if k == 1 {
						key += "  vs  "
					}
					key += top + " [" + cr + "]"
				}
				kept[key]++
				continue
			}
			if !v.Keep {
				w := v.Why
				if i := strings.Index(w, ":"); i > 0 && !strings.HasPrefix(w, "both") {
					w = w[:i]
				}
				why[w]++
				continue
			}
			key := ""
			for k, a := range r.Accesses {
				top := "?"
				for _, fr := range a.Frames {
					if !Std(fr.Pkg()) {
						top = fr.Func + " " + filepath.Base(fr.File)
						break
					}
				}
				if k == 1 {
					key += "  vs  "
				}
				key += v.Sides[k].Owner + ":" + top
			}
			if kept[key] == 0 && os.Getenv("DST_POC_DUMPKEPT") != "" {
				fmt.Println(r.Text)
			}
			kept[key]++
		}
	}
	fmt.Printf("files %d reports %d (accesses unrestored %d)\n", len(files), n, unrestored)
	for _, m := range []map[string]int{why, kept} {
		keys := make([]string, 0, len(m))
		tot := 0
		for k, c := range m {
			keys = append(keys, k)
			tot += c
		}
		sort.Slice(keys, func(i, j int) bool { return m[keys[i]] > m[keys[j]] })
		fmt.Printf("-- %d\n", tot)
		for i, k := range keys {
			if i == 40 {
				break
			}
			fmt.Printf("%6d %s\n", m[k], k)
		}
	}
}

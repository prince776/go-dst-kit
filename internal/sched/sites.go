package sched

import (
	"hash/fnv"
	"maps"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Code sites for interleaving pairs (Options.Pairs).

const (
	// siteFinished is where a task that returned handed off.
	siteFinished = 1
	// siteLibrary is a scheduling point with no frame outside go-dst-kit.
	siteLibrary = 2
)

// noteSite records where t hands off (Park, Yield).
func (s *Scheduler) noteSite(t *Task) {
	if !s.opts.Pairs && !s.opts.RecordSteps {
		return
	}
	t.site = callerSite()
	if !t.internal() {
		s.lastSite = t.site
	}
}

// siteCache maps a program counter to its site (0: only library frames
// there). PCs are fixed for the life of a process, and the site is a hash
// of function and line, so the cache is shared by every run.
var siteCache sync.Map

// libraryPrefixes are go-dst-kit's packages whose frames aren't sites: the
// World and what implements it, each named exactly, so that go-dst-kit's
// test packages (internal/sched_test, dsttest_test, ...), the contract
// suite's programs (internal/worldtest) and the examples count as
// programs under test.
var libraryPrefixes = []string{
	"runtime.",
	"github.com/prince776/go-dst-kit/dst.",
	"github.com/prince776/go-dst-kit/internal/sched.",
	"github.com/prince776/go-dst-kit/internal/simworld.",
	"github.com/prince776/go-dst-kit/internal/devenv.",
	"github.com/prince776/go-dst-kit/device.",
	"github.com/prince776/go-dst-kit/device/simdisk.",
	"github.com/prince776/go-dst-kit/device/simnet.",
	"github.com/prince776/go-dst-kit/sim.",
	"github.com/prince776/go-dst-kit/internal/points.",
	"github.com/prince776/go-dst-kit/internal/worldhook.",
	"github.com/prince776/go-dst-kit/realworld.",
	"github.com/prince776/go-dst-kit/check.",
	"github.com/prince776/go-dst-kit/dsthttp.",
	"github.com/prince776/go-dst-kit/dstgrpc.",
}

// isLibrary reports whether fn's frames are skipped: go-dst-kit's own, and
// the receive helper dstmigrate writes into a migrated package (dstRecv),
// so a receive's site is the line that called it, not the helper's.
func isLibrary(fn string) bool {
	if strings.HasSuffix(fn, ".dstRecv") || strings.Contains(fn, ".dstRecv[") {
		return true
	}
	for _, p := range libraryPrefixes {
		if strings.HasPrefix(fn, p) {
			return true
		}
	}
	return false
}

// callerSite is the first frame of the current goroutine's stack outside
// go-dst-kit.
func callerSite() uint64 {
	var pcs [32]uintptr
	n := runtime.Callers(3, pcs[:])
	for _, pc := range pcs[:n] {
		if v, ok := siteCache.Load(pc); ok {
			if site := v.(uint64); site != 0 {
				return site
			}
			continue
		}
		site := siteAt(pc)
		siteCache.Store(pc, site)
		if site != 0 {
			return site
		}
	}
	return siteLibrary
}

// siteAt is the site of pc: its first frame outside go-dst-kit, inlined
// frames included, or 0.
func siteAt(pc uintptr) uint64 {
	frames := runtime.CallersFrames([]uintptr{pc})
	for {
		f, more := frames.Next()
		if f.Function != "" && !isLibrary(f.Function) {
			name := f.Function + ":" + strconv.Itoa(f.Line)
			h := hashSite(name)
			siteNames.Store(h, name)
			siteFiles.Store(h, f.File+":"+strconv.Itoa(f.Line))
			return h
		}
		if !more {
			return 0
		}
	}
}

// startSite is the site of a task that hasn't handed off yet: its start
// function, named as Spawn was told (machine prefix and instance number
// dropped, so every node's copy of a goroutine is one site).
func startSite(name string) uint64 {
	if i := strings.LastIndexByte(name, '#'); i >= 0 {
		name = name[:i]
	}
	if i := strings.IndexByte(name, '/'); i >= 0 && !strings.Contains(name[:i], ".") {
		name = name[i+1:]
	}
	h := hashSite("go " + name)
	siteNames.Store(h, "go "+name)
	return h
}

// siteNames maps a site to its function and line (SiteName), siteFiles
// to its file and line (SiteFile): a site's hash is of the name alone, so
// it is the same wherever the module sits.
var siteNames, siteFiles sync.Map

// SiteFile is a code site's file and line ("/path/x.go:12"), when this
// process met it at a line of code ("" for a goroutine's start, or a site
// it didn't meet).
func SiteFile(site uint64) string {
	if v, ok := siteFiles.Load(site); ok {
		return v.(string)
	}
	return ""
}

func hashSite(s string) uint64 {
	h := fnv.New64a()
	h.Write([]byte(s))
	return h.Sum64() | 4 // never 0, 1 or 2
}

// pairKey combines two sites, in order.
func pairKey(a, b uint64) uint64 {
	k := a*0x9e3779b97f4a7c15 ^ (b<<31 | b>>33)
	if k == 0 {
		k = 1
	}
	return k
}

// NoteNilWorld records that a nil World fell back to the calling task's
// (dst.Or), at the first frame outside go-dst-kit: "file.go:LINE
// (pkg.Func)". It is a record only: no step, no draw, nothing in the
// fingerprint.
func (s *Scheduler) NoteNilWorld() {
	site := nilWorldSite()
	if s.nilWorlds == nil {
		s.nilWorlds = map[string]int{}
	}
	if s.nilWorlds[site] == 0 {
		s.Logf("a nil World fell back to its process's World at %s", site)
	}
	s.nilWorlds[site]++
}

// NilWorldSite is a site where a nil World fell back, and how often.
type NilWorldSite struct {
	Site  string
	Times int
}

// NilWorlds lists NoteNilWorld's sites, sorted.
func (s *Scheduler) NilWorlds() []NilWorldSite {
	var out []NilWorldSite
	for _, k := range slices.Sorted(maps.Keys(s.nilWorlds)) {
		out = append(out, NilWorldSite{k, s.nilWorlds[k]})
	}
	return out
}

// nilSiteCache maps a program counter to its nil-World site ("" if only
// library frames are there).
var nilSiteCache sync.Map

// nilWorldSite is the first frame of the caller's stack outside
// go-dst-kit, as "file.go:LINE (pkg.Func)".
func nilWorldSite() string {
	var pcs [32]uintptr
	n := runtime.Callers(3, pcs[:])
	for _, pc := range pcs[:n] {
		if v, ok := nilSiteCache.Load(pc); ok {
			if site := v.(string); site != "" {
				return site
			}
			continue
		}
		site := ""
		frames := runtime.CallersFrames([]uintptr{pc})
		for {
			f, more := frames.Next()
			if f.Function != "" && !isLibrary(f.Function) {
				fn := f.Function
				if i := strings.LastIndexByte(fn, '/'); i >= 0 {
					fn = fn[i+1:]
				}
				site = filepath.Base(f.File) + ":" + strconv.Itoa(f.Line) + " (" + fn + ")"
				break
			}
			if !more {
				break
			}
		}
		nilSiteCache.Store(pc, site)
		if site != "" {
			return site
		}
	}
	return "go-dst-kit"
}

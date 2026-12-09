// Command genllms writes the site for agents (https://llmstxt.org).
//
//	genllms            write site/public/llms.txt and site/public/llms-full.txt
//	genllms --check    fail if either is out of date
//	genllms --pages D  write a Markdown copy of every page into the
//	                   built site D (guides/fakes.md beside guides/fakes.html)
//
// Pages are taken in the sidebar's order (site/.vitepress/config.mts), with
// their code samples (<<< @/path#region, <!--@include: path-->) put in
// place. llms.txt lists them, each with its first sentence; llms-full.txt
// is every page, then `go doc -all` of each public package. Links are
// relative to the site's root, or to base once the site has a home.
//
// Run it from anywhere in the repository.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/prince776/go-dst-kit/tools/internal/repo"
)

// base is the site's URL, e.g. "https://example.org/go-dst-kit/"; "" for
// relative links.
const base = "https://go-dst-kit.prince776.dev/"

// pkgs are the public packages whose go doc -all ends llms-full.txt.
var pkgs = []string{"dst", "dsttest", "dsttest/check", "fault", "fault/faults", "realworld", "dst/dstbugs", "integration/dsthttp",
	"device", "device/devicetest", "device/simdisk", "device/simnet"}

func main() {
	root, err := repo.Root()
	if err != nil {
		fmt.Fprintln(os.Stderr, "genllms:", err)
		os.Exit(2)
	}
	code, err := run(root, os.Args[1:], os.Stdout)
	if err != nil {
		fmt.Fprintln(os.Stderr, "genllms:", err)
		os.Exit(1)
	}
	os.Exit(code)
}

func run(root string, args []string, stdout io.Writer) (int, error) {
	g := &gen{site: filepath.Join(root, "site"), root: root}
	if len(args) >= 2 && args[0] == "--pages" {
		pages, err := g.pages()
		if err != nil {
			return 1, err
		}
		for _, p := range pages {
			md := g.pageMD(p.link)
			dest := filepath.Join(args[1], md)
			os.MkdirAll(filepath.Dir(dest), 0o755)
			text := strings.TrimSpace(relink(g, p.text, filepath.Dir(md))) + "\n"
			if err := os.WriteFile(dest, []byte(text), 0o644); err != nil {
				return 1, err
			}
		}
		return 0, nil
	}
	idx, full, err := g.build()
	if err != nil {
		return 1, err
	}
	want := []struct{ file, text string }{
		{filepath.Join(g.site, "public/llms.txt"), idx},
		{filepath.Join(g.site, "public/llms-full.txt"), full},
	}
	if len(args) >= 1 && args[0] == "--check" {
		code := 0
		for _, w := range want {
			if have, err := os.ReadFile(w.file); err != nil || string(have) != w.text {
				rel, _ := filepath.Rel(root, w.file)
				fmt.Fprintf(stdout, "%s is out of date: run genllms (go run ./cmd/genllms in tools/)\n", filepath.ToSlash(rel))
				code = 1
			}
		}
		return code, nil
	}
	for _, w := range want {
		os.MkdirAll(filepath.Dir(w.file), 0o755)
		if err := os.WriteFile(w.file, []byte(w.text), 0o644); err != nil {
			return 1, err
		}
	}
	return 0, nil
}

type gen struct{ site, root string }

type item struct{ title, link string }

type section struct {
	name  string
	items []item
}

var (
	reText  = regexp.MustCompile(`text: '((?:[^'\\]|\\.)*)'|text: "([^"]*)"`)
	reLink  = regexp.MustCompile(`link: '([^']*)'`)
	reDesc  = regexp.MustCompile(`description: '([^']*)'`)
	reSnip  = regexp.MustCompile(`(?m)^<<< @/(\S+?)(?:#(\S+?))?(?:\{.*\})?\s*$`)
	reIncl  = regexp.MustCompile(`<!--@include: (\S+?)-->`)
	reRec   = regexp.MustCompile(`(?m)^<!-- recorded: \S+ -->\n`)
	reFront = regexp.MustCompile(`(?s)\A---\n.*?\n---\n`)
	reMark  = regexp.MustCompile(`(?m)^[ \t]*//\s*#(?:end)?region\b.*\n`)
	reSite  = regexp.MustCompile(`\]\((/[^)\s#]*)(#[^)\s]*)?\)`)
	reExt   = regexp.MustCompile(`\.\w+$`)
	reTitle = regexp.MustCompile(`\A#[^\n]*\n`)
	rePara  = regexp.MustCompile(`\n\s*\n`)
	reMDURL = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	reSent  = regexp.MustCompile(`^(.+?\.)(?:\s|$)`)
	rePkg   = regexp.MustCompile(`(?s)\Apackage \w+[^\n]*\n\n(.*?)(?:\n\n|\z)`)
)

// sidebar is the sidebar's sections and pages, in order.
func (g *gen) sidebar() ([]section, error) {
	b, err := os.ReadFile(filepath.Join(g.site, ".vitepress/config.mts"))
	if err != nil {
		return nil, err
	}
	cfg := string(b)
	i, j := strings.Index(cfg, "sidebar:"), strings.Index(cfg, "socialLinks:")
	if i < 0 || j < i {
		return nil, errors.New("config.mts: no sidebar: ... socialLinks:")
	}
	var out []section
	depth := 0
	for _, line := range strings.Split(cfg[i:j], "\n") {
		m := reText.FindStringSubmatch(line)
		link := reLink.FindStringSubmatch(line)
		title := ""
		if m != nil {
			title = m[1] + m[2]
		}
		switch {
		case m != nil && link != nil:
			out[len(out)-1].items = append(out[len(out)-1].items, item{title, link[1]})
		case m != nil && depth == 0:
			out = append(out, section{name: title})
		}
		depth += strings.Count(line, "items: [") - strings.Count(line, "],")
		depth = max(depth, 0)
	}
	return out, nil
}

func (g *gen) pageFile(link string) string {
	p := strings.Trim(link, "/")
	if p == "" {
		p = "index"
	}
	if f := filepath.Join(g.site, p+".md"); isFile(f) {
		return f
	}
	return filepath.Join(g.site, p, "index.md")
}

// pageMD is the served path of link's Markdown copy: guides/fakes.md,
// internals/index.md.
func (g *gen) pageMD(link string) string {
	rel, _ := filepath.Rel(g.site, g.pageFile(link))
	return filepath.ToSlash(rel)
}

func region(src, name string) (string, error) {
	if name != "" {
		q := regexp.QuoteMeta(name)
		re := regexp.MustCompile(`(?ms)^[ \t]*//\s*#region ` + q + `\s*\n(.*?)^[ \t]*//\s*#endregion ` + q + `\s*$`)
		m := re.FindStringSubmatch(src)
		if m == nil {
			return "", fmt.Errorf("no region %s", name)
		}
		src = m[1]
	}
	return strings.TrimRight(reMark.ReplaceAllString(src, ""), "\n"), nil
}

var langs = map[string]string{".go": "go", ".sh": "sh", ".json": "json", ".mod": "go"}

// expand puts a page's samples in place and drops its markers and front
// matter.
func (g *gen) expand(md, text string) (string, error) {
	var ferr error
	text = reSnip.ReplaceAllStringFunc(text, func(s string) string {
		m := reSnip.FindStringSubmatch(s)
		f := filepath.Join(g.site, m[1])
		src, err := os.ReadFile(f)
		if err != nil {
			ferr = err
			return s
		}
		r, err := region(string(src), m[2])
		if err != nil {
			ferr = err
			return s
		}
		return "```" + langs[filepath.Ext(f)] + "\n" + r + "\n```"
	})
	text = reIncl.ReplaceAllStringFunc(text, func(s string) string {
		b, err := os.ReadFile(filepath.Join(filepath.Dir(md), reIncl.FindStringSubmatch(s)[1]))
		if err != nil {
			ferr = err
			return s
		}
		return strings.TrimRight(string(b), "\n")
	})
	text = reRec.ReplaceAllString(text, "") // checksamples' markers
	if loc := reFront.FindStringIndex(text); loc != nil {
		text = text[loc[1]:]
	}
	return text, ferr
}

// relink points site links (/guides/fakes#x) at their Markdown copies,
// from fromDir.
func relink(g *gen, text, fromDir string) string {
	return reSite.ReplaceAllStringFunc(text, func(s string) string {
		m := reSite.FindStringSubmatch(s)
		path, frag := m[1], m[2]
		var target string
		if reExt.MatchString(path) { // a file: /llms.txt
			target = strings.TrimLeft(path, "/")
		} else if isFile(g.pageFile(path)) {
			target = g.pageMD(path)
		} else {
			target = strings.TrimLeft(path, "/") + ".md"
		}
		if base != "" {
			return "](" + base + target + frag + ")"
		}
		if fromDir == "" {
			fromDir = "."
		}
		rel, err := filepath.Rel(fromDir, target)
		if err != nil {
			rel = target
		}
		return "](" + filepath.ToSlash(rel) + frag + ")"
	})
}

// summary is a page's first sentence of prose after its title.
func summary(text string) string {
	body := reTitle.ReplaceAllString(strings.TrimSpace(text), "")
	for _, para := range rePara.Split(body, -1) {
		p := strings.TrimSpace(para)
		if r, _ := utf8.DecodeRuneInString(p); p == "" || strings.ContainsRune("#<|:`-*>!", r) || strings.HasPrefix(p, "```") {
			continue
		}
		p = strings.Join(strings.Fields(p), " ")
		p = reMDURL.ReplaceAllString(p, "$1")
		if m := reSent.FindStringSubmatch(p); m != nil {
			return m[1]
		}
		return p
	}
	return ""
}

type page struct{ section, title, link, file, text string }

func (g *gen) pages() ([]page, error) {
	secs, err := g.sidebar()
	if err != nil {
		return nil, err
	}
	var out []page
	for _, s := range secs {
		for _, it := range s.items {
			f := g.pageFile(it.link)
			b, err := os.ReadFile(f)
			if err != nil {
				return nil, err
			}
			text, err := g.expand(f, string(b))
			if err != nil {
				return nil, fmt.Errorf("%s: %v", f, err)
			}
			out = append(out, page{s.name, it.title, it.link, f, text})
		}
	}
	return out, nil
}

func (g *gen) build() (string, string, error) {
	head, err := os.ReadFile(filepath.Join(g.site, ".vitepress/config.mts"))
	if err != nil {
		return "", "", err
	}
	dm := reDesc.FindStringSubmatch(string(head))
	if dm == nil {
		return "", "", errors.New("config.mts: no description")
	}
	desc := dm[1]
	mod := repo.Module
	idx := []string{fmt.Sprintf("# go-dst-kit\n\n> %s: write a service as ordinary goroutine-and-channel Go that takes a "+
		"`*dst.World`; in tests the World is simulated, so a whole cluster runs in one process under "+
		"crashes, partitions and disk faults, and one seed replays a failure exactly.\n\n"+
		"Module `%s` (Go 1.25+, no dependencies). Every page below with its code, and the API "+
		"(`go doc -all`), is in [llms-full.txt](%sllms-full.txt). For exact signatures run "+
		"`go doc %s/dsttest` (and /dst, /fault, /check). Agent skills: `skills/` in the module "+
		"(see Using with coding agents). Machine-readable output: `-dst.json=-`, `dst explain -json`, "+
		"`dst trace -json`.\n", desc, mod, base, mod)}
	full := []string{fmt.Sprintf("# go-dst-kit: the whole site and API\n\n> %s.\n\nEvery page of the site in reading order, "+
		"then `go doc -all` of each public package. Generated by tools/cmd/genllms.\n", desc)}
	pages, err := g.pages()
	if err != nil {
		return "", "", err
	}
	sec := "\x00"
	for _, p := range pages {
		if p.section != sec {
			idx = append(idx, "\n## "+p.section+"\n")
			sec = p.section
		}
		md := g.pageMD(p.link)
		idx = append(idx, fmt.Sprintf("- [%s](%s%s): %s", p.title, base, md, summary(p.text)))
		full = append(full, fmt.Sprintf("\n---\n\n<!-- page: %s -->\n\n%s\n", md, strings.TrimSpace(relink(g, p.text, ""))))
	}
	idx = append(idx, "\n## API\n")
	full = append(full, "\n---\n\n# API reference (go doc -all)\n")
	docs, err := g.goDocs()
	if err != nil {
		return "", "", err
	}
	for i, p := range pkgs {
		out := docs[i]
		line := ""
		if m := rePkg.FindStringSubmatch(out); m != nil {
			line = strings.Join(strings.Fields(m[1]), " ")
		}
		if m := reSent.FindStringSubmatch(line); m != nil {
			line = m[1]
		}
		idx = append(idx, fmt.Sprintf("- [%s/%s](https://pkg.go.dev/%s/%s): %s", mod, p, mod, p, line))
		full = append(full, fmt.Sprintf("\n## package %s/%s\n\n```\n%s\n```\n", mod, p, strings.TrimRight(out, " \t\n\r\v\f")))
	}
	return strings.Join(idx, "\n") + "\n", strings.Join(full, ""), nil
}

// goDocs runs go doc -all on each package, in parallel.
func (g *gen) goDocs() ([]string, error) {
	out := make([]string, len(pkgs))
	errs := make([]error, len(pkgs))
	var wg sync.WaitGroup
	for i, p := range pkgs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cmd := exec.Command("go", "doc", "-all", "./"+p)
			cmd.Dir = g.root
			cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod")
			b, err := cmd.Output()
			out[i], errs[i] = string(b), err
			if err != nil {
				errs[i] = fmt.Errorf("go doc -all ./%s: %v", p, err)
			}
		}()
	}
	wg.Wait()
	return out, errors.Join(errs...)
}

func isFile(f string) bool {
	st, err := os.Stat(f)
	return err == nil && st.Mode().IsRegular()
}

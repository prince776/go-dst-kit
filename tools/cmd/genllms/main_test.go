package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSummary(t *testing.T) {
	for in, want := range map[string]string{
		"# T\n\nFirst sentence. Second.\n":                     "First sentence.",
		"# T\n\n::: tip\nx\n:::\n\nA [link](/x) here. More.":   "A link here.",
		"# T\n\n```go\ncode\n```\n\n| a |\n\n- list\n\nProse.": "Prose.",
		"# T\n\nNo full stop":                                  "No full stop",
		"# T\n":                                                "",
	} {
		if got := summary(in); got != want {
			t.Errorf("summary(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRegion(t *testing.T) {
	src := "a\n\t// #region r\n\tx\n\t// #region inner\n\ty\n\t// #endregion inner\n\t// #endregion r\nb\n"
	if got, _ := region(src, "r"); got != "\tx\n\ty" {
		t.Errorf("region r = %q", got)
	}
	if got, _ := region(src, ""); got != "a\n\tx\n\ty\nb" { // the markers go, the code stays
		t.Errorf("whole file = %q", got)
	}
	if _, err := region(src, "nope"); err == nil {
		t.Error("a missing region isn't an error")
	}
}

// site writes a small site: config, two pages, a snippet.
func site(t *testing.T) (root string) {
	root = t.TempDir()
	files := map[string]string{
		"site/.vitepress/config.mts": "description: 'A kit',\nsidebar: [\n  {\n    text: 'Start',\n    items: [\n      { text: 'Why', link: '/start/why' },\n    ],\n  },\n  {\n    text: 'Guides',\n    items: [\n      { text: 'Fakes', link: '/guides/fakes' },\n    ],\n  },\n],\nsocialLinks: [],\n",
		"site/start/why.md":          "---\nfront: matter\n---\n# Why\n\nBecause. See [fakes](/guides/fakes#x).\n",
		"site/guides/fakes.md":       "# Fakes\n\nFake it.\n\n<<< @/snippets/x.go#r\n\n<!-- recorded: examples/x -->\n```text\nout\n```\n",
		"site/snippets/x.go":         "package x\n\n// #region r\nfunc F() {}\n// #endregion r\n",
	}
	for p, c := range files {
		os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755)
		os.WriteFile(filepath.Join(root, p), []byte(c), 0o644)
	}
	return root
}

// Checks: pages come in the sidebar's order with samples in place, front
// matter and markers gone, and site links pointing at Markdown copies.
// Fails if: a page is missed or misplaced, a sample isn't expanded, or a
// link isn't rewritten relative to the page.
func TestPages(t *testing.T) {
	root := site(t)
	g := &gen{site: filepath.Join(root, "site"), root: root}
	pages, err := g.pages()
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 2 || pages[0].title != "Why" || pages[1].section != "Guides" {
		t.Fatalf("pages: %+v", pages)
	}
	if strings.Contains(pages[0].text, "front: matter") {
		t.Error("front matter kept")
	}
	if !strings.Contains(pages[1].text, "```go\nfunc F() {}\n```") || strings.Contains(pages[1].text, "recorded:") {
		t.Errorf("fakes not expanded: %q", pages[1].text)
	}
	// With a base, a link is absolute wherever the page sits; without
	// one, it's relative to the page.
	fromStart, fromRoot := "](../guides/fakes.md#x)", "](guides/fakes.md#x)"
	if base != "" {
		fromStart, fromRoot = "]("+base+"guides/fakes.md#x)", "]("+base+"guides/fakes.md#x)"
	}
	if got := relink(g, pages[0].text, "start"); !strings.Contains(got, fromStart) {
		t.Errorf("relinked from start/: %q", got)
	}
	if got := relink(g, pages[0].text, ""); !strings.Contains(got, fromRoot) {
		t.Errorf("relinked from the root: %q", got)
	}
}

// Checks: --pages writes a Markdown copy of every page.
// (--check is exercised by CI's docs job on the real site: llms-full.txt
// needs go doc of the kit's packages.)
func TestWritePages(t *testing.T) {
	root := site(t)
	out := t.TempDir()
	var sb strings.Builder
	if code, err := run(root, []string{"--pages", out}, &sb); err != nil || code != 0 {
		t.Fatalf("--pages: %d %v", code, err)
	}
	for _, f := range []string{"start/why.md", "guides/fakes.md"} {
		if _, err := os.Stat(filepath.Join(out, f)); err != nil {
			t.Error(err)
		}
	}
}

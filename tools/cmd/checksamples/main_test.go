package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormAndMatches(t *testing.T) {
	for _, tc := range []struct {
		page, out string
		failing   bool
		want      bool
	}{
		{"ok  example.com/p  0.6s", "ok   example.com/p   12.3s", false, true},
		{"--- FAIL: TestX (0.20s)", "--- FAIL: TestX (1.5s)", false, true},
		{"100 seeds from 1: 2s simulated in 1.2s (343x), 5 steps", "100 seeds from 1: 2s simulated in 0.9s (500x), 5 steps", false, true},
		{"8 seeds from 1: 1s simulated in 1s (1x), 3 steps", "5 seeds from 1: 9s simulated in 2s (4x), 77 steps", true, true},
		{"8 seeds from 1: 1s simulated in 1s (1x), 3 steps", "5 seeds from 1: 9s simulated in 2s (4x), 77 steps", false, false},
		{"bundle: …/dst-bundles/TestX/1", "bundle: /var/folders/ab/T/dst-bundles/TestX/1", false, true},
		{"store_test.go:12: replay: go test …", "    store_test.go:40: replay: go test -run X", false, true},
		{"a line cut short...", "a line cut short and more", false, true},
		{"a different line", "another line", false, false},
	} {
		if got := matches(tc.page, tc.out, tc.failing); got != tc.want {
			t.Errorf("matches(%q, %q, %v) = %v, want %v", tc.page, tc.out, tc.failing, got, tc.want)
		}
	}
	if shape("took 12 steps at 0x1f") != shape("took 99 steps at 0xab3") {
		t.Error("shape keeps numbers")
	}
}

// site writes a small repository: a README and pages.
func site(t *testing.T, files map[string]string) string {
	root := t.TempDir()
	for p, c := range files {
		os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755)
		os.WriteFile(filepath.Join(root, p), []byte(c), 0o644)
	}
	return root
}

const snippet = "package s\n\n//#region r\nfunc F() {}\n//#endregion r\n"

// Checks: each rule fires on its bad input; a good site passes.
// Fails if: an inline Go block, a missing file or region, or a README
// block that differs from its region goes unreported.
func TestRules(t *testing.T) {
	good := map[string]string{
		"site/snippets/s.go": snippet,
		"site/guides/a.md":   "# A\n\n<<< @/snippets/s.go#r\n",
		"README.md":          "<!-- sample: snippets/s.go#r -->\n```go\nfunc F() {}\n```\n",
	}
	for _, tc := range []struct {
		name string
		edit map[string]string
		want string
	}{
		{"good", nil, ""},
		{"inline", map[string]string{"site/guides/b.md": "# B\n\n```go\nx\n```\n"}, "guides/b.md:3: an inline Go block"},
		{"no-file", map[string]string{"site/guides/b.md": "<<< @/snippets/nope.go#r\n"}, "guides/b.md:1: snippets/nope.go: no such file"},
		{"no-region", map[string]string{"site/guides/b.md": "<<< @/snippets/s.go#nope\n"}, "guides/b.md:1: snippets/s.go: no region nope"},
		{"skipped-dirs", map[string]string{"site/node_modules/x.md": "```go\n", "site/.vitepress/y.md": "```go\n"}, ""},
		{"readme-unmarked", map[string]string{"README.md": "```go\nx\n```\n"}, "README.md:1: a Go block without a sample marker"},
		{"readme-region", map[string]string{"README.md": "<!-- sample: snippets/s.go#nope -->\n```go\n```\n"}, "README.md:1: snippets/s.go: no region nope"},
		{"readme-differs", map[string]string{"README.md": "<!-- sample: snippets/s.go#r -->\n```go\nfunc G() {}\n```\n"}, "README.md:2: the Go block differs from snippets/s.go#r"},
		{"readme-no-block", map[string]string{"README.md": "<!-- sample: snippets/s.go#r -->\ntext\n"}, "README.md:1: the sample marker isn't followed by a Go block"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{}
			for k, v := range good {
				files[k] = v
			}
			for k, v := range tc.edit {
				files[k] = v
			}
			var out strings.Builder
			code := run(site(t, files), skipRecorded, &out)
			if tc.want == "" {
				if code != 0 {
					t.Fatalf("a good site fails: %s", out.String())
				}
				return
			}
			if code == 0 || !strings.Contains(out.String(), tc.want) {
				t.Fatalf("want %q, got (exit %d):\n%s", tc.want, code, out.String())
			}
		})
	}
}

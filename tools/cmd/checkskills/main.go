// Command checkskills checks that every name a skill gives an agent exists.
//
// For each skills/NAME/SKILL.md, and each reference file beside it
// (skills/NAME/*.md), it fails if:
//   - its front matter's name isn't NAME, or it has no description;
//   - a kit identifier it names (dst.Call, dsttest.Harness, h.Go, w.Sleep,
//     Options.Points) is unknown to go doc;
//   - a -dst.* flag isn't registered by dsttest;
//   - a dst subcommand, or a flag given to one, doesn't exist; so for
//     dstlint and dstmigrate flags;
//   - a `go install`ed path isn't a command of the kit;
//   - a site page it names (site page `guides/fakes`) is missing, or a
//     "quoted" section after it isn't one of that page's headings;
//   - a pointer at a page ($KIT/site/guides/fakes.md, or the site path
//     /guides/fakes#anchor) names a page or heading that doesn't exist, or
//     a SKILL.md has no "## Read when" section;
//   - a reference file it links ([checklist](checklist.md)) is missing;
//   - a JSON field it quotes (`"look_first"`) is in no record's struct
//     tags, or a "schema" number isn't the records' schema;
//   - a skill it names (skill `write-plant`) is missing;
//   - a ```go complete block doesn't compile (go vet, with and without the
//     dstbugs tag) in a module of its own that requires this kit.
//
// Run it from anywhere in the repository; it needs Go. It prints one line
// per problem and exits 1 if there is any.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/prince776/go-dst-kit/tools/internal/repo"
)

func main() {
	root, err := repo.Root()
	if err != nil {
		fmt.Fprintln(os.Stderr, "checkskills:", err)
		os.Exit(2)
	}
	bad := check(root, filepath.Join(root, "skills"), true)
	for _, b := range bad {
		fmt.Println(b)
	}
	if len(bad) > 0 {
		os.Exit(1)
	}
}

var (
	reFrontMatter = regexp.MustCompile(`(?s)\A---\n(.*?)\n---\n`)
	reDescription = regexp.MustCompile(`(?m)^description: \S`)
	reLink        = regexp.MustCompile(`\]\(((?:\.\./[\w-]+/)?[\w-]+\.md)(#[\w-]+)?\)`)
	reReadWhen    = regexp.MustCompile(`(?m)^## Read when`)
	reKitPage     = regexp.MustCompile(`\$KIT/site/([\w./-]+?\.md)`)
	reSitePath    = regexp.MustCompile(`\(/((?:guides|reference|internals|start|tutorial|case-studies)/[\w-]+|limits|related-work)(?:#([\w-]+))?\)`)
	reComplete    = regexp.MustCompile("(?ms)^```go complete\n(.*?)^```")
	reFenced      = regexp.MustCompile("(?ms)^```\\w*[^\n]*\n(.*?)^```")
	reFencedAll   = regexp.MustCompile("(?ms)^```.*?^```")
	reSpan        = regexp.MustCompile("`([^`]+)`")
	reIdent       = regexp.MustCompile(`([a-z]\w*)\.([A-Z]\w*)(?:\.([A-Z]\w*))?`)
	reBare        = regexp.MustCompile(`(Options|Harness|Point|Plant|World)\.([A-Z]\w*)`)
	reDstFlag     = regexp.MustCompile(`-dst\.([a-z][a-z.]*[a-z])`)
	reDstCmd      = regexp.MustCompile("dst (\\w+)((?: +[^ `]+)*)")
	reFlag        = regexp.MustCompile(`-([a-z][\w.-]*)`)
	reParaSplit   = regexp.MustCompile(`\n\s*\n`)
	reSitePage    = regexp.MustCompile("site pages? `([\\w/-]+)`(?:\\s*(?:to|and)\\s*`([\\w/-]+)`)?")
	reQuoted      = regexp.MustCompile(`^[^."]{0,30}"([^"]+)"`)
	reJSON        = regexp.MustCompile(`(?i)json`)
	reJSONField   = regexp.MustCompile("`\"([a-z][a-z_]*)\"")
	reSchema      = regexp.MustCompile("\"schema\"`?\\D{0,12}(\\d+)")
	reSkill       = regexp.MustCompile("skills? `([\\w-]+)`")
	reHeading     = regexp.MustCompile(`(?m)^#{1,4}\s+(.*)$`)
	reHeadingNum  = regexp.MustCompile(`^\d+\.\s*`)
	reHelpFlag    = regexp.MustCompile(`(?m)^\s+-([\w.-]+)`)
	reTag         = regexp.MustCompile(`json:"(\w+)`)
	reSchemaConst = regexp.MustCompile(`JSONSchema = (\d+)`)
	reFlagDecl    = regexp.MustCompile(`flag\.\w+\("dst\.([a-z.]+)"`)
	reCmdFunc     = regexp.MustCompile(`(?m)^func (\w+)Cmd\(`)
	reFsFlag      = regexp.MustCompile(`fs\.\w+\("([\w.-]+)"`)
	reGoInstall   = regexp.MustCompile(`go install ` + regexp.QuoteMeta(repo.Module) + `/(\S+)@`)
	rePkgMain     = regexp.MustCompile(`(?m)^package main$`)
	reTestPkg     = regexp.MustCompile(`(?m)^package \w+_test$`)
	reGoLine      = regexp.MustCompile(`(?m)^go (\S+)$`)
	reBlockFile   = regexp.MustCompile(`(?:\./)?(b\d+)/a(?:_test)?\.go`)
)

var (
	bare = map[string]string{"Options": "dsttest", "Harness": "dsttest", "Point": "dsttest", "Plant": "dsttest", "World": "dst"}
	recv = map[string][2]string{"h": {"dsttest", "Harness"}, "w": {"dst", "World"}}
)

// world is what exists, for the skills to be checked against.
type world struct {
	root      string
	skillsDir string
	pkgs      map[string]string // package name -> its directory, relative
	apis      map[string]*api   // directory -> what go doc knows of it
	json      map[string]bool
	schema    string
	dstFlags  map[string]bool
	subcmds   map[string]map[string]bool
	toolFlags map[string]map[string]bool
	skills    map[string]bool
	bad       []string
}

func (w *world) badf(format string, args ...any) { w.bad = append(w.bad, fmt.Sprintf(format, args...)) }

// check runs every check on the skills in skillsDir against the
// repository at root. tools says whether to build dstlint and dstmigrate
// for their flags and vet the complete blocks.
func check(root, skillsDir string, tools bool) []string {
	w := &world{root: root, skillsDir: skillsDir, apis: map[string]*api{}}
	var err error
	if w.pkgs, err = publicPackages(root); err != nil {
		return []string{"listing packages: " + err.Error()}
	}
	w.json = map[string]bool{}
	var jsonFiles []string
	for _, g := range []string{"cmd/dst/*.go", "cmd/dstbench/*.go", "dsttest/jsonout.go", "internal/bundle/*.go", "internal/why/*.go"} {
		m, _ := filepath.Glob(filepath.Join(root, g))
		jsonFiles = append(jsonFiles, m...)
	}
	for _, f := range jsonFiles {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		for _, m := range reTag.FindAllStringSubmatch(read(f), -1) {
			w.json[m[1]] = true
		}
	}
	if m := reSchemaConst.FindStringSubmatch(read(filepath.Join(root, "dsttest/jsonout.go"))); m != nil {
		w.schema = m[1]
	}
	w.dstFlags = map[string]bool{}
	for _, f := range goFiles(filepath.Join(root, "dsttest")) {
		for _, m := range reFlagDecl.FindAllStringSubmatch(read(f), -1) {
			w.dstFlags[m[1]] = true
		}
	}
	w.subcmds = map[string]map[string]bool{}
	for _, f := range goFiles(filepath.Join(root, "cmd/dst")) {
		text := read(f)
		locs := reCmdFunc.FindAllStringSubmatchIndex(text, -1)
		for _, loc := range locs {
			// The function runs to the next top-level func, or the file's end.
			body := text[loc[0]:]
			if i := strings.Index(body[1:], "\nfunc "); i >= 0 {
				body = body[:i+2]
			}
			flags := map[string]bool{}
			for _, m := range reFsFlag.FindAllStringSubmatch(body, -1) {
				flags[m[1]] = true
			}
			w.subcmds[text[loc[2]:loc[3]]] = flags
		}
	}
	w.toolFlags = map[string]map[string]bool{"dstlint": {}, "dstmigrate": {}}
	if tools {
		w.helpFlags()
	}
	w.skills = map[string]bool{}
	skillFiles, _ := filepath.Glob(filepath.Join(skillsDir, "*/SKILL.md"))
	for _, f := range skillFiles {
		w.skills[filepath.Base(filepath.Dir(f))] = true
	}

	mds, _ := filepath.Glob(filepath.Join(skillsDir, "*/*.md"))
	// Python's sorted(Path) order: by path components.
	slices.SortFunc(mds, func(a, b string) int {
		return slices.Compare(strings.Split(a, string(filepath.Separator)), strings.Split(b, string(filepath.Separator)))
	})
	var complete []block
	for _, md := range mds {
		complete = append(complete, w.checkFile(md)...)
	}
	if tools && len(complete) > 0 {
		w.vet(complete)
	}
	return w.bad
}

type block struct {
	where string
	src   string
}

func (w *world) checkFile(md string) []block {
	rel, _ := filepath.Rel(filepath.Dir(w.skillsDir), md)
	rel = filepath.ToSlash(rel)
	dir := filepath.Dir(md)
	skill := filepath.Base(dir)
	text := read(md)
	lineAt := func(s string, i int) int { return strings.Count(s[:i], "\n") + 1 }
	isSkill := filepath.Base(md) == "SKILL.md"

	if isSkill {
		fm := reFrontMatter.FindStringSubmatch(text)
		name := regexp.MustCompile(`(?m)^name: ` + regexp.QuoteMeta(skill) + `$`)
		if fm == nil || !name.MatchString(fm[1]) || !reDescription.MatchString(fm[1]) {
			w.badf("%s: front matter needs name: %s and a description", rel, skill)
		}
	}
	// A reference file beside it, or another skill's ([x](checklist.md)).
	for _, m := range reLink.FindAllStringSubmatchIndex(text, -1) {
		f := text[m[2]:m[3]]
		if !isFile(filepath.Join(dir, f)) {
			w.badf("%s:%d: %s: no such file beside it", rel, lineAt(text, m[0]), f)
		}
	}
	if isSkill && !reReadWhen.MatchString(text) {
		w.badf("%s: no \"## Read when\" section pointing at the pages for depth", rel)
	}
	// Pages as a user's project reaches them: $KIT/site/PATH.md, and the
	// site path (/PATH or /PATH#anchor).
	for _, m := range reKitPage.FindAllStringSubmatchIndex(text, -1) {
		p := text[m[2]:m[3]]
		if !isFile(filepath.Join(w.root, "site", p)) {
			w.badf("%s:%d: $KIT/site/%s: no such page", rel, lineAt(text, m[0]), p)
		}
	}
	for _, m := range reSitePath.FindAllStringSubmatchIndex(text, -1) {
		page := text[m[2]:m[3]]
		f := filepath.Join(w.root, "site", page+".md")
		n := lineAt(text, m[0])
		if !isFile(f) {
			w.badf("%s:%d: site path /%s: no such page", rel, n, page)
		} else if m[4] >= 0 {
			anchor := text[m[4]:m[5]]
			found := false
			for _, h := range rawHeadings(f) {
				if slug(h) == anchor {
					found = true
				}
			}
			if !found {
				w.badf("%s:%d: /%s#%s: no such heading", rel, n, page, anchor)
			}
		}
	}
	var complete []block
	for _, m := range reComplete.FindAllStringSubmatchIndex(text, -1) {
		complete = append(complete, block{fmt.Sprintf("%s:%d", rel, strings.Count(text[:m[0]], "\n")+2), text[m[2]:m[3]]})
	}

	// The code: spans and fenced blocks, each with its line.
	type code struct {
		line int
		text string
	}
	var codes []code
	for _, m := range reFenced.FindAllStringSubmatchIndex(text, -1) {
		codes = append(codes, code{lineAt(text, m[0]), text[m[2]:m[3]]})
	}
	prose := reFencedAll.ReplaceAllStringFunc(text, func(s string) string { return strings.Repeat("\n", strings.Count(s, "\n")) })
	for _, m := range reSpan.FindAllStringSubmatchIndex(prose, -1) {
		if s := prose[m[2]:m[3]]; !strings.Contains(s, "\n\n") {
			codes = append(codes, code{lineAt(prose, m[0]), strings.Join(strings.Fields(s), " ")})
		}
	}
	for _, c := range codes {
		where := fmt.Sprintf("%s:%d", rel, c.line)
		for _, m := range reIdent.FindAllStringSubmatchIndex(c.text, -1) {
			if m[0] > 0 && isWordOrDot(c.text[m[0]-1]) {
				continue
			}
			p, sym := c.text[m[2]:m[3]], c.text[m[4]:m[5]]
			meth := ""
			if m[6] >= 0 {
				meth = c.text[m[6]:m[7]]
			}
			var pkg string
			if r, ok := recv[p]; ok {
				pkg = r[0]
				sym, meth = r[1], sym
			} else if _, ok := w.pkgs[p]; ok {
				pkg = p
			} else {
				continue
			}
			full := sym
			if meth != "" {
				full += "." + meth
			}
			if !w.goDoc(pkg, full) {
				w.badf("%s: %s: go doc ./%s %s knows no such name", where, c.text[m[0]:m[1]], w.dir(pkg), full)
			}
		}
		for _, m := range reBare.FindAllStringSubmatchIndex(c.text, -1) {
			if m[0] > 0 && isWordOrDot(c.text[m[0]-1]) {
				continue
			}
			typ, name := c.text[m[2]:m[3]], c.text[m[4]:m[5]]
			if !w.goDoc(bare[typ], typ+"."+name) {
				w.badf("%s: %s: no such field or method", where, c.text[m[0]:m[1]])
			}
		}
		for _, m := range reDstFlag.FindAllStringSubmatch(c.text, -1) {
			if !w.dstFlags[m[1]] {
				w.badf("%s: -dst.%s: dsttest registers no such flag", where, m[1])
			}
		}
		for _, m := range reDstCmd.FindAllStringSubmatchIndex(c.text, -1) {
			if m[0] > 0 && isWordSlashDash(c.text[m[0]-1]) {
				continue
			}
			sub, rest := c.text[m[2]:m[3]], c.text[m[4]:m[5]]
			flags, ok := w.subcmds[sub]
			if !ok {
				w.badf("%s: dst %s: no such subcommand", where, sub)
				continue
			}
			for _, fl := range flagsIn(rest) {
				if !flags[fl] {
					w.badf("%s: dst %s -%s: no such flag", where, sub, fl)
				}
			}
		}
		for _, tool := range []string{"dstlint", "dstmigrate"} {
			re := regexp.MustCompile(tool + "((?: +[^ `]+)*)")
			for _, m := range re.FindAllStringSubmatchIndex(c.text, -1) {
				if m[0] > 0 && isWordSlashDash(c.text[m[0]-1]) {
					continue
				}
				for _, fl := range flagsIn(c.text[m[2]:m[3]]) {
					if !w.toolFlags[tool][fl] {
						w.badf("%s: %s -%s: no such flag", where, tool, fl)
					}
				}
			}
		}
		for _, m := range reGoInstall.FindAllStringSubmatch(c.text, -1) {
			if !isCommand(filepath.Join(w.root, m[1])) {
				w.badf("%s: %s: not a command of the kit", where, m[1])
			}
		}
	}

	// Site pages and skills named in the prose, each paragraph at a time.
	for _, para := range reParaSplit.Split(prose, -1) {
		// The paragraph's line: its first occurrence in the prose.
		n := strings.Count(prose[:strings.Index(prose, para)], "\n") + 1
		for _, m := range reSitePage.FindAllStringSubmatchIndex(para, -1) {
			for g := 2; g <= 4; g += 2 {
				if m[g] < 0 {
					continue
				}
				page := para[m[g]:m[g+1]]
				f := filepath.Join(w.root, "site", page+".md")
				if !isFile(f) {
					w.badf("%s:%d: site page %s: no such page", rel, n, page)
					continue
				}
				after := para[m[1]:min(len(para), m[1]+80)]
				q := reQuoted.FindStringSubmatch(after)
				if q == nil {
					continue
				}
				sec := strings.Join(strings.Fields(q[1]), " ")
				prefix, _, _ := strings.Cut(sec, ":")
				found := false
				for _, h := range headings(f) {
					if strings.HasPrefix(h, prefix) {
						found = true
					}
				}
				if !found {
					w.badf("%s:%d: site page %s has no section \"%s\"", rel, n, page, sec)
				}
			}
		}
		// In a paragraph about JSON output, a quoted name is a field.
		if reJSON.MatchString(para) {
			for _, m := range reJSONField.FindAllStringSubmatch(para, -1) {
				if !w.json[m[1]] {
					w.badf("%s:%d: \"%s\": no JSON record has this field", rel, n, m[1])
				}
			}
		}
		for _, m := range reSchema.FindAllStringSubmatch(para, -1) {
			if m[1] != w.schema {
				w.badf("%s:%d: \"schema\" %s: the records are schema %s", rel, n, m[1], w.schema)
			}
		}
		for _, m := range reSkill.FindAllStringSubmatch(para, -1) {
			if !w.skills[m[1]] {
				w.badf("%s:%d: skill %s: no such skill", rel, n, m[1])
			}
		}
	}
	return complete
}

// dir is pkg's directory, as go doc ./DIR names it.
func (w *world) dir(pkg string) string {
	if d, ok := w.pkgs[pkg]; ok {
		return d
	}
	return pkg
}

func (w *world) goDoc(pkg, sym string) bool {
	d := w.dir(pkg)
	a, ok := w.apis[d]
	if !ok {
		a, _ = loadAPI(filepath.Join(w.root, d))
		w.apis[d] = a
	}
	return a.has(sym)
}

// helpFlags builds dstlint and dstmigrate (one go build, in their module,
// with the toolchain its go.mod asks for) and reads their -h.
func (w *world) helpFlags() {
	d, err := os.MkdirTemp("", "checkskills")
	if err != nil {
		w.badf("building dstlint: %v", err)
		return
	}
	defer os.RemoveAll(d)
	b := exec.Command("go", "build", "-o", d+string(filepath.Separator), "./cmd/dstlint", "./cmd/dstmigrate")
	b.Dir = filepath.Join(w.root, "dstlint")
	// dstlint's Go floor is above the core's: let go pick its toolchain.
	b.Env = append(os.Environ(), "GOTOOLCHAIN=auto")
	if out, err := b.CombinedOutput(); err != nil {
		w.badf("building dstlint and dstmigrate: %s", strings.TrimSpace(string(out)))
		return
	}
	for tool := range w.toolFlags {
		out, _ := exec.Command(filepath.Join(d, tool), "-h").CombinedOutput()
		for _, m := range reHelpFlag.FindAllStringSubmatch(string(out), -1) {
			w.toolFlags[tool][m[1]] = true
		}
	}
}

// vet compiles the complete blocks, each a package of a module of its own
// that requires this kit, with and without the dstbugs tag.
func (w *world) vet(blocks []block) {
	gover := "1.25.0"
	if m := reGoLine.FindStringSubmatch(read(filepath.Join(w.root, "go.mod"))); m != nil {
		gover = m[1]
	}
	d, err := os.MkdirTemp("", "skillcheck")
	if err != nil {
		w.badf("vetting: %v", err)
		return
	}
	defer os.RemoveAll(d)
	gomod := fmt.Sprintf("module skillcheck\n\ngo %s\n\nrequire %s v0.0.0\n\nreplace %s => %s\n", gover, repo.Module, repo.Module, w.root)
	os.WriteFile(filepath.Join(d, "go.mod"), []byte(gomod), 0o644)
	where := map[string]string{}
	for i, b := range blocks {
		pkg := filepath.Join(d, fmt.Sprintf("b%d", i))
		os.Mkdir(pkg, 0o755)
		name := "a.go"
		if reTestPkg.MatchString(b.src) {
			name = "a_test.go"
		}
		os.WriteFile(filepath.Join(pkg, name), []byte(b.src), 0o644)
		where[fmt.Sprintf("b%d", i)] = b.where
	}
	for _, tags := range [][]string{nil, {"-tags", "dstbugs"}} {
		cmd := exec.Command("go", append(append([]string{"vet"}, tags...), "./...")...)
		cmd.Dir = d
		cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod")
		var stderr strings.Builder
		cmd.Stderr = &stderr
		if cmd.Run() != nil {
			out := reBlockFile.ReplaceAllStringFunc(stderr.String(), func(s string) string {
				if loc, ok := where[reBlockFile.FindStringSubmatch(s)[1]]; ok {
					return loc
				}
				return s
			})
			with := ""
			if tags != nil {
				with = " with " + tags[1]
			}
			w.badf("a complete Go block doesn't vet%s:\n%s", with, strings.TrimSpace(out))
		}
	}
}

// slug is VitePress's anchor for a heading.
func slug(h string) string {
	h = strings.ToLower(strings.TrimSpace(strings.NewReplacer("`", "", "*", "").Replace(h)))
	h = strings.Trim(regexp.MustCompile(`[^\w]+`).ReplaceAllString(h, "-"), "-")
	if h != "" && h[0] >= '0' && h[0] <= '9' {
		return "_" + h
	}
	return h
}

func rawHeadings(page string) []string {
	var out []string
	for _, m := range reHeading.FindAllStringSubmatch(read(page), -1) {
		out = append(out, m[1])
	}
	return out
}

func headings(page string) []string {
	var out []string
	for _, h := range rawHeadings(page) {
		out = append(out, strings.TrimSpace(reHeadingNum.ReplaceAllString(h, "")))
	}
	return out
}

// flagsIn is the flags in a command's arguments: -name, at the start or
// after a space.
func flagsIn(args string) []string {
	var out []string
	for _, m := range reFlag.FindAllStringSubmatchIndex(args, -1) {
		if m[0] > 0 && !isSpace(args[m[0]-1]) {
			continue
		}
		out = append(out, args[m[2]:m[3]])
	}
	return out
}

func isCommand(dir string) bool {
	for _, f := range goFiles(dir) {
		if rePkgMain.MatchString(read(f)) {
			return true
		}
	}
	return false
}

// goFiles is dir's .go files but its tests.
func goFiles(dir string) []string {
	m, _ := filepath.Glob(filepath.Join(dir, "*.go"))
	var out []string
	for _, f := range m {
		if !strings.HasSuffix(f, "_test.go") {
			out = append(out, f)
		}
	}
	return out
}

func read(f string) string {
	b, _ := os.ReadFile(f)
	return string(b)
}

func isFile(f string) bool {
	st, err := os.Stat(f)
	return err == nil && st.Mode().IsRegular()
}

func isWord(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}
func isWordOrDot(c byte) bool     { return isWord(c) || c == '.' }
func isWordSlashDash(c byte) bool { return isWord(c) || c == '/' || c == '-' }
func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f'
}

// Package loadfail tells dstlint's commands why loading their packages
// failed, when it did: go list can answer a pattern with no packages and
// no error (run from outside the module, or a go command too old for the
// module's go directive, which it reports only on its standard error and
// answers with nothing), and a type checker older than the module
// reports "package requires newer Go version" for every one. Both read
// as "nothing to do" where the tool doesn't look: it exits 0 having
// checked or changed nothing.
package loadfail

import (
	"fmt"
	"strings"

	"golang.org/x/tools/go/packages"
)

// newerGo is what a type checker older than a package's language
// version says.
const newerGo = "requires newer Go version"

// oldGo is what a go command older than the module's go directive says.
const oldGo = "go.mod requires go >="

// Check reports why nothing was loaded or every load failed, or "" when
// the failure is an ordinary one the caller reports as well as this would:
// err is packages.Load's error, pkgs its packages (each of which may
// carry its own errors), patterns what was asked for. The message names
// the cause and the fix ([loads-or-says-why]): for a Go toolchain older
// than the module, to build the tool with the project's toolchain, as
// the module would run it.
func Check(err error, pkgs []*packages.Package, patterns []string) string {
	if err != nil {
		if why := explain(err.Error()); why != err.Error() {
			return why
		}
		return "" // an ordinary load error: the caller reports it
	}
	if len(pkgs) == 0 && len(patterns) > 0 {
		return fmt.Sprintf("the patterns %s matched no packages: run from the module's directory, or inside it; if the module's go directive is newer than the tool's Go, build the tool with the project's toolchain (go install with the project's Go, or GOTOOLCHAIN=<the module's go version> go install)",
			quote(patterns))
	}
	var first string
	old, other := 0, 0
	seen := map[*packages.Module]bool{}
	for _, p := range pkgs {
		for _, e := range p.Errors {
			if first == "" {
				first = e.Msg
			}
			if strings.Contains(e.Msg, newerGo) {
				old++
			} else {
				other++
			}
		}
		if m := p.Module; m != nil && m.Error != nil && !seen[m] {
			seen[m] = true
			if first == "" {
				first = m.Error.Err
			}
			other++
		}
	}
	if old > 0 && other == 0 {
		return explain(first)
	}
	return ""
}

// explain dresses a too-old-Go failure with its fix; anything else
// passes through as it was.
func explain(msg string) string {
	if !strings.Contains(msg, newerGo) && !strings.Contains(msg, oldGo) {
		return msg
	}
	return fmt.Sprintf("%s: the tool's Go is older than the module's; build the tool with the project's toolchain and run it again (go install with the project's Go, or GOTOOLCHAIN=<the module's go version> go install)",
		cause(msg))
}

// cause is the line of a load failure that says what happened: go
// list's own line, out of go packages' "err: exit status 1: stderr: ..."
// wrapping, or the message itself.
func cause(msg string) string {
	if i := strings.Index(msg, "stderr: "); i >= 0 {
		msg = msg[i+len("stderr: "):]
	}
	if i := strings.IndexByte(msg, '\n'); i >= 0 {
		msg = msg[:i]
	}
	return strings.TrimSpace(msg)
}

// quote joins patterns for a message.
func quote(patterns []string) string {
	out := make([]string, len(patterns))
	for i, p := range patterns {
		out[i] = fmt.Sprintf("%q", p)
	}
	return strings.Join(out, " ")
}

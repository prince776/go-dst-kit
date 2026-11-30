package dst_test

import (
	"os/exec"
	"strings"
	"testing"
)

// Verifies: [real-without-realworld]
// Fails if: a program that never links realworld gets, from dst.Or(nil)
// and dst.Current(), a World whose filesystem or network doesn't reach
// the OS (or panics), or (negative) the program does link realworld, so
// it would prove nothing.
func TestRealWithoutRealworld(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a program")
	}
	deps, err := exec.Command("go", "list", "-deps", "./testdata/norealworld").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, deps)
	}
	if strings.Contains(string(deps), "go-dst-kit/realworld") {
		t.Fatalf("the program links realworld:\n%s", deps)
	}
	out, err := exec.Command("go", "run", "./testdata/norealworld").CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("without realworld: %v\n%s", err, out)
	}
}

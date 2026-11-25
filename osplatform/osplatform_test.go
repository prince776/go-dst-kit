package osplatform

import (
	"errors"
	"os"
	"testing"

	"github.com/prince776/go-dst-kit/platform"
	"github.com/prince776/go-dst-kit/platform/platformtest"
)

func TestLaw_FsContract(t *testing.T) {
	platformtest.TestFS(t, func(t *testing.T) platform.FS { return OSFS{Dir: t.TempDir()} })
}

// Names are confined to the directory.
func TestNamesStayInDir(t *testing.T) {
	f := OSFS{Dir: t.TempDir()}
	for _, name := range []string{"", ".", "..", "../x", "a/b", `a\b`} {
		if _, err := f.Create(name); !errors.Is(err, os.ErrInvalid) {
			t.Errorf("Create(%q) error = %v, want os.ErrInvalid", name, err)
		}
		if f.Exists(name) {
			t.Errorf("Exists(%q) = true", name)
		}
	}
}

func TestClockAndRand(t *testing.T) {
	if (Clock{}).Now().IsZero() {
		t.Fatal("Clock.Now is zero")
	}
	for range 1000 {
		if v := (Rand{}).Intn(7); v < 0 || v >= 7 {
			t.Fatalf("Intn(7) = %d", v)
		}
	}
}

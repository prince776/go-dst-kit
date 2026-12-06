package rootctx

import (
	"context"
	"testing"

	"github.com/prince776/go-dst-kit/dst"
)

// A _test.go file is not checked by these rules: a test makes its root
// contexts on purpose.
func TestRoot(t *testing.T) {
	bg := context.Background()
	_ = dst.FromContext(bg)
	withCtx(bg, "x")
}

// Package cli is the migration guide's context-first shape: free
// functions handed a context.Context first, as a command-line tool's
// packages are.
package cli

import (
	"context"
	"os"

	"github.com/prince776/go-dst-kit/dst"
)

// #region upload
func upload(ctx context.Context, path string) error {
	w := dst.FromContext(ctx)
	data, err := dst.ReadFile(w.FS(), path)
	if err != nil {
		return err
	}
	return process(ctx, data)
}

// #endregion upload

func process(ctx context.Context, data []byte) error {
	w := dst.FromContext(ctx)
	w.Sleep(0)
	_ = w.Now()
	return nil
}

func run(ctx context.Context, args []string) {
	_ = upload(ctx, args[0])
}

// #region main
func main() {
	var w *dst.World // the real World, from realworld.New or realworld.Default
	ctx := dst.WithWorld(context.Background(), w)
	run(ctx, os.Args[1:])
}

// #endregion main

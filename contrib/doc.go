// Package contrib is the go-dst-kit's companion packages: World versions
// of common libraries (errgroup, rate), a log handler (dstslog), and
// graceful shutdown on SIGTERM (graceful). It is a module of its own, so
// it may depend on golang.org/x packages, and is outside the kit's
// stability promise. Each keeps the real World an exact passthrough to
// the library it stands for.
package contrib

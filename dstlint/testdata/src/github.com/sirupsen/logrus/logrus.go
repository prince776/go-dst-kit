// Package logrus is a stub of github.com/sirupsen/logrus for the tests.
package logrus

func Fatal(args ...any) {}
func Info(args ...any)  {}

type Entry struct{}

func (*Entry) Fatalf(format string, args ...any) {}

// Package zap is a stub of go.uber.org/zap for the tests.
package zap

type Logger struct{}

func (*Logger) Fatal(msg string) {}
func (*Logger) Info(msg string)  {}

type SugaredLogger struct{}

func (*SugaredLogger) Fatalf(format string, args ...any) {}
func (*SugaredLogger) Infof(format string, args ...any)  {}

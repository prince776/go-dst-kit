package main

import (
	"regexp"
)

// hints: what to do where dstupgrade can't, for the kit's names that are
// gone without a one-for-one replacement (the CHANGELOG's rows).
var hints = []struct {
	re   *regexp.Regexp
	hint string
}{
	{regexp.MustCompile(`\b(Via|FirstStates|FirstMarks|FirstPairs|FirstProgress|Checkpoints|Forked|ForkSteps|ProgressLevel)\b`),
		"unexported in v0.3.0: exploration's and the determinism check's own. Drop the use (a measurement that printed it prints the Report's counts instead)"},
	{regexp.MustCompile(`\bExpect\b.*dsttest\.Result|dsttest\.Result.*\bExpect\b`),
		"Result.Expect is unexported: Report.NeverHappened lists what Sometimes required and no seed reached"},
	{regexp.MustCompile(`dsttest\.Faults\b|\b(Crash|Partition|Disk|Network|Pause|Points|Services)\b.*dsttest\.Faults`),
		"Options.Faults is a fault.Mix: fault.Enable(\"host.power-loss\", \"link.cut\", ...), with faults.PowerLossEffects(), faults.Network(), faults.Gray(); dsttest.DefaultFaults() for the old AllFaults"},
	{regexp.MustCompile(`dst\.Fault\b|\bInject\b`),
		"dst.Inject returns a dst.Decision (None, Fail, FailAfter); dst.Fault is gone"},
	{regexp.MustCompile(`\bCut\b`), "Harness.Cut is the timeline: Harness.Timeline(), Harness.Link(from, to), Harness.Quiet(...)"},
	{regexp.MustCompile(`\b(Shrink|Shrunk)\b`), "package dsttest/shrink: shrink.Run(t, opts, setup, path, budget)"},
	{regexp.MustCompile(`\b(Mux|NewMux)\b`), "simdisk.Mux is unexported: dsttest.Mount (a Host option) mounts a disk"},
	{regexp.MustCompile(`\b(Device|MountAt|DeviceOption|WithMount)\b`), "dsttest.Mount(dir, dsttest.Disk(mk), dsttest.Named(name))"},
	{regexp.MustCompile(`\bPartitioned?\b`), "simnet's Partition is unexported: Harness.Partition"},
	{regexp.MustCompile(`\b(Runner|NewRunner|Variant)\b`), "unexported: the package doc's \"Worker processes\" says what they did"},
	{regexp.MustCompile(`\b(FSChecks|NetChecks|NetLifecycleChecks)\b`), "unexported: devicetest.FS, Net, RealFS, RealNet, NetLifecycle run them"},
	{regexp.MustCompile(`\b(HostDown|ProcessGone)\b`), "device.Network's Attach returns a device.HostNet with Crash() and ProcessGone(p): move HostDown's body to its Crash()"},
	{regexp.MustCompile(`\b(OnCrashLoss|OnCrashLost|OnHoles|OnDirsUnordered|OnCorrupt|OnError)\b`), "simdisk's hooks are gone: the crash markers, Harness.OnCorrupt and the error markers report the same"},
	{regexp.MustCompile(`\bStrictIdentity\b`), "removed: goroutine identity is always checked"},
	{regexp.MustCompile(`\*dsttest\.T\b.*as \*testing\.T value`),
		"a *testing.T parameter can't take h.T(check): make it a testing.TB (dstupgrade does for a function declared in a _test.go file of the module; a func value, or a helper outside the module, is yours to change)"},
	{regexp.MustCompile(`type testing\.TB has no field or method (Run|Parallel|Deadline)\b`),
		"testing.TB has no Run, Parallel or Deadline (*testing.T's alone), and a simulation's T (h.T(check)) has none: move that part of the helper out to the test function, or keep a *testing.T helper for the real test and a testing.TB one for the simulation"},
	{regexp.MustCompile(`\bdeclared and not used: marker\d*\b`),
		"a marker dstupgrade left where Expect became Sometimes (the // TODO(dstupgrade) beside it): call it where the behaviour happens, or drop it (h.Mark(name) where the behaviour is only counted)"},
	{regexp.MustCompile(`\bExploreOptions\b`), "Options.Explore is an ExploreOptions: Runs, By ([]string), Fresh, Strike, Budget, RootBudget, Batch"},
	{regexp.MustCompile(`\b(Machine|NetEnv|Randomness|Timer|Waiter|Reporting|CrashKind|Spell|SpellReporter|Spells|Cuts|FaultSet|LinkOptions|Describer)\b`),
		"a device's API is sim.Env now (CHANGELOG, \"Package dsttest\", the second table)"},
}

func hint(msg string) string {
	for _, h := range hints {
		if h.re.MatchString(msg) {
			return h.hint
		}
	}
	return ""
}

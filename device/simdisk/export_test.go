package simdisk

// For the package's external tests: the crash's own report, beside its
// markers.

func OnCrashLoss(f *FS, fn func(lost int, torn bool)) { f.onCrashLoss = fn }
func OnCrashLost(f *FS, fn func(kind string))         { f.onCrashLost = fn }
func OnHoles(f *FS, fn func())                        { f.onHoles = fn }
func OnDirsUnordered(f *FS, fn func())                { f.onDirsUnordered = fn }

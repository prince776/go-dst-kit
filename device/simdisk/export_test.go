package simdisk

// For the package's external tests: the crash's own report, beside its
// markers.

func OnCrashLoss(f *Disk, fn func(lost int, torn bool)) { f.onCrashLoss = fn }
func OnCrashLost(f *Disk, fn func(kind string))         { f.onCrashLost = fn }
func OnHoles(f *Disk, fn func())                        { f.onHoles = fn }
func OnDirsUnordered(f *Disk, fn func())                { f.onDirsUnordered = fn }

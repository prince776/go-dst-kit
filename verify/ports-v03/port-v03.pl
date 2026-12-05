# port-v03.pl: mechanical rewrites of a stage-2 go-dst-kit adopter onto kit main (v0.3.0 API), from the CHANGELOG's tables.
# perl -0pi port-v03.pl FILES...
# import paths
s#go-dst-kit/faults"#go-dst-kit/fault/faults"#g;
s#go-dst-kit/dstbugs"#go-dst-kit/dst/dstbugs"#g;
s#go-dst-kit/check"#go-dst-kit/dsttest/check"#g;
s#go-dst-kit/dsthttp"#go-dst-kit/integration/dsthttp"#g;
s#go-dst-kit/dstgrpc"#go-dst-kit/integration/dstgrpc"#g;
s#go-dst-kit/contrib/#go-dst-kit/integration/x/#g;
s#go-dst-kit/experimental/shrink"#go-dst-kit/dsttest/shrink"#g;
# fault families are functions; faults.Disk is PowerLossEffects
s/faults\.Disk(\(\))?\.\.\./faults.PowerLossEffects().../g;
s/faults\.(Network|Gray)\.\.\./faults.$1().../g;
s/dsttest\.AllFaults\b/dsttest.DefaultFaults()/g;
s/dsttest\.NeverCrash(?!\()/dsttest.NeverCrash()/g;
# World methods that became functions
s/\b((?:\w+\.)*\w+)\.Simulated\(\)/dst.Simulated($1)/g;
s/\b((?:\w+\.)*(?:w|world|World\(\)))\.Logf\((?=")/dst.Logf($1, /g;
s/\b((?:\w+\.)*\w+)\.Buggify\(/dst.Buggify($1, /g;
# t first
s/dsttest\.(Sweep|Explore)\((?!t, |tb, )/dsttest.$1(t, /g;
s/\bshrink\.Run\((?!t, )/shrink.Run(t, /g;
# host power words
s/\.Crash\(\)/.PowerOff()/g;
s/\.Restart\(\)/.PowerOn()/g;
s/(\.m|\bm|\bmach|\bhost|\bnd\.m|\ba\.m|\bl\.m)\.Restart\b/$1.PowerOn/g;
s/\.Freeze\(\)/.Pause()/g; s/\.Thaw\(\)/.Resume()/g;
s/"host crashed"/"host powered off"/g;
# harness queries
s/\b(h|c\.h|\w+\.h)\.Rate\(([^()]*)\)/$1.FaultSettings($2).Rate/g;
s/\b(h|c\.h|\w+\.h)\.On\(/$1.FaultOn(/g;
s/\b(h|c\.h|\w+\.h)\.Summary\(/$1.FaultSummary(/g;
s/\bReport\.Escapes\b/Report.Stalls/g;
s/dst\.Locker\b/dst.FileLocker/g;
s/(m|mach|host|\w+\.m)\.Crash(?!\()/$1.PowerOff/g;
# ExploreOptions
s/\b(\w+)\.Explore = /$1.Explore.Runs = /g;
s/\b(\w+)\.ExploreBy = ((?:(?!\/\/)[^\n,])+?)(\s*\/\/[^\n]*)?$/$1.Explore.By = strings.Split($2, ",")$3/mg;
s/\b(\w+)\.Explore(Strike|Fresh|Budget|RootBudget|Batch) = /$1.Explore.$2 = /g;
s/\bExplore: (\w+),/Explore: dsttest.ExploreOptions{Runs: $1},/g;
s/(\w+)\.Explore(Strike|Fresh|Budget|RootBudget|Batch|By)(?!\s*=)/$1.Explore.$2/g;
s/dst\.Current\(\)\.Simulated\(\)/dst.Simulated(dst.Current())/g;

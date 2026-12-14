//go:build race

package corpus

// expect pins every case's outcome under race detection ([race-corpus]):
// for a racy case whether it is caught (in every seed) or missed (in
// every seed), and for every case whether the filter keeps a report that
// is not its planted race (a false alarm). Recorded from race POC AW3-T
// (race/pocaw3/full-aw3t.tsv, re-run in VERIFY-AW3.md), then moved only
// where the build changed a verdict, each with its reason (moved).
type expectation struct {
	caught bool // a racy case: its planted race kept in every seed
	fa     bool // a report kept that is not the planted race
	// tsanMay: the race detector itself may miss the planted race in some
	// seeds (tsanMayMiss); the case passes when at least one seed
	// catches it, and the totals count it as caught only in every seed.
	tsanMay bool
}

// tsanMayMiss is why a case is pinned tsanMay. aw2/std-both-sides
// (stage 7, after merging main d7b71c4): seed 3 (the program's read
// finishes before the device's write) is caught in 2-12 of 12 runs of
// the same binary, the schedule identical in caught and missed runs (read
// then write, same values). Its catch rate moves with unrelated changes
// and not with any edge: c83bad0 12/12, plus main's watcher fix
// (nMachines atomic) 5/12; on the merged tree, the atomic's Store and
// Load both hidden (RaceDisable, which does hide an atomic's edge,
// checked in a scratch program) 6/12, the count as a plain go:norace word
// 4/12, no stall-watcher ticks 5/12, GOGC=off 7/12, GORACE history_size
// 0/2/7 6/5/2 of 12. The raced word sees only the cache fill, the read
// and the write, under v3's 4 shadow cells, so shadow eviction is not
// shown either; the miss is inside the race detector's runtime. Plain
// -race has the same exposure: it can miss a race it would report in
// another run. Final round (device types from handles): 1-2 of 3 seeds a
// run, once 0 of 3 (and 0-2 of 3 with the handle recording switched
// off, against 1-2 at f12308ad: layout, not an edge). So a case pinned
// tsanMay that no seed caught gets two more rounds (runCase) before it
// fails: it must still be caught in some run.
const tsanMayMiss = "the race detector may miss it in some runs (tsanMayMiss)"

var expect = map[string]expectation{
	"1/racy/plain-ww":             {caught: true, fa: false},
	"1/racy/pool-write-after-put": {caught: true, fa: false},  // added (stage 8b, [race-pool-edge])
	"1/safe/pool-put-then-get":    {caught: false, fa: false}, // added (stage 8b, [race-pool-edge])
	// stage 8b's audit of dst's other edges (audit.go):
	"1/safe/timer-reset-then-recv":          {caught: false, fa: false}, // moved: FA until [race-timer-chan-edge] (stage 8c)
	"1/racy/timer-write-after-reset":        {caught: true, fa: false},
	"1/safe/ticker-reset-then-recv":         {caught: false, fa: false}, // moved: FA until [race-timer-chan-edge] (stage 8c)
	"1/safe/timer-reset-then-select":        {caught: false, fa: false},
	"1/racy/timer-write-after-reset-select": {caught: true, fa: false},
	"1/racy/after-write-after-arm":          {caught: true, fa: false},
	"1/racy/tick-write-after-arm":           {caught: true, fa: false},
	"1/racy/ticker-write-after-reset":       {caught: true, fa: false},
	"1/safe/chan-trysend-tryrecv":           {caught: false, fa: false},
	// the review's fixes (reviewfix.go, REVIEW-A 2026-12-12):
	"1/racy/http-handler-late-write":                         {caught: true, fa: false}, // B-F4
	"1/safe/http-handler-write-before-return":                {caught: false, fa: false},
	"1/safe/iosync-readat-tail-short":                        {caught: false, fa: false}, // B-F1
	"1/safe/iosync-readat-tail-short+user":                   {caught: false, fa: false},
	"1/racy/iosync-readat-tail-write-after":                  {caught: true, fa: false},
	"1/racy/iosync-readat-tail-write-after+user":             {caught: true, fa: false},
	"1/racy/deadline-ctx-done-then-read":                     {caught: true, fa: false}, // A-B1 (rule L)
	"1/racy/deadline-ctx-cause-then-read":                    {caught: true, fa: false},
	"1/racy/deadline-afterdone-then-read":                    {caught: true, fa: false},
	"1/racy/deadline-std-child-then-read":                    {caught: true, fa: false},
	"1/safe/afterdone-registrar-write":                       {caught: false, fa: false}, // A-S1
	"1/safe/afterdone-registrar-write-done-first":            {caught: false, fa: false},
	"1/safe/afterdone-registrar-write-deadline":              {caught: false, fa: false},
	"1/racy/afterdone-registrar-write-after":                 {caught: true, fa: false},
	"1/racy/afterdone-registration-after-cancel":             {caught: true, fa: false}, // A R2-S1
	"1/safe/afterdone-other-registrar-before-cancel":         {caught: false, fa: false},
	"1/racy/wg-add-from-zero-vs-wait":                        {caught: true, fa: false}, // A-S2
	"1/safe/wg-add-then-wait":                                {caught: false, fa: false},
	"1/racy/chan-close-vs-send":                              {caught: true, fa: false}, // A-S3
	"1/racy/chan-close-vs-select-send":                       {caught: true, fa: false},
	"1/safe/chan-send-then-close":                            {caught: false, fa: false},
	"1/safe/structchan-buffered-two-sends":                   {caught: false, fa: false}, // A-S4
	"1/racy/structchan-write-after-send":                     {caught: true, fa: false},
	"1/safe/chan-unbuffered-recv-before-send-receiver-parks": {caught: false, fa: false}, // A-N1
	"1/safe/chan-unbuffered-recv-before-send-sender-parks":   {caught: false, fa: false},

	"1/safe/afterdone-cancel":                            {caught: false, fa: false},
	"1/racy/afterdone-write-after-cancel":                {caught: true, fa: false},
	"1/safe/pipe-write-read":                             {caught: false, fa: false},
	"1/safe/mutex-trylock":                               {caught: false, fa: false},
	"1/safe/oncevalue":                                   {caught: false, fa: false},
	"1/safe/cond-broadcast":                              {caught: false, fa: false},
	"1/racy/plain-wr":                                    {caught: true, fa: false},
	"1/racy/spawn-after":                                 {caught: true, fa: false},
	"1/racy/chan-write-after-send":                       {caught: true, fa: false},
	"1/racy/chan-buffered-wrong-slot":                    {caught: true, fa: false},
	"1/racy/chan-buffered-send-before-recv":              {caught: true, fa: false},
	"1/racy/waitgroup-done-before-write":                 {caught: true, fa: false},
	"1/racy/afterfunc-write-after-arm":                   {caught: true, fa: false},
	"1/racy/mutex-one-side":                              {caught: true, fa: false},
	"1/racy/mutex-two-locks":                             {caught: true, fa: false},
	"1/racy/rwmutex-write-under-rlock":                   {caught: true, fa: false},
	"1/racy/once-outside":                                {caught: true, fa: false},
	"1/racy/context-write-after-cancel":                  {caught: true, fa: false},
	"1/racy/select-write-after-send":                     {caught: true, fa: false},
	"1/racy/cond-write-after-signal":                     {caught: true, fa: false},
	"1/racy/atomic-write-after-store":                    {caught: true, fa: false},
	"1/safe/spawn":                                       {caught: false, fa: false},
	"1/safe/chan-unbuffered-send-recv":                   {caught: false, fa: false},
	"1/safe/chan-unbuffered-recv-before-send-completes":  {caught: false, fa: false},
	"1/safe/chan-buffered-send-recv":                     {caught: false, fa: false},
	"1/safe/chan-buffered-semaphore":                     {caught: false, fa: false},
	"1/safe/chan-buffered-blocked-sender":                {caught: false, fa: false},
	"1/safe/chan-close":                                  {caught: false, fa: false},
	"1/safe/select":                                      {caught: false, fa: false},
	"1/safe/mutex":                                       {caught: false, fa: false},
	"1/safe/rwmutex":                                     {caught: false, fa: false},
	"1/safe/waitgroup":                                   {caught: false, fa: false},
	"1/safe/once":                                        {caught: false, fa: false},
	"1/safe/context-done-and-err":                        {caught: false, fa: false},
	"1/safe/afterfunc":                                   {caught: false, fa: false},
	"1/safe/cond":                                        {caught: false, fa: false},
	"1/safe/atomic":                                      {caught: false, fa: false},
	"1/safe/sleep-only":                                  {caught: false, fa: false},
	"2a/net-write-buf-mutated":                           {caught: true, fa: false},
	"2a/net-write-buf-safe":                              {caught: false, fa: false},
	"2a/net-read-buf-read":                               {caught: true, fa: false},
	"2a/net-read-buf-safe":                               {caught: false, fa: false},
	"2a/chan-struct-mutated":                             {caught: true, fa: false},
	"2a/chan-struct-safe":                                {caught: false, fa: false},
	"2a/disk-write-buf-mutated":                          {caught: true, fa: false},
	"2a/disk-write-buf-safe":                             {caught: false, fa: false},
	"2a/disk-read-buf-read":                              {caught: true, fa: false},
	"2a/disk-read-buf-safe":                              {caught: false, fa: false},
	"2a/custom-disk-write-buf-mutated":                   {caught: true, fa: false},
	"2a/custom-disk-write-buf-safe":                      {caught: false, fa: false},
	"2b/kv-program-writes-device-reads":                  {caught: true, fa: false},
	"2b/kv-program-writes-safe":                          {caught: false, fa: false},
	"2b/kv-device-writes-program-reads":                  {caught: true, fa: false},
	"2b/kv-device-writes-safe":                           {caught: false, fa: false},
	"2b/disk-retains-write-buf":                          {caught: true, fa: false},
	"2b/disk-retains-safe":                               {caught: false, fa: false},
	"2b/kv-two-tasks-device-internal":                    {caught: false, fa: false}, // stage 7: a named device's package is device code ([race-device-package]); was a false alarm (limit 5)
	"2c/check-reads-raced-word":                          {caught: true, fa: false},
	"2c/check-reads-safe":                                {caught: false, fa: false},
	"3sim/busy-safe":                                     {caught: false, fa: false},
	"3sim/custom-disk-busy-safe":                         {caught: false, fa: false},
	"3conc/watcher-reads-loop-field":                     {caught: true, fa: false},
	"3conc/watcher-atomic-safe":                          {caught: false, fa: false},
	"3conc/parallel-runs-global":                         {caught: true, fa: false},
	"3conc/parallel-runs-locked-safe":                    {caught: false, fa: false},
	"special/fake-pkg":                                   {caught: false, fa: false}, // moved: fakes are devices (stage 6 C)
	"special/fake-pkg-safe":                              {caught: false, fa: false},
	"special/fake-testfile":                              {caught: false, fa: false}, // moved: fakes are devices (stage 6 C)
	"special/fake-testfile-safe":                         {caught: false, fa: false},
	"special/client-vs-prod":                             {caught: true, fa: false},
	"special/client-vs-prod-safe":                        {caught: false, fa: false},
	"1d/device-results-safe":                             {caught: false, fa: false},
	"1d/write-then-read-iosync-safe":                     {caught: false, fa: false},
	"1d/write-then-stat-racy":                            {caught: true, fa: false},
	"2b/disk-leak-program-writes-on-builtin":             {caught: true, fa: false},
	"2b/disk-leak-program-writes-safe-on-builtin":        {caught: false, fa: false},
	"2b/disk-leak-device-writes-on-builtin":              {caught: true, fa: false},
	"2b/disk-leak-device-writes-safe-on-builtin":         {caught: false, fa: false},
	"2b/disk-leak-program-writes-on-user":                {caught: true, fa: false},
	"2b/disk-leak-program-writes-safe-on-user":           {caught: false, fa: false},
	"2b/disk-leak-device-writes-on-user":                 {caught: true, fa: false},
	"2b/disk-leak-device-writes-safe-on-user":            {caught: false, fa: false},
	"2a/net-write-buf-mutated+user":                      {caught: true, fa: false},
	"2a/net-write-buf-safe+user":                         {caught: false, fa: false},
	"2a/net-read-buf-read+user":                          {caught: true, fa: false},
	"2a/net-read-buf-safe+user":                          {caught: false, fa: false},
	"2a/disk-write-buf-mutated+user":                     {caught: true, fa: false},
	"2a/disk-write-buf-safe+user":                        {caught: false, fa: false},
	"2a/disk-read-buf-read+user":                         {caught: true, fa: false},
	"2a/disk-read-buf-safe+user":                         {caught: false, fa: false},
	"2a/custom-disk-write-buf-mutated+user":              {caught: true, fa: false},
	"2a/custom-disk-write-buf-safe+user":                 {caught: false, fa: false},
	"2b/disk-retains-write-buf+user":                     {caught: true, fa: false},
	"2b/disk-retains-safe+user":                          {caught: false, fa: false},
	"3sim/busy-safe+user":                                {caught: false, fa: false},
	"3sim/custom-disk-busy-safe+user":                    {caught: false, fa: false},
	"1d/device-results-safe+user":                        {caught: false, fa: false},
	"1d/write-then-read-iosync-safe+user":                {caught: false, fa: false},
	"1d/write-then-stat-racy+user":                       {caught: true, fa: false},
	"rev/walkdir-spawn-racy":                             {caught: true, fa: false},
	"rev/walkdir-spawn-safe":                             {caught: false, fa: false},
	"rev/walkdir-spawn-racy+user":                        {caught: true, fa: false},
	"rev/walkdir-spawn-safe+user":                        {caught: false, fa: false},
	"rev/walkdir-spawn-plain-builtin-racy":               {caught: true, fa: false},
	"rev/copy-fanin-racy":                                {caught: true, fa: false},
	"rev/copy-fanin-safe":                                {caught: false, fa: false},
	"rev/copy-fanin-racy+user":                           {caught: true, fa: false},
	"rev/copy-fanin-safe+user":                           {caught: false, fa: false},
	"rev/copy-fanin-plain-builtin-racy":                  {caught: true, fa: false},
	"rev/scrub-timer-then-read-racy":                     {caught: true, fa: false},
	"rev/scrub-timer-then-read-racy+user":                {caught: true, fa: false},
	"rev/scrub-read-then-timer-racy":                     {caught: true, fa: false},
	"rev/scrub-read-then-timer-racy+user":                {caught: true, fa: false},
	"rev/scrub-safe":                                     {caught: false, fa: false},
	"rev/scrub-safe+user":                                {caught: false, fa: false},
	"rev/net-window-wake-racy":                           {caught: true, fa: false},
	"rev/net-window-wake-safe":                           {caught: false, fa: false},
	"rev/net-window-wake-racy+user":                      {caught: true, fa: false},
	"rev/net-window-wake-safe+user":                      {caught: false, fa: false},
	"rev/loopscrub-timer-then-read-racy":                 {caught: true, fa: false},
	"rev/loopscrub-timer-then-read-racy+user":            {caught: true, fa: false},
	"rev/loopscrub-read-then-timer-racy":                 {caught: true, fa: false},
	"rev/loopscrub-read-then-timer-racy+user":            {caught: true, fa: false},
	"rev/loopscrub-safe":                                 {caught: false, fa: false},
	"rev/loopscrub-safe+user":                            {caught: false, fa: false},
	"rev/writebehind-retains-racy":                       {caught: true, fa: false},
	"rev/writebehind-retains-racy+user":                  {caught: true, fa: false},
	"rev/writebehind-safe":                               {caught: false, fa: false},
	"rev/writebehind-safe+user":                          {caught: false, fa: false},
	"aw3/writebehind-goroutine-racy":                     {caught: true, fa: false},
	"aw3/writebehind-goroutine-safe":                     {caught: false, fa: false},
	"aw3/lazy-direntry-info-safe":                        {caught: false, fa: false}, // was FA: the lazy Info runs the disk's Stat, a device type's method (item 3)
	"aw3/notify-callback-racy":                           {caught: false, fa: false},
	"aw3/notify-callback-safe":                           {caught: false, fa: false},
	"aw3/walkdir-open-then-spawn-racy":                   {caught: true, fa: false},
	"aw3/walkdir-open-then-spawn-safe":                   {caught: false, fa: false},
	"aw3/writebehind-goroutine-racy+user":                {caught: true, fa: false},
	"aw3/writebehind-goroutine-safe+user":                {caught: false, fa: false},
	"aw3/lazy-direntry-info-safe+user":                   {caught: false, fa: false},
	"aw3/notify-callback-racy+user":                      {caught: false, fa: false},
	"aw3/notify-callback-safe+user":                      {caught: false, fa: false},
	"aw3/walkdir-open-then-spawn-racy+user":              {caught: true, fa: false},
	"aw3/walkdir-open-then-spawn-safe+user":              {caught: false, fa: false},
	"awx/leak-after-one-write-on-builtin":                {caught: true, fa: false},
	"awx/leak-after-device-pair-on-builtin":              {caught: false, fa: false},
	"awx/leak-after-device-pair-on-user":                 {caught: false, fa: false},
	"awx/two-reads-one-buf":                              {caught: true, fa: false},
	"awx/two-reads-one-buf-safe":                         {caught: false, fa: false},
	"awx/two-reads-one-buf+user":                         {caught: true, fa: false},
	"awx/two-reads-one-buf-safe+user":                    {caught: false, fa: false},
	"cap/state-safe-on-builtin":                          {caught: false, fa: false}, // [race-device-package]
	"cap/state-safe-on-user":                             {caught: false, fa: false},
	"cap/peek-racy-on-builtin":                           {caught: true, fa: false},
	"cap/peek-racy-on-user":                              {caught: true, fa: false},
	"cap/file-state-safe-on-builtin":                     {caught: false, fa: false}, // a handle's capability (dst.As on the file)
	"cap/file-state-safe-on-user":                        {caught: false, fa: false},
	"cap/file-peek-racy-on-builtin":                      {caught: true, fa: false},
	"cap/file-peek-racy-on-user":                         {caught: true, fa: false},
	"aw2/std-both-sides-leak-on-builtin":                 {caught: true, fa: false, tsanMay: true}, // tsanMayMiss
	"aw2/std-both-sides-leak-on-user":                    {caught: true, fa: false, tsanMay: true}, // tsanMayMiss
	"aw2/lockdisk-write-then-stat-racy":                  {caught: false, fa: false},
	"aw2/lockdisk-write-then-stat-racy+user":             {caught: false, fa: false},
	"aw2/lockdisk-write-then-read-iosync-safe":           {caught: false, fa: false},
	"aw2/lockdisk-write-then-read-iosync-safe+user":      {caught: false, fa: false},
	"aw2/worldlockdisk-write-then-stat-racy":             {caught: false, fa: false},
	"aw2/worldlockdisk-write-then-stat-racy+user":        {caught: false, fa: false},
	"aw2/worldlockdisk-write-then-read-iosync-safe":      {caught: false, fa: false},
	"aw2/worldlockdisk-write-then-read-iosync-safe+user": {caught: false, fa: false},
	"aw2/net-write-then-sleep-racy":                      {caught: true, fa: false},
	"aw2/net-write-then-sleep-racy+user":                 {caught: true, fa: false},
	"aw2/net-write-then-sleep-safe":                      {caught: false, fa: false},
	"aw2/net-write-then-sleep-safe+user":                 {caught: false, fa: false},
	"aw2/dial-then-accept-racy":                          {caught: true, fa: false},
	"aw2/dial-then-accept-racy+user":                     {caught: true, fa: false},
	"aw2/udp-send-then-recv-racy":                        {caught: true, fa: false},
	"aw2/accept-results-safe":                            {caught: false, fa: false},
	"aw2/accept-results-safe+user":                       {caught: false, fa: false},

	// Fake = device twins (fakes.go), recorded 2026-12-12.
	"fake/retains-write-buf-racy":         {caught: true, fa: false},
	"fake/retains-write-buf-safe":         {caught: false, fa: false},
	"fake/retains-write-buf-racy+svc":     {caught: true, fa: false},
	"fake/retains-write-buf-safe+svc":     {caught: false, fa: false},
	"fake/leak-program-writes-racy":       {caught: true, fa: false},
	"fake/leak-program-writes-safe":       {caught: false, fa: false},
	"fake/leak-program-writes-racy+svc":   {caught: true, fa: false},
	"fake/leak-program-writes-safe+svc":   {caught: false, fa: false},
	"fake/leak-device-writes-racy":        {caught: true, fa: false},
	"fake/leak-device-writes-safe":        {caught: false, fa: false},
	"fake/leak-device-writes-racy+svc":    {caught: true, fa: false},
	"fake/leak-device-writes-safe+svc":    {caught: false, fa: false},
	"fake/scrub-timer-then-read-racy":     {caught: true, fa: false},
	"fake/scrub-timer-then-read-safe":     {caught: false, fa: false},
	"fake/scrub-timer-then-read-racy+svc": {caught: true, fa: false},
	"fake/scrub-timer-then-read-safe+svc": {caught: false, fa: false},
	"fake/scrub-read-then-timer-racy":     {caught: true, fa: false},
	"fake/scrub-read-then-timer-racy+svc": {caught: true, fa: false},
	"fake/writebehind-retains-racy":       {caught: true, fa: false},
	"fake/writebehind-retains-safe":       {caught: false, fa: false},
	"fake/writebehind-retains-racy+svc":   {caught: true, fa: false},
	"fake/writebehind-retains-safe+svc":   {caught: false, fa: false},
	"fake/writebehind-goroutine-racy":     {caught: true, fa: false},
	"fake/writebehind-goroutine-safe":     {caught: false, fa: false},
	"fake/writebehind-goroutine-racy+svc": {caught: true, fa: false},
	"fake/writebehind-goroutine-safe+svc": {caught: false, fa: false},
	"fake/notify-callback-racy":           {caught: false, fa: false},
	"fake/notify-callback-safe":           {caught: false, fa: false},
	"fake/notify-callback-racy+svc":       {caught: false, fa: false},
	"fake/notify-callback-safe+svc":       {caught: false, fa: false},
	"fake/copy-fanin-racy":                {caught: true, fa: false}, // dst.Callback
	"fake/copy-fanin-safe":                {caught: false, fa: false},
	"fake/copy-fanin-racy+svc":            {caught: true, fa: false}, // dst.Callback
	"fake/copy-fanin-safe+svc":            {caught: false, fa: false},
	"fake/walk-spawn-racy":                {caught: true, fa: false}, // dst.Callback
	"fake/walk-spawn-safe":                {caught: false, fa: false},
	"fake/walk-spawn-racy+svc":            {caught: true, fa: false}, // dst.Callback
	"fake/walk-spawn-safe+svc":            {caught: false, fa: false},
	"fake/two-calls-internal":             {caught: false, fa: false},
	"fake/two-calls-internal+svc":         {caught: false, fa: false},
	"fake/locked-write-then-stat":         {caught: false, fa: false},
	"fake/locked-write-then-stat+svc":     {caught: false, fa: false},
}

// pairDiffers lists the twin pairs ("case | twin") whose verdicts differ,
// each with the reason.
var pairDiffers = map[string]string{
	// (A fake calling the program back inside its op runs the callback
	// through dst.Callback, as the World layer runs a device's: the
	// copy-fanin and walk-spawn twins match.)
	// (A named device's package is device code since stage 7
	// ([race-device-package]): kv-two-tasks-device-internal matches its
	// fake twins.)
	// Not the same program in Go: a fake's lock is an in-process edge
	// (its plain reference is quiet); a disk's lock is not an edge real
	// I/O has (the real reference reports; limit 3).
	"aw2/lockdisk-write-then-stat-racy | fake/locked-write-then-stat":     "a fake's lock orders its callers in Go; a disk's lock isn't real I/O's",
	"aw2/lockdisk-write-then-stat-racy | fake/locked-write-then-stat+svc": "a fake's lock orders its callers in Go; a disk's lock isn't real I/O's",
}

# Case study: LLM-Tor

LLM-Tor is a backend for paid, anonymous access to language models. It
takes payments from a payment provider's webhooks, issues blind tokens
against credits, and redeems a token anonymously for one answer from a
model provider. Accounts have a permanent abuse token, and short-lived
transient tokens that clients rotate. Its promises are about money and
tokens: every payment credits exactly once, every credit charged
delivers a token, and a token buys one answer. This page is different
from the storage systems: there is no disk at all, and every finding is
in application logic, found because the checks state those promises.

## 1. How it was put under simulation

**What ran.** The real HTTP API (a chi router, `Service.Handler`) runs on
a simulated host that can crash and restart. Clients and the payment
provider's webhook sender run on hosts that never crash. The cloud
services around it are fakes outside every host, behind fault points
(`dst.Call`): the document store (throttling with 429s), the key vault,
two model providers, and the content-safety service. The fakes inject
lost replies, latency and outages, and the providers sometimes answer 503.
Content Safety flags one word, and some prompts, up to 20,000 bytes
long, contain it.

**Workload.** Two users with two devices each. The first device sets up
the account's permanent abuse token and stores a backup; the second
restores it. Clients buy, issue tokens (retrying the same request ID
until answered), redeem (retrying, and renewing an expired transient
token), resend redeemed requests expecting the saved answer, try spent
tokens on new prompts, and rotate their transient abuse token. The
payment provider delivers webhooks at least once, in any order, retrying
until it sees a 2xx. A model outside the hosts records payments, tokens
obtained and answers given.

**Sweeps.**

| Sweep | Faults |
|---|---|
| `TestDSTNoFaults` | scheduling only |
| `TestDSTRedelivery` | webhooks redelivered after delivery |
| `TestDSTServiceFaults` | cloud service failures, lost replies, latency, outages |
| `TestDSTCrashes` | server crashes (between requests) |
| `TestDSTCrashesMidRequest` | server crashes, with every service call slow so crashes land mid-request |
| `TestDSTEverything` | every fault class, and redelivery |
| `TestDSTFixedWorkload` | the combined mix at a fixed workload, as a floor |

**Checks, as the tests name them.**

- `[credit-once]`: every payment credits the user exactly once, whatever
  the webhook's retries, duplicates and reordering.
- `[charge-delivers]`: every credit charged delivered a token. A retried
  issuance (same request ID) is charged once.
- `[one-answer]`: a token is spent on one request (token, model, prompt),
  and any other request with it is refused. That request is answered by
  the model provider once, unless its answer was never saved. Then a
  retry asks again. The decision: the user never loses a credit, and the
  provider is rarely paid twice.
- `[live]`: once faults stop, every payment is credited, issuance
  succeeds and every issued token is redeemed.
- `[blocked]`: a flagged prompt never reaches a provider, and a harmless
  one is never blocked.
- `[backup]`: a device restores a backup some device of its user stored.

**Planted bugs.** The fixed bugs can be put back one at a time (build tag
`dstbugs`, `DSTBUG=<name>`; normal builds compile them out). Nine are
listed in `dstbench.json` with the sweeps that should catch each, and two
of them are held out: `hash-covers-abuse-tokens` and
`moderation-chunks-cut`. Building this benchmark found a hole in a
check: `token-spent-after-answer` was at first never found, since the
contract allows an unsaved answer to be asked for twice. The `[one-answer]`
check now also fails a token answered for two different prompts.

## 2. What it found

All ten are application logic. Each fixed finding is fixed in the
project; the two open ones are protocol decisions.

| # | Bug | Check that caught it | Faults needed | How often | Status |
|---|---|---|---|---|---|
| 1 | The payment webhook never checked its payment log and wrote each cart item separately: a redelivered webhook, or a retry after a lost reply, credited the payment again | `[credit-once]` | none to redelivery; service faults for the lost reply | every redelivery seed; seed 2 of the service-fault sweep | fixed |
| 2 | Lost updates: the webhook, issuance, abuse token issuance and sign-in each read the user and wrote all of it back unconditionally. Free tokens (a charge overwritten) and lost credits (a payment overwritten) | `[credit-once]`, `[charge-delivers]` | server crash mid-request | seeds 1, 3 and 24 of the mid-request crash sweep | fixed: ETags and conditional replace |
| 3 | The charge was saved before the auth token record and the in-memory retry cache: a retry after a failure or restart was charged again for one token | `[charge-delivers]` | service faults | seed 11 of the service-fault sweep | fixed: the answer is saved with the charge |
| 4 | The token was recorded only after the provider answered. A failure saving the answer, or a crash, left the token unspent: the retry bought a second answer, and any request could use the token | `[one-answer]` | service faults (a key vault outage) | seed 1 of the service-fault sweep | fixed: spent before asking, and saving retries |
| 5 | The request hash did not cover the prompt: a spent token with a new prompt got the first prompt's answer instead of a refusal | `[one-answer]` | none | by reading the code, then the check's reuse test | fixed |
| 6 | A regression in fix 4: the request hash covered the abuse tokens, which clients renew between a request and its retry. After a failure the retry was refused forever and the token lost | `[live]` | service faults | seed 7 (315 refusals) | fixed |
| 7 | The transient epoch is stamped by the client and checked against the server's clock. Near a month boundary, a client whose clock is behind gets a fresh token rejected as expired until its clock rolls over | the no-fault sweep | none (clocks differ by up to 10 ms; the simulation starts at 2030-01-01 00:00 UTC) | seed 16 of the no-fault sweep | **open: protocol decision** |
| 8 | The epoch inside a transient token is chosen by the client and blinded, so the server signs whatever epoch it holds. A client can mint tokens for future months in one session, up to the rotation cap, so an account-level ban does not stop them | found by reading, while investigating 7 | | | **open: protocol decision** |
| 9 | A provider error (any non-200) was saved as the token's answer: one 503 from an overloaded provider and the token could never be redeemed, because every retry got the saved error | `[live]` | providers answering 503 sometimes | 19,712 retries got the saved error; found by reading, then service faults | fixed: 5xx and 429 are not saved, so the retry asks again. A 4xx is still saved |
| 10 | Content Safety sees a prompt in fixed 9,000-byte chunks cut at raw byte offsets. Text that straddles a boundary is never analysed whole, so a flagged word there is missed and the prompt reaches the provider. A cut can also split a multi-byte character | `[blocked]` | none | 4 seeds in 2,000 of a no-fault sweep | fixed: chunks overlap by 500 bytes and are cut between characters |

### Notable findings

**A fix that created a bug (6).** Fix 4 spent the token before asking the
provider, and put the abuse tokens into the request hash so a different
request could not reuse it. But clients renew those tokens between a
request and its retry. After a failure, the retry carried new abuse
tokens, hashed differently, and was refused for good: the client lost
the token. The sweep found it at seed 7 with 315 refusals, and the check
`[live]` caught it as a client that never finished. A bug planted back as
`hash-covers-abuse-tokens` is the held-out benchmark case for it.

**One 503 spends a token for good (9).** Saving every provider reply as
the token's answer is right for a refusal and wrong for an overload.
With a provider answering 503 sometimes, a token redeemed once was
answered with the saved error on every retry, 19,712 times in one
sweep. The fix saves 4xx answers and lets 5xx and 429 ask again.

**A word cut in half (10).** The content-safety check was run per chunk
of 9,000 bytes. A flagged word placed across a boundary was never seen
whole. This one needs no fault at all. It is rare, because the word has
to land on the boundary: 4 of 2,000 no-fault seeds (the word at bytes
8,995, 8,994, 17,996 and 8,999). It was found by a plain sweep, and it
is the case the benchmark holds out to show how large a sweep has to be.

All ten came from plain sweeps or from reading, with checks and
workload written first. None needed guided exploration.

## 3. On v0.3.0

Every known bug is still caught, and no check changed. The upgrade ran
`dstupgrade`, and the only hand edits were the coverage wiring and the
module resolution. The renames of note were `dsthttp.Serve` taking the
library's own `*http.Server` and `dsthttp.Client(w, nil)`.

All seven sweeps pass at 300 seeds with no bug planted. With each bug put
back, failing seeds out of 300, in the order of the sweeps the benchmark
runs them against:

| Bug | Failing seeds | First failing seed, and the check |
|---|---|---|
| `webhook-not-idempotent` | Redelivery 241, Everything 182, FixedWorkload 179 | seed 1, `[credit-once]` |
| `lost-update` | CrashesMidRequest 243, Everything 15, FixedWorkload 12 | seed 1, `[credit-once]`; `[charge-delivers]` on the other two |
| `issuance-retry-charged` | ServiceFaults 146, Everything 82, FixedWorkload 73 | seeds 1 to 3, `[charge-delivers]` |
| `token-spent-after-answer` | ServiceFaults 6, Everything 6, FixedWorkload 0 | seed 5, `[one-answer]` |
| `prompt-not-hashed` | NoFaults 142, Everything 84, FixedWorkload 159 | seeds 2 to 5, `[one-answer]` |
| `hash-covers-abuse-tokens` (held out) | ServiceFaults 43, Everything 8, FixedWorkload 26 | seed 5, `[live]` |
| `rotation-blind-write` | CrashesMidRequest 49, Everything 0, FixedWorkload 1 | seed 4, `[credit-once]` |
| `provider-error-saved` | ServiceFaults 135, Everything 52, FixedWorkload 54 | seeds 3 to 5, `[live]` |
| `moderation-chunks-cut` (held out) | 0 at 300 seeds. 3 of 3,000 in the no-fault sweep | seed 823, `[blocked]` |

- **Eight of nine bugs are caught by the default faults at 300 seeds.**
  None needed a wider fault profile.
- **`moderation-chunks-cut` needs seeds, not faults.** Its detection
  depends on where a random prompt puts the flagged word relative to the
  9,000-byte boundary. The harness mounts no disk, so disk profiles such
  as `faults.StrictPOSIX()` cannot change it. It sits under the 300-seed
  floor on both kit versions: found at 4 of 2,000 seeds (the first past
  seed 1,000) earlier and 3 of 3,000 on v0.3.0, about 0.1%. Use 1,000
  seeds or more.
- **The rates of the two benchmark bugs the earlier record names**
  (`rotation-blind-write` 49/0/1 and `token-spent-after-answer` 6/6/0)
  reproduce exactly. The first baseline predates three workload changes
  that traded the easy bugs' rates for the hard ones' (failure-path
  behaviours, swarm features, the fixed workload), so its percentages for
  the others are from an older workload and not comparable.
- **Timing checks hold.** `[live]` runs in the 20-second recovery phase
  after the faults stop, and passes 300 of 300 on all seven sweeps with
  no bug and the default faults, which include the link faults.

## 4. How to replay

From the fork's checkout:

```sh
go test ./src/svc -run TestDST                         # every sweep, 100 seeds each (about a minute)
go test ./src/svc -run TestDSTEverything -dst.seeds=2000 -dst.first=random
go test ./src/svc -run '^TestDSTServiceFaults$' -dst.seed=7 -dst.v   # replay one seed, with its event log
DST_ALL=1 go test ./src/svc -run TestDSTCrashesMidRequest -v         # list every failing seed
```

The benchmark of the planted bugs, with go-dst-kit's `dstbench`:

```sh
go run github.com/prince776/go-dst-kit/cmd/dstbench -seeds 300
```

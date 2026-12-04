# What a fake should answer

Model the service's documented failure modes, not only its happy path.
"Point" means a `dst.Call` decision (Fail: refused; FailAfter: acted,
reply lost); "answer" means an error response the fake returns when
`dst.Inject` says so.

| Service | Model at least |
|---|---|
| A database (Postgres, DynamoDB, Cosmos) | throttling (answer: the request didn't run), timeouts that may have committed (point: FailAfter), not found, precondition failed on a conditional write, latency |
| An object store | not found, precondition failed (ETag), throttling (503 slow down), a write that committed but whose reply was lost (FailAfter) |
| A key service (KMS, Key Vault) | throttling, unavailable, a disabled key |
| An HTTP API (an LLM provider, payments) | 4xx for bad requests, 429 with retry-after, 500/503 overloaded, slow answers, errors inside a 200 |
| A webhook sender | at-least-once delivery, duplicates, any order, retries after a non-2xx or a timeout |
| A queue | a receive that consumed the message but lost the reply (a write, not a read), redelivery after a visibility timeout, duplicates |

## Kinds of operation

| Operation | Fail | FailAfter |
|---|---|---|
| A read without side effects | the same error | the same error |
| A write | refused: nothing happened | applied, caller sees an error |
| A read with side effects (consuming receive, lease renewal) | refused | the effect happened, caller never heard |
| A multi-step operation | one point per step | one point per step |

## Checks the code under test should survive

- Only errors that are certainly refusals mean "didn't happen";
  everything else, a context deadline included, is ambiguous.
- A retry after an ambiguous error reuses the request's identity
  (idempotency key, request ID, ETag).
- An error answer is never saved as if it were data.

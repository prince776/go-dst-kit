# Security

go-dst-kit is a testing library. Its simulation runs inside `go test`;
in production your code uses the real World, a passthrough to the
standard library (`realworld`).

## What counts

- A way the real World behaves differently from the standard library
  call it stands for (a different file permission, a path that escapes
  `realworld.Options{Dir}`, a deadline or TLS setting dropped), since
  that code runs in production.
- `dsthttp` or `dstgrpc` weakening what `net/http` or gRPC would do in
  production.
- The `dst` CLI or a bundle (`dst timeline`'s page, `dst replay`) running
  code or reading files a user wouldn't expect from a bundle they were
  sent.

## What doesn't

- Bugs the simulation finds in your code: that's its job.
- A simulation that is wrong (a fault it can't model, a seed that
  doesn't replay): report it as an ordinary bug.
- Anything that needs an attacker to control your test code or its
  seed.

## How to report

Use GitHub's private vulnerability reporting: the repository's
**Security** tab, **Report a vulnerability**. Please don't open a public
issue. The project has a single maintainer for now ([who maintains
it](site/reference/compatibility.md#who-maintains-it)), so replies and
fixes are best-effort. Fixes ship in a patch release of the
latest minor version, with a CHANGELOG entry once it's public.

# Using with coding agents

A coding agent can adopt the kit, write simulation tests and debug
failing seeds the way you would. The kit gives it three things: skills,
docs it can read whole, and output it can parse.

## Skills

A skill is a written procedure that an agent loads when its task
matches. Each step carries the judgement the guides teach: why the step
matters, the usual trap, and how to check that it worked. Each skill
ends with "Read when" pointers to the pages that go deeper. The pointers
are given both as site pages and as paths in the module, such as
`$KIT/site/guides/checks.md`, where `$KIT` is the kit's directory in the
module cache (the `go list -m` command below prints it). Long
checklists sit in files next to the skill.

The repository's tests check that every identifier, command, JSON
field, page and pointer a skill names exists, and that every complete
code block in a skill compiles.

| Skill | For |
|---|---|
| `adopt-dst` | the whole adoption, end to end: sizing, migration, first test, plants, CI; sends each step to its skill |
| `migrate-package` | one package onto a World: dstmigrate, what it can't do, dstlint and its rules, what neither sees, production unchanged |
| `write-sim-test` | a test: hosts, a workload like real clients, checks that state guarantees, faults a family at a time, seed counts |
| `write-device-or-fault` | a disk, network or named device of your own, or a wrapper of a built-in one: the lifecycle, the contract suites, `Unwrap`; a fault of your own, proved to do something |
| `fake-service` | a service you don't run, failing the way the real one does (`dst.Call`, `dst.Inject`, `dst.Step`, service hosts) |
| `explore-rare-bugs` | guided exploration beside the sweeps: markers, states and progress quantities worth steering by, measured first; compared with a plain sweep; triaging a find |
| `write-plant` | a planted bug that proves a check catches it, and only it; a candidate fix; validating a fix wide |
| `review-sim-test` | whether a green sweep means anything: coverage, plants, vacuous passes, worker-process traps, budgets |
| `debug-failure` | from a failing seed to its first wrong event: the records, `dst explain`, `dst trace`, the replay, stuck runs, nondeterminism |
| `triage-seed` | bug or test, with evidence; fix it and keep it fixed, never by weakening the test |
| `report-bug` | a found bug as a regression test and a drafted upstream report (never posted unasked) |

The skills are in the repository's `skills/` folder. To use them, copy
them into your project from the kit version your module uses:

```sh
mkdir -p .claude/skills
cp -r "$(go list -m -f '{{.Dir}}' github.com/prince776/go-dst-kit)"/skills/* .claude/skills/
```

`.claude/skills` is where Claude Code reads project skills. If your
agent uses another folder, copy them there instead.

Each skill is a `SKILL.md` file with `name` and `description` front
matter, so other agents that read that format can use them too. If your
agent reads an `AGENTS.md` file, add this section to it:

```md
## Simulation tests (go-dst-kit)
- Sweep: `go test -run TestX -dst.seeds=500 -dst.json=-` (`-dst.seeds` and its siblings reach `dsttest.Run`, not `Sweep` or `Plants`; `-dst.json` reaches all four); each failing seed's record has `replay` and `bundle`.
- Debug: `dst explain -json BUNDLE`, then `dst trace -json -around 20 BUNDLE`, then the replay command.
- Never make a failure pass by weakening a check, narrowing faults or lowering seeds.
- API: `go doc github.com/prince776/go-dst-kit/dsttest`; docs: the site's llms-full.txt.
```

## Docs an agent can read whole

The site follows the [llms.txt](https://llmstxt.org) convention:

- [`/llms.txt`](/llms.txt) lists every page, one line each.
- [`/llms-full.txt`](/llms-full.txt) contains every page in reading
  order with its code samples, followed by `go doc -all` of each public
  package.
- Every page also has a Markdown copy at its path plus `.md`, such as
  `/guides/fakes.md`.

For exact signatures, use `go doc`, which always matches the version in
your module.

## Output an agent can parse

With `-dst.json=-`, the test writes one JSON record per seed and a
summary per `Run` (or `Sweep`, `Explore`, `Plants`) call, mixed in with `go test`'s own output. Each
record is a single line that starts with `{"kind":`. Here is a failing
seed's record from [chapter 6](/tutorial/6-a-failing-seed)'s planted
bug, pretty-printed:

```json
{
    "kind": "seed",
    "schema": 2,
    "test": "TestPlanted",
    "call": 0,
    "index": 5,
    "seed": 6,
    "path": "6",
    "outcome": "fail",
    "failure": {
        "kind": "unfinished",
        "message": "workload goroutines too slow (finished only after the recovery phase: lengthen RecoveryPhase if that's expected):\n  workload1: finished ~1.33s after the recovery phase ended (was: read from kv:7000)\n  workload3: finished ~1.29s after the recovery phase ended (was: read from kv:7000)"
    },
    "replay": "go test -run '^TestPlanted$' -v github.com/prince776/go-dst-kit/examples/tutorial/ch6 -dst.seed=6 -dst.v",
    "bundle": "/var/folders/…/T/dst-bundles/github.com_prince776_go-dst-kit_examples_tutorial_ch6/TestPlanted/6",
    "fingerprint": "8d3746f51622389b",
    "steps": 21503,
    "sim_ns": 21330000000,
    "wall_ns": 40216250,
    "coverage": {
        "a crash lost an unsynced write": 1,
        "disk lost unsynced writes": 1,
        "fault: disk.power-loss-in-io": 1,
        "fault: link.cut": 3,
        "fault: link.reset": 3,
        "keep-alive probe drew a reset": 2,
        "point index.add: fail": 4,
        "point index.add: fail-after": 25,
        "point index.add: stopped": 23
    }
}
```

The summary line comes last for each `Run` call:

```json
{"kind":"summary","schema":2,"test":"TestPlanted","call":0,"first_seed":1,"runs":13,"failures":1,"ok":false,"steps":221342,"sim_ns":261330000000,"wall_ns":96314833}
```

`schema` changes only when a field changes its meaning or is removed
([every field](/reference/flags#json-records)). Given the record's
`bundle` directory, `dst explain -json` says what failed and which code
to read first:

```sh
$ dst explain -json /var/folders/…/TestPlanted/6
```

```json
  "kind": "unfinished",
  …
  "goroutines": [
    {
      "name": "main",
      "where": "test",
      "why": "took the failing step",
      "recent": [
  …
  "look_first": [
    {
      "at": "…/examples/tutorial/ch6/kv.go:219",
      "func": "github.com/prince776/go-dst-kit/examples/tutorial/ch6.(*Store).mirror",
      "why": "where ch6.Serve.func1 waits"
    },
    …
    {
      "at": "…/examples/tutorial/ch6/kv.go:260",
      "func": "github.com/prince776/go-dst-kit/examples/tutorial/ch6.ServeReplica",
      "why": "where kv2.main waits"
    }
  ]
```

`dst trace -json` prints the bundle's events, one per line, filtered by
host, goroutine, kind or time. `dstlint -json` reports escapes in the
same way. See [CLI tools](/reference/tools).

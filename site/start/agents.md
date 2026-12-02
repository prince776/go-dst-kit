# Using with coding agents

A coding agent can adopt the kit, write simulation tests and debug failing
seeds the way you would. It needs three things, and the kit ships all
three:

- skills that tell it how;
- docs it can read whole;
- output it can parse.

## Skills

A skill is a short procedure an agent loads when the task matches it.
Each one names the kit's identifiers, commands and site pages, and a check
in CI makes sure every one of those exists and that every complete code
block in a skill compiles.

| Skill | For |
|---|---|
| `adopt-dst` | bringing a Go project under simulation, a package at a time |
| `write-sim-test` | a first test: servers on hosts, a workload, checks |
| `fake-service` | a service you don't run, failing the way the real one does (`dst.Call`, `dst.Inject`, `dst.Step`) |
| `write-plant` | a planted bug that proves a check catches it, or a candidate fix |
| `debug-failure` | from a failing seed to its first wrong event: the records, `dst explain`, `dst trace`, the replay |
| `triage-seed` | bug or test? Fix it and keep it fixed, never by weakening the test |

In Claude Code, install them as a plugin:

```sh
claude plugin marketplace add prince776/go-dst-kit
claude plugin install go-dst-kit@go-dst-kit
```

They load as `/go-dst-kit:debug-failure` and so on, and update with the
repository. To pin them to the kit version your module uses, copy them
into the project instead:

```sh
mkdir -p .claude/skills
cp -r "$(go list -m -f '{{.Dir}}' github.com/prince776/go-dst-kit)"/skills/* .claude/skills/
```

Each skill is a `SKILL.md` file with `name` and `description` front
matter. Agents that read that format can use the same files.

For an agent that reads `AGENTS.md` instead, add this to yours:

```md
## Simulation tests (go-dst-kit)
- Sweep: `go test -run TestX -dst.seeds=500 -dst.json=-`; each failing seed's record has `replay` and `bundle`.
- Debug: `dst explain -json BUNDLE`, then `dst trace -json -around 20 BUNDLE`, then the replay command.
- Never make a failure pass by weakening a check, narrowing faults or lowering seeds.
- API: `go doc github.com/prince776/go-dst-kit/dsttest`; docs: the site's llms-full.txt.
```

## Docs an agent can read whole

The site follows the [llms.txt](https://llmstxt.org) convention.
[`/llms.txt`](/llms.txt) is an index of every page with a line on each,
and [`/llms-full.txt`](/llms-full.txt) is every page in reading order,
followed by `go doc -all` of each public package. Both have their code
samples in place. Every page also has a Markdown copy at its own path
with `.md` added, such as `/guides/fakes.md`.

For exact signatures, `go doc` is better than any page: it is always the
version the module uses.

## Output an agent can parse

`-dst.json=-` writes a record per seed and a summary for each `Run` call,
among `go test`'s own lines. Each record is one line starting with
`{"kind":`. On [chapter 6](/tutorial/6-a-failing-seed)'s planted bug, one
failing record, pretty-printed, is:

```json
{
    "kind": "seed",
    "schema": 1,
    "test": "TestPlanted",
    "call": 0,
    "index": 0,
    "seed": 1,
    "path": "1",
    "outcome": "fail",
    "failure": {
        "kind": "stuck",
        "message": "workload goroutines stuck (deadlock, leak or lost liveness: still blocked after a further recovery phase):\n  workload1: read from kv:7000"
    },
    "replay": "go test -run '^TestPlanted$' -v github.com/prince776/go-dst-kit/examples/tutorial/ch6 -dst.seed=1 -dst.v",
    "bundle": "/var/folders/…/T/dst-bundles/github.com_prince776_go-dst-kit_examples_tutorial_ch6/TestPlanted/1",
    "trace": "14abd3e7a7a444fb",
    "steps": 13295,
    "sim_ns": 30000000000,
    "wall_ns": 24832209,
    "coverage": {
        "fault: host.power-loss": 4,
        "fault: link.cut": 7,
        "host crashed": 4,
        "point index.add: fail": 15,
        "point index.add: fail-after": 2
    }
}
```

The summary ends the call:

```json
{"kind":"summary","schema":1,"test":"TestPlanted","call":0,"first_seed":1,"runs":3,"failures":1,"ok":false,"steps":40396,"sim_ns":70000000000,"wall_ns":90619500}
```

`schema` changes only when a field changes meaning or goes away. Every
field is in [Flags and options](/reference/flags#json-records).

From the record's `bundle`, `dst explain -json` says what failed and
where to read first:

```sh
$ dst explain -json /var/folders/…/TestPlanted/1
```

```json
  "kind": "stuck",
  …
  "goroutines": [
    {
      "name": "workload1",
      "where": "test",
      "why": "stuck: read from kv:7000",
      "recent": null
    },
  …
  "look_first": [
    {
      "at": "…/examples/tutorial/ch6/kv.go:360",
      "func": "github.com/prince776/go-dst-kit/examples/tutorial/ch6.(*Client).try",
      "why": "where workload1 waits"
    },
    {
      "at": "…/examples/tutorial/ch6/kv.go:258",
      "func": "github.com/prince776/go-dst-kit/examples/tutorial/ch6.ServeReplica",
      "why": "where kv2.main waits"
    }
  ]
```

`dst trace -json` prints the run's events one per line, filtered by host,
goroutine, kind or time. `dstlint -json` reports escapes as JSON. All of
them are in [CLI tools](/reference/tools).

---
layout: home

hero:
  name: go-dst-kit
  text: Deterministic simulation testing for ordinary Go
  tagline: Run a whole cluster in one process, under crashes, power loss, partitions and disk errors. One seed decides every choice, so a failure replays step for step.
  actions:
    - theme: brand
      text: Quickstart
      link: /start/quickstart
    - theme: alt
      text: Why simulate?
      link: /start/why
    - theme: alt
      text: How it works
      link: /internals/

features:
  - title: Your code stays your code
    details: Goroutines, channels, locks, timers, files and sockets keep their shape but go through a World. In production the World is the standard library behind one branch.
  - title: Faults you'd never reach by hand
    details: A crash between two writes. Power lost mid-fsync. A disk that keeps a rename but drops the file it named. A partition during a leader handover. Each seed draws its own mix.
  - title: Every failure replays
    details: Same seed and code, same run. A bug that took ten thousand runs to find replays with one command, every scheduling decision logged.
  - title: Proven on real systems
    details: 15 bugs in hashicorp/raft, 11 in rosedb, findings in pebble, memberlist and go-diskqueue. Most lose acknowledged data or leave a cluster unable to elect a leader.
    link: /case-studies/
    linkText: The case studies
---

## What a test looks like

<<< @/snippets/home/home_test.go#test

```text
--- FAIL: TestStore
    seed 2891 failed: final check "converged" failed: db2 is missing key k17
        faults: host.power-loss (every ~672ms, for ~480ms, any host); link.cut (every ~2.7s, ...);
                disk.torn (rate 22%); ...
        replay: go test -run '^TestStore$' -v ./ -dst.seed=2891 -dst.v
```

A seed is the source of every decision in a run. Five hundred seeds are
five hundred histories, each with its own crashes, delays and
interleavings, and each replayable. They're samples, not every possible
history, so run more nightly.

## Where to start

- **New here?** Read [Why simulate?](/start/why), then [the
  quickstart](/start/quickstart) finds three bugs in a twenty-line store.
- **Existing project?** [Migrating your code](/guides/migrating) starts
  with one command and says what's left, from a weekend to a project.
- **How can it work?** [How it works](/internals/) goes from the
  scheduler to guided exploration.

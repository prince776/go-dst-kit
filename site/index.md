---
layout: home

hero:
  name: go-dst-kit
  text: Deterministic simulation testing for ordinary Go
  tagline: Run a whole cluster in one process, under crashes, power loss, partitions and disk errors. One seed decides every choice in a run, so a failure replays exactly, step for step.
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
    details: Goroutines, channels, select, locks, timers, files and sockets keep their shape. They go through a World instead of the runtime, and in production the World is the plain standard library behind one branch, measured.
  - title: Faults you'd never reach by hand
    details: A crash between two writes. Power lost mid-fsync. A disk that keeps a rename but drops the file it named. A partition during a leader handover. Each seed draws its own mix, and a sweep explores many of them.
  - title: Every failure replays
    details: Same seed and code, same run, step for step. A bug that took ten thousand runs to find takes one command to see again, with every scheduling decision in the log.
  - title: Proven on real systems
    details: 15 bugs in hashicorp/raft, 11 in rosedb, findings in pebble, memberlist and go-diskqueue. Most lose acknowledged data or leave a cluster unable to elect a leader.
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

A seed is not an input you choose; it's the source of every decision the
simulation makes. Five hundred seeds are five hundred different
histories of your system, each with its own crashes, delays and
interleavings, and each one you can replay. They're samples, not every
possible history: run more of them nightly.

## Where to start

- **New here?** [Why simulate?](/start/why) is a five-minute read on what
  this is for, and [the quickstart](/start/quickstart) finds three real
  bugs in a twenty-line store.
- **Bringing an existing project?** [Migrating your code](/guides/migrating)
  starts with one command that does the substitutions, and says how much
  is left after it, from a weekend to a project.
- **Curious how it can possibly work?** [How it works](/internals/) walks
  from the scheduler to guided exploration.

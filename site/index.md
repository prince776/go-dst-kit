---
layout: home

hero:
  name: go-dst-kit
  text: Test your Go system against crashes, power loss and partitions. Replay every failure.
  tagline: Deterministic simulation testing for ordinary Go. Your real code runs a whole cluster in one test process, on a simulated disk, network and clock. One seed decides every choice, so a failure replays step for step.
  actions:
    - theme: brand
      text: Quickstart
      link: /start/quickstart
    - theme: alt
      text: What it found
      link: /case-studies/
    - theme: alt
      text: GitHub
      link: https://github.com/prince776/go-dst-kit
---

<script setup>
import { withBase } from 'vitepress'
</script>

<div class="landing">

<section class="home-section">

## Bugs it found in real systems

Nine real codebases, 111 findings. Most lose
acknowledged data or leave a cluster stuck. Each one replays from a seed.

<div class="home-bugs">

<a class="home-bug" :href="withBase('/case-studies/raft')">
<span class="home-bug-project">hashicorp/raft</span>
<strong>A cluster that never elects a leader again</strong>
<span>A voter partitioned during a server replacement keeps a stale configuration. Lose one more server and a live majority stays leaderless for good.</span>
</a>

<a class="home-bug" :href="withBase('/case-studies/rosedb')">
<span class="home-bug-project">rosedb</span>
<strong>Orphaned WAL chunks read back as a valid record</strong>
<span>A power loss leaves part of a record behind. After a restart it joins the next record into one that passes its checksums, and reading it panics or returns a key and value nobody wrote.</span>
</a>

<a class="home-bug" :href="withBase('/case-studies/wal-g')">
<span class="home-bug-project">wal-g</span>
<strong>Retention deletes a backup that is still uploading</strong>
<span>A retention run that overlaps a backup hollows it out, and a later restore of that backup fails.</span>
</a>

<a class="home-bug" :href="withBase('/case-studies/raft')">
<span class="home-bug-project">hashicorp/raft</span>
<strong>A snapshot index that goes backwards</strong>
<span>Two snapshots race in ordinary operation; the new leader then resends the same snapshot forever: 27,593 times in one run.</span>
</a>

</div>

<p class="home-more">Also: 38 findings in <a :href="withBase('/case-studies/pebble')">pebble</a>, 11 in <a :href="withBase('/case-studies/memberlist')">memberlist</a>, and more in <a :href="withBase('/case-studies/go-diskqueue')">go-diskqueue</a>, <a :href="withBase('/case-studies/tidwall-wal')">tidwall/wal</a> and <a :href="withBase('/case-studies/yamux')">yamux</a>. <a :href="withBase('/case-studies/')">All case studies →</a></p>

</section>

<section class="home-section">

## How it works

<div class="home-steps">

<div class="home-step">
<span class="home-step-n">1</span>
<h3>Your code takes a World</h3>
<p>Goroutines, channels, locks, timers, files and sockets keep their shape but go through a <code>*dst.World</code>. <a :href="withBase('/guides/migrating')"><code>dstmigrate</code></a> does most of the rewrite, and <code>dstlint</code> catches what's left.</p>
</div>

<div class="home-step">
<span class="home-step-n">2</span>
<h3>A test runs the cluster under faults</h3>
<p>Hosts, processes and clients run in one process, one goroutine at a time. Each seed draws its own crashes, power losses, torn writes, partitions and interleavings, and your checks run throughout.</p>
</div>

<div class="home-step">
<span class="home-step-n">3</span>
<h3>A failing seed replays</h3>
<p>Same seed and code, same run. Rerun it with a flag, read its timeline, or let the kit shrink it to fewer faults.</p>
</div>

</div>

This is an ordinary Go test of a replicated store: three hosts and a
workload under the default faults, with one check after every step and
one at the end.

<<< @/snippets/home/home_test.go#test

</section>

<section class="home-section">

## What gets simulated

<div class="home-grid">

<div>
<h3>Scheduling</h3>
<p>One goroutine runs at a time; the seed picks which. Guided exploration steers toward rare interleavings.</p>
</div>

<div>
<h3>Disks</h3>
<p>Power loss mid-write, torn writes, lost or reordered directory updates, a full disk, corruption, slow and stalled IO.</p>
</div>

<div>
<h3>Network</h3>
<p>TCP-like streams and UDP. Partitions, one-way cuts, resets, loss, duplication and latency spikes.</p>
</div>

<div>
<h3>Hosts and processes</h3>
<p>Crashes, kills, pauses, power loss and restarts. A restarted process boots again from what its disk kept.</p>
</div>

<div>
<h3>Time</h3>
<p>Virtual time, so a day of timeouts runs in milliseconds. Each host's clock has its own offset and drift, and can step.</p>
</div>

<div>
<h3>Services you don't run</h3>
<p>Fakes for the outside world, with outages. Adapters for <code>net/http</code> and gRPC, and your own disk or network models.</p>
</div>

</div>

</section>

<section class="home-section home-split">

<div>

## Nothing changes in production

In production the World is the standard library: each call is the exact
`std` call behind one branch, with no extra logic and no dependencies.
An uncontended mutex costs 16.1ns against 15.2ns, and a TCP round trip
or an `fsync` is unchanged. [The numbers →](/reference/performance)

</div>

<div>

## Fits how you already test

It's `go test`. Your `testing.TB` helpers and assertion libraries run
inside the simulation. Seeds run in parallel worker processes, with
nightly sweeps in CI, Bazel support, and an `llms.txt` for coding
agents. [Migrating your code →](/guides/migrating)

</div>

</section>

<section class="home-section home-start">

## Start here

Go 1.25 or later. The library has no dependencies.

<div class="home-install">

```sh
go get github.com/prince776/go-dst-kit@latest
```

</div>

<div class="home-paths">

<a :href="withBase('/start/why')"><strong>Why simulate?</strong><span>What ordinary tests miss, and why a seed beats a flaky retry.</span></a>

<a :href="withBase('/start/quickstart')"><strong>Quickstart</strong><span>Find three bugs in a twenty-line note store.</span></a>

<a :href="withBase('/tutorial/1-a-store-on-a-host')"><strong>Tutorial</strong><span>Build and test a replicated KV store, step by step.</span></a>

<a :href="withBase('/internals/')"><strong>How it works</strong><span>The scheduler, the disk and network models, and guided exploration.</span></a>

</div>

</section>

</div>

---
layout: home

hero:
  name: go-dst-kit
  text: Deterministic Simulation Testing for Ordinary Go Code
  tagline: Run your real services as a whole cluster inside one go test, through crashes, power loss, partitions and clock skew. One seed decides every choice, so any failure replays exactly, step for step.
  actions:
    - theme: brand
      text: Get started
      link: /start/quickstart
    - theme: alt
      text: Case studies
      link: '#case-studies'
    - theme: alt
      text: GitHub
      link: https://github.com/prince776/go-dst-kit
---

<script setup>
import { withBase } from 'vitepress'
</script>

<div class="landing">

<section class="home-section home-demo">

## See it in 80 seconds

<div class="demo-grid">
<video class="demo-video" controls preload="none" playsinline poster="./media/go-dst-kit-demo-poster.png" src="./media/go-dst-kit-demo.mp4"></video>
<div class="demo-notes">

The [quickstart](/start/quickstart), narrated:

1. **A distributed lock breaks.** On seed 2, a delayed reply lets two workers write under the same lease.
2. **The seed replays it,** step for step, so you read what happened instead of guessing.
3. **Fencing tokens fix it.** With every fault on, a hundred seeds pass in under a second.

</div>
</div>

</section>

<section class="home-section">

## Why go-dst-kit

<div class="home-points">

<div>
<h3>Ordinary Go, no magic</h3>
<p>No patched runtime, custom toolchain, wasm build or hypervisor. Your code calls a World shaped like the standard library. In production each call is the <code>std</code> call itself, and the library has no dependencies.</p>
</div>

<div>
<h3>Every failure replays</h3>
<p>A failing seed reruns with the same interleaving, faults and clock readings. Read its timeline, ask <code>dst explain</code> for the first wrong event, or shrink it to fewer faults.</p>
</div>

<div>
<h3>The crashes real disks have</h3>
<p>Power loss mid-write, torn and unsynced writes, directory updates that don't survive. The disk is checked against an independent POSIX model and against crashes recorded on real file systems.</p>
</div>

<div>
<h3>A whole cluster in one test</h3>
<p>Hosts, processes, links and clocks in one process, on virtual time: timeouts and backoffs cost no wall-clock time, and seeds run in parallel worker processes.</p>
</div>

<div>
<h3>Reaches the rare cases</h3>
<p>Plain sweeps cover the common paths. Guided exploration steers seeds toward rare, dangerous states, such as retries in flight during a failover, and keeps the ones that get closer.</p>
</div>

<div>
<h3>Built for coding agents</h3>
<p><code>dstmigrate</code> does the mechanical rewrite and <code>dstlint</code> finds what's left. Skills, <code>llms.txt</code> and parseable output let an agent adopt, test and debug. Agents did most of the case-study adoptions.</p>
</div>

</div>

</section>

<section class="home-section">

## How it works

<div class="home-steps">

<div class="home-step">
<span class="home-step-n">1</span>
<h3>Your code takes a World</h3>
<p>Goroutines, channels, locks, timers, files and sockets keep their shape but go through a <code>*dst.World</code>. <a :href="withBase('/guides/migrating')"><code>dstmigrate</code></a> does most of the rewrite.</p>
</div>

<div class="home-step">
<span class="home-step-n">2</span>
<h3>A test runs the cluster under faults</h3>
<p>Hosts, processes and clients run one goroutine at a time. Each seed draws its own crashes, power losses, torn writes, partitions and interleavings, while your checks watch.</p>
</div>

<div class="home-step">
<span class="home-step-n">3</span>
<h3>A failing seed replays</h3>
<p>The test fails with the seed, the faults it drew and the command that replays it. Same seed and code, same run.</p>
</div>

</div>

<div class="home-code">

<div>
<p class="home-code-label">Your code, after migration</p>

<<< @/snippets/home/migrate.go#migrate

</div>

<div>
<p class="home-code-label">A test of a three-node store</p>

<<< @/snippets/home/home_test.go#test

</div>

</div>

</section>

<section class="home-section">

## Case studies

To try the kit on real code, we adopted it on nine codebases, from
hashicorp/raft and Pebble to wal-g. These are some of the findings. Each
replays from a seed and comes with its evidence, and several have a plain
Go test against the unmodified upstream code. Most haven't been reported
upstream yet, so read them as strong candidates, not confirmed bugs.

<div class="home-bugs">

<a class="home-bug" :href="withBase('/case-studies/raft')">
<span class="home-bug-project">hashicorp/raft</span>
<strong>A cluster that never elects a leader again</strong>
<span>A voter partitioned during a server replacement keeps a stale configuration. Lose one more server and a live majority stays leaderless for good.</span>
<span class="home-bug-status">Not reported yet; the symptom matches open issue #472</span>
</a>

<a class="home-bug" :href="withBase('/case-studies/rosedb')">
<span class="home-bug-project">rosedb</span>
<strong>A torn log record that reads back as valid</strong>
<span>A power loss leaves part of a record behind. After a restart it joins the next record into one that passes its checksums, and reading it panics or returns a key and value nobody wrote.</span>
<span class="home-bug-status">Not reported yet; reproduced by a plain test on the unmodified log</span>
</a>

<a class="home-bug" :href="withBase('/case-studies/wal-g')">
<span class="home-bug-project">wal-g</span>
<strong>Retention empties a backup while it uploads</strong>
<span>A retention run overlapping a backup push deletes its files. The push still reports success, and restoring the latest backup fails.</span>
<span class="home-bug-status">Not reported yet</span>
</a>

<a class="home-bug" :href="withBase('/case-studies/raft')">
<span class="home-bug-project">hashicorp/raft</span>
<strong>A snapshot index that goes backwards</strong>
<span>Two snapshots race in ordinary operation. The node later leads and resends the same snapshot forever: 27,593 times in one run.</span>
<span class="home-bug-status">Not reported yet</span>
</a>

</div>

<p class="home-more">More in <a :href="withBase('/case-studies/pebble')">Pebble</a>, <a :href="withBase('/case-studies/memberlist')">memberlist</a>, <a :href="withBase('/case-studies/go-diskqueue')">go-diskqueue</a>, <a :href="withBase('/case-studies/tidwall-wal')">tidwall/wal</a> and <a :href="withBase('/case-studies/yamux')">yamux</a>. <a :href="withBase('/case-studies/')">All case studies, with evidence and replay commands →</a></p>

</section>

<section class="home-section">

## What gets simulated

<div class="home-grid">

<div>
<h3>Scheduling</h3>
<p>One goroutine runs at a time; the seed picks which. Channels, select, locks and contexts go through the scheduler.</p>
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
<p>Virtual time. Each host's clock has its own offset and drift, and can step.</p>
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
`std` call behind one branch, with no extra logic. An uncontended mutex
costs 16.1ns against 15.2ns, and a TCP round trip or an `fsync` is
unchanged. [The numbers →](/reference/performance)

</div>

<div>

## Fits how you already test

It's `go test`. Your `testing.TB` helpers and assertion libraries run
inside the simulation. Nightly sweeps run in CI, Bazel works, and any
seed found anywhere replays on your laptop.
[Migrating your code →](/guides/migrating)

</div>

</section>

<section class="home-section">

## Start here

Go 1.25 or later.

<div class="home-install">

```sh
go get github.com/prince776/go-dst-kit@latest
```

</div>

<div class="home-paths">

<a :href="withBase('/start/why')"><strong>Why simulate?</strong><span>What ordinary tests miss, and why a seed beats a flaky retry.</span></a>

<a :href="withBase('/start/quickstart')"><strong>Quickstart</strong><span>Break a distributed lock two ways, then fix it with fencing.</span></a>

<a :href="withBase('/tutorial/1-a-store-on-a-host')"><strong>Tutorial</strong><span>Build and test a replicated KV store, step by step.</span></a>

<a :href="withBase('/internals/')"><strong>Internals</strong><span>The scheduler, the disk and network models, and guided exploration.</span></a>

</div>

</section>

<p class="home-footer">Apache 2.0 · Built by <a href="https://prince776.dev">Prince Gupta</a> · <a :href="withBase('/related-work')">Related work</a></p>

</div>

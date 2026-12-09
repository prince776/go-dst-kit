<template>
  <div class="hero-term" role="img" aria-label="A test run fails on seed 2891 with the faults it drew; rerunning that seed fails the same way">
    <div class="hero-term-bar"><span></span><span></span><span></span></div>
<pre><span class="p">$</span> go test ./store
<span class="f">--- FAIL: TestStore</span>
    seed 2891 failed: final check "converged" failed:
        db2 is missing key k17
    faults: host.power-loss, link.cut, disk.torn
    replay: go test -run '^TestStore$' ./store -dst.seed=2891

<span class="p">$</span> go test -run '^TestStore$' ./store -dst.seed=2891
<span class="c"># same crashes, same interleaving, same lost key</span>
<span class="f">--- FAIL: TestStore</span>
    seed 2891 failed: final check "converged" failed:
        db2 is missing key k17</pre>
  </div>
</template>

<style scoped>
.hero-term {
  width: 100%;
  max-width: 520px;
  border: 1px solid var(--vp-c-divider);
  border-radius: 10px;
  background: var(--vp-code-block-bg);
  overflow: hidden;
  text-align: left;
}
.hero-term-bar {
  display: flex;
  gap: 6px;
  padding: 10px 14px;
  border-bottom: 1px solid var(--vp-c-divider);
}
.hero-term-bar span {
  width: 10px;
  height: 10px;
  border-radius: 50%;
  background: var(--vp-c-divider);
}
pre {
  margin: 0;
  padding: 14px 16px 16px;
  font-family: var(--vp-font-family-mono);
  font-size: 12.5px;
  line-height: 1.6;
  color: var(--vp-c-text-1);
  overflow-x: auto;
  white-space: pre;
}
@media (max-width: 640px) {
  pre { font-size: 11px; }
}
.p { color: var(--vp-c-text-3); }
.f { color: var(--vp-c-danger-1); font-weight: 600; }
.c { color: var(--vp-c-text-3); }
</style>

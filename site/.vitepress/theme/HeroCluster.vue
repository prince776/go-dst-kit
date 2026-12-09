<template>
  <figure class="cl">
    <svg viewBox="0 0 520 354" role="img"
      aria-label="A five-node cluster in one simulated run: the leader n1 replicates to its followers while n5 is partitioned away, n3 has crashed and n4 has lost power. The final check finds a committed entry lost, and the seed replays the same run.">
      <!-- header -->
      <text x="16" y="24" class="mono strong">seed 2891</text>
      <text x="504" y="24" class="mono bad" text-anchor="end">✗ committed entry 41 was lost</text>

      <!-- faint full mesh -->
      <g class="mesh">
        <line v-for="(e, i) in mesh" :key="i" :x1="e[0].x" :y1="e[0].y" :x2="e[1].x" :y2="e[1].y" />
      </g>

      <!-- leader traffic -->
      <line :x1="n1.x" :y1="n1.y" :x2="n2.x" :y2="n2.y" class="link" />
      <line :x1="n1.x" :y1="n1.y" :x2="n4.x" :y2="n4.y" class="link" />
      <line :x1="n1.x" :y1="n1.y" :x2="n3.x" :y2="n3.y" class="dead" />
      <line :x1="n1.x" :y1="n1.y" :x2="n5.x" :y2="n5.y" class="cutlink" />

      <!-- partition -->
      <circle :cx="n5.x" :cy="n5.y" r="44" class="partition" />
      <g class="badstroke">
        <line :x1="cut.x - 6" :y1="cut.y - 6" :x2="cut.x + 6" :y2="cut.y + 6" />
        <line :x1="cut.x + 6" :y1="cut.y - 6" :x2="cut.x - 6" :y2="cut.y + 6" />
      </g>

      <!-- messages in flight -->
      <g class="msgs">
        <circle r="3.5" class="msg">
          <animateMotion :path="`M${n1.x},${n1.y} L${n2.x},${n2.y}`" dur="1.8s" repeatCount="indefinite" />
        </circle>
        <circle r="3.5" class="msg ack">
          <animateMotion :path="`M${n2.x},${n2.y} L${n1.x},${n1.y}`" dur="1.8s" begin="0.9s" repeatCount="indefinite" />
        </circle>
        <circle r="3.5" class="msg">
          <animateMotion :path="`M${n1.x},${n1.y} L${n4.x},${n4.y}`" dur="2.2s" begin="0.4s" repeatCount="indefinite" />
        </circle>
        <circle r="3.5" class="msg">
          <animateMotion :path="`M${n1.x},${n1.y} L${cut.x},${cut.y}`" dur="1.4s" begin="0.2s" repeatCount="indefinite" />
        </circle>
      </g>

      <!-- nodes -->
      <g v-for="n in nodes" :key="n.name">
        <circle :cx="n.x" :cy="n.y" r="25" :class="['node', n.state]" />
        <text :x="n.x" :y="n.y + 4" class="mono" text-anchor="middle" :class="{ dim: n.state === 'down' }">{{ n.name }}</text>
      </g>

      <!-- node notes -->
      <text :x="n1.x + 32" :y="n1.y - 8" class="small brand">leader</text>
      <text :x="n1.x + 32" :y="n1.y + 7" class="small dim">term 4</text>

      <g class="badstroke">
        <line :x1="n3.x + 16" :y1="n3.y - 30" :x2="n3.x + 28" :y2="n3.y - 18" />
        <line :x1="n3.x + 28" :y1="n3.y - 30" :x2="n3.x + 16" :y2="n3.y - 18" />
      </g>
      <text :x="n3.x" :y="n3.y + 44" class="small bad" text-anchor="middle">crashed</text>

      <path :d="`M${n4.x - 30} ${n4.y - 36} l-6 10 h5 l-3 10 l9 -13 h-5 l3 -7 z`" class="badfill" />
      <text :x="n4.x" :y="n4.y + 44" class="small bad" text-anchor="middle">power loss</text>
      <text :x="n4.x" :y="n4.y + 58" class="tiny dim" text-anchor="middle">unsynced writes gone</text>

      <text :x="n5.x" :y="n5.y + 60" class="small bad" text-anchor="middle">partitioned</text>

      <!-- replay -->
      <text x="16" y="344" class="mono small">
        <tspan class="dim">$</tspan> go test -run TestRaft -dst.seed=2891
        <tspan class="dim"> # the same run, every time</tspan>
      </text>
    </svg>
  </figure>
</template>

<script setup lang="ts">
// Five replicas on a pentagon around (260, 170).
const at = (deg: number) => {
  const r = (deg * Math.PI) / 180
  return { x: Math.round(260 + 112 * Math.cos(r)), y: Math.round(170 + 112 * Math.sin(r)) }
}
const n1 = { name: 'n1', state: 'leader', ...at(-90) }
const n2 = { name: 'n2', state: 'up', ...at(-18) }
const n3 = { name: 'n3', state: 'down', ...at(54) }
const n4 = { name: 'n4', state: 'hurt', ...at(126) }
const n5 = { name: 'n5', state: 'up', ...at(198) }
const nodes = [n1, n2, n3, n4, n5]
// Where the leader's link to n5 meets the partition around n5.
const cut = (() => {
  const dx = n1.x - n5.x, dy = n1.y - n5.y, d = Math.hypot(dx, dy)
  return { x: Math.round(n5.x + (44 * dx) / d), y: Math.round(n5.y + (44 * dy) / d) }
})()
const mesh = nodes.flatMap((a, i) => nodes.slice(i + 1).map((b) => [a, b]))
</script>

<style scoped>
.cl {
  margin: 0;
  width: 100%;
  max-width: 540px;
  padding: 8px 4px 2px;
  border: 1px solid var(--vp-c-divider);
  border-radius: 12px;
  background: var(--vp-c-bg-soft);
}
svg { display: block; width: 100%; height: auto; }
text { fill: var(--vp-c-text-1); font-size: 12px; font-family: var(--vp-font-family-base); }
.mono { font-family: var(--vp-font-family-mono); }
.strong { font-weight: 600; }
.small { font-size: 11px; }
.tiny { font-size: 10px; }
.dim { fill: var(--vp-c-text-3); }
.bad { fill: var(--vp-c-danger-1); }
.brand { fill: var(--vp-c-brand-1); font-weight: 600; }
.mesh line { stroke: var(--vp-c-divider); stroke-width: 1; }
.link { stroke: var(--vp-c-text-2); stroke-width: 1.5; }
.dead { stroke: var(--vp-c-text-3); stroke-width: 1.5; stroke-dasharray: 2 4; }
.cutlink { stroke: var(--vp-c-text-2); stroke-width: 1.5; stroke-dasharray: 5 3; }
.partition { fill: var(--vp-c-danger-soft); fill-opacity: 0.5; stroke: var(--vp-c-danger-1); stroke-width: 1.5; stroke-dasharray: 6 4; }
.node { fill: var(--vp-c-bg); stroke: var(--vp-c-text-2); stroke-width: 1.5; }
.node.leader { stroke: var(--vp-c-brand-1); stroke-width: 2.5; }
.node.down { stroke: var(--vp-c-text-3); stroke-dasharray: 3 3; fill: var(--vp-c-bg-soft); }
.node.hurt { stroke: var(--vp-c-danger-1); }
.msg { fill: var(--vp-c-brand-1); }
.msg.ack { fill: var(--vp-c-text-2); }
.badfill { fill: var(--vp-c-danger-1); }
.badstroke line { stroke: var(--vp-c-danger-1); stroke-width: 2.5; stroke-linecap: round; }
@media (prefers-reduced-motion: reduce) { .msgs { display: none; } }
</style>

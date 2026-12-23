import { execFileSync } from 'node:child_process'
import { defineConfig } from 'vitepress'

// The Guides sidebar: learning first, then the how-to guides. Only
// Start is open by default; a group with the current page opens itself.
const guide = [
  {
    text: 'Start',
    collapsed: false,
    items: [
      { text: 'Why simulate?', link: '/start/why' },
      { text: 'Quickstart', link: '/start/quickstart' },
      { text: 'The mental model', link: '/start/concepts' },
      { text: 'What you get out of the box', link: '/start/out-of-the-box' },
      { text: 'Using with coding agents', link: '/start/agents' },
      { text: 'FAQ', link: '/start/faq' },
    ],
  },
  {
    text: 'Tutorial: a replicated KV store',
    collapsed: true,
    items: [
      { text: '1. A KV store on a host', link: '/tutorial/1-a-store-on-a-host' },
      { text: '2. The network', link: '/tutorial/2-the-network' },
      { text: '3. Disks and crashes', link: '/tutorial/3-disks-and-crashes' },
      { text: '4. A replica, and fresh reads', link: '/tutorial/4-checks' },
      { text: '5. Faking a service', link: '/tutorial/5-faking-a-service' },
      { text: '6. A failing seed', link: '/tutorial/6-a-failing-seed' },
      { text: '7. CI and guided exploration', link: '/tutorial/7-ci-and-guided-exploration' },
    ],
  },
  {
    text: 'Adopting',
    collapsed: true,
    items: [
      { text: 'Migrating your code', link: '/guides/migrating' },
      { text: 'Escapes', link: '/guides/escapes' },
      { text: "Services you don't run", link: '/guides/services' },
      { text: 'Your own filesystem or network', link: '/guides/devices' },
    ],
  },
  {
    text: 'Writing good tests',
    collapsed: true,
    items: [
      { text: 'Designing the workload', link: '/guides/workload' },
      { text: 'Checks that mean something', link: '/guides/checks' },
      { text: 'Assertions and your test helpers', link: '/guides/assertions' },
      { text: 'Faking the services you call', link: '/guides/fakes' },
      { text: 'Rare paths: Buggify', link: '/guides/buggify' },
      { text: 'Work that takes time', link: '/guides/work' },
      { text: 'Proving your checks work', link: '/guides/proving-checks' },
    ],
  },
  {
    text: 'Finding bugs',
    collapsed: true,
    items: [
      { text: 'When a seed fails', link: '/guides/debugging' },
      { text: 'Time-travel debugging', link: '/guides/time-travel' },
      { text: 'Why did it fail?', link: '/guides/why' },
      { text: 'Finding rare bugs', link: '/guides/guided-exploration' },
      {
        text: 'Detectors',
        link: '/guides/detectors',
        collapsed: false,
        items: [
          { text: 'Leaks', link: '/guides/leaks' },
          { text: 'Lock order', link: '/guides/lockdep' },
          { text: 'Races', link: '/guides/race' },
        ],
      },
      { text: 'Running in CI', link: '/guides/ci' },
      { text: 'Using Bazel', link: '/guides/bazel' },
    ],
  },
  {
    text: 'Extending',
    collapsed: true,
    items: [
      { text: 'Your own devices', link: '/guides/custom-devices' },
      { text: 'Your own faults', link: '/guides/custom-faults' },
    ],
  },
  {
    text: 'Background',
    collapsed: true,
    items: [
      { text: 'Limits', link: '/limits' },
      { text: 'Related work', link: '/related-work' },
    ],
  },
]

export default defineConfig({
  title: 'go-dst-kit',
  description: 'Deterministic simulation testing for ordinary Go',
  base: process.env.SITE_BASE ?? '/',
  cleanUrls: true,
  // A Markdown copy of every page beside its HTML, for agents (llms.txt).
  buildEnd(site) {
    execFileSync('go', ['run', './cmd/genllms', '--pages', site.outDir], { cwd: `${site.srcDir}/../tools`, stdio: 'inherit' })
  },
  head: [
    ['link', { rel: 'icon', href: '/favicon.ico', sizes: 'any' }],
    ['link', { rel: 'icon', type: 'image/svg+xml', href: '/favicon.svg' }],
    ['link', { rel: 'apple-touch-icon', href: '/apple-touch-icon.png' }],
    // Page views, without cookies (goatcounter.com). It counts nothing on
    // localhost. The theme counts the pages opened by a link.
    ['script', { async: '', src: 'https://gc.zgo.at/count.js', 'data-goatcounter': 'https://go-dst-kit.goatcounter.com/count' }],
  ],
  lastUpdated: false,
  themeConfig: {
    logo: '/favicon.svg',
    nav: [
      { text: 'Guides', link: '/start/why', activeMatch: '^/(start|tutorial|guides)/|^/(limits|related-work)' },
      { text: 'Internals', link: '/internals/', activeMatch: '^/internals/' },
      { text: 'API Reference', link: '/reference/api', activeMatch: '^/reference/' },
      { text: 'Case studies', link: '/case-studies/', activeMatch: '^/case-studies/' },
    ],
    // One sidebar per top-level section, so each shows only its own pages.
    sidebar: {
      '/start/': guide,
      '/tutorial/': guide,
      '/limits': guide,
      '/related-work': guide,
      '/guides/': guide,
      '/internals/': [
        {
          text: 'Internals',
          collapsed: false,
          items: [
            { text: 'Architecture', link: '/internals/' },
            { text: 'The scheduler', link: '/internals/scheduler' },
            { text: 'Determinism and replay', link: '/internals/determinism' },
            { text: 'Runs and worker processes', link: '/internals/execution' },
          ],
        },
        {
          text: 'The models',
          collapsed: false,
          items: [
            { text: 'The simulated disk', link: '/internals/disk' },
            { text: 'The simulated network', link: '/internals/network' },
            { text: 'How the models are checked', link: '/internals/models' },
          ],
        },
        {
          text: 'Finding bugs',
          collapsed: false,
          items: [
            { text: 'Faults and the swarm', link: '/internals/faults' },
            { text: 'Guided exploration', link: '/internals/explorer' },
            { text: 'Shrinking (experimental)', link: '/internals/shrinking' },
            { text: 'Leak detection', link: '/internals/leaks' },
            { text: 'Lock-order detection', link: '/internals/lockdep' },
            { text: 'Race detection', link: '/internals/race' },
            { text: 'Time-travel debugging', link: '/internals/time-travel' },
          ],
        },
      ],
      '/reference/': [
        {
          text: 'API',
          collapsed: false,
          items: [
            { text: 'API at a glance', link: '/reference/api' },
            { text: 'Substitutions', link: '/reference/substitutions' },
            { text: 'Flags and options', link: '/reference/flags' },
            { text: 'CLI tools', link: '/reference/tools' },
            { text: 'Time travel in detail', link: '/reference/time-travel' },
          ],
        },
        {
          text: 'Faults',
          collapsed: false,
          items: [
            { text: 'The fault model', link: '/reference/fault-model' },
            { text: 'Fault specification', link: '/reference/fault-spec' },
          ],
        },
        {
          text: 'Project',
          collapsed: false,
          items: [
            { text: 'Compatibility', link: '/reference/compatibility' },
            { text: 'Performance', link: '/reference/performance' },
            { text: 'Changelog', link: '/reference/changelog' },
          ],
        },
      ],
      '/case-studies/': [
        {
          text: 'Case studies',
          collapsed: false,
          items: [{ text: 'Overview', link: '/case-studies/' }],
        },
        {
          text: 'Consensus and membership',
          collapsed: false,
          items: [
            { text: 'hashicorp/raft', link: '/case-studies/raft' },
            { text: 'hashicorp/memberlist', link: '/case-studies/memberlist' },
          ],
        },
        {
          text: 'Storage engines and logs',
          collapsed: false,
          items: [
            { text: 'cockroachdb/pebble', link: '/case-studies/pebble' },
            { text: 'rosedb and its WAL', link: '/case-studies/rosedb' },
            { text: 'tidwall/wal', link: '/case-studies/tidwall-wal' },
            { text: 'go-diskqueue', link: '/case-studies/go-diskqueue' },
          ],
        },
        {
          text: 'Applications',
          collapsed: false,
          items: [
            { text: 'wal-g (PostgreSQL backups)', link: '/case-studies/wal-g' },
            { text: 'LLM-Tor (a payments backend)', link: '/case-studies/llm-tor' },
          ],
        },
        {
          text: 'Worked example',
          collapsed: false,
          items: [{ text: 'hashicorp/yamux, start to finish', link: '/case-studies/yamux' }],
        },
      ],
    },
    socialLinks: [{ icon: 'github', link: 'https://github.com/prince776/go-dst-kit' }],
    search: { provider: 'local' },
    outline: { level: [2, 3] },
    footer: { message: 'Apache-2.0. What is stable, and what may change: Compatibility.' },
  },
})

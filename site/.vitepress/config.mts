import { execFileSync } from 'node:child_process'
import { defineConfig } from 'vitepress'

export default defineConfig({
  title: 'go-dst-kit',
  description: 'Deterministic simulation testing for ordinary Go',
  base: process.env.SITE_BASE ?? '/',
  // Local review only: lets the dev server answer through an ngrok tunnel.
  vite: { server: { allowedHosts: ['.ngrok-free.app'] } },
  cleanUrls: true,
  // A Markdown copy of every page beside its HTML, for agents (llms.txt).
  buildEnd(site) {
    execFileSync('go', ['run', './cmd/genllms', '--pages', site.outDir], { cwd: `${site.srcDir}/../tools`, stdio: 'inherit' })
  },
  lastUpdated: false,
  themeConfig: {
    nav: [
      { text: 'Quickstart', link: '/start/quickstart' },
      { text: 'Guides', link: '/guides/migrating' },
      { text: 'How it works', link: '/internals/' },
      { text: 'Reference', link: '/reference/api' },
      { text: 'Case studies', link: '/case-studies/' },
    ],
    sidebar: [
      {
        text: 'Learn',
        items: [
          { text: 'Why simulate?', link: '/start/why' },
          { text: 'Quickstart', link: '/start/quickstart' },
          { text: 'The mental model', link: '/start/concepts' },
          {
            text: 'Tutorial: a replicated KV store',
            collapsed: false,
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
          { text: 'What you get out of the box', link: '/start/out-of-the-box' },
          { text: 'Using with coding agents', link: '/start/agents' },
          { text: 'FAQ', link: '/start/faq' },
        ],
      },
      {
        text: 'Guides: adopting',
        collapsed: false,
        items: [
          { text: 'Migrating your code', link: '/guides/migrating' },
          { text: 'Escapes', link: '/guides/escapes' },
          { text: "Services you don't run", link: '/guides/services' },
          { text: 'Your own filesystem or network', link: '/guides/devices' },
        ],
      },
      {
        text: 'Guides: writing good tests',
        collapsed: false,
        items: [
          { text: 'Designing the workload', link: '/guides/workload' },
          { text: 'Checks that mean something', link: '/guides/checks' },
          { text: 'Assertions and your test helpers', link: '/guides/assertions' },
          { text: 'Faking the services you call', link: '/guides/fakes' },
          { text: 'Rare paths: Buggify', link: '/guides/buggify' },
          { text: 'Proving your checks work', link: '/guides/proving-checks' },
        ],
      },
      {
        text: 'Guides: finding bugs',
        collapsed: false,
        items: [
          { text: 'When a seed fails', link: '/guides/debugging' },
          { text: 'Finding rare bugs', link: '/guides/guided-exploration' },
          { text: 'Running in CI', link: '/guides/ci' },
          { text: 'Using Bazel', link: '/guides/bazel' },
        ],
      },
      {
        text: 'Guides: extending',
        collapsed: false,
        items: [
          { text: 'Your own devices', link: '/guides/custom-devices' },
          { text: 'Your own faults', link: '/guides/custom-faults' },
        ],
      },
      {
        text: 'How it works',
        items: [
          { text: 'Architecture', link: '/internals/' },
          { text: 'The scheduler', link: '/internals/scheduler' },
          { text: 'The simulated disk', link: '/internals/disk' },
          { text: 'The simulated network', link: '/internals/network' },
          { text: 'How the models are checked', link: '/internals/models' },
          { text: 'Faults and the swarm', link: '/internals/faults' },
          { text: 'Determinism and replay', link: '/internals/determinism' },
          { text: 'Runs and worker processes', link: '/internals/execution' },
          { text: 'Guided exploration', link: '/internals/explorer' },
          { text: 'Shrinking (experimental)', link: '/internals/shrinking' },
        ],
      },
      {
        text: 'Reference',
        items: [
          { text: 'API at a glance', link: '/reference/api' },
          { text: 'Substitutions', link: '/reference/substitutions' },
          { text: 'The fault model', link: '/reference/fault-model' },
          { text: 'Fault specification', link: '/reference/fault-spec' },
          { text: 'Flags and options', link: '/reference/flags' },
          { text: 'CLI tools', link: '/reference/tools' },
          { text: 'Compatibility', link: '/reference/compatibility' },
          { text: 'Performance', link: '/reference/performance' },
          { text: 'Changelog', link: '/reference/changelog' },
        ],
      },
      {
        text: 'Field notes',
        items: [
          { text: 'What it found', link: '/case-studies/' },
                    { text: 'Worked example: yamux', link: '/case-studies/yamux' },
          { text: 'hashicorp/raft', link: '/case-studies/raft' },
          { text: 'rosedb and its WAL', link: '/case-studies/rosedb' },
          { text: 'cockroachdb/pebble', link: '/case-studies/pebble' },
          { text: 'hashicorp/memberlist', link: '/case-studies/memberlist' },
          { text: 'go-diskqueue', link: '/case-studies/go-diskqueue' },
          { text: 'wal-g', link: '/case-studies/wal-g' },
          { text: 'LLM-Tor', link: '/case-studies/llm-tor' },
          { text: 'tidwall/wal', link: '/case-studies/tidwall-wal' },

          { text: 'Limits', link: '/limits' },
          { text: 'Related work', link: '/related-work' },
        ],
      },
    ],
    socialLinks: [{ icon: 'github', link: 'https://github.com/prince776/go-dst-kit' }],
    search: { provider: 'local' },
    outline: { level: [2, 3] },
    footer: { message: 'Apache-2.0. What is stable, and what may change: Compatibility.' },
  },
})

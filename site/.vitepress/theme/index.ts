import { h, nextTick, onMounted, watch } from 'vue'
import DefaultTheme from 'vitepress/theme'
import { useRoute } from 'vitepress'
import HeroCluster from './HeroCluster.vue'
import './home.css'

// Scroll the sidebar so the current page's link is in view: opening a
// deep page (or following a link to one) otherwise leaves the sidebar at
// its top. Only the sidebar scrolls, never the page.
function revealActiveLink() {
  nextTick(() => {
    const nav = document.querySelector('.VPSidebar') as HTMLElement | null
    const link = nav?.querySelector('.is-active > .item, .is-active') as HTMLElement | null
    if (!nav || !link) return
    const n = nav.getBoundingClientRect()
    const l = link.getBoundingClientRect()
    if (l.top < n.top + 64 || l.bottom > n.bottom - 32) {
      nav.scrollTop += l.top - n.top - n.height / 3
    }
  })
}

// Count a page opened by a link: the site is one page to the browser, so
// GoatCounter's script counts only the first (.vitepress/config.mts).
function countPage(path: string) {
  (window as any).goatcounter?.count?.({ path })
}

// The default theme, with the home page's hero showing a simulated
// cluster in one seed, and a sidebar that follows the current page.
export default {
  extends: DefaultTheme,
  Layout: () => h(DefaultTheme.Layout, null, {
    'home-hero-image': () => h(HeroCluster),
  }),
  setup() {
    const route = useRoute()
    onMounted(revealActiveLink)
    watch(() => route.path, revealActiveLink)
    watch(() => route.path, countPage)
  },
}

import { h } from 'vue'
import DefaultTheme from 'vitepress/theme'
import HeroTerminal from './HeroTerminal.vue'
import './home.css'

// The default theme, with the home page's hero showing a failing seed and
// its replay. Everything else is the default theme unchanged.
export default {
  extends: DefaultTheme,
  Layout: () => h(DefaultTheme.Layout, null, {
    'home-hero-image': () => h(HeroTerminal),
  }),
}

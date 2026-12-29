import { ref, watch } from 'vue'

export const dark = ref(typeof localStorage !== 'undefined' && localStorage.getItem('theme') === 'dark')

export function syncTheme() {
  watch(dark, value => {
    const mode = value ? 'dark' : 'light'
    document.documentElement.dataset.theme = mode
    document.documentElement.setAttribute('theme-mode', mode)
    localStorage.setItem('theme', mode)
  }, { immediate: true, flush: 'sync' })
}

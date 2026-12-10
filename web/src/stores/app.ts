import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import type { SupportedLocale } from '@/locales'

// The applied color scheme.
export type Theme = 'light' | 'dark'
// The user's choice; "system" follows the operating system preference.
export type ThemePreference = Theme | 'system'

const DARK_QUERY = '(prefers-color-scheme: dark)'

function systemPrefersDark(): boolean {
  return typeof window !== 'undefined' && typeof window.matchMedia === 'function'
    && window.matchMedia(DARK_QUERY).matches
}

export const useAppStore = defineStore('app', () => {
  const locale = ref<SupportedLocale>('en-US')
  const theme = ref<ThemePreference>('system')
  const sidebarCollapsed = ref(false)

  // Track live OS changes so "system" switches without a reload.
  const systemDark = ref(systemPrefersDark())
  if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
    window.matchMedia(DARK_QUERY).addEventListener?.('change', event => {
      systemDark.value = event.matches
    })
  }

  const resolvedTheme = computed<Theme>(() => {
    if (theme.value === 'system') return systemDark.value ? 'dark' : 'light'
    return theme.value
  })

  function setLocale(l: SupportedLocale) {
    locale.value = l
  }
  function setTheme(t: ThemePreference) {
    theme.value = t
  }
  function toggleSidebar() {
    sidebarCollapsed.value = !sidebarCollapsed.value
  }

  return { locale, theme, resolvedTheme, sidebarCollapsed, setLocale, setTheme, toggleSidebar }
}, {
  persist: {
    storage: typeof window !== 'undefined' ? window.localStorage : undefined,
    pick: ['locale', 'theme', 'sidebarCollapsed']
  }
})

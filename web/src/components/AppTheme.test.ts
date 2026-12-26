import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { computed, defineComponent, nextTick } from 'vue'
import { ConfigProvider, theme } from 'ant-design-vue'
import { expect, it } from 'vitest'
import { useAppStore } from '@/stores/app'
import AppTheme from './AppTheme.vue'

// The app shell in miniature: the store's theme picks the Ant algorithm.
const Harness = defineComponent({
  components: { ConfigProvider, AppTheme },
  setup: () => {
    const app = useAppStore()
    return { algorithm: computed(() => app.resolvedTheme === 'dark' ? theme.darkAlgorithm : theme.defaultAlgorithm) }
  },
  template: '<ConfigProvider :theme="{ algorithm }"><AppTheme><div /></AppTheme></ConfigProvider>',
})

it('updates custom surface and text colors with the component theme', async () => {
  const pinia = createPinia()
  setActivePinia(pinia)
  const app = useAppStore()
  app.setTheme('dark')
  const wrapper = mount(Harness, { global: { plugins: [pinia] } })
  const root = document.documentElement
  expect(root.style.getPropertyValue('--ant-color-bg-container')).toBe('#141414')
  expect(root.style.getPropertyValue('--ant-color-bg-layout')).toBe('#000000')
  expect(root.style.getPropertyValue('--ant-color-text')).toContain('255, 255, 255')
  expect(root.style.colorScheme).toBe('dark')
  expect(root.lang).toBe('en-US')
  app.setTheme('light')
  await nextTick()
  expect(root.style.getPropertyValue('--ant-color-bg-container')).toBe('#ffffff')
  app.setTheme('dark')
  await nextTick()
  expect(root.style.getPropertyValue('--ant-color-bg-container')).toBe('#141414')
  // Without an OS dark preference, "system" resolves to light.
  app.setTheme('system')
  await nextTick()
  expect(root.style.colorScheme).toBe('light')
  wrapper.unmount()
})

// Every `var(--ant-*)` in the sources must be one AppTheme defines; an
// undefined variable renders transparent (a status dot loses its colour).
const sources = import.meta.glob(['/src/**/*.vue', '/src/**/*.scss', '/src/**/*.css'], { query: '?raw', import: 'default', eager: true }) as Record<string, string>

function referencedVars(): Map<string, string[]> {
  const out = new Map<string, string[]>()
  for (const [file, text] of Object.entries(sources)) {
    for (const [, name] of text.matchAll(/var\(\s*(--ant-[a-z0-9-]+)/g)) {
      if (name) out.set(name, [...(out.get(name) ?? []), file])
    }
  }
  return out
}

it.each(['light', 'dark'] as const)('defines every --ant-* variable the sources use in the %s theme', async mode => {
  const pinia = createPinia()
  setActivePinia(pinia)
  const app = useAppStore()
  app.setTheme(mode)
  const root = document.documentElement
  root.removeAttribute('style')
  const wrapper = mount(Harness, { global: { plugins: [pinia] } })
  await nextTick()
  const used = referencedVars()
  // The dashboard status dots are the regression this guards.
  expect([...used.keys()]).toEqual(expect.arrayContaining(['--ant-color-warning', '--ant-color-text-quaternary']))
  const missing = [...used].filter(([name]) => !root.style.getPropertyValue(name).trim()).map(([name, files]) => `${name} (${files.join(', ')})`)
  expect(missing).toEqual([])
  expect(root.style.colorScheme).toBe(mode)
  wrapper.unmount()
})
